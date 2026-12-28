package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

// ftyp builds an ISOBMFF ftyp box followed by some filler.
func ftyp(major string, compat ...string) []byte {
	size := 16 + 4*len(compat)
	b := binary.BigEndian.AppendUint32(nil, uint32(size)) //nolint:gosec // small test value
	b = append(b, "ftyp"+major+"\x00\x00\x00\x00"...)
	for _, c := range compat {
		b = append(b, c...)
	}
	return append(b, "\x00\x00\x00\x08free"...)
}

func TestSniff(t *testing.T) {
	tests := []struct {
		name string
		head []byte
		want imageFormat
	}{
		{"jpeg", []byte("\xFF\xD8\xFF\xE0\x00\x10JFIF"), formatJPEG},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), formatPNG},
		{"gif87a", []byte("GIF87a\x01\x00"), formatGIF},
		{"gif89a", []byte("GIF89a\x01\x00"), formatGIF},
		{"webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 "), formatWebP},
		{"avif", ftyp("avif", "avif", "mif1", "miaf"), formatAVIF},
		{"avis", ftyp("avis", "avis", "msf1"), formatAVIF},
		{"avif via mif1", ftyp("mif1", "mif1", "avif"), formatAVIF},

		{"heic", ftyp("heic", "mif1", "heic"), formatReject},
		{"heix", ftyp("heix", "mif1"), formatReject},
		{"heif mif1", ftyp("mif1", "mif1", "heic"), formatReject},
		{"hevc sequence", ftyp("hevc", "msf1"), formatReject},
		{"tiff le", []byte("II*\x00\x08\x00\x00\x00"), formatReject},
		{"tiff be", []byte("MM\x00*\x00\x00\x00\x08"), formatReject},
		{"bmp", []byte("BM\x36\x00\x00\x00"), formatReject},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), formatReject},
		{"svg xml", []byte(`<?xml version="1.0"?><svg/>`), formatReject},
		{"svg bom ws", []byte("\xEF\xBB\xBF \n\t<svg/>"), formatReject},
		{"html", []byte("<!doctype html><html>"), formatReject},
		{"hls", []byte("#EXTM3U\n#EXT-X-VERSION:3\n"), formatReject},
		{"concat", []byte("ffconcat version 1.0\nfile '/etc/passwd'\n"), formatReject},
		{"pdf", []byte("%PDF-1.7\n"), formatReject},
		{"zip", []byte("PK\x03\x04\x14\x00"), formatReject},
		{"jxl", []byte("\xFF\x0A\xFA"), formatReject},
		{"jp2", []byte("\x00\x00\x00\x0cjP  \r\n\x87\n\x00\x00\x00\x14ftypjp2 "), formatReject},
		{"psd", []byte("8BPS\x00\x01"), formatReject},

		{"mp4", ftyp("isom", "isom", "iso2", "avc1", "mp41"), formatUnknown},
		{"mov", ftyp("qt  ", "qt  "), formatUnknown},
		{"3gp", ftyp("3gp4", "3gp4", "isom"), formatUnknown},
		{"mkv", []byte("\x1A\x45\xDF\xA3\x93\x42\x82\x88matroska"), formatUnknown},
		{"mpegts", []byte("\x47\x40\x00\x10\x00"), formatUnknown},
		{"empty", nil, formatUnknown},
		{"short jpeg", []byte("\xFF\xD8"), formatUnknown},
		{"riff avi", []byte("RIFF\x24\x00\x00\x00AVI LIST"), formatUnknown},
		{"truncated ftyp", []byte("\x00\x00\x00\x18ftypavi"), formatUnknown},
		{"ftyp size 0", append([]byte("\x00\x00\x00\x00ftypheic\x00\x00\x00\x00"), "avif"...), formatReject},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sniff(tt.head); got != tt.want {
				t.Errorf("sniff = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestImageFormatProperties(t *testing.T) {
	for _, f := range []imageFormat{formatJPEG, formatPNG, formatGIF, formatWebP, formatAVIF} {
		if !f.isImage() || f.demuxer() == "" {
			t.Errorf("%v: not a complete image format", f)
		}
		if !catalog.ValidMimeType(f.kind(), f.mimeType()) {
			t.Errorf("%v: %s/%s not allowed by the catalog", f, f.kind(), f.mimeType())
		}
	}
	for _, f := range []imageFormat{formatUnknown, formatReject} {
		if f.isImage() || f.mimeType() != "" || f.demuxer() != "" {
			t.Errorf("%v must not be an image", f)
		}
	}
	if formatGIF.kind() != catalog.KindGIF || formatPNG.kind() != catalog.KindImage {
		t.Error("wrong kinds")
	}
}

func TestIsText(t *testing.T) {
	// Puts the two bytes of "ä" on either side of a chunk boundary.
	split := strings.Repeat("x", cryptoio.ChunkSize-1) + "ä"
	tests := []struct {
		name string
		data string
		want bool
	}{
		{"ascii", "hello\n", true},
		{"whitespace controls", "a\tb\r\nc\fd\v", true},
		{"utf-8", "Grüße 👋 \uFFFD", true},
		{"rune across chunks", split, true},
		{"rune across chunks, more text", split + "more", true},
		{"exactly one chunk", strings.Repeat("x", cryptoio.ChunkSize), true},

		{"empty", "", false},
		{"nul", "a\x00b", false},
		{"escape", "\x1b[31mred", false},
		{"delete", "a\x7f", false},
		{"windows-1252", "Gr\xfc\xdfe", false},
		{"utf-16", "\xFF\xFEh\x00i\x00", false},
		{"truncated rune", "abc\xC3", false},
		{"truncated rune after a chunk", split[:cryptoio.ChunkSize], false},
		{"invalid in second chunk", split + "\xff", false},
		{"pdf", "%PDF-1.7\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := isText(strings.NewReader(tt.data))
			if err != nil || got != tt.want {
				t.Errorf("isText = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	failure := errors.New("read failed")
	if _, err := isText(iotest.ErrReader(failure)); !errors.Is(err, failure) {
		t.Errorf("read error lost: %v", err)
	}
}

func FuzzSniff(f *testing.F) {
	for _, s := range [][]byte{
		[]byte("\xFF\xD8\xFF\xE0"), []byte("\x89PNG\r\n\x1a\n"), []byte("GIF89a"),
		[]byte("RIFF\x00\x00\x00\x00WEBP"), ftyp("avif", "mif1"), ftyp("mif1", "avif"),
		ftyp("heic", "mif1"), ftyp("isom", "mp41"), []byte("<svg/>"), []byte("II*\x00"), nil,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		head := data[:min(len(data), sniffLen)]
		got := sniff(head)
		// Every accepted image must carry its signature.
		switch got {
		case formatJPEG:
			if !bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}) {
				t.Fatal("JPEG without signature")
			}
		case formatPNG:
			if !bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")) {
				t.Fatal("PNG without signature")
			}
		case formatGIF:
			if !bytes.HasPrefix(head, []byte("GIF87a")) && !bytes.HasPrefix(head, []byte("GIF89a")) {
				t.Fatal("GIF without signature")
			}
		case formatWebP:
			if len(head) < 12 || string(head[:4]) != "RIFF" || string(head[8:12]) != "WEBP" {
				t.Fatal("WebP without signature")
			}
		case formatAVIF:
			if len(head) < 16 || string(head[4:8]) != "ftyp" || !bytes.Contains(head[8:], []byte("avi")) {
				t.Fatal("AVIF without signature")
			}
		case formatReject, formatUnknown:
			if looksLikeMarkup(head) && got != formatReject {
				t.Fatal("markup not rejected")
			}
		default:
			t.Fatalf("unexpected result %v", got)
		}
		if sniff(head) != got {
			t.Fatal("not deterministic")
		}
	})
}
