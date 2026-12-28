package web

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ngrie/obscura/internal/catalog"
)

// FuzzParseTags checks the parser for the upload's tags field: it must never
// panic, and whatever it accepts must already be normalized and within the
// catalog's limits.
func FuzzParseTags(f *testing.F) {
	for _, seed := range []string{
		``,
		`{}`,
		`{"actors": ["Alice", "Bob"], "genres": ["Sci-Fi"]}`,
		`{" a ": [" x ", "x"], "a": ["y"]}`,
		`{"a": []}`,
		`{"a": null}`,
		`null`,
		`[]`,
		`{"a": "b"}`,
		`{"a": [1, 2]}`,
		`{"\u0000": ["\ud800"]}`,
		`{} trailing`,
		`{"a": ["` + strings.Repeat("v", 300) + `"]}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		tags, err := ParseTags(s)
		if err != nil {
			if tags != nil {
				t.Fatal("tags returned with error")
			}
			return
		}
		if len(tags) > catalog.MaxTagKeys {
			t.Fatalf("%d keys", len(tags))
		}
		for k, vals := range tags {
			if k == "" || strings.TrimSpace(k) != k || !utf8.ValidString(k) || utf8.RuneCountInString(k) > catalog.MaxTagKeyLen {
				t.Fatalf("bad key %q", k)
			}
			if len(vals) == 0 || len(vals) > catalog.MaxTagValues {
				t.Fatalf("key %q has %d values", k, len(vals))
			}
			for _, v := range vals {
				if v == "" || strings.TrimSpace(v) != v || !utf8.ValidString(v) || utf8.RuneCountInString(v) > catalog.MaxTagValueLen {
					t.Fatalf("bad value %q", v)
				}
			}
		}
		again, err := catalog.NormalizeTags(tags)
		if err != nil {
			t.Fatalf("accepted tags fail normalization: %v", err)
		}
		if len(tags) > 0 && !reflect.DeepEqual(again, tags) {
			t.Fatalf("not normalized: %v -> %v", tags, again)
		}
	})
}
