// Package filecrypt: enkripsi lampiran (rontgen, foto, bukti transfer) sebelum masuk object storage.
// AES-256-GCM, nonce acak per file, id lampiran sebagai AAD (ciphertext tidak bisa ditukar ke lampiran lain).
// Format: "OLE1" | nonce 12 byte | ciphertext+tag. Kunci dari FILE_ENCRYPTION_KEY (base64, 32 byte).
package filecrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

var magic = []byte("OLE1")

var ErrCorrupt = errors.New("filecrypt: file rusak atau kunci salah")

type Box struct{ aead cipher.AEAD }

// New: kunci kosong → nil (enkripsi nonaktif; unggahan ditolak, file tidak pernah disimpan polos).
func New(keyB64 string) (*Box, error) {
	keyB64 = strings.TrimSpace(keyB64)
	if keyB64 == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil {
		return nil, fmt.Errorf("FILE_ENCRYPTION_KEY bukan base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("FILE_ENCRYPTION_KEY harus 32 byte (sekarang %d)", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Enabled() bool { return b != nil }

func (b *Box) Seal(plain []byte, aad string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(magic)+len(nonce)+len(plain)+b.aead.Overhead())
	out = append(out, magic...)
	out = append(out, nonce...)
	return b.aead.Seal(out, nonce, plain, []byte(aad)), nil
}

func (b *Box) Open(sealed []byte, aad string) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < len(magic)+n+b.aead.Overhead() || !bytes.Equal(sealed[:len(magic)], magic) {
		return nil, ErrCorrupt
	}
	nonce := sealed[len(magic) : len(magic)+n]
	plain, err := b.aead.Open(nil, nonce, sealed[len(magic)+n:], []byte(aad))
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}
