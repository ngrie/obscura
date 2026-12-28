package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

// Integration tests run the real pipeline with ffmpeg. Test media is
// generated at runtime with lavfi sources; cases whose input needs an encoder
// or muxer missing from the local ffmpeg build are skipped, unless
// OBSCURA_REQUIRE_FFMPEG=1 (set in CI) turns every such skip into a failure,
// so no case can silently drop out. -short always skips.

func strictFFmpeg() bool { return os.Getenv("OBSCURA_REQUIRE_FFMPEG") == "1" }

func skipMissing(t *testing.T, format string, args ...any) {
	t.Helper()
	if strictFFmpeg() {
		t.Fatalf(format+" (required by OBSCURA_REQUIRE_FFMPEG=1)", args...)
	}
	t.Skipf(format, args...)
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("ffmpeg integration test (skipped with -short)")
	}
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			skipMissing(t, "%s not installed", bin)
		}
	}
}

var (
	capsOnce sync.Once
	encoders map[string]bool
	muxers   map[string]bool
)

func loadCaps(t *testing.T) {
	t.Helper()
	capsOnce.Do(func() {
		parse := func(flag string) map[string]bool {
			out, err := exec.CommandContext(context.Background(), "ffmpeg", "-hide_banner", flag).Output()
			if err != nil {
				t.Fatalf("ffmpeg %s: %v", flag, err)
			}
			m := map[string]bool{}
			for line := range strings.Lines(string(out)) {
				if f := strings.Fields(line); len(f) >= 2 {
					for name := range strings.SplitSeq(f[1], ",") {
						m[name] = true
					}
				}
			}
			return m
		}
		encoders, muxers = parse("-encoders"), parse("-muxers")
	})
}

func need(t *testing.T, names ...string) {
	t.Helper()
	loadCaps(t)
	for _, n := range names {
		if mux, ok := strings.CutPrefix(n, "muxer:"); ok {
			if !muxers[mux] {
				skipMissing(t, "ffmpeg lacks the %s muxer needed to generate the input", mux)
			}
		} else if !encoders[n] {
			skipMissing(t, "ffmpeg lacks the %s encoder needed to generate the input", n)
		}
	}
}

// gen creates a test file with ffmpeg; args end before the output path.
func gen(t *testing.T, name string, args ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), name)
	full := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)
	full = append(full, out)
	if b, err := exec.CommandContext(t.Context(), "ffmpeg", full...).CombinedOutput(); err != nil {
		t.Fatalf("generating %s: %v\n%s", name, err, b)
	}
	return out
}

func lavfiVideo(w, h, rate int, dur float64) []string {
	return []string{"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d:duration=%g", w, h, rate, dur)}
}

func lavfiSine(dur float64) []string {
	return []string{"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:sample_rate=48000:duration=%g", dur)}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *testEnv) decryptMedia(t *testing.T, id string) []byte {
	t.Helper()
	fr, err := cryptoio.OpenFile(e.store.MediaPath(id), e.dek, id)
	if err != nil {
		t.Fatal(err)
	}
	defer fr.Close()
	b, err := io.ReadAll(fr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *testEnv) decryptThumb(t *testing.T, id string) []byte {
	t.Helper()
	b, err := cryptoio.OpenThumb(e.dek, id, readFile(t, e.store.ThumbPath(id)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// probeBytes runs ffprobe on decrypted output, written outside data/work.
func probeBytes(t *testing.T, data []byte) *probeResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probe.mp4")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	tl, err := lookTools("", "")
	if err != nil {
		t.Fatal(err)
	}
	pr, err := tl.probe(context.Background(), t.TempDir(), input{url: "file:" + path, protocols: "file"}, false)
	if err != nil {
		var te *toolError
		if errors.As(err, &te) {
			t.Fatalf("ffprobe: %v\n%s", err, te.stderr)
		}
		t.Fatal(err)
	}
	return pr
}

func topLevelBoxes(data []byte) []string {
	var boxes []string
	for len(data) >= 8 {
		size := uint64(binary.BigEndian.Uint32(data[:4]))
		typ := string(data[4:8])
		hdr := uint64(8)
		if size == 1 && len(data) >= 16 {
			size, hdr = binary.BigEndian.Uint64(data[8:16]), 16
		}
		if size == 0 {
			size = uint64(len(data))
		}
		boxes = append(boxes, typ)
		if size < hdr || size > uint64(len(data)) {
			break
		}
		data = data[size:]
	}
	return boxes
}

func boxIndex(boxes []string, typ string) int {
	for i, b := range boxes {
		if b == typ {
			return i
		}
	}
	return -1
}

func (e *testEnv) plan(id string) *videoPlan {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return e.m.jobs[id].plan
}

func (e *testEnv) mustDone(t *testing.T, data []byte, opts Options) (Job, catalog.Item) {
	t.Helper()
	j := e.wait(t, e.submit(t, data, opts).ID)
	if j.State != StateDone {
		t.Fatalf("job %+v", j)
	}
	it, err := e.store.Get(j.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Kind != it.Kind {
		t.Errorf("job kind %q, item kind %q", j.Kind, it.Kind)
	}
	thumb := e.decryptThumb(t, it.ID)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("thumbnail is not a JPEG: %v", err)
	}
	if cfg.Width > thumbMaxWidth || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Errorf("thumbnail size %dx%d", cfg.Width, cfg.Height)
	}
	if want := min(it.Width, thumbMaxWidth); cfg.Width != want && it.Height <= thumbMaxHeight {
		t.Errorf("thumbnail width %d, want %d", cfg.Width, want)
	}
	return j, it
}

func TestIntegrationVideo(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	e := newTestEnv(t, true)

	h264 := []string{"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p"}
	tests := []struct {
		name      string
		need      []string
		file      string
		args      []string
		opts      Options
		copyVideo bool
		audio     bool
		copyAudio bool
		w, h      int
		dur       float64
		moovAtEnd bool // asserts the input really has the moov atom at the end
	}{
		{
			name: "h264 aac remux, moov at end", need: []string{"libx264", "aac"}, file: "in.mp4",
			args:      concat(lavfiVideo(320, 240, 25, 1), lavfiSine(1), h264, []string{"-c:a", "aac", "-shortest"}),
			copyVideo: true, audio: true, copyAudio: true, w: 320, h: 240, dur: 1, moovAtEnd: true,
		},
		{
			name: "hevc 10-bit transcode", need: []string{"libx265", "aac"}, file: "in.mp4",
			args: concat(lavfiVideo(320, 240, 25, 1), lavfiSine(1),
				[]string{"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le", "-x265-params", "log-level=error", "-tag:v", "hvc1", "-c:a", "aac", "-shortest"}),
			audio: true, copyAudio: true, w: 320, h: 240, dur: 1,
		},
		{
			name: "mkv with ac3 audio", need: []string{"libx264", "ac3"}, file: "in.mkv",
			args:      concat(lavfiVideo(320, 240, 25, 1), lavfiSine(1), h264, []string{"-c:a", "ac3", "-shortest"}),
			copyVideo: true, audio: true, w: 320, h: 240, dur: 1,
		},
		{
			name: "no audio", need: []string{"libx264"}, file: "in.mp4",
			args:      concat(lavfiVideo(320, 240, 25, 1), h264),
			copyVideo: true, w: 320, h: 240, dur: 1, moovAtEnd: true,
		},
		{
			name: "downscale landscape", need: []string{"libx264"}, file: "in.mp4",
			args: concat(lavfiVideo(1920, 1080, 5, 1), h264), opts: Options{Downscale: 720},
			w: 1280, h: 720, dur: 1,
		},
		{
			name: "downscale portrait", need: []string{"libx264"}, file: "in.mp4",
			args: concat(lavfiVideo(1080, 1920, 5, 1), h264), opts: Options{Downscale: 720},
			w: 720, h: 1280, dur: 1,
		},
		{
			name: "downscale to 1080p", need: []string{"libx264"}, file: "in.mp4",
			args: concat(lavfiVideo(2560, 1440, 5, 1), h264), opts: Options{Downscale: 1080},
			w: 1920, h: 1080, dur: 1,
		},
		{
			name: "downscale odd portrait", need: []string{"ffv1"}, file: "in.mkv",
			args: concat(lavfiVideo(1001, 1999, 5, 1), []string{"-c:v", "ffv1"}), opts: Options{Downscale: 720},
			w: 720, h: 1438, dur: 1,
		},
		{
			name: "downscale odd landscape", need: []string{"ffv1"}, file: "in.mkv",
			args: concat(lavfiVideo(1999, 1001, 5, 1), []string{"-c:v", "ffv1"}), opts: Options{Downscale: 720},
			w: 1438, h: 720, dur: 1,
		},
		{
			name: "odd dimensions without downscale", need: []string{"ffv1"}, file: "in.mkv",
			args: concat(lavfiVideo(641, 481, 5, 1), []string{"-c:v", "ffv1"}),
			w:    640, h: 480, dur: 1,
		},
		{
			name: "small video is not upscaled", need: []string{"libx264"}, file: "in.mp4",
			args: concat(lavfiVideo(640, 360, 10, 1), h264), opts: Options{Downscale: 720},
			copyVideo: true, w: 640, h: 360, dur: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			need(t, tt.need...)
			src := readFile(t, gen(t, tt.file, tt.args...))
			if tt.moovAtEnd {
				boxes := topLevelBoxes(src)
				if boxIndex(boxes, "moov") < boxIndex(boxes, "mdat") {
					t.Fatalf("test input has moov before mdat: %v", boxes)
				}
			}
			j, it := e.mustDone(t, src, tt.opts)
			if it.Kind != catalog.KindVideo || it.MimeType != "video/mp4" || it.Animated {
				t.Errorf("item %+v", it)
			}
			if it.Width != tt.w || it.Height != tt.h {
				t.Errorf("size %dx%d, want %dx%d", it.Width, it.Height, tt.w, tt.h)
			}
			if math.Abs(it.DurationSec-tt.dur) > 0.3 {
				t.Errorf("duration %v, want ≈%v", it.DurationSec, tt.dur)
			}
			if p := e.plan(j.ID); p == nil || p.copyVideo != tt.copyVideo || p.copyAudio != tt.copyAudio || p.hasAudio != tt.audio {
				t.Errorf("plan %+v", p)
			}

			out := e.decryptMedia(t, it.ID)
			if int64(len(out)) != it.SizeBytes {
				t.Errorf("SizeBytes %d, decrypted %d", it.SizeBytes, len(out))
			}
			boxes := topLevelBoxes(out)
			if m, d := boxIndex(boxes, "moov"), boxIndex(boxes, "mdat"); m < 0 || d < 0 || m > d {
				t.Errorf("output not faststart: %v", boxes)
			}
			pr := probeBytes(t, out)
			v, a := pr.videoStream(), pr.audioStream()
			if v == nil || v.CodecName != "h264" || v.PixFmt != "yuv420p" {
				t.Fatalf("output video %+v", v)
			}
			if v.Width%2 != 0 || v.Height%2 != 0 {
				t.Errorf("odd output dimensions %dx%d", v.Width, v.Height)
			}
			if n := len(pr.Streams); n != 1+btoi(tt.audio) {
				t.Errorf("%d output streams", n)
			}
			if tt.audio && (a == nil || a.CodecName != "aac") {
				t.Errorf("output audio %+v", a)
			}
		})
	}
}

func TestIntegrationImages(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	e := newTestEnv(t, true)

	avifEnc, avifArgs := avifEncoder(t)
	frame := func(w, h int) []string {
		return append(lavfiVideo(w, h, 1, 1), "-frames:v", "1")
	}
	tests := []struct {
		name     string
		need     []string
		file     string
		args     []string
		opts     Options
		kind     catalog.Kind
		mime     string
		w, h     int
		animated bool
		dur      float64
	}{
		{
			name: "jpeg", need: []string{"mjpeg"}, file: "a.jpg", args: concat(frame(320, 240), []string{"-c:v", "mjpeg", "-f", "mjpeg"}),
			kind: catalog.KindImage, mime: "image/jpeg", w: 320, h: 240,
		},
		{
			name: "large jpeg", need: []string{"mjpeg"}, file: "a.jpg", args: concat(frame(1600, 900), []string{"-c:v", "mjpeg", "-f", "mjpeg"}),
			kind: catalog.KindImage, mime: "image/jpeg", w: 1600, h: 900,
		},
		{
			name: "png", need: []string{"png"}, file: "a.png", args: concat(frame(200, 100), []string{"-c:v", "png", "-f", "image2pipe"}),
			kind: catalog.KindImage, mime: "image/png", w: 200, h: 100,
		},
		{
			name: "webp", need: []string{"libwebp", "muxer:webp"}, file: "a.webp", args: concat(frame(320, 240), []string{"-c:v", "libwebp", "-f", "webp"}),
			kind: catalog.KindImage, mime: "image/webp", w: 320, h: 240,
		},
		{
			name: "avif", need: []string{avifEnc, "muxer:avif"}, file: "a.avif", args: concat(frame(320, 240), avifArgs, []string{"-pix_fmt", "yuv420p", "-f", "avif"}),
			kind: catalog.KindImage, mime: "image/avif", w: 320, h: 240,
		},
		{
			name: "static gif", need: []string{"gif"}, file: "a.gif", args: concat(frame(160, 120), []string{"-f", "gif"}),
			kind: catalog.KindGIF, mime: "image/gif", w: 160, h: 120,
		},
		{
			name: "animated gif", need: []string{"gif"}, file: "a.gif", args: concat(lavfiVideo(160, 120, 10, 2), []string{"-f", "gif"}),
			kind: catalog.KindGIF, mime: "image/gif", w: 160, h: 120, animated: true, dur: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			need(t, tt.need...)
			src := readFile(t, gen(t, tt.file, tt.args...))
			_, it := e.mustDone(t, src, tt.opts)
			if it.Kind != tt.kind || it.MimeType != tt.mime || it.Width != tt.w || it.Height != tt.h || it.Animated != tt.animated {
				t.Errorf("item %+v", it)
			}
			if math.Abs(it.DurationSec-tt.dur) > 0.3 {
				t.Errorf("duration %v, want ≈%v", it.DurationSec, tt.dur)
			}
			if !bytes.Equal(e.decryptMedia(t, it.ID), src) || it.SizeBytes != int64(len(src)) {
				t.Error("image not stored bit-exact")
			}
		})
	}
}

// avifEncoder picks the first available AV1 encoder. If there is none, it
// returns libaom-av1 so that need() reports it as missing.
func avifEncoder(t *testing.T) (name string, args []string) {
	t.Helper()
	loadCaps(t)
	switch {
	case encoders["libaom-av1"]:
		return "libaom-av1", []string{"-c:v", "libaom-av1", "-still-picture", "1", "-cpu-used", "8"}
	case encoders["libsvtav1"]:
		return "libsvtav1", []string{"-c:v", "libsvtav1", "-svtav1-params", "log-level=0"}
	case encoders["librav1e"]:
		return "librav1e", []string{"-c:v", "librav1e"}
	default:
		return "libaom-av1", nil
	}
}

func TestIntegrationTransparentThumbnail(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	need(t, "png")
	e := newTestEnv(t, true)
	src := readFile(t, gen(t, "alpha.png", "-f", "lavfi", "-i", "color=c=red@0.5:size=64x48,format=rgba",
		"-frames:v", "1", "-c:v", "png", "-f", "image2pipe"))
	_, it := e.mustDone(t, src, Options{})
	img, err := jpeg.Decode(bytes.NewReader(e.decryptThumb(t, it.ID)))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(32, 24).RGBA()
	// red at 50 % over #09090b
	wantR, wantG := 0.5*255+0.5*9, 0.5*9
	if math.Abs(float64(r>>8)-wantR) > 16 || math.Abs(float64(g>>8)-wantG) > 16 || b>>8 > 24 {
		t.Errorf("pixel %d,%d,%d; want ≈%.0f,%.0f,5", r>>8, g>>8, b>>8, wantR, wantG)
	}
}

func TestIntegrationRejected(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	e := newTestEnv(t, true)

	randomBytes := make([]byte, 200_000)
	for i := range randomBytes {
		randomBytes[i] = byte(i*7919 + i/13)
	}
	tests := []struct {
		name string
		need []string
		data func(t *testing.T) []byte
	}{
		{"heic", nil, func(*testing.T) []byte {
			return append(ftyp("heic", "mif1", "heic"), bytes.Repeat([]byte{0}, 4096)...)
		}},
		{"tiff", []string{"tiff"}, func(t *testing.T) []byte {
			return readFile(t, gen(t, "a.tiff", concat(lavfiVideo(64, 48, 1, 1), []string{"-frames:v", "1", "-c:v", "tiff", "-f", "image2pipe"})...))
		}},
		{"bmp", []string{"bmp"}, func(t *testing.T) []byte {
			return readFile(t, gen(t, "a.bmp", concat(lavfiVideo(64, 48, 1, 1), []string{"-frames:v", "1", "-c:v", "bmp", "-f", "image2pipe"})...))
		}},
		{"audio only (renamed .m4a)", []string{"aac"}, func(t *testing.T) []byte {
			return readFile(t, gen(t, "a.mp4", concat(lavfiSine(1), []string{"-c:a", "aac"})...))
		}},
		{"random bytes", nil, func(*testing.T) []byte { return randomBytes }},
		{"oversized text", nil, func(*testing.T) []byte { return bytes.Repeat([]byte("just some text\n"), MaxTextBytes/15+1) }},
		{"empty", nil, func(*testing.T) []byte { return nil }},
		{"truncated jpeg", nil, func(*testing.T) []byte { return []byte("\xFF\xD8\xFF\xE0garbage") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			need(t, tt.need...)
			j := e.wait(t, e.submit(t, tt.data(t), Options{Title: "rejected"}).ID)
			if j.State != StateFailed || j.ItemID != "" {
				t.Fatalf("job %+v", j)
			}
			if j.Error != "unsupported format" && j.Error != "processing failed" {
				t.Errorf("error %q", j.Error)
			}
		})
	}
	t.Cleanup(func() {
		if e.store.Len() != 0 {
			t.Error("rejected upload reached the catalog")
		}
	})
}

// TestIntegrationNoIndirection checks that formats which reference other
// files or URLs (HLS, concat) are never followed, even past the signature
// check.
func TestIntegrationNoIndirection(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.NotFound(w, nil)
	}))
	defer srv.Close()

	tl, err := lookTools("", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	playlist := filepath.Join(dir, "list")
	body := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\n" + srv.URL + "/seg.ts\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(playlist, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// Allow http here on purpose: only the demuxer whitelist stands in the way.
	in := input{url: "file:" + playlist, protocols: "file,http,tcp", formats: videoFormats}
	if _, err := tl.probe(context.Background(), dir, in, false); err == nil {
		t.Error("HLS playlist accepted")
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("ffprobe fetched %d URLs from the playlist", n)
	}
}

func TestIntegrationZeroCleartext(t *testing.T) {
	requireFFmpeg(t)
	need(t, "libx264", "aac", "png")
	e := newTestEnv(t, true)

	const (
		title     = "Obscura-Secret-Title-7f3a"
		tagKey    = "obscura-secret-tagkey-91c2"
		tagValue  = "Obscura-Secret-TagValue-5d0e"
		metaTitle = "Obscura-Embedded-Metadata-Title-b44d"
		fileName  = "Obscura-Original-Filename-e81f.mp4"
	)
	opts := Options{Title: title, Tags: map[string][]string{tagKey: {tagValue}}}
	video := readFile(t, gen(t, fileName, concat(lavfiVideo(320, 240, 25, 2), lavfiSine(2),
		[]string{"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-metadata", "title=" + metaTitle})...))
	image := readFile(t, gen(t, "image.png", concat(lavfiVideo(320, 240, 1, 1), []string{"-frames:v", "1", "-c:v", "png", "-f", "image2pipe"})...))

	_, vit := e.mustDone(t, video, opts)
	_, iit := e.mustDone(t, image, opts)
	if !bytes.Contains(video, []byte(metaTitle)) {
		t.Fatal("test video lacks the embedded title")
	}
	if !bytes.Contains(e.decryptMedia(t, vit.ID), []byte(metaTitle)) {
		t.Log("note: remuxed output dropped the embedded title")
	}

	needles := [][]byte{[]byte(title), []byte(tagKey), []byte(tagValue), []byte(metaTitle), []byte(fileName)}
	for _, src := range [][]byte{video, image, e.decryptMedia(t, vit.ID), e.decryptThumb(t, vit.ID), e.decryptThumb(t, iit.ID)} {
		needles = append(needles, samples(src)...)
	}
	scan := func(stage string) {
		t.Helper()
		for _, dir := range []string{e.dataDir, e.workDir} {
			err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if strings.Contains(path, "Obscura") {
					t.Errorf("%s: plaintext in file name %s", stage, path)
				}
				data := readFile(t, path)
				for _, n := range needles {
					if bytes.Contains(data, n) {
						t.Errorf("%s: %s contains plaintext %.24q", stage, path, n)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		e.assertNoLeftovers(t)
	}
	scan("after upload")

	for _, id := range []string{vit.ID, iit.ID} {
		files, err := e.store.Delete(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	scan("after delete")

	// Cancel a transcode that is still running.
	big := readFile(t, gen(t, "big.mp4", concat(lavfiVideo(1920, 1080, 30, 8),
		[]string{"-c:v", "libx264", "-preset", "ultrafast", "-crf", "35", "-pix_fmt", "yuv420p"})...))
	opts.Downscale = 720
	j := e.submit(t, big, opts)
	e.waitFor(t, j.ID, func(j Job) bool { return j.State == StateProcessing })
	e.m.CancelAll()
	if j, _ := e.m.Get(j.ID); j.State != StateCanceled || j.ItemID != "" {
		t.Errorf("after cancel: %+v", j)
	}
	if e.store.Len() != 0 {
		t.Error("canceled job reached the catalog")
	}
	for _, sub := range []string{catalog.MediaDir, catalog.ThumbsDir} {
		if entries, _ := os.ReadDir(filepath.Join(e.dataDir, sub)); len(entries) != 0 {
			t.Errorf("%s not empty after cancel: %v", sub, entries)
		}
	}
	needles = append(needles, samples(big)...)
	scan("after cancel")
}

func samples(data []byte) [][]byte {
	var out [][]byte
	for _, frac := range []float64{0.1, 0.35, 0.6, 0.85} {
		off := int(float64(len(data)) * frac)
		if off+32 <= len(data) {
			w := data[off : off+32]
			if len(bytes.Trim(w, "\x00\xff")) > 16 { // skip padding-like runs
				out = append(out, w)
			}
		}
	}
	return out
}

func concat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
