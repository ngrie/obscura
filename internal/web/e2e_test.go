package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/media"
)

// requireFFmpeg skips without ffmpeg, or fails with OBSCURA_REQUIRE_FFMPEG=1
// (set in CI). -short always skips.
func requireFFmpeg(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("ffmpeg integration test (skipped with -short)")
	}
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			if os.Getenv("OBSCURA_REQUIRE_FFMPEG") == "1" {
				t.Fatalf("%s not installed (required by OBSCURA_REQUIRE_FFMPEG=1)", bin)
			}
			t.Skipf("%s not installed", bin)
		}
	}
}

// genMedia creates test input with ffmpeg; args end before the output path.
func genMedia(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), name)
	full := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)
	full = append(full, out)
	if b, err := exec.CommandContext(t.Context(), "ffmpeg", full...).CombinedOutput(); err != nil {
		if os.Getenv("OBSCURA_REQUIRE_FFMPEG") == "1" {
			t.Fatalf("generating %s: %v\n%s", name, err, b)
		}
		t.Skipf("ffmpeg cannot generate %s: %v\n%s", name, err, b)
	}
	data, err := os.ReadFile(out) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	return data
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

func (e *env) get(path string) []byte {
	e.t.Helper()
	resp := e.do(http.MethodGet, path, nil, nil)
	expectStatus(e.t, resp, http.StatusOK)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// scanForPlaintext fails if any needle appears in a file name or file
// content below the data or work dir.
func (e *env) scanForPlaintext(stage string, needles [][]byte) {
	e.t.Helper()
	for _, dir := range []string{e.dataDir, e.workDir} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path) //nolint:gosec // test file
			if err != nil {
				return err
			}
			for _, n := range needles {
				if bytes.Contains([]byte(filepath.Base(path)), n) {
					e.t.Errorf("%s: plaintext in file name %s", stage, path)
				}
				if bytes.Contains(data, n) {
					e.t.Errorf("%s: %s contains plaintext %.24q", stage, path, n)
				}
			}
			return nil
		})
		if err != nil {
			e.t.Fatal(err)
		}
	}
	e.assertNoLeftovers()
}

// TestEndToEndZeroCleartext runs a full cycle through the HTTP API with real
// ffmpeg and checks after each stage that no plaintext is on disk, and that the
// logs contain no titles, tags or file names.
func TestEndToEndZeroCleartext(t *testing.T) {
	requireFFmpeg(t)
	e := newEnv(t, envOpts{realFFmpeg: true})

	const (
		title     = "Obscura-Secret-Title-7f3a"
		newTitle  = "Obscura-Renamed-Title-0c9d"
		tagKey    = "obscura-secret-tagkey-91c2"
		tagValue  = "Obscura-Secret-TagValue-5d0e"
		newTag    = "Obscura-New-TagValue-a1b2"
		metaTitle = "Obscura-Embedded-Metadata-Title-b44d"
		videoName = "Obscura-Original-Filename-e81f.mp4"
		imageName = "Obscura-Image-Filename-33aa.png"
	)
	secrets := []string{title, newTitle, tagKey, tagValue, newTag, metaTitle, videoName, imageName, testPassword}
	tagsJSON, _ := json.Marshal(map[string][]string{tagKey: {tagValue}})

	video := genMedia(t, "in.mp4",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=25:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest",
		"-metadata", "title="+metaTitle)
	image := genMedia(t, "in.png", "-f", "lavfi", "-i", "testsrc2=size=320x240:rate=1:duration=1",
		"-frames:v", "1", "-c:v", "png", "-f", "image2pipe")
	if !bytes.Contains(video, []byte(metaTitle)) {
		t.Fatal("test video lacks the embedded title")
	}

	e.setup()
	expectStatus(t, e.do(http.MethodPost, "/api/lock", nil, nil), http.StatusNoContent)
	e.login(e.client)

	resp := e.upload(e.client,
		part{name: "title", data: []byte(title)},
		part{name: "tags", data: tagsJSON},
		part{name: "file", filename: videoName, data: video},
	)
	expectStatus(t, resp, http.StatusAccepted)
	vjob := e.waitJob(readJSON[uploadResponse](t, resp).JobID, func(j media.Job) bool { return !j.State.Active() })

	resp = e.upload(e.client,
		part{name: "file", filename: imageName, data: image},
		part{name: "title", data: []byte(title)},
		part{name: "tags", data: tagsJSON},
	)
	expectStatus(t, resp, http.StatusAccepted)
	ijob := e.waitJob(readJSON[uploadResponse](t, resp).JobID, func(j media.Job) bool { return !j.State.Active() })

	text := bytes.Repeat([]byte("Obscura-Secret-Text-Content-62be\n"), 100)
	resp = e.upload(e.client,
		part{name: "title", data: []byte(title)},
		part{name: "tags", data: tagsJSON},
		part{name: "file", filename: "notes.txt", data: text},
	)
	expectStatus(t, resp, http.StatusAccepted)
	tjob := e.waitJob(readJSON[uploadResponse](t, resp).JobID, func(j media.Job) bool { return !j.State.Active() })
	if vjob.State != media.StateDone || ijob.State != media.StateDone || tjob.State != media.StateDone {
		t.Fatalf("jobs failed: %+v %+v %+v", vjob, ijob, tjob)
	}
	if vjob.Kind != catalog.KindVideo || ijob.Kind != catalog.KindImage || tjob.Kind != catalog.KindText {
		t.Fatalf("kinds: %s %s %s", vjob.Kind, ijob.Kind, tjob.Kind)
	}

	list := readJSON[mediaListResponse](t, e.do(http.MethodGet, "/api/media", nil, nil))
	if len(list.Items) != 3 {
		t.Fatalf("items: %+v", list.Items)
	}
	for _, it := range list.Items {
		if it.Title != title || len(it.Tags[tagKey]) != 1 || it.Tags[tagKey][0] != tagValue {
			t.Errorf("metadata not stored: %+v", it)
		}
	}

	// Playback: the video is an MP4 that supports ranges, the image is
	// delivered bit-identical.
	vcontent := e.get("/api/media/" + vjob.ItemID + "/content")
	if len(vcontent) < 12 || string(vcontent[4:8]) != "ftyp" {
		t.Fatal("video content is not an MP4")
	}
	resp = e.do(http.MethodGet, "/api/media/"+vjob.ItemID+"/content", nil, http.Header{"Range": {"bytes=100-199"}})
	expectStatus(t, resp, http.StatusPartialContent)
	if got := resp.Header.Get("Content-Range"); got != fmt.Sprintf("bytes 100-199/%d", len(vcontent)) || resp.Header.Get("Content-Type") != "video/mp4" {
		t.Errorf("range response: %q %q", got, resp.Header.Get("Content-Type"))
	}
	resp = e.do(http.MethodGet, "/api/media/"+ijob.ItemID+"/content", nil, nil)
	if icontent, _ := io.ReadAll(resp.Body); !bytes.Equal(icontent, image) || resp.Header.Get("Content-Type") != "image/png" {
		t.Error("image not delivered bit-identical as image/png")
	}
	resp = e.do(http.MethodGet, "/api/media/"+tjob.ItemID+"/content", nil, nil)
	if tcontent, _ := io.ReadAll(resp.Body); !bytes.Equal(tcontent, text) || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Error("text not delivered bit-identical as text/plain")
	}
	expectError(t, e.do(http.MethodGet, "/api/media/"+tjob.ItemID+"/thumb", nil, nil), http.StatusNotFound, "not_found")
	vthumb := e.get("/api/media/" + vjob.ItemID + "/thumb")
	ithumb := e.get("/api/media/" + ijob.ItemID + "/thumb")
	for _, th := range [][]byte{vthumb, ithumb} {
		if !bytes.HasPrefix(th, []byte{0xFF, 0xD8, 0xFF}) {
			t.Error("thumbnail is not a JPEG")
		}
	}

	resp = e.doJSON(e.client, http.MethodPut, "/api/media/"+vjob.ItemID+"/thumb", map[string]any{"position_sec": 1.5})
	expectStatus(t, resp, http.StatusNoContent)
	newThumb := e.get("/api/media/" + vjob.ItemID + "/thumb")
	if !bytes.HasPrefix(newThumb, []byte{0xFF, 0xD8, 0xFF}) || bytes.Equal(newThumb, vthumb) {
		t.Error("thumbnail was not replaced by another JPEG")
	}

	resp = e.doJSON(e.client, http.MethodPatch, "/api/media/"+vjob.ItemID, map[string]any{
		"title": newTitle, "tags": map[string][]string{tagKey: {tagValue, newTag}},
	})
	expectStatus(t, resp, http.StatusOK)

	needles := make([][]byte, 0, 64)
	for _, s := range secrets {
		needles = append(needles, []byte(s))
	}
	for _, src := range [][]byte{video, image, text, vcontent, vthumb, newThumb, ithumb} {
		needles = append(needles, samples(src)...)
	}
	e.scanForPlaintext("after upload", needles)

	for _, id := range []string{vjob.ItemID, ijob.ItemID, tjob.ItemID} {
		expectStatus(t, e.do(http.MethodDelete, "/api/media/"+id, nil, nil), http.StatusNoContent)
	}
	for _, sub := range []string{catalog.MediaDir, catalog.ThumbsDir} {
		if entries, _ := os.ReadDir(filepath.Join(e.dataDir, sub)); len(entries) != 0 {
			t.Errorf("%s not empty after delete", sub)
		}
	}
	e.scanForPlaintext("after delete", needles)

	// Lock while a transcode is running.
	big := genMedia(t, "big.mp4", "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=30:duration=8",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "35", "-pix_fmt", "yuv420p")
	resp = e.upload(e.client,
		part{name: "title", data: []byte(title)},
		part{name: "downscale_720p", data: []byte("true")},
		part{name: "file", filename: videoName, data: big},
	)
	expectStatus(t, resp, http.StatusAccepted)
	bjob := readJSON[uploadResponse](t, resp).JobID
	e.waitJob(bjob, func(j media.Job) bool { return j.State == media.StateProcessing })
	expectStatus(t, e.do(http.MethodPost, "/api/lock", nil, nil), http.StatusNoContent)
	if j, _ := e.jobs.Get(bjob); j.State != media.StateCanceled || j.ItemID != "" {
		t.Errorf("job after lock: %+v", j)
	}
	if e.vault.Unlocked() {
		t.Error("vault unlocked after lock")
	}
	for _, sub := range []string{catalog.MediaDir, catalog.ThumbsDir} {
		if entries, _ := os.ReadDir(filepath.Join(e.dataDir, sub)); len(entries) != 0 {
			t.Errorf("%s not empty after canceled job", sub)
		}
	}
	e.scanForPlaintext("after lock", append(needles, samples(big)...))

	logs := e.logs.String()
	if !strings.Contains(logs, `"route":"POST /api/upload"`) || !strings.Contains(logs, "vault locked") {
		t.Fatalf("log capture incomplete:\n%s", logs)
	}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("logs contain %q", s)
		}
	}
}

// TestLogsContainNoUserContent runs the API without ffmpeg, including
// failing requests, and checks the logs for titles, tags, file names and
// SPA paths.
func TestLogsContainNoUserContent(t *testing.T) {
	ffprobe, release := sleepyFFprobe(t)
	e := newEnv(t, envOpts{ffprobe: ffprobe})
	const (
		title    = "Log-Secret-Title-55e1"
		tagKey   = "log-secret-key-1f0c"
		tagValue = "Log-Secret-Value-aa71"
		fileName = "Log-Secret-Filename-0d3b.mkv"
		spaPath  = "/Log-Secret-Route-6c2f"
	)
	e.setup()
	tags := fmt.Sprintf(`{%q: [%q]}`, tagKey, tagValue)
	resp := e.upload(e.client, part{name: "title", data: []byte(title)}, part{name: "tags", data: []byte(tags)}, part{name: "file", filename: fileName, data: []byte("payload\x00")})
	expectStatus(t, resp, http.StatusAccepted)
	job := readJSON[uploadResponse](t, resp).JobID
	expectStatus(t, e.upload(e.client, part{name: "tags", data: []byte(`{"` + tagKey + `": "x"}`)}, part{name: "file", filename: fileName, data: []byte("x")}), http.StatusBadRequest)
	it := e.addItem(catalog.KindImage, "image/png", []byte("x"))
	expectStatus(t, e.doJSON(e.client, http.MethodPatch, "/api/media/"+it.ID, map[string]any{"title": title, "tags": map[string][]string{tagKey: {tagValue}}}), http.StatusOK)
	expectStatus(t, e.doJSON(e.client, http.MethodPatch, "/api/media/"+it.ID, map[string]any{"title": strings.Repeat(title, 100)}), http.StatusBadRequest)
	expectStatus(t, e.do(http.MethodGet, spaPath+"?q="+title, nil, nil), http.StatusOK)
	expectStatus(t, e.do(http.MethodGet, "/api/"+title, nil, nil), http.StatusNotFound)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.waitJob(job, func(j media.Job) bool { return !j.State.Active() })
	e.vault.Lock()

	logs := e.logs.String()
	if !strings.Contains(logs, `"route":"POST /api/upload"`) {
		t.Fatalf("log capture incomplete:\n%s", logs)
	}
	for _, s := range []string{title, tagKey, tagValue, fileName, spaPath, testPassword} {
		if strings.Contains(logs, s) {
			t.Errorf("logs contain %q:\n%s", s, logs)
		}
	}
}
