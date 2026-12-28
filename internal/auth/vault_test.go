package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Minimal Argon2id parameters to keep tests fast.
var testParams = Params{Time: 1, Memory: 64, Threads: 1}

func TestDefaultParamsMatchPlan(t *testing.T) {
	want := Params{Time: 3, Memory: 64 * 1024, Threads: 4}
	if DefaultParams != want {
		t.Fatalf("DefaultParams = %+v, want %+v", DefaultParams, want)
	}
	if err := DefaultParams.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestKeyFileRoundtrip(t *testing.T) {
	kf, dek, err := NewKeyFile([]byte("correct horse"), testParams)
	if err != nil {
		t.Fatal(err)
	}
	if len(dek) != 32 || len(kf.Salt) != 16 {
		t.Fatalf("dek %d, salt %d", len(dek), len(kf.Salt))
	}
	got, err := kf.Unwrap([]byte("correct horse"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, dek) {
		t.Fatal("DEK mismatch")
	}
	if _, err := kf.Unwrap([]byte("wrong")); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := kf.Unwrap(nil); !errors.Is(err, ErrEmptyPassword) {
		t.Errorf("empty password: %v", err)
	}
}

func TestNewKeyFileErrors(t *testing.T) {
	if _, _, err := NewKeyFile(nil, testParams); !errors.Is(err, ErrEmptyPassword) {
		t.Errorf("empty: %v", err)
	}
	if _, _, err := NewKeyFile([]byte("pw"), Params{}); !errors.Is(err, ErrInvalidKeyFile) {
		t.Errorf("zero params: %v", err)
	}
	if _, err := Wrap(make([]byte, 16), []byte("pw"), testParams); err == nil {
		t.Error("short DEK accepted")
	}
}

func TestDifferentSetupsDiffer(t *testing.T) {
	a, dekA, _ := NewKeyFile([]byte("pw"), testParams)
	b, dekB, _ := NewKeyFile([]byte("pw"), testParams)
	if bytes.Equal(dekA, dekB) || bytes.Equal(a.Salt, b.Salt) || bytes.Equal(a.Nonce, b.Nonce) {
		t.Fatal("DEK, salt or nonce reused")
	}
}

func TestChangePassword(t *testing.T) {
	kf, dek, _ := NewKeyFile([]byte("old"), testParams)
	if _, err := kf.ChangePassword([]byte("bad"), []byte("new"), testParams); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong old password: %v", err)
	}
	if _, err := kf.ChangePassword([]byte("old"), nil, testParams); !errors.Is(err, ErrEmptyPassword) {
		t.Fatalf("empty new password: %v", err)
	}
	nkf, err := kf.ChangePassword([]byte("old"), []byte("new"), testParams)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(nkf.Salt, kf.Salt) {
		t.Error("salt not renewed")
	}
	if _, err := nkf.Unwrap([]byte("old")); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("old password still valid: %v", err)
	}
	got, err := nkf.Unwrap([]byte("new"))
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("DEK changed or unwrap failed: %v", err)
	}
}

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), KeyFileName)
	if _, err := LoadKeyFile(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	kf, dek, _ := NewKeyFile([]byte("pw"), testParams)
	if err := kf.Save(path); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("perm = %v", st.Mode().Perm())
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("tmp file left behind")
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, dek) {
		t.Fatal("DEK stored in clear")
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"version", "kdf", "time", "memory", "threads", "salt", "nonce", "wrapped_dek"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("field %q missing in auth.json", k)
		}
	}
	loaded, err := LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := loaded.Unwrap([]byte("pw"))
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("unwrap after load: %v", err)
	}
}

// Tampering with auth.json must yield an error, never a different DEK.
func TestKeyFileTampering(t *testing.T) {
	kf, _, _ := NewKeyFile([]byte("pw"), testParams)
	mutate := func(f func(k *KeyFile)) *KeyFile {
		c := *kf
		c.Salt = bytes.Clone(kf.Salt)
		c.Nonce = bytes.Clone(kf.Nonce)
		c.WrappedDEK = bytes.Clone(kf.WrappedDEK)
		f(&c)
		return &c
	}
	cases := []struct {
		name string
		kf   *KeyFile
		want error
	}{
		{"salt", mutate(func(k *KeyFile) { k.Salt[0] ^= 1 }), ErrWrongPassword},
		{"nonce", mutate(func(k *KeyFile) { k.Nonce[0] ^= 1 }), ErrWrongPassword},
		{"wrapped", mutate(func(k *KeyFile) { k.WrappedDEK[0] ^= 1 }), ErrWrongPassword},
		{"tag", mutate(func(k *KeyFile) { k.WrappedDEK[len(k.WrappedDEK)-1] ^= 1 }), ErrWrongPassword},
		{"time", mutate(func(k *KeyFile) { k.Time = 2 }), ErrWrongPassword},
		{"version", mutate(func(k *KeyFile) { k.Version = 2 }), ErrInvalidKeyFile},
		{"kdf", mutate(func(k *KeyFile) { k.KDF = "scrypt" }), ErrInvalidKeyFile},
		{"short salt", mutate(func(k *KeyFile) { k.Salt = k.Salt[:8] }), ErrInvalidKeyFile},
		{"short nonce", mutate(func(k *KeyFile) { k.Nonce = k.Nonce[:8] }), ErrInvalidKeyFile},
		{"short wrapped", mutate(func(k *KeyFile) { k.WrappedDEK = k.WrappedDEK[:20] }), ErrInvalidKeyFile},
		{"huge memory", mutate(func(k *KeyFile) { k.Memory = 1 << 31 }), ErrInvalidKeyFile},
		{"huge time", mutate(func(k *KeyFile) { k.Time = 1000 }), ErrInvalidKeyFile},
		{"zero threads", mutate(func(k *KeyFile) { k.Threads = 0 }), ErrInvalidKeyFile},
		{"too many threads", mutate(func(k *KeyFile) { k.Threads = 255 }), ErrInvalidKeyFile},
		{"memory below threads", mutate(func(k *KeyFile) { k.Threads = 16 }), ErrInvalidKeyFile},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.kf.Unwrap([]byte("pw")); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseKeyFileInvalid(t *testing.T) {
	for _, in := range []string{"", "{", "[]", `{"version":1}`, `{"version":1,"kdf":"argon2id","salt":"!!"}`} {
		if _, err := ParseKeyFile([]byte(in)); !errors.Is(err, ErrInvalidKeyFile) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func FuzzParseKeyFile(f *testing.F) {
	kf, _, _ := NewKeyFile([]byte("pw"), testParams)
	valid, _ := json.Marshal(kf)
	f.Add(valid)
	f.Add([]byte(`{"version":1,"kdf":"argon2id","time":4294967295,"memory":4294967295,"threads":255}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		k, err := ParseKeyFile(data)
		if err != nil {
			return
		}
		if k.Memory > maxMemory || k.Time > maxTime || k.Threads > maxThreads {
			t.Fatalf("accepted excessive params: %+v", k.Params)
		}
	})
}
