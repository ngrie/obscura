// Package cryptoio implements Obscura's on-disk encryption formats: the
// chunked, seekable .venc format for media, single-shot blobs for the catalog
// and thumbnails, and the HKDF key hierarchy below the DEK.
package cryptoio

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

const (
	KeySize   = 32
	SaltSize  = 32
	NonceSize = 12
	TagSize   = 16
)

// HKDF info prefixes. The DEK is never used directly; every purpose gets its
// own derived key.
const (
	infoCatalog = "obscura/catalog/v1"
	infoVenc    = "obscura/venc/v1"
	infoTenc    = "obscura/tenc/v1"
)

var (
	// ErrAuth covers wrong keys as well as tampered, swapped or truncated data.
	ErrAuth   = errors.New("cryptoio: authentication failed")
	ErrFormat = errors.New("cryptoio: invalid format")
	ErrKey    = errors.New("cryptoio: invalid key")
)

func NewKey() []byte {
	k := make([]byte, KeySize)
	_, _ = rand.Read(k) // never fails since Go 1.24
	return k
}

// Wipe zeroes b. This is best effort: Go does not guarantee that no other
// copies of the data exist in memory.
func Wipe(b []byte) {
	clear(b)
}

func CatalogKey(dek []byte) ([]byte, error) {
	return derive(dek, nil, infoCatalog)
}

// fileKey binds a key to one file (via its random salt) and to its item ID,
// so swapping two files on disk causes an authentication failure.
func fileKey(root, salt []byte, prefix, id string) ([]byte, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: empty id", ErrKey)
	}
	if len(salt) != SaltSize {
		return nil, fmt.Errorf("%w: salt length %d", ErrKey, len(salt))
	}
	return derive(root, salt, prefix+id)
}

func derive(root, salt []byte, info string) ([]byte, error) {
	if len(root) != KeySize {
		return nil, fmt.Errorf("%w: root key length %d", ErrKey, len(root))
	}
	return hkdf.Key(sha256.New, root, salt, info, KeySize)
}

// NewAEAD returns AES-256-GCM and wipes key afterwards; the cipher keeps its
// own expanded copy.
func NewAEAD(key []byte) (cipher.AEAD, error) {
	defer Wipe(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}
