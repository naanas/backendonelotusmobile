// Package reports: ringkasan bisnis (OW-01), sub-laporan (OW-04), ekspor PDF/Excel (OW-05), audit log (OW-18),
// rekonsiliasi gateway (OW-19), pengingat massal (OW-20). Laporan dihitung langsung dari tabel transaksi.
package reports

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/pdf"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/platform/xlsx"
	"github.com/onelotuspt/api/internal/storage"
)

var jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

type Service struct {
	d  *app.Deps
	st *storage.Client
	gw gateway.PaymentGateway

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at time.Time
	v  *Summary
}

func New(d *app.Deps, st *storage.Client, gw gateway.PaymentGateway) *Service {
	return &Service{d: d, st: st, gw: gw, cache: map[string]cached{}}
}

func owner(ctx context.Context) (*principal.Principal, error) {
	p := principal.From(ctx)
	if !p.Can(principal.ReportsRead) {
		return nil, apperr.Forbidden("")
	}
	return p, nil
}

// Range: [From, To] tanggal WIB inklusif.
type Range struct {
	From, To time.Time
	Branch   uuid.UUID
}

func (r Range) start() time.Time { return time.Date(r.From.Year(), r.From.Month(), r.From.Day(), 0, 0, 0, 0, jakarta) }
func (r Range) end() time.Time {
	return time.Date(r.To.Year(), r.To.Month(), r.To.Day(), 0, 0, 0, 0, jakarta).AddDate(0, 0, 1)
}

func (s *Service) Resolve(ctx context.Context, from, to *time.Time, branch *uuid.UUID) (Range, error) {
	p, err := owner(ctx)
	if err != nil {
		return Range{}, err
	}
	now := s.d.Now().In(jakarta)
	r := Range{From: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), To: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC),
		Branch: p.BranchID}
	if from != nil {
		r.From = *from
	}
	if to != nil {
		r.To = *to
	}
	if r.To.Before(r.From) {
		return r, apperr.Field("to", "Tanggal akhir sebelum tanggal awal.")
	}
	if r.To.Sub(r.From) > 400*24*time.Hour {
		return r, apperr.Field("from", "Rentang laporan maksimal 13 bulan.")
	}
	if branch != nil {
		if !p.InBranch(*branch) {
			return r, apperr.Forbidden("")
		}
		r.Branch = *branch
	}
	return r, nil
}

// ---- ringkasan (OW-01, cache 5 menit) ----

type Point struct {
	Label string
	Value int64
}

type TherapistCount struct {
	StaffID  uuid.UUID
	Name     string
	Sessions int
}

type Alert struct {
	Kind     string
	Count    int
	Amount   *int64
	DeepLink string
}

type Summary struct {
	Range            Range
	UpdatedAt        time.Time
	Revenue          int64
	DeltaPct         float64
	Series           []Point
	ReturningPct     float64
	UtilizationPct   float64
	ByTherapist      []TherapistCount
	Alerts           []Alert
}

// revenueExpr: pendapatan = pembayaran berhasil kecuali pemakaian paket & poin (sudah dihitung saat dijual).
const revenueWhere = `y.status = 'succeeded' AND y.method NOT IN ('package', 'points') AND i.branch_id = $1 AND y.paid_at >= $2 AND y.paid_at < $3`

func (s *Service) revenue(ctx context.Context, branch uuid.UUID, a, b time.Time) (int64, error) {
	var v int64
	err := s.d.Pool.QueryRow(ctx, `SELECT coalesce(sum(y.amount),0) - coalesce((SELECT sum(r.amount) FROM refunds r JOIN invoices i2 ON i2.id = r.invoice_id
		WHERE r.status = 'processed' AND i2.branch_id = $1 AND r.processed_at >= $2 AND r.processed_at < $3), 0)
		FROM payments y JOIN invoices i ON i.id = y.invoice_id WHERE `+revenueWhere, branch, a, b).Scan(&v)
	return v, err
}

func (s *Service) Summary(ctx context.Context, r Range) (*Summary, error) {
	key := fmt.Sprintf("%s|%s|%s", r.Branch, r.From.Format("2006-01-02"), r.To.Format("2006-01-02"))
	s.mu.Lock()
	if c, ok := s.cache[key]; ok && s.d.Now().Sub(c.at) < 5*time.Minute {
		s.mu.Unlock()
		return c.v, nil
	}
	s.mu.Unlock()
	a, b := r.start(), r.end()
	out := &Summary{Range: r, UpdatedAt: s.d.Now()}
	var err error
	if out.Revenue, err = s.revenue(ctx, r.Branch, a, b); err != nil {
		return nil, err
	}
	prev, err := s.revenue(ctx, r.Branch, a.Add(-b.Sub(a)), a)
	if err != nil {
		return nil, err
	}
	if prev > 0 {
		out.DeltaPct = float64(out.Revenue-prev) * 100 / float64(prev)
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT to_char((y.paid_at AT TIME ZONE 'Asia/Jakarta')::date, 'YYYY-MM-DD'), sum(y.amount)
		FROM payments y JOIN invoices i ON i.id = y.invoice_id WHERE `+revenueWhere+` GROUP BY 1 ORDER BY 1`, r.Branch, a, b)
	if err != nil {
		return nil, err
	}
	out.Series, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Point, error) {
		var p Point
		return p, row.Scan(&p.Label, &p.Value)
	})
	if err != nil {
		return nil, err
	}
	// Pasien kembali: pasien periode ini yang sudah pernah datang sebelumnya.
	var total, returning int
	if err := s.d.Pool.QueryRow(ctx, `WITH cur AS (SELECT DISTINCT patient_id FROM sessions WHERE branch_id = $1 AND status = 'completed'
			AND scheduled_start >= $2 AND scheduled_start < $3)
		SELECT count(*), count(*) FILTER (WHERE EXISTS (SELECT 1 FROM sessions s2 WHERE s2.patient_id = cur.patient_id AND s2.status = 'completed'
			AND s2.scheduled_start < $2) OR EXISTS (SELECT 1 FROM legacy_records lr WHERE lr.patient_id = cur.patient_id)) FROM cur`,
		r.Branch, a, b).Scan(&total, &returning); err != nil {
		return nil, err
	}
	if total > 0 {
		out.ReturningPct = float64(returning) * 100 / float64(total)
	}
	// Utilisasi: menit sesi terjadwal/selesai ÷ (terapis aktif × menit jam buka) pada rentang.
	var booked int64
	if err := s.d.Pool.QueryRow(ctx, `SELECT coalesce(sum(extract(epoch FROM scheduled_end - scheduled_start) / 60), 0)::bigint FROM sessions
		WHERE branch_id = $1 AND status IN ('scheduled','arrived','in_progress','completed') AND scheduled_start >= $2 AND scheduled_start < $3`,
		r.Branch, a, b).Scan(&booked); err != nil {
		return nil, err
	}
	capacity, err := s.capacityMinutes(ctx, r)
	if err != nil {
		return nil, err
	}
	if capacity > 0 {
		out.UtilizationPct = min(100, float64(booked)*100/float64(capacity))
	}
	rows, err = s.d.Pool.Query(ctx, `SELECT st.id, st.name, count(*) FROM sessions se JOIN staff st ON st.id = se.therapist_id
		WHERE se.branch_id = $1 AND se.status = 'completed' AND se.scheduled_start >= $2 AND se.scheduled_start < $3
		GROUP BY st.id, st.name ORDER BY 3 DESC`, r.Branch, a, b)
	if err != nil {
		return nil, err
	}
	out.ByTherapist, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (TherapistCount, error) {
		var t TherapistCount
		return t, row.Scan(&t.StaffID, &t.Name, &t.Sessions)
	})
	if err != nil {
		return nil, err
	}
	var inactive, recvCount, cashDiff, approvals int
	var recvAmount int64
	if err := s.d.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM patients p WHERE NOT p.is_archived AND p.merged_into_id IS NULL AND (p.home_branch_id = $1 OR p.home_branch_id IS NULL)
		  AND greatest((SELECT max(scheduled_start) FROM sessions s WHERE s.patient_id = p.id AND s.status = 'completed'),
		               (SELECT max(record_date)::timestamptz FROM legacy_records l WHERE l.patient_id = p.id)) BETWEEN now() - interval '90 days' AND now() - interval '30 days'),
		(SELECT count(*) FROM invoices WHERE branch_id = $1 AND status IN ('unpaid','awaiting_payment','partially_paid') AND balance > 0 AND issued_at < now() - interval '7 days'),
		(SELECT coalesce(sum(balance),0) FROM invoices WHERE branch_id = $1 AND status IN ('unpaid','awaiting_payment','partially_paid') AND balance > 0 AND issued_at < now() - interval '7 days'),
		(SELECT count(*) FROM cash_closings WHERE branch_id = $1 AND difference <> 0 AND business_date >= $2::date AND business_date <= $3::date),
		(SELECT count(*) FROM approvals WHERE status = 'pending' AND (branch_id = $1 OR branch_id IS NULL))`,
		r.Branch, r.From, r.To).Scan(&inactive, &recvCount, &recvAmount, &cashDiff, &approvals); err != nil {
		return nil, err
	}
	out.Alerts = []Alert{
		{Kind: "inactive_patients", Count: inactive, DeepLink: "onelotus://patients?filter=inactive_30d"},
		{Kind: "receivables_over_7d", Count: recvCount, Amount: &recvAmount, DeepLink: "onelotus://receivables"},
		{Kind: "cash_difference", Count: cashDiff, DeepLink: "onelotus://cash-closings"},
		{Kind: "pending_approvals", Count: approvals, DeepLink: "onelotus://approvals"},
	}
	s.mu.Lock()
	s.cache[key] = cached{at: s.d.Now(), v: out}
	s.mu.Unlock()
	return out, nil
}

func (s *Service) capacityMinutes(ctx context.Context, r Range) (int64, error) {
	var hoursRaw []byte
	var therapists int64
	if err := s.d.Pool.QueryRow(ctx, `SELECT opening_hours, (SELECT count(DISTINCT sr.staff_id) FROM staff_roles sr JOIN staff st ON st.id = sr.staff_id
		WHERE sr.branch_id = b.id AND sr.role = 'therapist' AND st.status = 'active') FROM branches b WHERE b.id = $1`, r.Branch).Scan(&hoursRaw, &therapists); err != nil {
		return 0, err
	}
	var hours map[string][][]string
	_ = json.Unmarshal(hoursRaw, &hours)
	keys := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	var perTherapist int64
	for d := r.From; !d.After(r.To); d = d.AddDate(0, 0, 1) {
		for _, rg := range hours[keys[d.Weekday()]] {
			if len(rg) != 2 {
				continue
			}
			a, err1 := time.Parse("15:04", rg[0])
			b, err2 := time.Parse("15:04", rg[1])
			if err1 == nil && err2 == nil {
				perTherapist += int64(b.Sub(a).Minutes())
			}
		}
	}
	return perTherapist * therapists, nil
}

// ---- sub-laporan (OW-04) ----

type Column struct{ Key, Label, Type string }

type Table struct {
	Columns []Column
	Rows    []map[string]any
	Totals  map[string]any
	Chart   map[string]any
}

var Reports = []string{"revenue", "top_services", "therapist_performance", "retention", "home_visit", "packages", "receivables",
	"refunds_discounts", "patients", "commissions"}

func (s *Service) query(ctx context.Context, cols []Column, sql string, args ...any) (*Table, error) {
	rows, err := s.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := &Table{Columns: cols, Rows: []map[string]any{}, Totals: map[string]any{}}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, c := range cols {
			if i < len(vals) {
				m[c.Key] = vals[i]
				if c.Type == "money" || c.Type == "number" {
					if n, ok := toInt(vals[i]); ok {
						t.Totals[c.Key] = toIntOr(t.Totals[c.Key]) + n
					}
				}
			}
		}
		t.Rows = append(t.Rows, m)
	}
	return t, rows.Err()
}

func toInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int32:
		return int64(x), true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	}
	return 0, false
}

func toIntOr(v any) int64 {
	n, _ := toInt(v)
	return n
}

func (s *Service) Report(ctx context.Context, name string, r Range, groupBy string, includeContacts bool) (*Table, error) {
	a, b := r.start(), r.end()
	switch name {
	case "revenue":
		label := map[string]string{
			"day":       `to_char((y.paid_at AT TIME ZONE 'Asia/Jakarta')::date, 'YYYY-MM-DD')`,
			"week":      `to_char(date_trunc('week', y.paid_at AT TIME ZONE 'Asia/Jakarta'), 'YYYY-MM-DD')`,
			"month":     `to_char(y.paid_at AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM')`,
			"method":    `y.method::text`,
			"branch":    `(SELECT name FROM branches WHERE id = i.branch_id)`,
			"therapist": `coalesce((SELECT st.name FROM sessions se JOIN staff st ON st.id = se.therapist_id WHERE se.id = i.session_id), 'Tanpa terapis')`,
		}[groupBy]
		if label == "" {
			label = `to_char((y.paid_at AT TIME ZONE 'Asia/Jakarta')::date, 'YYYY-MM-DD')`
		}
		t, err := s.query(ctx, []Column{{"label", "Kelompok", "text"}, {"total", "Pendapatan", "money"}, {"count", "Transaksi", "number"}},
			`SELECT `+label+`, sum(y.amount)::bigint, count(*)::bigint FROM payments y JOIN invoices i ON i.id = y.invoice_id WHERE `+revenueWhere+` GROUP BY 1 ORDER BY 1`,
			r.Branch, a, b)
		if err == nil {
			t.Chart = map[string]any{"type": "bar", "x": "label", "y": "total"}
		}
		return t, err
	case "top_services":
		return s.query(ctx, []Column{{"service", "Layanan", "text"}, {"qty", "Jumlah", "number"}, {"amount", "Nilai", "money"}},
			`SELECT it.description, sum(it.qty)::bigint, sum(it.amount)::bigint FROM invoice_items it JOIN invoices i ON i.id = it.invoice_id
			 WHERE it.kind = 'service' AND i.status IN ('paid','partially_paid','partially_refunded') AND i.branch_id = $1 AND i.paid_at >= $2 AND i.paid_at < $3
			 GROUP BY 1 ORDER BY 3 DESC LIMIT 50`, r.Branch, a, b)
	case "therapist_performance":
		return s.query(ctx, []Column{{"therapist", "Terapis", "text"}, {"sessions", "Sesi selesai", "number"}, {"home_visits", "Home visit", "number"},
			{"no_show", "Tidak datang", "number"}, {"avg_pain_drop", "Rata-rata turun nyeri", "number"}, {"revenue", "Nilai tagihan", "money"}},
			`SELECT st.name, count(*) FILTER (WHERE se.status = 'completed')::bigint,
			   count(*) FILTER (WHERE se.status = 'completed' AND se.location_type = 'home_visit')::bigint,
			   count(*) FILTER (WHERE se.status = 'no_show')::bigint,
			   round(avg(sr.pain_before - sr.pain_after) FILTER (WHERE se.status = 'completed'), 1)::float8,
			   coalesce(sum(iv.total) FILTER (WHERE iv.status <> 'cancelled'), 0)::bigint
			 FROM sessions se JOIN staff st ON st.id = se.therapist_id
			 LEFT JOIN session_records sr ON sr.session_id = se.id AND sr.deleted_at IS NULL
			 LEFT JOIN invoices iv ON iv.session_id = se.id
			 WHERE se.branch_id = $1 AND se.scheduled_start >= $2 AND se.scheduled_start < $3 GROUP BY st.name ORDER BY 2 DESC`, r.Branch, a, b)
	case "retention":
		return s.query(ctx, []Column{{"month", "Bulan", "text"}, {"patients", "Pasien", "number"}, {"new", "Pasien baru", "number"},
			{"returning", "Pasien kembali", "number"}},
			`WITH m AS (SELECT to_char(se.scheduled_start AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM') AS month, se.patient_id,
			   min(se.scheduled_start) AS first_in_month FROM sessions se
			   WHERE se.branch_id = $1 AND se.status = 'completed' AND se.scheduled_start >= $2 AND se.scheduled_start < $3 GROUP BY 1, 2)
			 SELECT month, count(*)::bigint,
			   count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM sessions s2 WHERE s2.patient_id = m.patient_id AND s2.status = 'completed' AND s2.scheduled_start < m.first_in_month)
			                    AND NOT EXISTS (SELECT 1 FROM legacy_records lr WHERE lr.patient_id = m.patient_id))::bigint,
			   count(*) FILTER (WHERE EXISTS (SELECT 1 FROM sessions s2 WHERE s2.patient_id = m.patient_id AND s2.status = 'completed' AND s2.scheduled_start < m.first_in_month)
			                    OR EXISTS (SELECT 1 FROM legacy_records lr WHERE lr.patient_id = m.patient_id))::bigint
			 FROM m GROUP BY month ORDER BY month`, r.Branch, a, b)
	case "home_visit":
		return s.query(ctx, []Column{{"therapist", "Terapis", "text"}, {"visits", "Kunjungan", "number"}, {"cancelled_on_site", "Batal di lokasi", "number"},
			{"manual_checkin", "Check-in manual", "number"}, {"transport", "Ongkos transport", "money"}},
			`SELECT st.name, count(*)::bigint, count(*) FILTER (WHERE hv.cancelled_on_site)::bigint,
			   count(*) FILTER (WHERE hv.checkin_manual_reason IS NOT NULL)::bigint, coalesce(sum(hv.transport_fee) FILTER (WHERE se.status = 'completed'), 0)::bigint
			 FROM sessions se JOIN home_visits hv ON hv.session_id = se.id JOIN staff st ON st.id = se.therapist_id
			 WHERE se.branch_id = $1 AND se.scheduled_start >= $2 AND se.scheduled_start < $3 GROUP BY st.name ORDER BY 2 DESC`, r.Branch, a, b)
	case "packages":
		return s.query(ctx, []Column{{"package", "Paket", "text"}, {"sold", "Terjual", "number"}, {"revenue", "Pendapatan", "money"},
			{"active", "Masih aktif", "number"}, {"sessions_used", "Sesi terpakai", "number"}},
			`SELECT pk.name, count(DISTINCT po.id) FILTER (WHERE po.created_at >= $2 AND po.created_at < $3 AND po.status <> 'pending_payment')::bigint,
			   coalesce(sum(i.total) FILTER (WHERE i.paid_at >= $2 AND i.paid_at < $3), 0)::bigint,
			   count(DISTINCT po.id) FILTER (WHERE po.status = 'active')::bigint, coalesce(sum(po.sessions_used), 0)::bigint
			 FROM packages pk LEFT JOIN package_ownerships po ON po.package_id = pk.id AND po.branch_id = $1
			 LEFT JOIN invoices i ON i.id = po.invoice_id GROUP BY pk.name ORDER BY 2 DESC`, r.Branch, a, b)
	case "receivables":
		return s.query(ctx, []Column{{"number", "Tagihan", "text"}, {"patient", "Pasien", "text"}, {"age_days", "Umur (hari)", "number"},
			{"balance", "Sisa", "money"}},
			`SELECT coalesce(i.number, '-'), p.name, extract(day FROM now() - coalesce(i.issued_at, i.created_at))::bigint, i.balance
			 FROM invoices i JOIN patients p ON p.id = i.patient_id
			 WHERE i.branch_id = $1 AND i.status IN ('unpaid','awaiting_payment','partially_paid') AND i.balance > 0 AND coalesce(i.issued_at, i.created_at) < $3
			   AND $2::timestamptz IS NOT NULL -- piutang: semua yang terbit sebelum akhir rentang
			 ORDER BY 3 DESC`, r.Branch, a, b)
	case "refunds_discounts":
		return s.query(ctx, []Column{{"kind", "Jenis", "text"}, {"reason", "Alasan", "text"}, {"count", "Jumlah", "number"}, {"amount", "Nominal", "money"}},
			`SELECT 'Refund', r.reason_code, count(*)::bigint, sum(r.amount)::bigint FROM refunds r JOIN invoices i ON i.id = r.invoice_id
			   WHERE r.status = 'processed' AND i.branch_id = $1 AND r.processed_at >= $2 AND r.processed_at < $3 GROUP BY 2
			 UNION ALL
			 SELECT 'Diskon manual', coalesce(i.manual_discount_reason, '-'), count(*)::bigint, sum(i.manual_discount)::bigint FROM invoices i
			   WHERE i.manual_discount > 0 AND i.manual_discount_status = 'approved' AND i.branch_id = $1 AND i.issued_at >= $2 AND i.issued_at < $3 GROUP BY 2
			 UNION ALL
			 SELECT 'Voucher', v.code::text, count(*)::bigint, sum(vr.amount)::bigint FROM voucher_redemptions vr JOIN vouchers v ON v.id = vr.voucher_id
			   JOIN invoices i ON i.id = vr.invoice_id WHERE i.branch_id = $1 AND vr.redeemed_at >= $2 AND vr.redeemed_at < $3 GROUP BY 2`, r.Branch, a, b)
	case "patients":
		cols := []Column{{"number", "No.", "number"}, {"name", "Nama", "text"}, {"registered", "Terdaftar", "date"}, {"sessions", "Sesi", "number"}}
		phone := `NULL`
		if includeContacts {
			cols = append(cols, Column{"phone", "HP", "text"})
			phone = `p.phone`
		}
		return s.query(ctx, cols,
			`SELECT p.number, p.name, to_char(p.created_at AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM-DD'),
			   (SELECT count(*) FROM sessions se WHERE se.patient_id = p.id AND se.status = 'completed')::bigint, `+phone+`
			 FROM patients p WHERE p.merged_into_id IS NULL AND (p.home_branch_id = $1 OR p.home_branch_id IS NULL)
			   AND p.created_at >= $2 AND p.created_at < $3 ORDER BY p.number`, r.Branch, a, b)
	case "commissions":
		return s.query(ctx, []Column{{"therapist", "Terapis", "text"}, {"period", "Periode", "text"}, {"estimated", "Estimasi", "money"},
			{"approved", "Disetujui", "money"}, {"paid", "Dibayar", "money"}},
			`SELECT st.name, to_char(c.period, 'YYYY-MM'), coalesce(sum(c.amount) FILTER (WHERE c.status = 'estimated'), 0)::bigint,
			   coalesce(sum(c.amount) FILTER (WHERE c.status = 'approved'), 0)::bigint, coalesce(sum(c.amount) FILTER (WHERE c.status = 'paid'), 0)::bigint
			 FROM commissions c JOIN staff st ON st.id = c.staff_id
			 WHERE c.period >= date_trunc('month', $2::timestamptz AT TIME ZONE 'Asia/Jakarta')::date AND c.period < $3::timestamptz
			   AND EXISTS (SELECT 1 FROM staff_roles sr WHERE sr.staff_id = st.id AND sr.branch_id = $1)
			 GROUP BY 1, 2 ORDER BY 2, 1`, r.Branch, a, b)
	}
	return nil, apperr.NotFound("Laporan tidak dikenal.")
}

// ---- ekspor (OW-05) ----

type ExportInput struct {
	Report          string
	Range           Range
	Format          string
	IncludeContacts bool
	Reason          *string
}

func (s *Service) Export(ctx context.Context, in ExportInput) (db.Export, error) {
	p, err := owner(ctx)
	if err != nil {
		return db.Export{}, err
	}
	if in.Format != "pdf" && in.Format != "xlsx" {
		return db.Export{}, apperr.Field("format", "Format: pdf atau xlsx.")
	}
	if in.IncludeContacts && (in.Reason == nil || strings.TrimSpace(*in.Reason) == "") {
		return db.Export{}, apperr.Field("reason", "Tulis alasan ekspor data kontak.")
	}
	known := false
	for _, r := range Reports {
		known = known || r == in.Report
	}
	if !known {
		return db.Export{}, apperr.Field("report", "Laporan tidak dikenal.")
	}
	if !s.st.Enabled() {
		return db.Export{}, storage.ErrDisabled
	}
	params, _ := json.Marshal(map[string]any{"from": in.Range.From.Format("2006-01-02"), "to": in.Range.To.Format("2006-01-02"), "branch_id": in.Range.Branch})
	var out db.Export
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if out, err = q.CreateExport(ctx, db.CreateExportParams{RequestedBy: p.ID, Report: in.Report, Params: params, Format: in.Format,
			IncludeContacts: in.IncludeContacts, Reason: in.Reason}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "export", ObjectType: "report", ObjectID: in.Report,
			Meta: map[string]any{"format": in.Format, "include_contacts": in.IncludeContacts, "reason": in.Reason, "export_id": out.ID}})
	})
	if err != nil {
		return out, err
	}
	// Dibangun di latar (exports.build); principal disalin agar laporan dihitung dengan akses yang sama.
	bg := principal.With(context.WithoutCancel(ctx), p)
	go s.build(bg, out, in)
	return out, nil
}

func (s *Service) build(ctx context.Context, e db.Export, in ExportInput) {
	_ = s.d.Q.SetExportStatus(ctx, db.SetExportStatusParams{ID: e.ID, Status: db.ExportStatusProcessing})
	path, err := s.render(ctx, e, in)
	st := db.ExportStatusReady
	if err != nil {
		slog.Error("ekspor gagal", "export", e.ID, "err", err)
		st, path = db.ExportStatusFailed, ""
	}
	var p *string
	if path != "" {
		p = &path
	}
	_ = s.d.Q.SetExportStatus(ctx, db.SetExportStatusParams{ID: e.ID, Status: st, FilePath: p})
}

func (s *Service) render(ctx context.Context, e db.Export, in ExportInput) (string, error) {
	t, err := s.Report(ctx, in.Report, in.Range, "day", in.IncludeContacts)
	if err != nil {
		return "", err
	}
	title := fmt.Sprintf("Laporan %s %s s.d. %s", in.Report, in.Range.From.Format("02/01/2006"), in.Range.To.Format("02/01/2006"))
	var data []byte
	ct := "application/pdf"
	if in.Format == "xlsx" {
		rows := [][]xlsx.Cell{{}}
		for _, c := range t.Columns {
			rows[0] = append(rows[0], c.Label)
		}
		for _, r := range t.Rows {
			var row []xlsx.Cell
			for _, c := range t.Columns {
				row = append(row, r[c.Key])
			}
			rows = append(rows, row)
		}
		if data, err = xlsx.Build(in.Report, rows); err != nil {
			return "", err
		}
		ct = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	} else {
		doc := pdf.A4()
		doc.Add(pdf.Line{Text: title, Bold: true, Size: 13}, pdf.Line{Text: ""})
		var head []string
		for _, c := range t.Columns {
			head = append(head, c.Label)
		}
		doc.Add(pdf.Line{Text: strings.Join(head, "  |  "), Bold: true, Size: 9})
		for _, r := range t.Rows {
			var cells []string
			for _, c := range t.Columns {
				cells = append(cells, fmt.Sprint(nz(r[c.Key])))
			}
			doc.Add(pdf.Line{Text: strings.Join(cells, "  |  "), Size: 9})
		}
		if len(t.Totals) > 0 {
			var tot []string
			for _, c := range t.Columns {
				if v, ok := t.Totals[c.Key]; ok {
					tot = append(tot, c.Label+": "+fmt.Sprint(v))
				}
			}
			doc.Add(pdf.Line{Text: ""}, pdf.Line{Text: "Total — " + strings.Join(tot, ", "), Bold: true, Size: 9})
		}
		data = doc.Bytes()
	}
	object := "exports/" + e.ID.String() + "." + in.Format
	if err := s.st.Upload(ctx, "documents", object, ct, data); err != nil {
		return "", err
	}
	return "documents/" + object, nil
}

func nz(v any) any {
	if v == nil {
		return "-"
	}
	return v
}

func (s *Service) GetExport(ctx context.Context, id uuid.UUID) (db.Export, *string, error) {
	p, err := owner(ctx)
	if err != nil {
		return db.Export{}, nil, err
	}
	e, err := s.d.Q.GetExport(ctx, id)
	if app.IsNoRows(err) || (err == nil && e.RequestedBy != p.ID) {
		return e, nil, apperr.NotFound("Ekspor tidak ditemukan.")
	}
	if err != nil || e.Status != db.ExportStatusReady || e.FilePath == nil {
		return e, nil, err
	}
	bucket, object, _ := strings.Cut(*e.FilePath, "/")
	url, err := s.st.SignDownload(ctx, bucket, object, 5*time.Minute)
	if err != nil {
		return e, nil, err
	}
	return e, &url, nil
}

// ---- audit log (OW-18) ----

func (s *Service) AuditLogs(ctx context.Context, actor, patient *uuid.UUID, action *string, from, to *time.Time, cursor *string, limit int) ([]db.ListAuditLogsRow, *string, error) {
	p := principal.From(ctx)
	if !p.Can(principal.AuditRead) {
		return nil, nil, apperr.Forbidden("")
	}
	params := db.ListAuditLogsParams{ActorID: actor, PatientID: patient, Action: action, BranchIds: p.BranchIDs, Lim: int32(limit + 1)}
	if from != nil {
		f := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, jakarta)
		params.FromAt = &f
	}
	if to != nil {
		t := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, jakarta).AddDate(0, 0, 1)
		params.ToAt = &t
	}
	if cursor != nil && *cursor != "" {
		var id int64
		if _, err := fmt.Sscan(*cursor, &id); err != nil {
			return nil, nil, apperr.Field("cursor", "Kursor tidak valid.")
		}
		params.BeforeID = &id
	}
	rows, err := s.d.Q.ListAuditLogs(ctx, params)
	if err != nil {
		return nil, nil, err
	}
	var next *string
	if len(rows) > limit {
		rows = rows[:limit]
		c := fmt.Sprint(rows[len(rows)-1].ID)
		next = &c
	}
	return rows, next, nil
}

// ---- rekonsiliasi (OW-19) ----

func (s *Service) Settlements(ctx context.Context, date *time.Time, status *string) ([]db.GatewaySettlement, error) {
	if _, err := owner(ctx); err != nil {
		return nil, err
	}
	var d *time.Time
	if date != nil {
		x := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
		d = &x
	}
	return s.d.Q.ListSettlements(ctx, db.ListSettlementsParams{SettlementDate: d, Status: status})
}

func (s *Service) CheckSettlement(ctx context.Context, id uuid.UUID, note string) (db.GatewaySettlement, error) {
	p, err := owner(ctx)
	if err != nil {
		return db.GatewaySettlement{}, err
	}
	if strings.TrimSpace(note) == "" {
		return db.GatewaySettlement{}, apperr.Field("note", "Tulis catatan pengecekan.")
	}
	var out db.GatewaySettlement
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		out, err = q.CheckSettlement(ctx, db.CheckSettlementParams{ID: id, CheckedBy: &p.ID, CheckedNote: &note})
		if app.IsNoRows(err) {
			return apperr.NotFound("Data rekonsiliasi tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "check", ObjectType: "settlement", ObjectID: id.String(), Meta: map[string]any{"note": note}})
	})
	return out, err
}

// ImportSettlements (job 07.00 WIB): tarik transaksi Tripay & cocokkan dengan pembayaran (biaya layanan = mdr).
func (s *Service) ImportSettlements(ctx context.Context) error {
	if !s.gw.Enabled() {
		return nil
	}
	cutoff := s.d.Now().Add(-72 * time.Hour)
	for page := 1; page <= 20; page++ {
		txs, more, err := s.gw.Transactions(ctx, page)
		if err != nil {
			return err
		}
		stop := false
		for _, t := range txs {
			if t.PaidAt == nil || t.Status != gateway.StatusPaid {
				continue
			}
			if t.PaidAt.Before(cutoff) {
				stop = true
				continue
			}
			match := db.SettleStatusMismatch
			var payID *uuid.UUID
			if p, err := s.d.Q.PaymentByRef(ctx, &t.Reference); err == nil {
				payID = &p.ID
				if p.Amount == t.Amount && p.Status == db.PaymentStatusSucceeded {
					match = db.SettleStatusMatched
				}
			}
			d := t.PaidAt.In(jakarta)
			if err := s.d.Q.UpsertSettlement(ctx, db.UpsertSettlementParams{Gateway: db.PaymentGatewayTripay,
				SettlementDate: time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC), GatewayRef: t.Reference, PaymentID: payID,
				Gross: t.Amount, Mdr: t.Fee, Net: t.Amount - t.Fee, MatchStatus: match}); err != nil {
				return err
			}
		}
		if !more || stop {
			return nil
		}
	}
	return nil
}

// ---- pengingat massal (OW-20) ----

type CampaignInput struct {
	Segment    string
	Days       int
	TemplateID uuid.UUID
	Exclude    []uuid.UUID
}

type Recipient = db.SegmentInactiveRow

type CampaignPreview struct {
	Recipients     []Recipient
	OptedOut       int
	RemindedRecent int
	Sample         string
	Template       db.Template
}

func render(body string, vars map[string]string) string {
	for k, v := range vars {
		body = strings.ReplaceAll(body, "{"+k+"}", v)
	}
	return body
}

func (s *Service) campaign(ctx context.Context, q *db.Queries, in CampaignInput) (*CampaignPreview, error) {
	p, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	tpl, err := q.GetTemplate(ctx, in.TemplateID)
	if app.IsNoRows(err) || (err == nil && tpl.Kind != db.TemplateKindWaMessage) {
		return nil, apperr.Field("template_id", "Pilih template pesan WhatsApp.")
	}
	if err != nil {
		return nil, err
	}
	var rows []Recipient
	switch in.Segment {
	case "inactive_days":
		if in.Days <= 0 {
			in.Days = 30
		}
		rows, err = q.SegmentInactive(ctx, db.SegmentInactiveParams{Days: int32(in.Days), BranchID: &p.BranchID})
	case "package_low":
		var r []db.SegmentPackageLowRow
		r, err = q.SegmentPackageLow(ctx, db.SegmentPackageLowParams{Remaining: 1, BranchID: &p.BranchID}) // TODO(workshop): batas "hampir habis"
		for _, x := range r {
			rows = append(rows, Recipient(x))
		}
	case "receivables":
		var r []db.SegmentReceivablesRow
		r, err = q.SegmentReceivables(ctx, &p.BranchID)
		for _, x := range r {
			rows = append(rows, Recipient(x))
		}
	default:
		return nil, apperr.Field("segment.type", "Segmen tidak dikenal.")
	}
	if err != nil {
		return nil, err
	}
	excluded := map[uuid.UUID]bool{}
	for _, id := range in.Exclude {
		excluded[id] = true
	}
	out := &CampaignPreview{Template: tpl, Recipients: []Recipient{}}
	for _, r := range rows {
		if excluded[r.ID] {
			continue
		}
		if !r.RemindersOk {
			out.OptedOut++
			continue
		}
		recent, err := q.RecentlyMessaged(ctx, db.RecentlyMessagedParams{Recipient: *r.Phone, TemplateKey: &tpl.Key})
		if err != nil {
			return nil, err
		}
		if recent {
			out.RemindedRecent++
			continue
		}
		out.Recipients = append(out.Recipients, r)
	}
	var content struct {
		Body string `json:"body"`
	}
	_ = json.Unmarshal(tpl.Content, &content)
	name := "Pasien"
	if len(out.Recipients) > 0 {
		name = out.Recipients[0].Name
	}
	out.Sample = render(content.Body, map[string]string{"nama": name})
	return out, nil
}

func (s *Service) PreviewCampaign(ctx context.Context, in CampaignInput) (*CampaignPreview, error) {
	return s.campaign(ctx, s.d.Q, in)
}

// SendCampaign: antre WA per penerima (maks 1×/7 hari per pasien untuk template yang sama).
func (s *Service) SendCampaign(ctx context.Context, in CampaignInput) (uuid.UUID, int, error) {
	p, err := owner(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var id uuid.UUID
	var n int
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pv, err := s.campaign(ctx, q, in)
		if err != nil {
			return err
		}
		if len(pv.Recipients) == 0 {
			return apperr.Conflict("conflict", "Tidak ada penerima.")
		}
		seg, _ := json.Marshal(map[string]any{"type": in.Segment, "days": in.Days})
		excl := in.Exclude
		if excl == nil {
			excl = []uuid.UUID{}
		}
		if id, err = q.CreateCampaign(ctx, db.CreateCampaignParams{Segment: seg, TemplateID: pv.Template.ID, ExcludedIds: excl,
			RecipientCount: int32(len(pv.Recipients)), CreatedBy: p.ID}); err != nil {
			return err
		}
		var content struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(pv.Template.Content, &content)
		for _, r := range pv.Recipients {
			vars, _ := json.Marshal(map[string]string{"nama": r.Name})
			body := render(content.Body, map[string]string{"nama": r.Name})
			rid := r.ID
			if err := q.QueueCampaignMessage(ctx, db.QueueCampaignMessageParams{Recipient: *r.Phone, TemplateKey: &pv.Template.Key,
				Variables: vars, Body: &body, RelatedID: &rid, CampaignID: &id}); err != nil {
				return err
			}
		}
		n = len(pv.Recipients)
		return app.Audit(ctx, q, app.AuditEntry{Action: "campaign", ObjectType: "campaign", ObjectID: id.String(),
			Meta: map[string]any{"segment": in.Segment, "recipients": n}})
	})
	return id, n, err
}
