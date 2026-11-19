package jobs

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onelotuspt/api/internal/db"
)

func testCredentials(t *testing.T, tokenURI string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	b, _ := json.Marshal(map[string]string{"project_id": "uji", "client_email": "fcm@uji.iam", "private_key": pemKey, "token_uri": tokenURI})
	return string(b)
}

func TestFCMMessage(t *testing.T) {
	tk := "payment.failed"
	m := fcmMessage(db.MessageOutbox{Recipient: "tok-1", TemplateKey: &tk,
		Variables: json.RawMessage(`{"title":"Pembayaran gagal","body":"INV-1 gagal","deep_link":"onelotus://pasien/paket","data":{"invoice_id":"i1","n":2}}`)})
	if m["token"] != "tok-1" {
		t.Fatalf("token = %v", m["token"])
	}
	n := m["notification"].(map[string]string)
	if n["title"] != "Pembayaran gagal" || n["body"] != "INV-1 gagal" {
		t.Fatalf("notification = %v", n)
	}
	d := m["data"].(map[string]string)
	if d["deep_link"] != "onelotus://pasien/paket" || d["type"] != "payment.failed" || d["invoice_id"] != "i1" || d["n"] != "2" {
		t.Fatalf("data = %v", d)
	}
}

func TestNewFCMSenderRejectsBadCredentials(t *testing.T) {
	if _, err := NewFCMSender("", "", nil); err == nil {
		t.Fatal("kredensial kosong harus ditolak")
	}
	if _, err := NewFCMSender(`{"client_email":"a","private_key":"bukan pem","project_id":"x"}`, "", nil); err == nil {
		t.Fatal("private key rusak harus ditolak")
	}
}

func TestFCMSend(t *testing.T) {
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || r.Form.Get("assertion") == "" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"akses","expires_in":3600}`))
		case strings.HasSuffix(r.URL.Path, "/messages:send"):
			if r.Header.Get("Authorization") != "Bearer akses" {
				w.WriteHeader(401)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &sent)
			msg := sent["message"].(map[string]any)
			if msg["token"] == "mati" {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"name":"projects/uji/messages/123"}`))
		}
	}))
	defer srv.Close()

	f, err := NewFCMSender(testCredentials(t, srv.URL+"/token"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.BaseURL = srv.URL
	ref, err := f.Send(context.Background(), db.MessageOutbox{Recipient: "hidup", Variables: json.RawMessage(`{"title":"Hai","body":"Isi"}`)})
	if err != nil || ref != "projects/uji/messages/123" {
		t.Fatalf("kirim: ref=%q err=%v", ref, err)
	}
	if !strings.Contains(srv.URL, "127.0.0.1") || sent == nil {
		t.Fatal("pesan tidak sampai ke server palsu")
	}
	// Token perangkat mati → tidak dianggap gagal (tidak diulang).
	ref, err = f.Send(context.Background(), db.MessageOutbox{Recipient: "mati", Variables: json.RawMessage(`{"body":"x"}`)})
	if err != nil || ref != "unregistered" {
		t.Fatalf("token mati: ref=%q err=%v", ref, err)
	}
}
