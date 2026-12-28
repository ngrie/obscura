package catalog

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAddValidation(t *testing.T) {
	cases := map[string]func(*Item){
		"empty id":           func(it *Item) { it.ID = "" },
		"uppercase id":       func(it *Item) { it.ID = strings.ToUpper(idFor(0xabc)) },
		"path id":            func(it *Item) { it.ID = "../../../../etc/passwd-0000-0000-000000" },
		"id without dashes":  func(it *Item) { it.ID = strings.ReplaceAll(it.ID, "-", "0") },
		"non-hex id":         func(it *Item) { it.ID = "g" + it.ID[1:] },
		"unknown kind":       func(it *Item) { it.Kind = "audio" },
		"empty mime":         func(it *Item) { it.MimeType = "" },
		"mime of other kind": func(it *Item) { it.MimeType = "video/mp4" },
		"svg":                func(it *Item) { it.MimeType = "image/svg+xml" },
		"html":               func(it *Item) { it.Kind, it.MimeType = KindText, "text/html" },
		"animated image":     func(it *Item) { it.Animated = true },
		"negative width":     func(it *Item) { it.Width = -1 },
		"negative height":    func(it *Item) { it.Height = -1 },
		"negative size":      func(it *Item) { it.SizeBytes = -1 },
		"negative duration":  func(it *Item) { it.DurationSec = -1 },
		"NaN duration":       func(it *Item) { it.DurationSec = math.NaN() },
		"Inf duration":       func(it *Item) { it.DurationSec = math.Inf(1) },
		"long title":         func(it *Item) { it.Title = strings.Repeat("ä", MaxTitleLen+1) },
		"invalid utf8 title": func(it *Item) { it.Title = "\xff" },
		"empty tag key":      func(it *Item) { it.Tags = map[string][]string{" ": {"x"}} },
		"empty tag value":    func(it *Item) { it.Tags = map[string][]string{"k": {"x", "\t"}} },
		"long tag key":       func(it *Item) { it.Tags = map[string][]string{strings.Repeat("k", MaxTagKeyLen+1): {"x"}} },
		"long tag value":     func(it *Item) { it.Tags = map[string][]string{"k": {strings.Repeat("v", MaxTagValueLen+1)}} },
		"invalid utf8 tag":   func(it *Item) { it.Tags = map[string][]string{"k": {"\xfe"}} },
		"too many tag keys": func(it *Item) {
			it.Tags = map[string][]string{}
			for i := range MaxTagKeys + 1 {
				it.Tags[fmt.Sprint("k", i)] = []string{"v"}
			}
		},
		"too many tag values": func(it *Item) {
			vals := make([]string, MaxTagValues+1)
			for i := range vals {
				vals[i] = fmt.Sprint("v", i)
			}
			it.Tags = map[string][]string{"k": vals}
		},
	}
	s, _ := newStore(t)
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			it := testItem(1)
			mutate(&it)
			if _, err := s.Add(it); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Add = %v, want ErrInvalid", err)
			}
		})
	}
	if s.Len() != 0 {
		t.Fatal("invalid item stored")
	}
}

func TestAddValidKinds(t *testing.T) {
	s, _ := newStore(t)
	cases := []Item{
		{Kind: KindVideo, MimeType: "video/mp4", DurationSec: 12.5, Width: 1280, Height: 720},
		{Kind: KindImage, MimeType: "image/jpeg"},
		{Kind: KindImage, MimeType: "image/webp"},
		{Kind: KindImage, MimeType: "image/avif"},
		{Kind: KindGIF, MimeType: "image/gif", Animated: true, DurationSec: 1.2},
		{Kind: KindGIF, MimeType: "image/gif"},
		{Kind: KindText, MimeType: "text/plain; charset=utf-8"},
	}
	for i, it := range cases {
		it.ID = idFor(i + 1)
		if _, err := s.Add(it); err != nil {
			t.Errorf("%s/%s: %v", it.Kind, it.MimeType, err)
		}
	}
}

func TestAddNormalizes(t *testing.T) {
	s, _ := newStore(t)
	before := time.Now()
	in := testItem(1)
	in.CreatedAt = time.Time{}
	in.Title = "  Holiday \n"
	in.Tags = map[string][]string{
		"actors ": {" One", "Two", "One "},
		" actors": {"Three", "Two"},
		"year":    {"2020"},
		"empty":   {},
	}
	got, err := s.Add(in)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"actors": {"Three", "Two", "One"}, "year": {"2020"}}
	if got.Title != "Holiday" || !reflect.DeepEqual(got.Tags, want) {
		t.Fatalf("got title %q tags %v", got.Title, got.Tags)
	}
	if got.CreatedAt.Before(before.Add(-time.Second)) || got.CreatedAt.Location() != time.UTC {
		t.Fatalf("CreatedAt = %v", got.CreatedAt)
	}
	stored, _ := s.Get(in.ID)
	if !reflect.DeepEqual(stored, got) {
		t.Fatal("returned item differs from stored item")
	}

	nilTags := testItem(2)
	nilTags.Tags = nil
	got, err = s.Add(nilTags)
	if err != nil || got.Tags == nil {
		t.Fatalf("nil tags: %v, %v", got.Tags, err)
	}

	local := testItem(3)
	local.CreatedAt = time.Date(2026, 5, 1, 12, 0, 0, 0, time.FixedZone("X", 3600))
	got, _ = s.Add(local)
	if got.CreatedAt.Location() != time.UTC || !got.CreatedAt.Equal(local.CreatedAt) {
		t.Fatalf("CreatedAt not normalized to UTC: %v", got.CreatedAt)
	}
}

func TestAddDuplicate(t *testing.T) {
	s, _ := newStore(t)
	mustAdd(t, s, testItem(1))
	dup := testItem(1)
	dup.Title = "other"
	if _, err := s.Add(dup); !errors.Is(err, ErrExists) {
		t.Fatalf("Add duplicate = %v", err)
	}
	if it, _ := s.Get(idFor(1)); it.Title != "item" {
		t.Fatal("duplicate overwrote item")
	}
}

func TestGetListUpdateDelete(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Get(idFor(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing = %v", err)
	}
	mustAdd(t, s, testItem(2), testItem(1), testItem(3))
	same := testItem(4)
	same.CreatedAt = testItem(3).CreatedAt
	mustAdd(t, s, same)

	list, _ := s.List()
	var order []string
	for _, it := range list {
		order = append(order, it.ID)
	}
	// Newest first, ties broken by ID.
	if want := []string{idFor(3), idFor(4), idFor(2), idFor(1)}; !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}

	title := " New title "
	got, err := s.Update(idFor(1), Patch{Title: &title})
	if err != nil || got.Title != "New title" || !reflect.DeepEqual(got.Tags, testItem(1).Tags) {
		t.Fatalf("Update title = %+v, %v", got, err)
	}
	got, err = s.Update(idFor(1), Patch{Tags: map[string][]string{"k": {" v "}}})
	if err != nil || got.Title != "New title" || !reflect.DeepEqual(got.Tags, map[string][]string{"k": {"v"}}) {
		t.Fatalf("Update tags = %+v, %v", got, err)
	}
	if got, _ = s.Update(idFor(1), Patch{}); got.Title != "New title" || len(got.Tags) != 1 {
		t.Fatalf("empty patch changed item: %+v", got)
	}
	if got, _ = s.Update(idFor(1), Patch{Tags: map[string][]string{}}); len(got.Tags) != 0 {
		t.Fatal("empty tag map did not clear tags")
	}

	long := strings.Repeat("x", MaxTitleLen+1)
	if _, err := s.Update(idFor(1), Patch{Title: &long}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Update invalid title = %v", err)
	}
	if _, err := s.Update(idFor(1), Patch{Tags: map[string][]string{"": {"x"}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Update invalid tags = %v", err)
	}
	if _, err := s.Update(idFor(9), Patch{Title: &title}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update missing = %v", err)
	}

	files, err := s.Delete(idFor(2))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(s.Dir(), MediaDir, idFor(2)+MediaExt),
		filepath.Join(s.Dir(), ThumbsDir, idFor(2)+ThumbExt),
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("Delete files = %v", files)
	}
	if _, err := s.Delete(idFor(2)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete twice = %v", err)
	}
	if s.Len() != 3 {
		t.Fatalf("Len = %d", s.Len())
	}
}

func TestDeepCopies(t *testing.T) {
	s, _ := newStore(t)
	in := testItem(1)
	if _, err := s.Add(in); err != nil {
		t.Fatal(err)
	}
	in.Tags["genre"][0] = "mutated"
	in.Tags["new"] = []string{"x"}

	ret, _ := s.Get(idFor(1))
	ret.Tags["genre"][1] = "mutated"
	ret.Tags["other"] = nil

	list, _ := s.List()
	list[0].Tags["genre"][0] = "mutated"
	list[0].Title = "mutated"

	patch := map[string][]string{"k": {"v"}}
	upd, err := s.Update(idFor(1), Patch{Tags: patch})
	if err != nil {
		t.Fatal(err)
	}
	patch["k"][0] = "mutated"
	upd.Tags["k"][0] = "mutated"

	got, _ := s.Get(idFor(1))
	if got.Title != "item" || !reflect.DeepEqual(got.Tags, map[string][]string{"k": {"v"}}) {
		t.Fatalf("store state was mutated through a copy: %+v", got)
	}

	// Snapshots taken before an update must not change with it.
	title := "after"
	snap, _ := s.List()
	if _, err := s.Update(idFor(1), Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if snap[0].Title != "item" {
		t.Fatal("earlier snapshot changed")
	}
}

func TestConcurrentWriters(t *testing.T) {
	s, dir := newStore(t)
	const writers, perWriter = 8, 5
	mustAdd(t, s, testItem(0))

	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range perWriter {
				n := 1 + w*perWriter + i
				if _, err := s.Add(testItem(n)); err != nil {
					t.Error(err)
					return
				}
				tags := map[string][]string{"writer": {fmt.Sprint(w)}}
				if _, err := s.Update(idFor(0), Patch{Tags: tags}); err != nil {
					t.Error(err)
					return
				}
			}
		})
		wg.Go(func() {
			for range perWriter {
				list, err := s.List()
				if err != nil {
					t.Error(err)
					return
				}
				for _, it := range list {
					if _, err := s.Get(it.ID); err != nil {
						t.Error(err)
						return
					}
				}
				_ = s.Len()
			}
		})
	}
	wg.Wait()

	if s.Len() != 1+writers*perWriter {
		t.Fatalf("Len = %d, lost writes", s.Len())
	}
	want, _ := s.List()
	r := mustOpen(t, dir, testKey(1))
	got, _ := r.List()
	if !reflect.DeepEqual(got, want) {
		t.Fatal("disk state differs from memory after concurrent writes")
	}

	// Concurrent deletes: each item is deleted exactly once.
	var mu sync.Mutex
	deleted := 0
	for range 4 {
		wg.Go(func() {
			for n := range 1 + writers*perWriter {
				if _, err := s.Delete(idFor(n)); err == nil {
					mu.Lock()
					deleted++
					mu.Unlock()
				} else if !errors.Is(err, ErrNotFound) {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if deleted != 1+writers*perWriter || s.Len() != 0 {
		t.Fatalf("deleted %d, Len %d", deleted, s.Len())
	}
	if mustOpen(t, dir, testKey(1)).Len() != 0 {
		t.Fatal("disk not empty")
	}
}

func TestCloseDuringWrites(t *testing.T) {
	s, _ := newStore(t)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 20 {
				_, err := s.Add(testItem(1 + w*20 + i))
				if errors.Is(err, ErrClosed) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	s.Close()
	wg.Wait()
	if _, err := s.List(); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id := NewID()
		if !ValidID(id) {
			t.Fatalf("invalid id %q", id)
		}
		if id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("not a UUIDv4: %q", id)
		}
		if seen[id] {
			t.Fatal("duplicate id")
		}
		seen[id] = true
	}
}

func TestDecode(t *testing.T) {
	valid := fmt.Sprintf(`{"version":1,"items":{%q:{"id":%q,"kind":"video","mime_type":"video/mp4","title":"t","tags":null,"duration_sec":1,"animated":false,"width":1,"height":1,"size_bytes":1,"created_at":"2026-01-01T01:00:00+01:00"}}}`, idFor(1), idFor(1))
	items, err := decode([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	it := items[idFor(1)]
	if it.Tags == nil || it.CreatedAt.Location() != time.UTC || !it.CreatedAt.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("not normalized: %+v", it)
	}
	if items, err := decode([]byte(`{"version":1}`)); err != nil || len(items) != 0 {
		t.Fatalf("no items: %v, %v", items, err)
	}

	bad := map[string]string{
		"not json":       `nope`,
		"trailing data":  `{"version":1,"items":{}} {}`,
		"unknown field":  `{"version":1,"items":{},"extra":1}`,
		"unknown item":   strings.Replace(valid, `"animated"`, `"rating":5,"animated"`, 1),
		"version 0":      `{"items":{}}`,
		"version 2":      `{"version":2,"items":{}}`,
		"key mismatch":   strings.Replace(valid, fmt.Sprintf("%q:{", idFor(1)), fmt.Sprintf("%q:{", idFor(2)), 1),
		"invalid id":     strings.ReplaceAll(valid, idFor(1), "../x"),
		"unknown kind":   strings.Replace(valid, `"video"`, `"audio"`, 1),
		"negative width": strings.Replace(valid, `"width":1`, `"width":-1`, 1),
	}
	for name, in := range bad {
		if _, err := decode([]byte(in)); !errors.Is(err, ErrInvalidData) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLoadIgnoresInputLimits(t *testing.T) {
	// Limits may be tightened later; existing catalogs must stay readable.
	it := testItem(1)
	it.Title = strings.Repeat("x", MaxTitleLen*2)
	it.MimeType = "image/x-legacy"
	plain, err := encode(map[string]Item{it.ID: it})
	if err != nil {
		t.Fatal(err)
	}
	items, err := decode(plain)
	if err != nil || items[it.ID].Title != it.Title {
		t.Fatalf("decode = %v", err)
	}
}
