package catalog

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const Version = 1

type Catalog struct {
	Version int             `json:"version"`
	Items   map[string]Item `json:"items"` // key = Item.ID
}

type Kind string

const (
	KindVideo Kind = "video"
	KindImage Kind = "image"
	KindGIF   Kind = "gif"
	KindText  Kind = "text"
)

type Item struct {
	ID          string              `json:"id"` // names <id>.venc and <id>.tenc
	Kind        Kind                `json:"kind"`
	MimeType    string              `json:"mime_type"`
	Title       string              `json:"title"`
	Tags        map[string][]string `json:"tags"` // e.g. {"actors": ["One", "Two"]}
	DurationSec float64             `json:"duration_sec"`
	Animated    bool                `json:"animated"` // GIFs only
	Width       int                 `json:"width"`
	Height      int                 `json:"height"`
	SizeBytes   int64               `json:"size_bytes"` // plaintext size
	CreatedAt   time.Time           `json:"created_at"`
}

// Input limits keep a single request from bloating the catalog, which is
// rewritten in full on every change.
const (
	MaxTitleLen    = 500 // runes
	MaxTagKeys     = 50
	MaxTagKeyLen   = 64 // runes
	MaxTagValues   = 200
	MaxTagValueLen = 200 // runes
)

// mimeTypes is the allowlist of content types per kind. Media is served with
// exactly this type, so nothing outside the list may enter the catalog.
var mimeTypes = map[Kind][]string{
	KindVideo: {"video/mp4"},
	KindImage: {"image/jpeg", "image/png", "image/webp", "image/avif"},
	KindGIF:   {"image/gif"},
	KindText:  {"text/plain; charset=utf-8"},
}

func ValidMimeType(k Kind, mime string) bool {
	return slices.Contains(mimeTypes[k], mime)
}

func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// ValidID accepts only the canonical lowercase UUID form. IDs become file
// names, so this also rules out path separators and, on case-insensitive
// file systems, two IDs that would map to the same file.
func ValidID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}

func NormalizeTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if !utf8.ValidString(title) {
		return "", fmt.Errorf("%w: title is not valid UTF-8", ErrInvalid)
	}
	if utf8.RuneCountInString(title) > MaxTitleLen {
		return "", fmt.Errorf("%w: title longer than %d characters", ErrInvalid, MaxTitleLen)
	}
	return title, nil
}

// NormalizeTags returns a fresh map with trimmed keys and values. Keys that
// collide after trimming are merged, duplicate values within a key are
// dropped (keeping the first occurrence), and keys without values are
// removed. Empty keys or values are rejected rather than silently dropped.
func NormalizeTags(tags map[string][]string) (map[string][]string, error) {
	out := make(map[string][]string, len(tags))
	for _, rawKey := range slices.Sorted(maps.Keys(tags)) {
		key := strings.TrimSpace(rawKey)
		if err := checkTagString("tag key", key, MaxTagKeyLen); err != nil {
			return nil, err
		}
		for _, raw := range tags[rawKey] {
			v := strings.TrimSpace(raw)
			if err := checkTagString("tag value", v, MaxTagValueLen); err != nil {
				return nil, err
			}
			if !slices.Contains(out[key], v) {
				out[key] = append(out[key], v)
			}
		}
		if len(out[key]) > MaxTagValues {
			return nil, fmt.Errorf("%w: more than %d values for one tag", ErrInvalid, MaxTagValues)
		}
	}
	if len(out) > MaxTagKeys {
		return nil, fmt.Errorf("%w: more than %d tag keys", ErrInvalid, MaxTagKeys)
	}
	return out, nil
}

func checkTagString(what, s string, maxLen int) error {
	switch {
	case s == "":
		return fmt.Errorf("%w: empty %s", ErrInvalid, what)
	case !utf8.ValidString(s):
		return fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalid, what)
	case utf8.RuneCountInString(s) > maxLen:
		return fmt.Errorf("%w: %s longer than %d characters", ErrInvalid, what, maxLen)
	}
	return nil
}

// newItem validates a caller-supplied item and returns a normalized copy that
// shares no memory with the input.
func newItem(it Item, now time.Time) (Item, error) {
	if err := checkStructure(it); err != nil {
		return Item{}, err
	}
	if !ValidMimeType(it.Kind, it.MimeType) {
		return Item{}, fmt.Errorf("%w: mime type not allowed for kind %q", ErrInvalid, it.Kind)
	}
	if it.Animated && it.Kind != KindGIF {
		return Item{}, fmt.Errorf("%w: only GIFs can be animated", ErrInvalid)
	}
	var err error
	if it.Title, err = NormalizeTitle(it.Title); err != nil {
		return Item{}, err
	}
	if it.Tags, err = NormalizeTags(it.Tags); err != nil {
		return Item{}, err
	}
	if it.CreatedAt.IsZero() {
		it.CreatedAt = now
	}
	it.CreatedAt = it.CreatedAt.UTC()
	return it, nil
}

// checkStructure holds the invariants that are also enforced when loading.
// Length limits and the MIME allowlist are deliberately not part of it, so
// that tightening them later can never make an existing catalog unreadable.
func checkStructure(it Item) error {
	switch {
	case !ValidID(it.ID):
		return fmt.Errorf("%w: id is not a canonical UUID", ErrInvalid)
	case it.Kind != KindVideo && it.Kind != KindImage && it.Kind != KindGIF && it.Kind != KindText:
		return fmt.Errorf("%w: unknown kind", ErrInvalid)
	case it.Width < 0 || it.Height < 0 || it.SizeBytes < 0:
		return fmt.Errorf("%w: negative dimension or size", ErrInvalid)
	case math.IsNaN(it.DurationSec) || math.IsInf(it.DurationSec, 0) || it.DurationSec < 0:
		// NaN and Inf would also make json.Marshal fail on every later save.
		return fmt.Errorf("%w: invalid duration", ErrInvalid)
	}
	return nil
}

func cloneItem(it Item) Item {
	tags := make(map[string][]string, len(it.Tags))
	for k, v := range it.Tags {
		tags[k] = slices.Clone(v)
	}
	it.Tags = tags
	return it
}

func encode(items map[string]Item) ([]byte, error) {
	return json.Marshal(Catalog{Version: Version, Items: items})
}

// decode parses decrypted catalog JSON. Unknown fields are rejected: an older
// binary that silently dropped them would erase data on its next save.
func decode(data []byte) (map[string]Item, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Catalog
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidData, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrInvalidData)
	}
	if c.Version != Version {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidData, c.Version)
	}
	items := make(map[string]Item, len(c.Items))
	for key, it := range c.Items {
		if err := checkStructure(it); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidData, err)
		}
		if key != it.ID {
			return nil, fmt.Errorf("%w: item key does not match its id", ErrInvalidData)
		}
		if it.Tags == nil {
			it.Tags = map[string][]string{}
		}
		it.CreatedAt = it.CreatedAt.UTC()
		items[key] = it
	}
	return items, nil
}
