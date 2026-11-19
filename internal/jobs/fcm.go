package jobs

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/onelotuspt/api/internal/db"
)

// FCMSender: push lewat Firebase Cloud Messaging HTTP v1 (PUSH_PROVIDER=fcm).
// Kredensial: isi file service account Firebase di FCM_CREDENTIALS_JSON (rahasia, simpan di env hosting).
// Pesan outbox kanal push: recipient = token FCM perangkat, variables = {title, body, deep_link, data}
// (lihat notify.queuePush). Token yang sudah tidak berlaku dihapus dari sesi agar tidak dicoba lagi.
type FCMSender struct {
	ProjectID   string
	clientEmail string
	tokenURI    string
	key         *rsa.PrivateKey
	Client      *http.Client
	Q           *db.Queries
	// BaseURL: kosong = https://fcm.googleapis.com (diganti di tes).
	BaseURL string

	mu     sync.Mutex
	access string
	until  time.Time
}

// NewFCMSender membaca JSON service account. projectID kosong → diambil dari JSON.
func NewFCMSender(credentialsJSON, projectID string, q *db.Queries) (*FCMSender, error) {
	var sa struct {
		ProjectID   string `json:"project_id"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
		TokenURI    string `json:"token_uri"`
	}
	if err := json.Unmarshal([]byte(credentialsJSON), &sa); err != nil {
		return nil, fmt.Errorf("FCM_CREDENTIALS_JSON bukan JSON service account: %w", err)
	}
	if sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("FCM_CREDENTIALS_JSON tanpa client_email/private_key")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(sa.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("private_key service account tidak valid: %w", err)
	}
	if projectID == "" {
		projectID = sa.ProjectID
	}
	if projectID == "" {
		return nil, errors.New("project_id Firebase kosong (isi FCM_PROJECT_ID)")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &FCMSender{ProjectID: projectID, clientEmail: sa.ClientEmail, tokenURI: sa.TokenURI, key: key,
		Client: &http.Client{Timeout: 15 * time.Second}, Q: q}, nil
}

func (f *FCMSender) Channel() db.Channel { return db.ChannelPush }

// accessToken: OAuth2 bearer dari service account (JWT RS256 → token endpoint Google), disimpan ±55 menit.
func (f *FCMSender) accessToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.access != "" && time.Now().Before(f.until) {
		return f.access, nil
	}
	now := time.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":   f.clientEmail,
		"scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud":   f.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	}).SignedString(f.key)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := f.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token Google ditolak (%d): %s", res.StatusCode, raw)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || tok.AccessToken == "" {
		return "", fmt.Errorf("respons token Google tidak dikenal: %s", raw)
	}
	f.access = tok.AccessToken
	f.until = now.Add(time.Duration(max(tok.ExpiresIn, 600)-300) * time.Second)
	return f.access, nil
}

// fcmMessage: isi pesan FCM dari variabel outbox push.
func fcmMessage(m db.MessageOutbox) map[string]any {
	var v struct {
		Title    string          `json:"title"`
		Body     string          `json:"body"`
		DeepLink string          `json:"deep_link"`
		Data     json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(m.Variables, &v)
	if v.Body == "" {
		v.Body = deref(m.Body)
	}
	if v.Title == "" {
		v.Title = "One Lotus"
	}
	// FCM data hanya menerima nilai string.
	data := map[string]string{"type": deref(m.TemplateKey), "deep_link": v.DeepLink}
	var extra map[string]any
	if json.Unmarshal(v.Data, &extra) == nil {
		for k, x := range extra {
			if s, ok := x.(string); ok {
				data[k] = s
			} else if b, err := json.Marshal(x); err == nil {
				data[k] = string(b)
			}
		}
	}
	return map[string]any{
		"token":        m.Recipient,
		"notification": map[string]string{"title": v.Title, "body": v.Body},
		"data":         data,
		"android": map[string]any{
			"priority":     "high",
			"notification": map[string]any{"channel_id": "onelotus_default"},
		},
		"apns": map[string]any{"payload": map[string]any{"aps": map[string]any{"sound": "default"}}},
	}
}

func (f *FCMSender) Send(ctx context.Context, m db.MessageOutbox) (string, error) {
	token, err := f.accessToken(ctx)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]any{"message": fcmMessage(m)})
	base := f.BaseURL
	if base == "" {
		base = "https://fcm.googleapis.com"
	}
	endpoint := base + "/v1/projects/" + url.PathEscape(f.ProjectID) + "/messages:send"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := f.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode == http.StatusOK {
		var ok struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &ok)
		slog.Info("push FCM terkirim", "type", deref(m.TemplateKey), "to", mask(m.Recipient))
		return ok.Name, nil
	}
	if res.StatusCode == http.StatusUnauthorized {
		f.mu.Lock()
		f.access = "" // paksa ambil token baru di percobaan berikutnya
		f.mu.Unlock()
	}
	// Token perangkat sudah tidak berlaku (aplikasi dihapus / token diganti): jangan diulang, hapus dari sesi.
	if res.StatusCode == http.StatusNotFound || bytes.Contains(raw, []byte("UNREGISTERED")) ||
		(res.StatusCode == http.StatusBadRequest && bytes.Contains(raw, []byte("registration token"))) {
		if f.Q != nil {
			_ = f.Q.ClearPushToken(ctx, m.Recipient)
		}
		slog.Warn("token FCM tidak berlaku, dihapus", "to", mask(m.Recipient))
		return "unregistered", nil
	}
	return "", fmt.Errorf("FCM menolak (%d): %s", res.StatusCode, raw)
}
