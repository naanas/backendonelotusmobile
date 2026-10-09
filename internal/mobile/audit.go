package mobile

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
)

// execer = *pgxpool.Pool atau pgx.Tx, agar audit ikut transaksi yang sama.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// actor = siapa yang melakukan perubahan (audit log OW-18).
type actor struct {
	Kind string // staff | patient | system
	ID   string
	Ref  string
}

func staffActor(c *gin.Context) actor {
	return actor{Kind: "staff", ID: currentUser(c).ID, Ref: ref(c)}
}

// audit mencatat perubahan (§6.2: setiap perpindahan status tercatat di audit log).
func audit(ctx context.Context, q execer, a actor, action, entity, entityID string, data any) error {
	if data == nil {
		data = map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `
		INSERT INTO mobile.audit_log (actor_kind, actor_id, action, entity, entity_id, data, request_ref)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, a.Kind, nullIfEmpty(a.ID), action, entity, entityID, string(b), nullIfEmpty(a.Ref))
	return err
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// pgConstraint mengembalikan nama constraint yang dilanggar (unique / exclusion), atau "".
func pgConstraint(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && (pe.Code == "23505" || pe.Code == "23P01") {
		return pe.ConstraintName
	}
	return ""
}
