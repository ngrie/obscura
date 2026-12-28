package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os/exec"
	"strconv"
	"time"
)

// Every ffmpeg/ffprobe run starts with these flags. -loglevel error keeps
// stderr short; it may still contain embedded metadata such as titles, so it
// only ever lives in an in-memory buffer and never reaches logs or errors.
var (
	ffmpegBase  = []string{"-hide_banner", "-nostats", "-nostdin", "-loglevel", "error"}
	ffprobeBase = []string{"-hide_banner", "-loglevel", "error"}
)

// videoFormats lists the demuxers ffmpeg may use for an uploaded video.
// Restricting them keeps playlist/indirection formats (HLS, DASH, concat, …)
// out: those would make ffmpeg fetch arbitrary URLs or local files named
// inside the upload.
const videoFormats = "mov,matroska,avi,flv,mpegts,mpeg,asf,ogg,mxf,ivf,nut,rm,dv,wtv,h264,hevc,m4v,mpegvideo,obu"

const (
	maxStderr      = 64 << 10
	maxProbeOutput = 4 << 20
	// A 640×2048 RGBA PNG is at most ~5 MiB; anything larger is not a thumbnail.
	maxThumbPNG = 16 << 20

	thumbMaxWidth  = 640
	thumbMaxHeight = 2048
	thumbQuality   = 85
	// Videos are not thumbnailed later than this by default.
	thumbDefaultMax = 5 * time.Second

	maxImagePixels = 200_000_000
	maxVideoPixels = 8192 * 8192
)

// thumbBackground matches the UI's page background; JPEG has no alpha, so
// transparent images are flattened onto it.
var thumbBackground = color.RGBA{R: 0x09, G: 0x09, B: 0x0b, A: 0xff}

// toolError deliberately keeps stderr out of Error(): callers may log errors,
// and stderr can contain metadata embedded in the upload.
type toolError struct {
	tool   string
	err    error
	stderr []byte
}

func (e *toolError) Error() string {
	var ee *exec.ExitError
	if errors.As(e.err, &ee) {
		return fmt.Sprintf("media: %s failed (exit status %d)", e.tool, ee.ExitCode())
	}
	return fmt.Sprintf("media: %s failed", e.tool)
}

func (e *toolError) Unwrap() error { return e.err }

// limitedBuffer keeps the first max bytes and silently discards the rest, so a
// misbehaving tool cannot exhaust memory.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room < len(p) {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

type tools struct {
	ffmpeg  string
	ffprobe string
}

// run reduces the environment to TMPDIR, pointing into the job's work dir, so
// nothing can spill elsewhere.
func (t *tools) run(ctx context.Context, bin, dir string, args []string, stdoutMax int) ([]byte, error) {
	stdout := &limitedBuffer{max: stdoutMax}
	stderr := &limitedBuffer{max: maxStderr}
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // fixed binary, arguments are built by this package, no shell
	cmd.Dir = dir
	cmd.Env = []string{"TMPDIR=" + dir}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	name := "ffmpeg"
	if bin == t.ffprobe {
		name = "ffprobe"
	}
	if err != nil {
		return nil, &toolError{tool: name, err: err, stderr: stderr.buf.Bytes()}
	}
	if stdout.overflow {
		return nil, &toolError{tool: name, err: errors.New("output too large"), stderr: stderr.buf.Bytes()}
	}
	return stdout.buf.Bytes(), nil
}

type input struct {
	url       string
	protocols string // -protocol_whitelist
	format    string // forced demuxer (-f), or empty
	formats   string // -format_whitelist when not forced
}

func (in input) args() []string {
	a := []string{"-protocol_whitelist", in.protocols}
	if in.format != "" {
		a = append(a, "-f", in.format)
	} else if in.formats != "" {
		a = append(a, "-format_whitelist", in.formats)
	}
	return a
}

type probeResult struct {
	Streams []probeStream `json:"streams"`
	Format  struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
}

type probeStream struct {
	Index         int    `json:"index"`
	CodecType     string `json:"codec_type"`
	CodecName     string `json:"codec_name"`
	Profile       string `json:"profile"`
	PixFmt        string `json:"pix_fmt"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Duration      string `json:"duration"`
	NbReadPackets string `json:"nb_read_packets"`
	Disposition   struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
	Tags struct {
		Rotate string `json:"rotate"`
	} `json:"tags"`
	SideDataList []struct {
		Rotation *float64 `json:"rotation"`
	} `json:"side_data_list"`
}

func (t *tools) probe(ctx context.Context, dir string, in input, countPackets bool) (*probeResult, error) {
	args := append([]string{}, ffprobeBase...)
	if countPackets {
		args = append(args, "-count_packets")
	}
	args = append(args, in.args()...)
	args = append(args, "-print_format", "json", "-show_format", "-show_streams", "-i", in.url)
	out, err := t.run(ctx, t.ffprobe, dir, args, maxProbeOutput)
	if err != nil {
		return nil, err
	}
	var pr probeResult
	if err := json.Unmarshal(out, &pr); err != nil {
		return nil, fmt.Errorf("media: parse ffprobe output: %w", err)
	}
	return &pr, nil
}

// videoStream returns the first real video stream, skipping cover art.
func (pr *probeResult) videoStream() *probeStream {
	for i := range pr.Streams {
		s := &pr.Streams[i]
		if s.CodecType == "video" && s.Disposition.AttachedPic == 0 {
			return s
		}
	}
	return nil
}

func (pr *probeResult) audioStream() *probeStream {
	for i := range pr.Streams {
		if pr.Streams[i].CodecType == "audio" {
			return &pr.Streams[i]
		}
	}
	return nil
}

func (pr *probeResult) duration() float64 {
	if d := parseSeconds(pr.Format.Duration); d > 0 {
		return d
	}
	if v := pr.videoStream(); v != nil {
		return parseSeconds(v.Duration)
	}
	return 0
}

func parseSeconds(s string) float64 {
	d, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
		return 0
	}
	return d
}

// displaySize swaps width and height for streams rotated by ±90°, so the
// catalog stores what the browser shows.
func (s *probeStream) displaySize() (w, h int) {
	rot := 0.0
	for _, sd := range s.SideDataList {
		if sd.Rotation != nil {
			rot = *sd.Rotation
		}
	}
	if rot == 0 && s.Tags.Rotate != "" {
		rot, _ = strconv.ParseFloat(s.Tags.Rotate, 64)
	}
	if r := math.Mod(math.Abs(rot), 180); r > 45 && r < 135 {
		return s.Height, s.Width
	}
	return s.Width, s.Height
}

// videoPlan is the outcome of the remux-vs-transcode decision.
type videoPlan struct {
	copyVideo bool
	copyAudio bool
	hasAudio  bool
	// downscale is the target length of the shorter edge, or 0 to keep the size.
	downscale int
}

// planVideo copies H.264 8-bit yuv420p as is and transcodes everything else.
// Downscaling only applies if the shorter edge exceeds the requested length.
func planVideo(v, a *probeStream, downscale int) videoPlan {
	p := videoPlan{hasAudio: a != nil}
	if min(v.Width, v.Height) > downscale {
		p.downscale = downscale
	}
	p.copyVideo = v.CodecName == "h264" && v.PixFmt == "yuv420p" && p.downscale == 0
	p.copyAudio = a != nil && a.CodecName == "aac"
	return p
}

// evenScaleFilter rounds to even dimensions, which yuv420p requires.
const evenScaleFilter = "scale=trunc(iw/2)*2:trunc(ih/2)*2"

// downscaleFilter scales the shorter edge to at most edge px (never up), keeps
// the aspect ratio and yields even dimensions for both orientations.
func downscaleFilter(edge int) string {
	return fmt.Sprintf("scale='if(gt(iw,ih),-2,trunc(min(%[1]d,iw)/2)*2)':'if(gt(iw,ih),trunc(min(%[1]d,ih)/2)*2,-2)'", edge)
}

func (p videoPlan) args(in input, videoIndex int, out string) []string {
	args := append([]string{}, ffmpegBase...)
	args = append(args, "-y")
	args = append(args, in.args()...)
	args = append(args, "-i", in.url,
		"-map", "0:"+strconv.Itoa(videoIndex), "-map", "0:a:0?")
	if p.copyVideo {
		args = append(args, "-c:v", "copy")
	} else {
		vf := evenScaleFilter
		if p.downscale > 0 {
			vf = downscaleFilter(p.downscale)
		}
		args = append(args, "-vf", vf, "-c:v", "libx264", "-preset", "fast", "-crf", "23", "-pix_fmt", "yuv420p")
	}
	if p.hasAudio {
		if p.copyAudio {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", "aac", "-b:a", "128k")
		}
	}
	return append(args, "-max_muxing_queue_size", "4096", "-movflags", "+faststart", "-f", "mp4", out)
}

func defaultVideoThumb(duration float64) time.Duration {
	return min(thumbDefaultMax, time.Duration(duration*0.1*float64(time.Second)))
}

// thumbnail renders the last frame that starts at or before the position, like
// a paused player. The PNG only ever exists in memory.
func (t *tools) thumbnail(ctx context.Context, dir string, in input, at time.Duration) ([]byte, error) {
	// The window is widened if it has no frame, e.g. because the audio is
	// longer than the video. The first frame is the last resort.
	for _, window := range []time.Duration{500 * time.Millisecond, 3 * time.Second, 0} {
		if at <= 0 {
			window = 0
		}
		png, err := t.renderFrame(ctx, dir, in, at, window)
		if err != nil {
			return nil, err
		}
		if len(png) > 0 {
			return encodeThumb(png)
		}
		if window == 0 {
			break
		}
	}
	return nil, errors.New("media: no frame for thumbnail")
}

// renderFrame returns the last frame within the window that ends at the given
// position, or the very first frame if window is 0. The result is empty if
// there is no such frame.
func (t *tools) renderFrame(ctx context.Context, dir string, in input, at, window time.Duration) ([]byte, error) {
	args := append([]string{}, ffmpegBase...)
	args = append(args, in.args()...)
	vf := fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease", thumbMaxWidth, thumbMaxHeight)
	if window > 0 {
		start := max(at-window, 0)
		length := at - start
		// -t counts from the first decoded frame, not from the start, so it
		// only limits the work and select enforces the end.
		args = append(args, "-ss", formatSeconds(start), "-t", formatSeconds(length+time.Millisecond))
		// reverse buffers the whole window, hence only after scaling.
		vf = fmt.Sprintf("select='lte(t,%s)',%s,reverse", formatSeconds(length), vf)
	}
	args = append(args, "-i", in.url,
		"-map", "0:v:0", "-frames:v", "1", "-vf", vf,
		"-f", "image2pipe", "-c:v", "png", "-pix_fmt", "rgba", "pipe:1")
	return t.run(ctx, t.ffmpeg, dir, args, maxThumbPNG)
}

func formatSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

func encodeThumb(pngData []byte) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(pngData))
	if err != nil {
		return nil, fmt.Errorf("media: decode thumbnail: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > thumbMaxWidth || cfg.Height > thumbMaxHeight {
		return nil, errors.New("media: unexpected thumbnail size")
	}
	src, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, fmt.Errorf("media: decode thumbnail: %w", err)
	}
	dst := image.NewRGBA(src.Bounds())
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: thumbBackground}, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Over)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// lookTools resolves the binaries once, so later runs do not depend on PATH.
func lookTools(ffmpeg, ffprobe string) (*tools, error) {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	fm, err := exec.LookPath(ffmpeg)
	if err != nil {
		return nil, fmt.Errorf("media: ffmpeg not found: %w", err)
	}
	fp, err := exec.LookPath(ffprobe)
	if err != nil {
		return nil, fmt.Errorf("media: ffprobe not found: %w", err)
	}
	return &tools{ffmpeg: fm, ffprobe: fp}, nil
}
