package cryptoio

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ngrie/obscura/internal/fsutil"
)

// Layout of a .venc file:
//
//	"OBSC" ‖ 0x01 ‖ fileSalt (32) ‖ chunk 0 ‖ chunk 1 ‖ … ‖ final chunk
//
// Each chunk holds up to ChunkSize bytes of ciphertext followed by a 16-byte
// tag. All chunks except the last are full; the last holds 0…ChunkSize bytes.
//
//	key:      HKDF(root, fileSalt, "obscura/venc/v1" ‖ id)
//	nonce i:  0x00000000 ‖ uint64_be(i)
//	AAD i:    header ‖ uint64_be(i) ‖ finalFlag (0x01 for the last chunk)
//
// The AAD authenticates the header and prevents reordering chunks or
// truncating the file at a chunk boundary.
const (
	ChunkSize      = 64 * 1024
	VencHeaderSize = len(vencMagic) + 1 + SaltSize

	vencMagic    = "OBSC"
	vencVersion  = 0x01
	encChunkSize = ChunkSize + TagSize
	// Keeps a single key well within GCM usage limits (≈ 256 TiB per file).
	maxChunks = 1 << 32
)

func chunkNonce(i uint64) []byte {
	var n [NonceSize]byte
	binary.BigEndian.PutUint64(n[4:], i)
	return n[:]
}

func chunkAAD(dst, header []byte, i uint64, final bool) []byte {
	dst = append(dst[:0], header...)
	dst = binary.BigEndian.AppendUint64(dst, i)
	if final {
		return append(dst, 0x01)
	}
	return append(dst, 0x00)
}

// Writer encrypts a plaintext stream into the .venc format. The final chunk
// is only written by Close, which does not close the underlying writer.
type Writer struct {
	w      io.Writer
	aead   cipher.AEAD
	header []byte
	buf    []byte
	out    []byte
	aad    []byte
	idx    uint64
	n      int64
	err    error
	closed bool
}

// NewWriter writes the header to w. root is the DEK, or an ephemeral job key
// for upload staging.
func NewWriter(w io.Writer, root []byte, id string) (*Writer, error) {
	salt := randomBytes(SaltSize)
	key, err := fileKey(root, salt, infoVenc, id)
	if err != nil {
		return nil, err
	}
	aead, err := NewAEAD(key)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 0, VencHeaderSize)
	header = append(header, vencMagic...)
	header = append(header, vencVersion)
	header = append(header, salt...)
	if _, err := w.Write(header); err != nil {
		return nil, err
	}
	return &Writer{
		w:      w,
		aead:   aead,
		header: header,
		buf:    make([]byte, 0, ChunkSize),
		out:    make([]byte, 0, encChunkSize),
		aad:    make([]byte, 0, VencHeaderSize+9),
	}, nil
}

func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, os.ErrClosed
	}
	if w.err != nil {
		return 0, w.err
	}
	written := 0
	for len(p) > 0 {
		// A full buffer is only flushed once more data arrives, so that Close
		// can still mark it as the final chunk.
		if len(w.buf) == ChunkSize {
			if err := w.flush(false); err != nil {
				w.err = err
				return written, err
			}
		}
		n := copy(w.buf[len(w.buf):ChunkSize], p)
		w.buf = w.buf[:len(w.buf)+n]
		p = p[n:]
		written += n
		w.n += int64(n)
	}
	return written, nil
}

func (w *Writer) flush(final bool) error {
	if w.idx >= maxChunks {
		return fmt.Errorf("%w: file too large", ErrFormat)
	}
	w.aad = chunkAAD(w.aad, w.header, w.idx, final)
	w.out = w.aead.Seal(w.out[:0], chunkNonce(w.idx), w.buf, w.aad)
	Wipe(w.buf)
	w.buf = w.buf[:0]
	w.idx++
	_, err := w.w.Write(w.out)
	return err
}

// Close writes the final chunk, which is also done for empty plaintext.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}
	w.closed = true
	if w.err == nil {
		w.err = w.flush(true)
	}
	Wipe(w.buf[:cap(w.buf)])
	return w.err
}

// discard closes the writer without writing the final chunk.
func (w *Writer) discard() {
	if !w.closed {
		w.closed = true
		w.err = os.ErrClosed
	}
	Wipe(w.buf[:cap(w.buf)])
}

func (w *Writer) Size() int64 {
	return w.n
}

// Reader is an io.ReadSeeker over a .venc file that reads, authenticates and
// decrypts chunks on demand, caching the most recent one. It is not safe for
// concurrent use.
type Reader struct {
	src      io.ReaderAt
	aead     cipher.AEAD
	header   []byte
	size     int64
	nChunks  int64
	lastLen  int
	off      int64
	cache    []byte
	cacheIdx int64
	enc      []byte
	aad      []byte
}

// NewReader validates the header and length and authenticates the final
// chunk up front, so Size can be trusted (e.g. for Content-Length) before any
// data is read.
func NewReader(src io.ReaderAt, srcSize int64, root []byte, id string) (*Reader, error) {
	if srcSize < int64(VencHeaderSize+TagSize) {
		return nil, fmt.Errorf("%w: file too short", ErrFormat)
	}
	header := make([]byte, VencHeaderSize)
	if err := readFullAt(src, header, 0); err != nil {
		return nil, err
	}
	if string(header[:len(vencMagic)]) != vencMagic {
		return nil, fmt.Errorf("%w: bad magic", ErrFormat)
	}
	if header[len(vencMagic)] != vencVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrFormat, header[len(vencMagic)])
	}

	body := srcSize - int64(VencHeaderSize)
	nFull, rem := body/encChunkSize, body%encChunkSize
	var nChunks int64
	var lastLen int
	switch {
	case rem == 0:
		nChunks, lastLen = nFull, ChunkSize
	case rem < TagSize:
		return nil, fmt.Errorf("%w: truncated chunk", ErrFormat)
	default:
		nChunks, lastLen = nFull+1, int(rem-TagSize)
	}
	if nChunks > maxChunks {
		return nil, fmt.Errorf("%w: too many chunks", ErrFormat)
	}

	key, err := fileKey(root, header[len(vencMagic)+1:], infoVenc, id)
	if err != nil {
		return nil, err
	}
	aead, err := NewAEAD(key)
	if err != nil {
		return nil, err
	}
	r := &Reader{
		src:      src,
		aead:     aead,
		header:   header,
		size:     (nChunks-1)*ChunkSize + int64(lastLen),
		nChunks:  nChunks,
		lastLen:  lastLen,
		cache:    make([]byte, 0, ChunkSize),
		cacheIdx: -1,
		enc:      make([]byte, encChunkSize),
		aad:      make([]byte, 0, VencHeaderSize+9),
	}
	if err := r.load(nChunks - 1); err != nil {
		return nil, err
	}
	return r, nil
}

func readFullAt(src io.ReaderAt, p []byte, off int64) error {
	n, err := src.ReadAt(p, off)
	if n == len(p) {
		return nil // ReadAt may return io.EOF alongside a full read at the end
	}
	if err == nil || errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected end of file", ErrFormat)
	}
	return err
}

func (r *Reader) load(i int64) error {
	if i == r.cacheIdx {
		return nil
	}
	r.cacheIdx = -1
	final := i == r.nChunks-1
	plainLen := ChunkSize
	if final {
		plainLen = r.lastLen
	}
	enc := r.enc[:plainLen+TagSize]
	if err := readFullAt(r.src, enc, int64(VencHeaderSize)+i*encChunkSize); err != nil {
		return err
	}
	r.aad = chunkAAD(r.aad, r.header, uint64(i), final)                    //nolint:gosec // 0 <= i < maxChunks
	pt, err := r.aead.Open(r.cache[:0], chunkNonce(uint64(i)), enc, r.aad) //nolint:gosec // 0 <= i < maxChunks
	if err != nil {
		return fmt.Errorf("%w: chunk %d", ErrAuth, i)
	}
	r.cache = pt
	r.cacheIdx = i
	return nil
}

func (r *Reader) Size() int64 {
	return r.size
}

func (r *Reader) Read(p []byte) (int, error) {
	if r.off >= r.size {
		return 0, io.EOF
	}
	n := 0
	for len(p) > 0 && r.off < r.size {
		if err := r.load(r.off / ChunkSize); err != nil {
			return n, err
		}
		c := copy(p, r.cache[r.off%ChunkSize:])
		p = p[c:]
		n += c
		r.off += int64(c)
	}
	return n, nil
}

// Seek only moves the logical plaintext offset; it does not touch the disk.
func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.off + offset
	case io.SeekEnd:
		abs = r.size + offset
	default:
		return 0, errors.New("cryptoio: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("cryptoio: negative position")
	}
	r.off = abs
	return abs, nil
}

func (r *Reader) Wipe() {
	Wipe(r.cache[:cap(r.cache)])
	r.cache = r.cache[:0]
	r.cacheIdx = -1
}

type FileReader struct {
	*Reader
	f *os.File
}

func OpenFile(path string, root []byte, id string) (*FileReader, error) {
	f, err := os.Open(path) //nolint:gosec // path is built from the data dir and an item ID
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	r, err := NewReader(f, st.Size(), root, id)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileReader{Reader: r, f: f}, nil
}

func (fr *FileReader) Close() error {
	fr.Wipe()
	return fr.f.Close()
}

// FileWriter writes a .venc file atomically. It deliberately has no Close:
// the file only becomes visible through Commit, and Abort (safe to defer)
// discards it.
type FileWriter struct {
	w  *Writer
	af *fsutil.AtomicFile
}

func CreateFile(path string, root []byte, id string) (*FileWriter, error) {
	af, err := fsutil.CreateAtomic(path, 0o600)
	if err != nil {
		return nil, err
	}
	w, err := NewWriter(af, root, id)
	if err != nil {
		return nil, errors.Join(err, af.Abort())
	}
	return &FileWriter{w: w, af: af}, nil
}

func (fw *FileWriter) Write(p []byte) (int, error) {
	return fw.w.Write(p)
}

func (fw *FileWriter) Size() int64 {
	return fw.w.Size()
}

func (fw *FileWriter) Commit() error {
	if err := fw.w.Close(); err != nil {
		return errors.Join(err, fw.af.Abort())
	}
	return fw.af.Commit()
}

// Abort is a no-op after Commit.
func (fw *FileWriter) Abort() error {
	fw.w.discard()
	return fw.af.Abort()
}
