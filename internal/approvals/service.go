// Package approvals: antrean persetujuan owner (OW-06): reset password, cuti; jenis keuangan menyusul (fase 2).
package approvals

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/staff"
)

// Handler: efek keputusan untuk jenis approval dari modul lain (diskon, refund, …). Dipanggil dalam transaksi.
type Handler func(ctx context.Context, q *db.Queries, a db.Approval, approve bool) error

type Service struct {
	d        *app.Deps
	staff    *staff.Service
	handlers map[db.ApprovalType]Handler
}

func New(d *app.Deps, st *staff.Service) *Service {
	return &Service{d: d, staff: st, handlers: map[db.ApprovalType]Handler{
		// Selisih kas cukup dicatat keputusannya (tidak mengubah data kas).
		db.ApprovalTypeCashDifference: func(context.Context, *db.Queries, db.Approval, bool) error { return nil },
	}}
}

// Handle mendaftarkan efek keputusan untuk satu jenis approval.
func (s *Service) Handle(t db.ApprovalType, h Handler) { s.handlers[t] = h }

type ListInput struct {
	Status, Type *string
	Cursor       *string
	Limit        *int
}

func (s *Service) List(ctx context.Context, in ListInput) ([]db.ListApprovalsRow, page.Info, error) {
	p := principal.From(ctx)
	c, err := page.Decode(in.Cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	params := db.ListApprovalsParams{BranchID: &p.BranchID, BeforeAt: c.At, BeforeID: c.ID, Lim: int32(page.Limit(in.Limit) + 1)}
	if in.Status != nil && *in.Status != "" {
		st := db.ApprovalStatus(*in.Status)
		if !st.Valid() {
			return nil, page.Info{}, apperr.Field("status", "Status tidak dikenal.")
		}
		params.Status = db.NullApprovalStatus{ApprovalStatus: st, Valid: true}
	}
	if in.Type != nil && *in.Type != "" {
		t := db.ApprovalType(*in.Type)
		if !t.Valid() {
			return nil, page.Info{}, apperr.Field("type", "Jenis tidak dikenal.")
		}
		params.Type = db.NullApprovalType{ApprovalType: t, Valid: true}
	}
	rows, err := s.d.Q.ListApprovals(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	rows, info := page.Trim(rows, page.Limit(in.Limit), func(r db.ListApprovalsRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
	return rows, info, nil
}

type Result struct {
	Approval          db.Approval
	RequesterName     *string
	TemporaryPassword *string
}

// Decide memutuskan approval (tidak bisa dibatalkan; koreksi lewat transaksi baru).
func (s *Service) Decide(ctx context.Context, id uuid.UUID, approve bool, reason string) (*Result, error) {
	p := principal.From(ctx)
	reason = strings.TrimSpace(reason)
	if !approve && reason == "" {
		return nil, apperr.Field("reason", "Tulis alasan penolakan.")
	}
	var out Result
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		a, err := q.GetApprovalForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Permintaan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if a.Status != db.ApprovalStatusPending {
			return apperr.Conflict("conflict", "Permintaan ini sudah diputuskan.")
		}
		status := db.ApprovalStatusRejected
		if approve {
			status = db.ApprovalStatusApproved
		}
		var reasonPtr *string
		if reason != "" {
			reasonPtr = &reason
		}
		switch a.Type {
		case db.ApprovalTypePasswordReset:
			if approve {
				pw, err := s.staff.ResetPassword(ctx, q, a.SubjectID)
				if err != nil {
					return err
				}
				out.TemporaryPassword = &pw
			}
		case db.ApprovalTypeLeave:
			if err := s.decideLeave(ctx, q, a, approve); err != nil {
				return err
			}
		default:
			h := s.handlers[a.Type]
			if h == nil {
				return apperr.ErrNotImpl
			}
			if err := h(ctx, q, a, approve); err != nil {
				return err
			}
		}
		decided, err := q.DecideApproval(ctx, db.DecideApprovalParams{ID: id, Status: status, DecidedBy: &p.ID, Reason: reasonPtr})
		if err != nil {
			return err
		}
		out.Approval = decided
		if a.RequestedBy != nil {
			name, _ := q.StaffName(ctx, *a.RequestedBy)
			out.RequesterName = &name
			if a.Type != db.ApprovalTypePasswordReset && a.Type != db.ApprovalTypeLeave { // cuti: leave.decided
				verdict := "ditolak"
				if approve {
					verdict = "disetujui"
				}
				if err := notify.Staff(ctx, q, []uuid.UUID{*a.RequestedBy}, notify.Message{Type: "approval.decided",
					Title: "Permintaan " + verdict, Body: "Permintaanmu " + verdict + " owner.",
					Data: map[string]any{"approval_id": id, "type": a.Type}}); err != nil {
					return err
				}
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "approve", false: "reject"}[approve],
			ObjectType: "approval", ObjectID: id.String(), BranchID: a.BranchID, Meta: map[string]any{"type": a.Type, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) decideLeave(ctx context.Context, q *db.Queries, a db.Approval, approve bool) error {
	lv, err := q.GetLeave(ctx, a.SubjectID)
	if err != nil {
		return err
	}
	if lv.Status != db.LeaveStatusPending {
		return apperr.Conflict("conflict", "Cuti ini sudah tidak menunggu keputusan.")
	}
	status := db.LeaveStatusRejected
	if approve {
		status = db.LeaveStatusApproved
	}
	if _, err := q.SetLeaveStatus(ctx, db.SetLeaveStatusParams{ID: lv.ID, Status: status}); err != nil {
		return err
	}
	title, body := "Cuti ditolak", "Pengajuan cutimu ditolak."
	if approve {
		title, body = "Cuti disetujui", "Pengajuan cutimu disetujui."
		affected, err := q.MarkSessionsNeedsAction(ctx, db.MarkSessionsNeedsActionParams{TherapistID: &lv.StaffID, StartsAt: lv.StartsAt, EndsAt: lv.EndsAt})
		if err != nil {
			return err
		}
		// Kasir cabang terkait perlu memindah sesi (KS-08).
		branches := map[uuid.UUID]int{}
		for _, r := range affected {
			branches[r.BranchID]++
		}
		for b, n := range branches {
			bb := b
			cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &bb})
			if err != nil {
				return err
			}
			if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "session.changed", Title: "Sesi perlu dipindah",
				Body: strconv.Itoa(n) + " sesi terdampak cuti terapis.", DeepLink: "onelotus://sessions/bulk-reassign",
				Data: map[string]any{"leave_id": lv.ID}}); err != nil {
				return err
			}
		}
	}
	return notify.Staff(ctx, q, []uuid.UUID{lv.StaffID}, notify.Message{Type: "leave.decided", Title: title, Body: body,
		Data: map[string]any{"leave_id": lv.ID}})
}
