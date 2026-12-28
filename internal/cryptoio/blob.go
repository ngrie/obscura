package cryptoio

import (
	"fmt"
)

// Single-shot formats for small files:
//
//	catalog.enc: "OBSK" ‖ 0x01 ‖ nonce (12) ‖ ciphertext+tag
//	             key HKDF(DEK, ∅, "obscura/catalog/v1"), AAD = magic ‖ version
//	<id>.tenc:   "OBST" ‖ 0x01 ‖ fileSalt (32) ‖ nonce (12) ‖ ciphertext+tag
//	             key HKDF(DEK, fileSalt, "obscura/tenc/v1" ‖ id),
//	             AAD = magic ‖ version ‖ fileSalt
const (
	catalogMagic = "OBSK"
	thumbMagic   = "OBST"
	blobVersion  = 0x01

	catalogHeaderSize = len(catalogMagic) + 1
	thumbHeaderSize   = len(thumbMagic) + 1 + SaltSize
)

func SealCatalog(dek, plaintext []byte) ([]byte, error) {
	key, err := CatalogKey(dek)
	if err != nil {
		return nil, err
	}
	header := append([]byte(catalogMagic), blobVersion)
	return seal(key, header, plaintext)
}

func OpenCatalog(dek, data []byte) ([]byte, error) {
	header, err := checkHeader(data, catalogMagic, catalogHeaderSize)
	if err != nil {
		return nil, err
	}
	key, err := CatalogKey(dek)
	if err != nil {
		return nil, err
	}
	return open(key, header, data[len(header):])
}

func SealThumb(dek []byte, id string, plaintext []byte) ([]byte, error) {
	salt := randomBytes(SaltSize)
	key, err := fileKey(dek, salt, infoTenc, id)
	if err != nil {
		return nil, err
	}
	header := append(append([]byte(thumbMagic), blobVersion), salt...)
	return seal(key, header, plaintext)
}

func OpenThumb(dek []byte, id string, data []byte) ([]byte, error) {
	header, err := checkHeader(data, thumbMagic, thumbHeaderSize)
	if err != nil {
		return nil, err
	}
	key, err := fileKey(dek, header[len(thumbMagic)+1:], infoTenc, id)
	if err != nil {
		return nil, err
	}
	return open(key, header, data[len(header):])
}

func checkHeader(data []byte, magic string, headerSize int) ([]byte, error) {
	if len(data) < headerSize+NonceSize+TagSize {
		return nil, fmt.Errorf("%w: too short", ErrFormat)
	}
	if string(data[:len(magic)]) != magic {
		return nil, fmt.Errorf("%w: bad magic", ErrFormat)
	}
	if v := data[len(magic)]; v != blobVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrFormat, v)
	}
	return data[:headerSize:headerSize], nil
}

func seal(key, header, plaintext []byte) ([]byte, error) {
	aead, err := NewAEAD(key)
	if err != nil {
		return nil, err
	}
	nonce := randomBytes(NonceSize)
	out := make([]byte, 0, len(header)+NonceSize+len(plaintext)+TagSize)
	out = append(out, header...)
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plaintext, header), nil
}

func open(key, header, rest []byte) ([]byte, error) {
	aead, err := NewAEAD(key)
	if err != nil {
		return nil, err
	}
	pt, err := aead.Open(nil, rest[:NonceSize], rest[NonceSize:], header)
	if err != nil {
		return nil, ErrAuth
	}
	return pt, nil
}
