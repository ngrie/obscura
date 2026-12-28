package media

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlanVideo(t *testing.T) {
	h264 := &probeStream{CodecName: "h264", PixFmt: "yuv420p", Width: 1920, Height: 1080}
	uhd := &probeStream{CodecName: "h264", PixFmt: "yuv420p", Width: 3840, Height: 2160}
	small := &probeStream{CodecName: "h264", PixFmt: "yuv420p", Width: 1280, Height: 720}
	portrait := &probeStream{CodecName: "h264", PixFmt: "yuv420p", Width: 1080, Height: 1920}
	aac := &probeStream{CodecName: "aac"}
	ac3 := &probeStream{CodecName: "ac3"}
	tests := []struct {
		name      string
		v, a      *probeStream
		downscale int
		want      videoPlan
	}{
		{"h264 aac remux", h264, aac, 0, videoPlan{copyVideo: true, copyAudio: true, hasAudio: true}},
		{"h264 ac3", h264, ac3, 0, videoPlan{copyVideo: true, hasAudio: true}},
		{"h264 no audio", h264, nil, 0, videoPlan{copyVideo: true}},
		{"h264 downscale", h264, aac, 720, videoPlan{copyAudio: true, hasAudio: true, downscale: 720}},
		{"portrait downscale", portrait, nil, 720, videoPlan{downscale: 720}},
		{"720p downscale is no-op", small, aac, 720, videoPlan{copyVideo: true, copyAudio: true, hasAudio: true}},
		{"1080p downscale", uhd, aac, 1080, videoPlan{copyAudio: true, hasAudio: true, downscale: 1080}},
		{"1080p downscale is no-op", h264, aac, 1080, videoPlan{copyVideo: true, copyAudio: true, hasAudio: true}},
		{"hevc", &probeStream{CodecName: "hevc", PixFmt: "yuv420p", Width: 640, Height: 360}, aac, 0, videoPlan{copyAudio: true, hasAudio: true}},
		{"h264 10-bit", &probeStream{CodecName: "h264", Profile: "High 10", PixFmt: "yuv420p10le", Width: 640, Height: 360}, nil, 0, videoPlan{}},
		{"h264 444", &probeStream{CodecName: "h264", PixFmt: "yuv444p", Width: 640, Height: 360}, nil, 0, videoPlan{}},
		{"h264 full range", &probeStream{CodecName: "h264", PixFmt: "yuvj420p", Width: 640, Height: 360}, nil, 0, videoPlan{}},
		{"vp9 opus", &probeStream{CodecName: "vp9", PixFmt: "yuv420p", Width: 640, Height: 360}, &probeStream{CodecName: "opus"}, 0, videoPlan{hasAudio: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := planVideo(tt.v, tt.a, tt.downscale); got != tt.want {
				t.Errorf("planVideo = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestVideoPlanArgs(t *testing.T) {
	in := input{url: "http://127.0.0.1:1/jobs/x/input?token=t", protocols: "http,tcp", formats: videoFormats}
	join := func(p videoPlan) string { return strings.Join(p.args(in, 2, "file:/work/x/output.mp4"), " ") }

	remux := join(videoPlan{copyVideo: true, copyAudio: true, hasAudio: true})
	for _, want := range []string{
		"-hide_banner -nostats -nostdin -loglevel error -y",
		"-protocol_whitelist http,tcp -format_whitelist " + videoFormats + " -i http://",
		"-map 0:2 -map 0:a:0?", "-c:v copy", "-c:a copy", "-movflags +faststart -f mp4 file:/work/x/output.mp4",
	} {
		if !strings.Contains(remux, want) {
			t.Errorf("remux args lack %q:\n%s", want, remux)
		}
	}
	if strings.Contains(remux, "libx264") || strings.Contains(remux, "-vf") {
		t.Errorf("remux must not transcode: %s", remux)
	}

	tr := join(videoPlan{hasAudio: true})
	for _, want := range []string{
		"-vf " + evenScaleFilter, "-c:v libx264 -preset fast -crf 23 -pix_fmt yuv420p", "-c:a aac -b:a 128k",
	} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcode args lack %q:\n%s", want, tr)
		}
	}

	for _, edge := range []int{720, 1080} {
		ds := join(videoPlan{downscale: edge})
		if !strings.Contains(ds, "-vf "+downscaleFilter(edge)) || strings.Contains(ds, "-c:a") {
			t.Errorf("downscale args for %d: %s", edge, ds)
		}
	}
}

func TestInputArgs(t *testing.T) {
	forced := input{url: "u", protocols: "file", format: "mov", formats: "ignored"}
	if got := forced.args(); !slices.Equal(got, []string{"-protocol_whitelist", "file", "-f", "mov"}) {
		t.Errorf("forced: %v", got)
	}
	open := input{url: "u", protocols: "http,tcp"}
	if got := open.args(); !slices.Equal(got, []string{"-protocol_whitelist", "http,tcp"}) {
		t.Errorf("open: %v", got)
	}
}

func TestDefaultVideoThumb(t *testing.T) {
	if got := defaultVideoThumb(20); got != 2*time.Second {
		t.Errorf("10%% of 20 s: %v", got)
	}
	if got := defaultVideoThumb(3600); got != 5*time.Second {
		t.Errorf("capped: %v", got)
	}
	if got := defaultVideoThumb(0); got != 0 {
		t.Errorf("unknown duration: %v", got)
	}
}

func TestDisplaySize(t *testing.T) {
	rot := func(r float64) *float64 { return &r }
	s := probeStream{Width: 1920, Height: 1080}
	if w, h := s.displaySize(); w != 1920 || h != 1080 {
		t.Errorf("plain: %dx%d", w, h)
	}
	s.SideDataList = append(s.SideDataList, struct {
		Rotation *float64 `json:"rotation"`
	}{rot(-90)})
	if w, h := s.displaySize(); w != 1080 || h != 1920 {
		t.Errorf("side data -90: %dx%d", w, h)
	}
	s.SideDataList[0].Rotation = rot(180)
	if w, h := s.displaySize(); w != 1920 || h != 1080 {
		t.Errorf("side data 180: %dx%d", w, h)
	}
	legacy := probeStream{Width: 1920, Height: 1080}
	legacy.Tags.Rotate = "270"
	if w, h := legacy.displaySize(); w != 1080 || h != 1920 {
		t.Errorf("tag 270: %dx%d", w, h)
	}
}

func TestProbeResultHelpers(t *testing.T) {
	var pr probeResult
	pr.Streams = []probeStream{
		{Index: 0, CodecType: "video", CodecName: "mjpeg"},
		{Index: 1, CodecType: "audio", CodecName: "aac"},
		{Index: 2, CodecType: "video", CodecName: "h264", Duration: "4.5"},
	}
	pr.Streams[0].Disposition.AttachedPic = 1
	if v := pr.videoStream(); v == nil || v.Index != 2 {
		t.Errorf("cover art must be skipped: %+v", v)
	}
	if a := pr.audioStream(); a == nil || a.Index != 1 {
		t.Errorf("audio: %+v", a)
	}
	if d := pr.duration(); d != 4.5 {
		t.Errorf("stream duration fallback: %v", d)
	}
	pr.Format.Duration = "7.25"
	if d := pr.duration(); d != 7.25 {
		t.Errorf("format duration: %v", d)
	}
	for _, s := range []string{"", "N/A", "-1", "NaN", "inf"} {
		if parseSeconds(s) != 0 {
			t.Errorf("parseSeconds(%q) != 0", s)
		}
	}
	none := probeResult{Streams: []probeStream{{CodecType: "audio"}}}
	if none.videoStream() != nil || none.duration() != 0 {
		t.Error("audio-only must have no video")
	}
}

func TestEncodeThumbFlattensAlpha(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 32 {
			if x < 16 {
				src.Set(x, y, color.NRGBA{}) // fully transparent
			} else {
				src.Set(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	out, err := encodeThumb(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 32 || img.Bounds().Dy() != 16 {
		t.Fatalf("size %v", img.Bounds())
	}
	r, g, b, _ := img.At(4, 8).RGBA()
	if r>>8 > 0x20 || g>>8 > 0x20 || b>>8 > 0x20 {
		t.Errorf("transparent area not dark: %d %d %d", r>>8, g>>8, b>>8)
	}
	r, g, b, _ = img.At(28, 8).RGBA()
	if r>>8 < 0xe0 || g>>8 < 0xe0 || b>>8 < 0xe0 {
		t.Errorf("opaque area changed: %d %d %d", r>>8, g>>8, b>>8)
	}
}

func TestEncodeThumbRejects(t *testing.T) {
	if _, err := encodeThumb([]byte("not a png")); err == nil {
		t.Error("garbage accepted")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, thumbMaxWidth+1, 10))); err != nil {
		t.Fatal(err)
	}
	if _, err := encodeThumb(buf.Bytes()); err == nil {
		t.Error("oversized thumbnail accepted")
	}
}

func TestLimitedBuffer(t *testing.T) {
	b := &limitedBuffer{max: 5}
	for _, s := range []string{"ab", "cd", "efgh"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if got := b.buf.String(); got != "abcde" || !b.overflow {
		t.Errorf("buffer %q overflow=%v", got, b.overflow)
	}
}

func TestToolErrorHidesStderr(t *testing.T) {
	err := error(&toolError{tool: "ffmpeg", err: errors.New("boom"), stderr: []byte("title: SECRET")})
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "boom") {
		t.Errorf("stderr or details leaked: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "exit 3")
	exitErr := cmd.Run()
	err = &toolError{tool: "ffprobe", err: exitErr}
	if got := err.Error(); got != "media: ffprobe failed (exit status 3)" {
		t.Errorf("message %q", got)
	}
}
