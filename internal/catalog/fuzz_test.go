package catalog

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// FuzzDecode checks the parser for decrypted catalog JSON: it must never
// panic, only fail with ErrInvalidData, and everything it accepts must
// survive an encode/decode roundtrip unchanged and yield safe file names.
func FuzzDecode(f *testing.F) {
	it := testItem(1)
	it.Tags["empty"] = nil
	full, err := encode(map[string]Item{it.ID: it, idFor(2): testItem(2)})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(full)
	f.Add([]byte(`{"version":1,"items":{}}`))
	f.Add([]byte(`{"version":1,"items":null}`))
	f.Add([]byte(fmt.Sprintf(`{"version":1,"items":{%q:{"id":%q,"kind":"gif","created_at":"2026-01-01T00:00:00+05:00","duration_sec":-0}}}`, idFor(3), idFor(3))))
	f.Add([]byte(`{"version":1,"items":{"a":{"id":"a"}}}`))
	f.Add([]byte(`{"version":1,"items":{},"version":2}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		items, err := decode(data)
		if err != nil {
			if !errors.Is(err, ErrInvalidData) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		for id, it := range items {
			if !ValidID(id) || it.ID != id || it.Tags == nil {
				t.Fatalf("invalid item accepted: %+v", it)
			}
		}
		again, err := encode(items)
		if err != nil {
			t.Fatalf("re-encode: %v", err)
		}
		round, err := decode(again)
		if err != nil {
			t.Fatalf("decode after re-encode: %v", err)
		}
		if !reflect.DeepEqual(round, items) {
			t.Fatalf("roundtrip changed data:\n%+v\n%+v", items, round)
		}
	})
}
