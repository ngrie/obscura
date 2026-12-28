package media

import (
	"bytes"
	"errors"
	"image/jpeg"
	"math"
	"testing"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
)

func TestRenderThumbnailInvalid(t *testing.T) {
	e := newTestEnv(t, false)
	for name, tt := range map[string]struct {
		kind catalog.Kind
		at   time.Duration
	}{
		"image":             {catalog.KindImage, 0},
		"gif":               {catalog.KindGIF, 0},
		"negative position": {catalog.KindVideo, -time.Second},
	} {
		it := catalog.Item{ID: catalog.NewID(), Kind: tt.kind}
		if _, err := e.m.RenderThumbnail(t.Context(), "unused", e.dek, it, tt.at); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e.assertNoLeftovers(t)
}

func TestIntegrationRenderThumbnail(t *testing.T) {
	requireFFmpeg(t)
	t.Parallel()
	need(t, "libx264", "aac")
	e := newTestEnv(t, true)
	// 30 fps, one second each of red, green and blue. The audio is longer, so
	// the last second has no frames.
	src := readFile(t, gen(t, "in.mp4",
		"-f", "lavfi", "-i", "color=c=red:size=64x48:rate=30:duration=1",
		"-f", "lavfi", "-i", "color=c=lime:size=64x48:rate=30:duration=1",
		"-f", "lavfi", "-i", "color=c=blue:size=64x48:rate=30:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=3.5",
		"-filter_complex", "[0:v][1:v][2:v]concat=n=3:v=1[v]", "-map", "[v]", "-map", "3:a",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac"))
	_, it := e.mustDone(t, src, Options{})

	const red, green, blue = 0, 1, 2
	for _, tt := range []struct {
		sec  float64
		want int
	}{
		{0, red},
		{0.99, red}, // between the last red and the first green frame
		{1, green},
		{1.5, green},
		{1.99, green},
		{2, blue},
		{2.99, blue},
		{3.4, blue},
		{100, blue},
	} {
		at := time.Duration(tt.sec * float64(time.Second))
		data, err := e.m.RenderThumbnail(t.Context(), e.store.MediaPath(it.ID), e.dek, it, at)
		if err != nil {
			t.Fatalf("%v: %v", at, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(32, 24).RGBA()
		rgb := []uint32{r >> 8, g >> 8, b >> 8}
		for i, v := range rgb {
			want := 0.0
			if i == tt.want {
				want = 255
			}
			if math.Abs(float64(v)-want) > 40 {
				t.Errorf("%v: pixel %v, want channel %d", at, rgb, tt.want)
				break
			}
		}
	}
	e.assertNoLeftovers(t)
}
