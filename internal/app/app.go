// Package app: dependensi bersama modul (DB, query sqlc, signer JWT, jam) + helper audit & app_config.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type Deps struct {
	Pool      *pgxpool.Pool
	Q         *db.Queries
	Signer    *authn.Signer
	Now       func() time.Time
	OTPDevLog bool
	cfg       configCache
}

func New(pool *pgxpool.Pool, signer *authn.Signer, now func() time.Time) *Deps {
	return &Deps{Pool: pool, Q: db.New(pool), Signer: signer, Now: now}
}

// Tx menjalankan fn dalam satu transaksi.
func (d *Deps) Tx(ctx context.Context, fn func(q *db.Queries, tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error { return fn(d.Q.WithTx(tx), tx) })
}

// IsNoRows: hasil query :one kosong.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// Audit menulis audit_logs (§13). Gagal menulis audit = gagal aksi (dipanggil di transaksi yang sama).
type AuditEntry struct {
	Action     string
	ObjectType string
	ObjectID   string
	PatientID  *uuid.UUID
	BranchID   *uuid.UUID
	Meta       map[string]any
	// Actor opsional (mis. login: principal belum ada di context).
	ActorType string
	ActorID   *uuid.UUID
}

func Audit(ctx context.Context, q *db.Queries, e AuditEntry) error {
	p := principal.From(ctx)
	m := principal.MetaFrom(ctx)
	actorType, actorID := e.ActorType, e.ActorID
	if actorType == "" {
		actorType = "system"
		if p != nil {
			actorType = p.Type
			id := p.ID
			actorID = &id
		}
	}
	meta := e.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	var objID *string
	if e.ObjectID != "" {
		objID = &e.ObjectID
	}
	return q.InsertAudit(ctx, db.InsertAuditParams{
		ActorType: db.SubjectType(actorType), ActorID: actorID, Action: e.Action, ObjectType: e.ObjectType,
		ObjectID: objID, PatientID: e.PatientID, BranchID: e.BranchID,
		DeviceID: strPtr(m.DeviceID), RequestID: strPtr(m.RequestID), Ip: strPtr(m.IP), Meta: raw,
	})
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Config membaca app_config (cache 30 dtk). Nilai yang menunggu workshop (§18) disimpan di sini.
type configCache struct {
	mu     sync.Mutex
	at     time.Time
	values map[string]json.RawMessage
}

func (d *Deps) Config(ctx context.Context) (map[string]json.RawMessage, error) {
	d.cfg.mu.Lock()
	defer d.cfg.mu.Unlock()
	if d.cfg.values != nil && d.Now().Sub(d.cfg.at) < 30*time.Second {
		return d.cfg.values, nil
	}
	rows, err := d.Q.ListAppConfig(ctx)
	if err != nil {
		return nil, err
	}
	vals := make(map[string]json.RawMessage, len(rows))
	for _, r := range rows {
		vals[r.Key] = r.Value
	}
	d.cfg.values, d.cfg.at = vals, d.Now()
	return vals, nil
}

// ConfigValue mengisi out dari app_config[key]; false bila kunci tidak ada.
func (d *Deps) ConfigValue(ctx context.Context, key string, out any) (bool, error) {
	vals, err := d.Config(ctx)
	if err != nil {
		return false, err
	}
	raw, ok := vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

// ForgetConfig: dipanggil setelah owner mengubah pengaturan.
func (d *Deps) ForgetConfig() {
	d.cfg.mu.Lock()
	d.cfg.values = nil
	d.cfg.mu.Unlock()
}
