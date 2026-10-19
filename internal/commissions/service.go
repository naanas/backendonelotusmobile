// Package commissions: komisi terapis (§8 Komisi, TR-12, OW-09). Estimasi dibuat saat sesi selesai dari
// commission_rules paling spesifik; owner menyetujui & menandai dibayar per periode. Aturan nominal diisi owner.
package commissions

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"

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

func periodOf(t time.Time) time.Time {
	j := t.In(jakarta)
	return time.Date(j.Year(), j.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func amountOf(r db.CommissionRule, base int64, units int64) int64 {
	if r.Type == db.DiscountTypePercent {
		return base * r.Value / 100
	}
	return r.Value * max(units, 1)
}

type snapshot struct {
	Price              int64  `json:"price"`
	PricePerExtraPoint int64  `json:"price_per_extra_point"`
	MemberPrice        *int64 `json:"member_price"`
}

// EstimateForSession: dipanggil saat sesi `completed` (dalam transaksi transisi).
// TODO(workshop): dasar komisi (harga kotor/bersih, home visit, titik tambahan) — §18 no. 4. Sementara: harga
// layanan dari snapshot sesi; titik tambahan = jumlah titik × harga per titik; home visit = ongkos transport.
func (s *Service) EstimateForSession(ctx context.Context, q *db.Queries, ses db.Session) error {
	if ses.TherapistID == nil {
		return nil
	}
	if exists, err := q.SessionCommissionExists(ctx, &ses.ID); err != nil || exists {
		return err
	}
	var snap snapshot
	_ = json.Unmarshal(ses.PriceSnapshot, &snap)
	date := ses.ScheduledStart.In(jakarta)
	onDate := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	inv, invErr := q.GetInvoiceBySession(ctx, &ses.ID)
	var invID *uuid.UUID
	if invErr == nil {
		invID = &inv.ID
	}
	type part struct {
		scope db.CommissionScope
		base  int64
		units int64
	}
	parts := []part{{db.CommissionScopeService, snap.Price, 1}}
	if rec, err := q.GetRecordBrief(ctx, ses.ID); err == nil && rec.ExtraPoints > 0 {
		parts = append(parts, part{db.CommissionScopeExtraPoint, int64(rec.ExtraPoints) * snap.PricePerExtraPoint, int64(rec.ExtraPoints)})
	}
	if ses.LocationType == db.LocationTypeHomeVisit {
		fee := int64(0)
		if hv, err := q.GetHomeVisit(ctx, ses.ID); err == nil {
			fee = hv.TransportFee
		}
		parts = append(parts, part{db.CommissionScopeHomeVisit, fee, 1})
	}
	for _, pt := range parts {
		rule, err := q.MatchCommissionRule(ctx, db.MatchCommissionRuleParams{Scope: pt.scope, OnDate: onDate,
			ServiceID: &ses.ServiceID, StaffID: ses.TherapistID})
		if app.IsNoRows(err) {
			continue // owner belum mengatur aturan untuk cakupan ini
		}
		if err != nil {
			return err
		}
		amount := amountOf(rule, pt.base, pt.units)
		if amount == 0 {
			continue
		}
		basis, _ := json.Marshal(map[string]any{"rule_id": rule.ID, "scope": pt.scope, "type": rule.Type, "value": rule.Value, "base": pt.base, "units": pt.units})
		if err := q.InsertCommission(ctx, db.InsertCommissionParams{StaffID: *ses.TherapistID, SessionID: &ses.ID, InvoiceID: invID,
			Period: periodOf(ses.ScheduledStart), Amount: amount, Basis: basis}); err != nil {
			return err
		}
	}
	return nil
}

func ParsePeriod(p *string, now time.Time) (time.Time, error) {
	if p == nil || *p == "" {
		return periodOf(now), nil
	}
	t, err := time.Parse("2006-01", *p)
	if err != nil {
		return time.Time{}, apperr.Field("period", "Periode format YYYY-MM.")
	}
	return t, nil
}

type Summary struct {
	Period     time.Time
	StaffID    uuid.UUID
	StaffName  string
	Sessions   int
	HomeVisits int
	Total      int64
	Adjustment int64
	Status     db.CommissionStatus
	Items      []db.CommissionsForPeriodRow
}

func initials(name *string) string {
	if name == nil {
		return ""
	}
	var b strings.Builder
	for _, w := range strings.Fields(*name) {
		r := []rune(w)
		if len(r) > 0 && unicode.IsLetter(r[0]) {
			b.WriteRune(unicode.ToUpper(r[0]))
			b.WriteByte('.')
		}
	}
	return b.String()
}

// Initials: inisial pasien (laporan komisi tidak menampilkan nama lengkap).
func Initials(name *string) string { return initials(name) }

func summarize(period time.Time, rows []db.CommissionsForPeriodRow) []Summary {
	by := map[uuid.UUID]*Summary{}
	var order []uuid.UUID
	for _, r := range rows {
		s := by[r.StaffID]
		if s == nil {
			s = &Summary{Period: period, StaffID: r.StaffID, StaffName: r.StaffName, Status: r.Status}
			by[r.StaffID] = s
			order = append(order, r.StaffID)
		}
		s.Items = append(s.Items, r)
		s.Total += r.Amount
		if r.RefundID != nil {
			s.Adjustment += r.Amount
		}
		if r.SessionID != nil && r.RefundID == nil {
			var b struct {
				Scope string `json:"scope"`
			}
			_ = json.Unmarshal(r.Basis, &b)
			switch b.Scope {
			case "service":
				s.Sessions++
			case "home_visit":
				s.HomeVisits++
			}
		}
		// Status ringkasan = status terendah (estimated < approved < paid).
		rank := map[db.CommissionStatus]int{db.CommissionStatusEstimated: 0, db.CommissionStatusApproved: 1, db.CommissionStatusPaid: 2}
		if rank[r.Status] < rank[s.Status] {
			s.Status = r.Status
		}
	}
	out := make([]Summary, 0, len(order))
	for _, id := range order {
		out = append(out, *by[id])
	}
	return out
}

func (s *Service) Mine(ctx context.Context, period *string) (Summary, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CommissionsReadOwn) {
		return Summary{}, apperr.Forbidden("")
	}
	per, err := ParsePeriod(period, s.d.Now())
	if err != nil {
		return Summary{}, err
	}
	rows, err := s.d.Q.CommissionsForPeriod(ctx, db.CommissionsForPeriodParams{Period: per, StaffID: &p.ID})
	if err != nil {
		return Summary{}, err
	}
	list := summarize(per, rows)
	if len(list) == 0 {
		name, _ := s.d.Q.StaffName(ctx, p.ID)
		return Summary{Period: per, StaffID: p.ID, StaffName: name, Status: db.CommissionStatusEstimated}, nil
	}
	return list[0], nil
}

func (s *Service) All(ctx context.Context, period *string, branch *uuid.UUID) ([]Summary, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CommissionsManage) {
		return nil, apperr.Forbidden("")
	}
	per, err := ParsePeriod(period, s.d.Now())
	if err != nil {
		return nil, err
	}
	if branch == nil {
		branch = &p.BranchID
	}
	rows, err := s.d.Q.CommissionsForPeriod(ctx, db.CommissionsForPeriodParams{Period: per, BranchID: branch})
	if err != nil {
		return nil, err
	}
	return summarize(per, rows), nil
}

// SetStatus: approve (estimated → approved, notifikasi commission.approved) / mark-paid (approved → paid).
func (s *Service) SetStatus(ctx context.Context, period string, staffIDs []uuid.UUID, paid bool, paidOn *time.Time, note *string) ([]Summary, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CommissionsManage) {
		return nil, apperr.Forbidden("")
	}
	per, err := ParsePeriod(&period, s.d.Now())
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	if len(staffIDs) > 0 {
		ids = staffIDs
	}
	from, to := db.CommissionStatusEstimated, db.CommissionStatusApproved
	if paid {
		from, to = db.CommissionStatusApproved, db.CommissionStatusPaid
	}
	at := s.d.Now()
	if paidOn != nil {
		at = *paidOn
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		touched, err := q.SetCommissionStatus(ctx, db.SetCommissionStatusParams{Status: to, Actor: &p.ID, PaidAt: &at, Note: note,
			Period: per, FromStatus: from, StaffIds: ids})
		if err != nil {
			return err
		}
		if len(touched) == 0 {
			return apperr.Conflict("invalid_transition", "Tidak ada komisi yang bisa diproses untuk periode ini.")
		}
		if !paid {
			if err := notify.Staff(ctx, q, touched, notify.Message{Type: "commission.approved", Title: "Komisi disetujui",
				Body: "Komisi periode " + per.Format("01/2006") + " sudah disetujui.", Data: map[string]any{"period": per.Format("2006-01")}}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "commission_paid", false: "commission_approve"}[paid],
			ObjectType: "commissions", ObjectID: per.Format("2006-01"), Meta: map[string]any{"staff": touched, "note": note}})
	})
	if err != nil {
		return nil, err
	}
	per2 := per.Format("2006-01")
	return s.All(ctx, &per2, nil)
}
