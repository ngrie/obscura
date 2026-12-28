package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
)

// process leaves cleaning up the job to its caller, also on success.
func (m *Manager) process(j *job) (*catalog.Item, error) {
	ctx := j.ctx
	workDir := filepath.Join(m.cfg.WorkDir, j.id)
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return nil, fmt.Errorf("media: create work dir: %w", err)
	}
	head, err := readHead(j.staging, j.key, j.id)
	if err != nil {
		return nil, err
	}
	url := m.lb.register(j.id, j.staging, j.key)

	itemID := catalog.NewID()
	f := sniff(head)
	var res *result
	if !f.isImage() {
		// Before formatReject: its short signatures (such as "BM") also match
		// plain text.
		res, err = processText(ctx, j, itemID)
	}
	switch {
	case err != nil || res != nil:
	case f == formatReject:
		return nil, ErrUnsupported
	case f.isImage():
		res, err = m.processImage(ctx, j, f, url, workDir, itemID)
	default:
		res, err = m.processVideo(ctx, j, url, workDir, itemID)
	}
	if err != nil {
		return nil, err
	}
	return m.store(ctx, j, itemID, res)
}

// result is what the type-specific paths hand to store. The media file is
// already in place at Store.MediaPath(itemID).
type result struct {
	item  catalog.Item
	thumb []byte // nil if the kind has none
}

func (m *Manager) probe(ctx context.Context, dir string, in input, countPackets bool) (*probeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.ProbeTimeout)
	defer cancel()
	return m.tools.probe(ctx, dir, in, countPackets)
}

func (m *Manager) processImage(ctx context.Context, j *job, f imageFormat, url, workDir, itemID string) (*result, error) {
	in := input{url: url, protocols: "http,tcp", format: f.demuxer()}
	pr, err := m.probe(ctx, workDir, in, f == formatGIF)
	if err != nil {
		return nil, unsupportedUnlessCanceled(ctx, err)
	}
	v := pr.videoStream()
	if v == nil || v.Width <= 0 || v.Height <= 0 || int64(v.Width)*int64(v.Height) > maxImagePixels {
		return nil, ErrUnsupported
	}
	it := catalog.Item{Kind: f.kind(), MimeType: f.mimeType(), Width: v.Width, Height: v.Height}
	if f == formatGIF {
		frames, _ := strconv.Atoi(v.NbReadPackets)
		it.Animated = frames > 1
		if it.Animated {
			it.DurationSec = pr.duration()
		}
	}
	thumb, err := m.tools.thumbnail(ctx, workDir, in, 0)
	if err != nil {
		return nil, err
	}
	src, err := cryptoio.OpenFile(j.staging, j.key, j.id)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if it.SizeBytes, err = storeUnchanged(ctx, j, src, itemID); err != nil {
		return nil, err
	}
	return &result{item: it, thumb: thumb}, nil
}

// processText returns nil without an error if the upload is not a text file.
func processText(ctx context.Context, j *job, itemID string) (*result, error) {
	src, err := cryptoio.OpenFile(j.staging, j.key, j.id)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if src.Size() > MaxTextBytes {
		return nil, nil
	}
	if ok, err := isText(src); err != nil || !ok {
		return nil, err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	it := catalog.Item{Kind: catalog.KindText, MimeType: "text/plain; charset=utf-8"}
	if it.SizeBytes, err = storeUnchanged(ctx, j, src, itemID); err != nil {
		return nil, err
	}
	return &result{item: it}, nil
}

// storeUnchanged re-encrypts the staged file chunk by chunk from the job key
// to the DEK, so the cleartext never touches the work dir.
func storeUnchanged(ctx context.Context, j *job, staged io.Reader, itemID string) (int64, error) {
	return encryptTo(ctx, staged, j.dst.Store.MediaPath(itemID), j.dst.DEK, itemID)
}

func (m *Manager) processVideo(ctx context.Context, j *job, url, workDir, itemID string) (*result, error) {
	in := input{url: url, protocols: "http,tcp", formats: videoFormats}
	pr, err := m.probe(ctx, workDir, in, false)
	if err != nil {
		return nil, unsupportedUnlessCanceled(ctx, err)
	}
	v := pr.videoStream()
	if v == nil || v.Width <= 0 || v.Height <= 0 || int64(v.Width)*int64(v.Height) > maxVideoPixels {
		return nil, ErrUnsupported
	}
	plan := planVideo(v, pr.audioStream(), j.downscale)
	j.plan = &plan

	outPath := filepath.Join(workDir, "output.mp4")
	if _, err := m.tools.run(ctx, m.tools.ffmpeg, workDir, plan.args(in, v.Index, "file:"+outPath), maxStderr); err != nil {
		return nil, err
	}
	out := input{url: "file:" + outPath, protocols: "file", format: "mov"}
	po, err := m.probe(ctx, workDir, out, false)
	if err != nil {
		return nil, err
	}
	ov := po.videoStream()
	if ov == nil {
		return nil, ErrProcessing
	}
	it := catalog.Item{Kind: catalog.KindVideo, MimeType: "video/mp4", DurationSec: po.duration()}
	it.Width, it.Height = ov.displaySize()
	thumb, err := m.tools.thumbnail(ctx, workDir, out, defaultVideoThumb(it.DurationSec))
	if err != nil {
		return nil, err
	}
	src, err := os.Open(outPath) //nolint:gosec // path inside the job's work dir
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if it.SizeBytes, err = encryptTo(ctx, src, j.dst.Store.MediaPath(itemID), j.dst.DEK, itemID); err != nil {
		return nil, err
	}
	_ = os.Remove(outPath)
	return &result{item: it, thumb: thumb}, nil
}

func unsupportedUnlessCanceled(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w (%w)", ErrUnsupported, err)
}

// store writes the thumbnail and adds the catalog entry. Files are written
// before the entry, so an entry never points to missing files; if anything
// fails, the files written so far are removed.
func (m *Manager) store(ctx context.Context, j *job, itemID string, res *result) (it *catalog.Item, err error) {
	st := j.dst.Store
	mediaPath, thumbPath := st.MediaPath(itemID), st.ThumbPath(itemID)
	defer func() {
		if err != nil {
			_ = os.Remove(mediaPath)
			_ = os.Remove(thumbPath)
		}
	}()
	if res.thumb != nil {
		sealed, err := cryptoio.SealThumb(j.dst.DEK, itemID, res.thumb)
		cryptoio.Wipe(res.thumb)
		if err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(thumbPath, sealed, 0o600); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	item := res.item
	item.ID = itemID
	item.Title = j.title
	item.Tags = j.tags
	added, err := st.Add(item)
	if err != nil {
		return nil, err
	}
	return &added, nil
}

// encryptTo copies src into a new .venc file under the DEK, checking for
// cancellation between chunks. The copy buffer holds cleartext and is wiped.
func encryptTo(ctx context.Context, src io.Reader, path string, dek []byte, id string) (int64, error) {
	fw, err := cryptoio.CreateFile(path, dek, id)
	if err != nil {
		return 0, err
	}
	defer func() { _ = fw.Abort() }()
	buf := make([]byte, cryptoio.ChunkSize)
	defer cryptoio.Wipe(buf)
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := fw.Write(buf[:n]); err != nil {
				return 0, err
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return 0, rerr
		}
	}
	size := fw.Size()
	return size, fw.Commit()
}
