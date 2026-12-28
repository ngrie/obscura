package cryptoio

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

func TestCatalogRoundtrip(t *testing.T) {
	dek := testKey(1)
	for _, pt := range [][]byte{nil, []byte(`{"version":1,"items":{}}`), plaintext(200_000, 1)} {
		enc, err := SealCatalog(dek, pt)
		if err != nil {
			t.Fatal(err)
		}
		if string(enc[:4]) != "OBSK" || enc[4] != 0x01 {
			t.Fatalf("bad header %x", enc[:5])
		}
		if len(enc) != catalogHeaderSize+NonceSize+len(pt)+TagSize {
			t.Fatalf("size %d", len(enc))
		}
		got, err := OpenCatalog(dek, enc)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, pt) {
			t.Fatal("mismatch")
		}
	}
}

func TestCatalogFreshNonce(t *testing.T) {
	a, _ := SealCatalog(testKey(1), []byte("x"))
	b, _ := SealCatalog(testKey(1), []byte("x"))
	if bytes.Equal(a, b) {
		t.Fatal("nonce reused")
	}
}

func TestThumbRoundtrip(t *testing.T) {
	dek := testKey(1)
	pt := plaintext(30_000, 2)
	enc, err := SealThumb(dek, testID, pt)
	if err != nil {
		t.Fatal(err)
	}
	if string(enc[:4]) != "OBST" || enc[4] != 0x01 {
		t.Fatalf("bad header %x", enc[:5])
	}
	got, err := OpenThumb(dek, testID, enc)
	if err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("open: %v", err)
	}
	if _, err := OpenThumb(dek, "other-id", enc); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong id: %v", err)
	}
	if _, err := OpenThumb(testKey(2), testID, enc); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong key: %v", err)
	}
	if _, err := SealThumb(dek, "", pt); !errors.Is(err, ErrKey) {
		t.Errorf("empty id: %v", err)
	}
}

// Every flipped bit and every truncation must be detected.
func TestBlobTampering(t *testing.T) {
	dek := testKey(1)
	cat, _ := SealCatalog(dek, []byte(`{"secret":"title"}`))
	thumb, _ := SealThumb(dek, testID, []byte("jpeg bytes"))
	open := map[string]func([]byte) ([]byte, error){
		"catalog": func(b []byte) ([]byte, error) { return OpenCatalog(dek, b) },
		"thumb":   func(b []byte) ([]byte, error) { return OpenThumb(dek, testID, b) },
	}
	for name, enc := range map[string][]byte{"catalog": cat, "thumb": thumb} {
		for i := range enc {
			c := bytes.Clone(enc)
			c[i] ^= 0x80
			if _, err := open[name](c); err == nil {
				t.Errorf("%s: flipped byte %d not detected", name, i)
			}
		}
		for n := range len(enc) {
			if _, err := open[name](enc[:n]); err == nil {
				t.Errorf("%s: truncation to %d not detected", name, n)
			}
		}
	}
	// Catalog and thumbnail blobs must not be interchangeable.
	if _, err := OpenThumb(dek, testID, cat); !errors.Is(err, ErrFormat) {
		t.Errorf("catalog as thumb: %v", err)
	}
	if _, err := OpenCatalog(dek, thumb); !errors.Is(err, ErrFormat) {
		t.Errorf("thumb as catalog: %v", err)
	}
	if _, err := OpenCatalog(make([]byte, 5), cat); !errors.Is(err, ErrKey) {
		t.Errorf("short dek: %v", err)
	}
	if _, err := SealCatalog(make([]byte, 5), nil); !errors.Is(err, ErrKey) {
		t.Errorf("seal short dek: %v", err)
	}
}

// Reference values, computed independently with
//
//	openssl kdf -keylen 32 -kdfopt digest:SHA256 -kdfopt hexkey:0101…01 \
//	  [-kdfopt hexsalt:0202…02] -kdfopt info:<info> HKDF
const (
	katCatalog = "8472fbbfcb9988a5ba173a6ce128fd9bc2b722cb39135381d73855ea19e44053"
	katVenc    = "43c5b567b8eecb0ac37fd6aa6311e3eb05e02aa8ba8ae4da73b488bdf1d678d3"
	katTenc    = "3629ddbee9b636b2057a61333a7da0b3b588f3815bf31e754af1ddaf541605c1"
)

// Key derivation is part of the file format and must never change silently.
func TestKeyDerivationKAT(t *testing.T) {
	dek := testKey(1)
	salt := bytes.Repeat([]byte{2}, SaltSize)

	cat, err := CatalogKey(dek)
	if err != nil {
		t.Fatal(err)
	}
	venc, _ := fileKey(dek, salt, infoVenc, testID)
	tenc, _ := fileKey(dek, salt, infoTenc, testID)
	vencOther, _ := fileKey(dek, salt, infoVenc, "other")

	keys := map[string][]byte{"catalog": cat, "venc": venc, "tenc": tenc, "venc-other": vencOther}
	seen := map[string]string{}
	for name, k := range keys {
		if len(k) != KeySize {
			t.Fatalf("%s: length %d", name, len(k))
		}
		h := hex.EncodeToString(k)
		if prev, ok := seen[h]; ok {
			t.Errorf("%s and %s derive the same key", name, prev)
		}
		seen[h] = name
	}

	want := map[string]string{
		"catalog": katCatalog,
		"venc":    katVenc,
		"tenc":    katTenc,
	}
	for name, w := range want {
		if got := hex.EncodeToString(keys[name]); got != w {
			t.Errorf("%s key = %s, want %s", name, got, w)
		}
	}

	if _, err := fileKey(dek, salt[:5], infoVenc, testID); !errors.Is(err, ErrKey) {
		t.Errorf("short salt: %v", err)
	}
}

func TestNewKeyAndWipe(t *testing.T) {
	a, b := NewKey(), NewKey()
	if len(a) != KeySize || bytes.Equal(a, b) {
		t.Fatal("NewKey not random")
	}
	Wipe(a)
	if !bytes.Equal(a, make([]byte, KeySize)) {
		t.Fatal("Wipe did not clear")
	}
	k := NewKey()
	if _, err := NewAEAD(k); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k, make([]byte, KeySize)) {
		t.Fatal("NewAEAD did not wipe key")
	}
}
