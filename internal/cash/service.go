// Package cash: kas tunai terapis home visit (TR-11/KS-16) dan tutup kas harian (KS-17).
package cash

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

var jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Service) today() time.Time { return dateOnly(s.d.Now().In(jakarta)) }

// Carried: kas tunai home visit milik terapis per hari + status serah terimanya.
type Carried struct {
	Date         time.Time
	Total        int64
	Status       db.HandoverStatus
	HandoverID   *uuid.UUID
	Transactions []db.TherapistCashPaymentsRow
}

func (s *Service) Mine(ctx context.Context) ([]Carried, error) {
	p := principal.From(ctx)
	if !p.HasRole(principal.Therapist) {
		return nil, apperr.Forbidden("")
	}
	pays, err := s.d.Q.TherapistCashPayments(ctx, db.TherapistCashPaymentsParams{TherapistID: &p.ID})
	if err != nil {
		return nil, err
	}
	hos, err := s.d.Q.HandoversOfTherapist(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	inHandover := map[uuid.UUID]db.CashHandover{}
	for _, h := range hos {
		for _, id := range h.PaymentIds {
			inHandover[id] = h
		}
	}
	byDay := map[time.Time]*Carried{}
	var order []time.Time
	for _, y := range pays {
		d := dateOnly(y.BusinessDate)
		c := byDay[d]
		if c == nil {
			c = &Carried{Date: d, Status: db.HandoverStatusCarried}
			byDay[d] = c
			order = append(order, d)
		}
		c.Transactions = append(c.Transactions, y)
		c.Total += y.Amount
		if h, ok := inHandover[y.ID]; ok {
			c.Status, c.HandoverID = h.Status, &h.ID
		}
	}
	out := make([]Carried, 0, len(order))
	for _, d := range order {
		out = append(out, *byDay[d])
	}
	return out, nil
}

// Handover: terapis menyerahkan kas tunai satu hari ke kasir tertentu.
func (s *Service) Handover(ctx context.Context, businessDate time.Time, cashierID uuid.UUID) (db.CashHandover, error) {
	p := principal.From(ctx)
	var out db.CashHandover
	if !p.HasRole(principal.Therapist) {
		return out, apperr.Forbidden("")
	}
	bd := dateOnly(businessDate)
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.LockKey(ctx, "handover:"+p.ID.String()+":"+bd.Format("2006-01-02")); err != nil {
			return err
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &p.BranchID})
		if err != nil {
			return err
		}
		valid := false
		for _, c := range cashiers {
			valid = valid || c == cashierID
		}
		if !valid {
			return apperr.Field("cashier_id", "Pilih kasir di cabang ini.")
		}
		pays, err := q.TherapistCashPayments(ctx, db.TherapistCashPaymentsParams{TherapistID: &p.ID, BusinessDate: &bd})
		if err != nil {
			return err
		}
		hos, err := q.HandoversOfTherapist(ctx, p.ID)
		if err != nil {
			return err
		}
		done := map[uuid.UUID]bool{}
		for _, h := range hos {
			for _, id := range h.PaymentIds {
				done[id] = true
			}
		}
		var ids []uuid.UUID
		var total int64
		for _, y := range pays {
			if !done[y.ID] {
				ids = append(ids, y.ID)
				total += y.Amount
			}
		}
		if len(ids) == 0 {
			return apperr.Conflict("conflict", "Tidak ada kas tunai yang belum diserahkan untuk tanggal ini.")
		}
		if out, err = q.CreateHandover(ctx, db.CreateHandoverParams{TherapistID: p.ID, BranchID: p.BranchID, BusinessDate: bd,
			AmountExpected: total, PaymentIds: ids, CashierID: &cashierID}); err != nil {
			return err
		}
		name, _ := q.StaffName(ctx, p.ID)
		if err := notify.Staff(ctx, q, []uuid.UUID{cashierID}, notify.Message{Type: "cash.handover_pending", Title: "Serah terima kas",
			Body: fmt.Sprintf("%s menyerahkan kas Rp%d.", name, total), DeepLink: "onelotus://cash-handovers/" + out.ID.String(),
			Data: map[string]any{"handover_id": out.ID}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "handover", ObjectType: "cash_handover", ObjectID: out.ID.String(),
			BranchID: &p.BranchID, Meta: map[string]any{"amount": total}})
	})
	return out, err
}

func (s *Service) Handovers(ctx context.Context, status *string, date *time.Time) ([]db.ListHandoversRow, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CashRead) {
		return nil, apperr.Forbidden("")
	}
	var d *time.Time
	if date != nil {
		x := dateOnly(*date)
		d = &x
	}
	return s.d.Q.ListHandovers(ctx, db.ListHandoversParams{BranchID: p.BranchID, Status: status, BusinessDate: d})
}

// Receive: kasir menerima kas; selisih wajib catatan + notifikasi owner (cash.difference).
func (s *Service) Receive(ctx context.Context, id uuid.UUID, received int64, note *string) (db.CashHandover, error) {
	p := principal.From(ctx)
	var out db.CashHandover
	if !p.Can(principal.CashClose) {
		return out, apperr.Forbidden("")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		h, err := q.GetHandoverForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && !p.InBranch(h.BranchID)) {
			return apperr.NotFound("Serah terima tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if h.Status != db.HandoverStatusHandedOver {
			return apperr.Conflict("invalid_transition", "Kas ini sudah diterima.")
		}
		status := db.HandoverStatusReceived
		if received != h.AmountExpected {
			if note == nil || strings.TrimSpace(*note) == "" {
				return apperr.Field("note", "Ada selisih. Tulis catatannya.")
			}
			status = db.HandoverStatusReceivedWithDiff
		}
		if out, err = q.ReceiveHandover(ctx, db.ReceiveHandoverParams{ID: id, AmountReceived: &received, Status: status, Note: note, CashierID: &p.ID}); err != nil {
			return err
		}
		if status == db.HandoverStatusReceivedWithDiff {
			owners, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleOwner, BranchID: &h.BranchID})
			if err != nil {
				return err
			}
			if err := notify.Staff(ctx, q, owners, notify.Message{Type: "cash.difference", Title: "Selisih kas terapis",
				Body: fmt.Sprintf("Seharusnya Rp%d, diterima Rp%d.", h.AmountExpected, received),
				Data: map[string]any{"handover_id": id}}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "receive_cash", ObjectType: "cash_handover", ObjectID: id.String(),
			BranchID: &h.BranchID, Meta: map[string]any{"expected": h.AmountExpected, "received": received, "note": note}})
	})
	return out, err
}

// ---- tutup kas ----

type Preview struct {
	BusinessDate time.Time
	Expected     map[string]int64
	Therapist    []db.ListHandoversRow
	OpenGateway  []db.Payment
	CanClose     bool
	Blocking     *string
}

func (s *Service) preview(ctx context.Context, q *db.Queries, branch uuid.UUID, bd time.Time) (*Preview, error) {
	out := &Preview{BusinessDate: bd, Expected: map[string]int64{"cash": 0, "qris": 0, "va": 0, "transfer_manual": 0, "ewallet": 0,
		"payment_link": 0, "package": 0, "points": 0}}
	rows, err := q.DayPaymentsByMethod(ctx, db.DayPaymentsByMethodParams{BranchID: branch, BusinessDate: bd})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out.Expected[r.Method] = r.Total
	}
	refunds, err := q.DayRefundsCash(ctx, db.DayRefundsCashParams{BranchID: branch, BusinessDate: bd})
	if err != nil {
		return nil, err
	}
	handed, err := q.DayReceivedHandovers(ctx, db.DayReceivedHandoversParams{BranchID: branch, BusinessDate: bd})
	if err != nil {
		return nil, err
	}
	// Uang tunai di laci = tunai klinik + kas terapis yang diterima − refund tunai.
	out.Expected["cash"] += handed - refunds
	out.Expected["cash_refunds"] = refunds
	out.Expected["therapist_cash_received"] = handed
	if out.Therapist, err = q.ListHandovers(ctx, db.ListHandoversParams{BranchID: branch, BusinessDate: &bd}); err != nil {
		return nil, err
	}
	if out.OpenGateway, err = q.DayOpenGatewayPayments(ctx, db.DayOpenGatewayPaymentsParams{BranchID: branch, BusinessDate: bd}); err != nil {
		return nil, err
	}
	closed, err := q.CashClosingExists(ctx, db.CashClosingExistsParams{BranchID: branch, BusinessDate: bd})
	if err != nil {
		return nil, err
	}
	out.CanClose = true
	switch {
	case closed:
		out.CanClose, out.Blocking = false, ptr("Kas tanggal ini sudah ditutup.")
	case len(out.OpenGateway) > 0:
		out.CanClose, out.Blocking = false, ptr("Masih ada pembayaran QRIS/VA yang menunggu.")
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func (s *Service) Preview(ctx context.Context, date *time.Time, branch *uuid.UUID) (*Preview, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CashRead) {
		return nil, apperr.Forbidden("")
	}
	b := p.BranchID
	if branch != nil {
		if !p.InBranch(*branch) {
			return nil, apperr.Forbidden("")
		}
		b = *branch
	}
	bd := s.today()
	if date != nil {
		bd = dateOnly(*date)
	}
	return s.preview(ctx, s.d.Q, b, bd)
}

func (s *Service) Close(ctx context.Context, date time.Time, counted int64, note *string) (db.CashClosing, error) {
	p := principal.From(ctx)
	var out db.CashClosing
	if !p.Can(principal.CashClose) {
		return out, apperr.Forbidden("Tutup kas dilakukan kasir.")
	}
	if counted < 0 {
		return out, apperr.Field("counted_cash", "Nominal tidak boleh negatif.")
	}
	bd := dateOnly(date)
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.LockKey(ctx, "closing:"+p.BranchID.String()+":"+bd.Format("2006-01-02")); err != nil {
			return err
		}
		pv, err := s.preview(ctx, q, p.BranchID, bd)
		if err != nil {
			return err
		}
		if !pv.CanClose {
			return apperr.Conflict("cash_closed", *pv.Blocking)
		}
		diff := counted - pv.Expected["cash"]
		if diff != 0 && (note == nil || strings.TrimSpace(*note) == "") {
			return apperr.Field("note", "Ada selisih. Tulis catatannya.")
		}
		exp, _ := json.Marshal(pv.Expected)
		if out, err = q.CreateCashClosing(ctx, db.CreateCashClosingParams{BranchID: p.BranchID, BusinessDate: bd, Expected: exp,
			CountedCash: counted, Difference: diff, Note: note, ClosedBy: p.ID}); err != nil {
			return err
		}
		if diff != 0 {
			owners, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleOwner, BranchID: &p.BranchID})
			if err != nil {
				return err
			}
			if err := notify.Staff(ctx, q, owners, notify.Message{Type: "cash.difference", Title: "Selisih tutup kas",
				Body: fmt.Sprintf("Selisih Rp%d pada %s.", diff, bd.Format("02/01")), Data: map[string]any{"closing_id": out.ID}}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "close_cash", ObjectType: "cash_closing", ObjectID: out.ID.String(),
			BranchID: &p.BranchID, Meta: map[string]any{"expected": pv.Expected, "counted": counted, "difference": diff}})
	})
	return out, err
}

// RemindOverdue (job 08.00 WIB): kas terapis > 1 hari kerja belum diserahkan.
func (s *Service) RemindOverdue(ctx context.Context) error {
	rows, err := s.d.Q.OverdueHandovers(ctx)
	if err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		for _, r := range rows {
			if r.TherapistID == nil {
				continue
			}
			if err := notify.Staff(ctx, q, []uuid.UUID{*r.TherapistID}, notify.Message{Type: "cash.handover_pending",
				Title: "Kas belum diserahkan", Body: "Ada kas tunai home visit yang belum diserahkan ke kasir."}); err != nil {
				return err
			}
		}
		return nil
	})
}
