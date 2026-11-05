package filecrypt

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func newBox(t *testing.T) *Box {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	b, err := New(base64.StdEncoding.EncodeToString(k))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpen(t *testing.T) {
	b := newBox(t)
	plain := []byte("\xff\xd8\xff rontgen")
	sealed, err := b.Seal(plain, "id-1")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plain) {
		t.Fatal("ciphertext memuat isi asli")
	}
	got, err := b.Open(sealed, "id-1")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("open: %v %q", err, got)
	}
	if _, err := b.Open(sealed, "id-2"); err != ErrCorrupt {
		t.Fatalf("aad lain harus gagal, dapat %v", err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := b.Open(sealed, "id-1"); err != ErrCorrupt {
		t.Fatalf("ciphertext diubah harus gagal, dapat %v", err)
	}
	if _, err := newBox(t).Open(sealed, "id-1"); err != ErrCorrupt {
		t.Fatal("kunci lain harus gagal")
	}
}

func TestNew(t *testing.T) {
	if b, err := New(""); b != nil || err != nil || b.Enabled() {
		t.Fatal("kunci kosong → nonaktif tanpa error")
	}
	if _, err := New(base64.StdEncoding.EncodeToString([]byte("pendek"))); err == nil {
		t.Fatal("kunci bukan 32 byte harus ditolak")
	}
}
