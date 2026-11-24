// Package storage: klien Supabase Storage (§12) — signed URL unggah (10 menit) & unduh (5 menit), cek objek.
// Semua bucket privat; hanya server (service_role) yang membuat URL.
package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onelotuspt/api/internal/platform/apperr"
)

type Client struct {
	base, key string
	http      *http.Client
}

func New(baseURL, serviceKey string) *Client {
	return &Client{base: strings.TrimRight(baseURL, "/") + "/storage/v1", key: serviceKey, http: &http.Client{Timeout: 60 * time.Second}}
}

var ErrDisabled = apperr.New(http.StatusServiceUnavailable, "storage_unavailable", "Penyimpanan file belum dikonfigurasi.")

func (c *Client) Enabled() bool { return c != nil && c.key != "" }

func escape(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) (*http.Response, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("apikey", c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && method != http.MethodHead {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return res, fmt.Errorf("storage %s %s: %d %s", method, path, res.StatusCode, b)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return res, err
		}
	}
	return res, nil
}

// SignUpload: URL PUT sekali pakai untuk bucket/objek (berlaku ±2 jam di Supabase; aplikasi memakai 10 menit).
func (c *Client) SignUpload(ctx context.Context, bucket, object string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/object/upload/sign/"+bucket+"/"+escape(object), map[string]any{}, &out); err != nil {
		return "", err
	}
	return c.base + out.URL, nil
}

// SignDownload: URL GET bertanda tangan.
func (c *Client) SignDownload(ctx context.Context, bucket, object string, ttl time.Duration) (string, error) {
	var out struct {
		SignedURL string `json:"signedURL"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/object/sign/"+bucket+"/"+escape(object), map[string]any{"expiresIn": int(ttl.Seconds())}, &out); err != nil {
		return "", err
	}
	return c.base + out.SignedURL, nil
}

// Stat: ukuran objek; exists=false bila belum diunggah.
func (c *Client) Stat(ctx context.Context, bucket, object string) (size int64, exists bool, err error) {
	res, err := c.do(ctx, http.MethodHead, "/object/"+bucket+"/"+escape(object), nil, nil)
	if err != nil {
		return 0, false, err
	}
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusBadRequest {
		return 0, false, nil
	}
	if res.StatusCode >= 300 {
		return 0, false, fmt.Errorf("storage HEAD %s/%s: %d", bucket, object, res.StatusCode)
	}
	return res.ContentLength, true, nil
}

// Upload: simpan objek dari server (struk PDF, ekspor). Menimpa bila sudah ada.
func (c *Client) Upload(ctx context.Context, bucket, object, contentType string, data []byte) error {
	if !c.Enabled() {
		return ErrDisabled
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/object/"+bucket+"/"+escape(object), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("apikey", c.key)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-upsert", "true")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("storage upload %s/%s: %d %s", bucket, object, res.StatusCode, b)
	}
	return nil
}

// Download: isi objek (dibaca server; lampiran terenkripsi didekripsi sebelum dikirim ke aplikasi).
func (c *Client) Download(ctx context.Context, bucket, object string, max int64) ([]byte, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/object/"+bucket+"/"+escape(object), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("apikey", c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return nil, fmt.Errorf("storage download %s/%s: %d %s", bucket, object, res.StatusCode, b)
	}
	return io.ReadAll(io.LimitReader(res.Body, max))
}

// Delete: hapus objek (abaikan bila memang tidak ada).
func (c *Client) Delete(ctx context.Context, bucket, object string) error {
	_, err := c.do(ctx, http.MethodDelete, "/object/"+bucket, map[string]any{"prefixes": []string{object}}, nil)
	return err
}
