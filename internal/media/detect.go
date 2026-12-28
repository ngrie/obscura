package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

const sniffLen = 64

// MaxTextBytes limits text files, because the browser loads and renders them
// as a whole.
const MaxTextBytes = 5 << 20

type imageFormat int

const (
	formatUnknown imageFormat = iota // not an image signature: try ffprobe
	formatReject                     // known, unsupported format
	formatJPEG
	formatPNG
	formatGIF
	formatWebP
	formatAVIF
)

func (f imageFormat) isImage() bool { return f >= formatJPEG }

func (f imageFormat) kind() catalog.Kind {
	if f == formatGIF {
		return catalog.KindGIF
	}
	return catalog.KindImage
}

func (f imageFormat) mimeType() string {
	switch f {
	case formatJPEG:
		return "image/jpeg"
	case formatPNG:
		return "image/png"
	case formatGIF:
		return "image/gif"
	case formatWebP:
		return "image/webp"
	case formatAVIF:
		return "image/avif"
	default:
		return ""
	}
}

// demuxer forces the ffmpeg demuxer matching the signature, so a polyglot
// file is always read the way it was classified.
func (f imageFormat) demuxer() string {
	switch f {
	case formatJPEG:
		return "jpeg_pipe"
	case formatPNG:
		return "png_pipe"
	case formatGIF:
		return "gif"
	case formatWebP:
		return "webp_pipe"
	case formatAVIF:
		return "mov"
	default:
		return ""
	}
}

// heifBrands are ISOBMFF brands of still-image formats (HEIC/HEIF and
// relatives). The mov demuxer would happily read some of them as a "video",
// so they are rejected before ffprobe runs.
var heifBrands = map[string]bool{
	"mif1": true, "mif2": true, "msf1": true, "miaf": true, "heic": true, "heix": true,
	"heim": true, "heis": true, "hevc": true, "hevx": true, "hevm": true, "hevs": true,
	"heif": true, "avci": true, "avcs": true, "jpeg": true, "jpgs": true,
}

// sniff classifies data by its leading bytes only. The file name and the
// client's Content-Type are never consulted.
func sniff(head []byte) imageFormat {
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return formatJPEG
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return formatPNG
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return formatGIF
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return formatWebP
	}
	if f, ok := sniffISOBMFF(head); ok {
		return f
	}
	for _, sig := range rejectSignatures {
		if bytes.HasPrefix(head, sig) {
			return formatReject
		}
	}
	if looksLikeMarkup(head) {
		return formatReject
	}
	return formatUnknown
}

// rejectSignatures are formats that must never reach ffprobe: other image
// formats (which ffmpeg can decode, but browsers mostly cannot), and text or
// archive formats that only waste a probe.
var rejectSignatures = [][]byte{
	[]byte("II*\x00"), []byte("MM\x00*"), // TIFF (also many camera raws)
	[]byte("BM"),                             // BMP
	{0x00, 0x00, 0x01, 0x00},                 // ICO
	{0x00, 0x00, 0x02, 0x00},                 // CUR
	[]byte("8BPS"),                           // PSD
	{0xFF, 0x0A},                             // JPEG XL codestream
	[]byte("\x00\x00\x00\x0cJXL \r\n\x87\n"), // JPEG XL container
	[]byte("\x00\x00\x00\x0cjP  \r\n\x87\n"), // JPEG 2000
	{0xFF, 0x4F, 0xFF, 0x51},                 // JPEG 2000 codestream
	[]byte("qoif"),                           // QOI
	{0x76, 0x2F, 0x31, 0x01},                 // OpenEXR
	[]byte("#?RADIANCE"), []byte("#?RGBE"),   // HDR
	[]byte("%PDF"), []byte("%!PS"), // PDF, PostScript
	[]byte("PK\x03\x04"), // ZIP
	[]byte("#EXTM3U"),    // HLS playlist
	[]byte("ffconcat"),   // ffmpeg concat script
}

// sniffISOBMFF handles "ftyp"-based files: AVIF is accepted as an image,
// HEIF-family brands are rejected, everything else (MP4, MOV, 3GP, …) is left
// to ffprobe.
func sniffISOBMFF(head []byte) (imageFormat, bool) {
	if len(head) < 16 || !bytes.Equal(head[4:8], []byte("ftyp")) {
		return formatUnknown, false
	}
	// Sizes 0 ("to end of file") and 1 (64-bit size) do not occur for ftyp
	// in practice; only the major brand is considered then.
	end := 16
	if size := int(binary.BigEndian.Uint32(head[:4])); size >= 16 {
		end = min(size, len(head))
	}
	major := string(head[8:12])
	var compat []string
	for i := 16; i+4 <= end; i += 4 {
		compat = append(compat, string(head[i:i+4]))
	}
	if major == "avif" || major == "avis" {
		return formatAVIF, true
	}
	isAVIF, isHEIF := false, heifBrands[major]
	for _, b := range compat {
		if b == "avif" || b == "avis" {
			isAVIF = true
		}
		if heifBrands[b] {
			isHEIF = true
		}
	}
	switch {
	case isAVIF && isHEIF:
		// e.g. major "mif1" with compatible "avif": an AVIF written by a
		// generic HEIF muxer.
		return formatAVIF, true
	case isHEIF:
		return formatReject, true
	default:
		return formatUnknown, false
	}
}

// looksLikeMarkup catches SVG, HTML and XML (optionally after a BOM and
// whitespace). SVG can carry scripts and is never accepted as an image.
func looksLikeMarkup(head []byte) bool {
	b := bytes.TrimPrefix(head, []byte("\xEF\xBB\xBF"))
	b = bytes.TrimLeft(b, " \t\r\n\f")
	return len(b) > 0 && b[0] == '<'
}

// isText reports whether r is non-empty UTF-8 throughout, without control
// characters other than whitespace. It stops at the first violation, so binary
// input is usually rejected within the first chunk.
func isText(r io.Reader) (bool, error) {
	buf := make([]byte, cryptoio.ChunkSize)
	defer cryptoio.Wipe(buf)
	kept := 0 // bytes of a rune split between two reads
	for first := true; ; first = false {
		n, err := io.ReadFull(r, buf[kept:])
		atEOF := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !atEOF {
			return false, err
		}
		b := buf[:kept+n]
		// A PDF may consist of text only.
		if first && (len(b) == 0 || bytes.HasPrefix(b, []byte("%PDF"))) {
			return false, nil
		}
		for len(b) > 0 && (atEOF || utf8.FullRune(b)) {
			c, size := utf8.DecodeRune(b)
			if (c == utf8.RuneError && size == 1) || isBinaryControl(c) {
				return false, nil
			}
			b = b[size:]
		}
		if atEOF {
			return true, nil
		}
		kept = copy(buf, b)
	}
}

func isBinaryControl(c rune) bool {
	return (c < ' ' && (c < '\t' || c > '\r')) || c == 0x7F
}
