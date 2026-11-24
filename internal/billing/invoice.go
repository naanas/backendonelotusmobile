// Package billing: tagihan, pembayaran (tunai/paket/poin/transfer/Tripay), struk, refund, piutang (§7.2, §8, §10).
package billing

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
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/storage"
	"golang.org/x/sync/errgroup"
)

var Jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

type Service struct {
	d   *app.Deps
	gw  gateway.PaymentGateway
	st  *storage.Client
	bus *events.Bus
	// Email pelanggan untuk Tripay (wajib di API Tripay; pasien tidak punya email di data klinik).
	CustomerEmail string
	// PublicPayURL: dasar link bayar WB-02 bila gateway tidak memberi checkout_url.
	OnPaid func(ctx context.Context, q *db.Queries, inv db.Invoice) error
}

func New(d *app.Deps, gw gateway.PaymentGateway, st *storage.Client, bus *events.Bus) *Service {
	return &Service{d: d, gw: gw, st: st, bus: bus, CustomerEmail: "pembayaran@onelotuspt.com"}
}

func day(t time.Time) time.Time {
	j := t.In(Jakarta)
	return time.Date(j.Year(), j.Month(), j.Day(), 0, 0, 0, 0, time.UTC)
}

// Detail: tagihan lengkap untuk serializer.
type Detail struct {
	Invoice     db.Invoice
	Items       []db.InvoiceItem
	Payments    []db.ListInvoicePaymentsRow
	Patient     db.Patient
	Session     *db.GetSessionViewRow
	VoucherCode *string
	Receipt     *db.Receipt
}

// canSee: kasir/owner cabang; terapis hanya tagihan home visit miliknya (§5 ◐).
func canSee(p *principal.Principal, q *db.Queries, ctx context.Context, inv db.Invoice) error {
	if !p.InBranch(inv.BranchID) {
		return apperr.NotFound("Tagihan tidak ditemukan.")
	}
	if p.Can(principal.BillingRead) {
		return nil
	}
	if inv.SessionID != nil {
		s, err := q.GetSessionView(ctx, *inv.SessionID)
		if err == nil && s.Session.LocationType == db.LocationTypeHomeVisit && s.Session.TherapistID != nil && *s.Session.TherapistID == p.ID {
			return nil
		}
	}
	return apperr.NotFound("Tagihan tidak ditemukan.")
}

func (s *Service) detail(ctx context.Context, q *db.Queries, inv db.Invoice) (*Detail, error) {
	out := &Detail{Invoice: inv}
	var err error
	if out.Items, err = q.ListInvoiceItems(ctx, inv.ID); err != nil {
		return nil, err
	}
	if out.Payments, err = q.ListInvoicePayments(ctx, inv.ID); err != nil {
		return nil, err
	}
	if out.Patient, err = q.GetPatient(ctx, inv.PatientID); err != nil {
		return nil, err
	}
	if inv.SessionID != nil {
		v, err := q.GetSessionView(ctx, *inv.SessionID)
		if err == nil {
			out.Session = &v
		}
	}
	if inv.VoucherID != nil {
		if code, err := q.VoucherCode(ctx, *inv.VoucherID); err == nil {
			out.VoucherCode = &code
		}
	}
	if r, err := q.GetReceiptByInvoice(ctx, inv.ID); err == nil {
		out.Receipt = &r
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Detail, error) {
	p := principal.From(ctx)
	inv, err := s.d.Q.GetInvoice(ctx, id)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Tagihan tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	if err := canSee(p, s.d.Q, ctx, inv); err != nil {
		return nil, err
	}
	return s.detail(ctx, s.d.Q, inv)
}

// BySession: tagihan sesi (dipakai kartu sesi & offline).
func (s *Service) BySession(ctx context.Context, sessionID uuid.UUID) (*Detail, error) {
	inv, err := s.d.Q.GetInvoiceBySession(ctx, &sessionID)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Tagihan belum ada.")
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, inv.ID)
}

type ListInput struct {
	Status, Method, Q *string
	Date              *time.Time
	BranchID          *uuid.UUID
	CollectedBy       *uuid.UUID
	SessionID         *uuid.UUID
	Cursor            *string
	Limit             *int
}

func (s *Service) List(ctx context.Context, in ListInput) ([]db.ListInvoicesRow, page.Info, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, page.Info{}, apperr.Forbidden("")
	}
	branch := p.BranchID
	if in.BranchID != nil {
		if !p.InBranch(*in.BranchID) {
			return nil, page.Info{}, apperr.Forbidden("")
		}
		branch = *in.BranchID
	}
	c, err := page.Decode(in.Cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(in.Limit)
	params := db.ListInvoicesParams{BranchID: branch, Method: in.Method, CollectedBy: in.CollectedBy, BeforeAt: c.At, BeforeID: c.ID, Lim: int32(lim + 1)}
	if in.Q != nil && strings.TrimSpace(*in.Q) != "" {
		q := strings.TrimSpace(*in.Q)
		params.Q = &q
	}
	if !p.Can(principal.BillingRead) {
		params.HomeVisitOf = &p.ID
	}
	if in.Status != nil && *in.Status != "" {
		for _, x := range strings.Split(*in.Status, ",") {
			if !db.InvoiceStatus(strings.TrimSpace(x)).Valid() {
				return nil, page.Info{}, apperr.Field("status", "Status tidak dikenal.")
			}
			params.Statuses = append(params.Statuses, strings.TrimSpace(x))
		}
	}
	if in.Date != nil {
		d := time.Date(in.Date.Year(), in.Date.Month(), in.Date.Day(), 0, 0, 0, 0, Jakarta)
		e := d.AddDate(0, 0, 1)
		params.DayStart, params.DayEnd = &d, &e
	}
	rows, err := s.d.Q.ListInvoices(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	if in.SessionID != nil {
		var keep []db.ListInvoicesRow
		for _, r := range rows {
			if r.SessionID != nil && *r.SessionID == *in.SessionID {
				keep = append(keep, r)
			}
		}
		rows = keep
	}
	rows, info := page.Trim(rows, lim, func(r db.ListInvoicesRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
	return rows, info, nil
}

// ---- buat ----

type CreateItem struct {
	ServiceID uuid.UUID
	Qty       int
}

type CreateInput struct {
	Kind      string
	PatientID uuid.UUID
	PackageID *uuid.UUID
	StartsOn  *time.Time
	Items     []CreateItem
}

func (s *Service) Create(ctx context.Context, in CreateInput) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(principal.BillingWrite) {
		return nil, apperr.Forbidden("")
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pt, err := q.GetPatient(ctx, in.PatientID)
		if app.IsNoRows(err) || (err == nil && pt.MergedIntoID != nil) {
			return apperr.Field("patient_id", "Pasien tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		inv, err := q.CreateInvoice(ctx, db.CreateInvoiceParams{ID: uuid.New(), BranchID: p.BranchID, PatientID: pt.ID, Kind: db.InvoiceKind(in.Kind)})
		if err != nil {
			return err
		}
		switch in.Kind {
		case "package":
			if in.PackageID == nil {
				return apperr.Field("package_id", "Pilih paket.")
			}
			pk, err := q.GetPackage(ctx, *in.PackageID)
			if app.IsNoRows(err) || (err == nil && !pk.IsActive) {
				return apperr.Field("package_id", "Paket tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			start := day(s.d.Now())
			if in.StartsOn != nil {
				start = time.Date(in.StartsOn.Year(), in.StartsOn.Month(), in.StartsOn.Day(), 0, 0, 0, 0, time.UTC)
			}
			if err := q.AddInvoiceItem(ctx, db.AddInvoiceItemParams{InvoiceID: inv.ID, Kind: db.ItemKindPackage, PackageID: &pk.ID,
				Description: pk.Name, Qty: 1, UnitPrice: pk.Price, Amount: pk.Price}); err != nil {
				return err
			}
			if _, err := q.CreateOwnership(ctx, db.CreateOwnershipParams{PatientID: pt.ID, PackageID: pk.ID, BranchID: p.BranchID,
				InvoiceID: &inv.ID, SessionsTotal: pk.SessionCount, StartsOn: start, ExpiresOn: start.AddDate(0, 0, int(pk.ValidDays)-1)}); err != nil {
				return err
			}
		case "manual":
			if len(in.Items) == 0 {
				return apperr.Field("items", "Tambahkan minimal 1 layanan.")
			}
			for i, it := range in.Items {
				sv, err := q.GetService(ctx, it.ServiceID)
				if app.IsNoRows(err) {
					return apperr.Field("items", "Layanan tidak ditemukan.")
				}
				if err != nil {
					return err
				}
				if it.Qty < 1 {
					it.Qty = 1
				}
				if err := q.AddInvoiceItem(ctx, db.AddInvoiceItemParams{InvoiceID: inv.ID, Kind: db.ItemKindService, ServiceID: &sv.ID,
					Description: sv.Name, Qty: int32(it.Qty), UnitPrice: sv.Price, Amount: int64(it.Qty) * sv.Price, SortOrder: int32(i)}); err != nil {
					return err
				}
			}
		default:
			return apperr.Field("kind", "Jenis tagihan: package atau manual.")
		}
		inv, err = s.recalc(ctx, q, inv, nil)
		if err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "invoice", ObjectID: inv.ID.String(),
			PatientID: &pt.ID, BranchID: &p.BranchID, Meta: map[string]any{"kind": in.Kind}}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}

// ---- hitung ulang (§6.4.4: subtotal → harga member → voucher → diskon manual → poin → total) ----

type discountChange struct {
	voucherID    *uuid.UUID
	setVoucher   bool
	manualAmount int64
	manualReason *string
	manualStatus string
	setManual    bool
	pointsUsed   int32
	setPoints    bool
}

type pointsRules struct {
	EarnPerRupiah    int64 `json:"earn_per_rupiah"`
	PointValue       int64 `json:"point_value"`
	MaxRedeemPercent int64 `json:"max_redeem_percent"`
	ExpiryDays       int   `json:"expiry_days"`
}

func (s *Service) points(ctx context.Context) pointsRules {
	var r pointsRules
	_, _ = s.d.ConfigValue(ctx, "points_rules", &r)
	return r
}

// memberPricing: harga member berlaku bila diaktifkan owner. TODO(workshop): definisi "member" (§18 no. 5);
// sementara = pasien dengan paket aktif bila app_config.member_pricing.enabled = true.
func (s *Service) memberPricing(ctx context.Context, q *db.Queries, patientID uuid.UUID) (bool, error) {
	var cfg struct {
		Enabled bool `json:"enabled"`
	}
	if _, err := s.d.ConfigValue(ctx, "member_pricing", &cfg); err != nil || !cfg.Enabled {
		return false, err
	}
	return q.ActiveMember(ctx, patientID)
}

func (s *Service) recalc(ctx context.Context, q *db.Queries, inv db.Invoice, ch *discountChange) (db.Invoice, error) {
	items, err := q.ListInvoiceItems(ctx, inv.ID)
	if err != nil {
		return inv, err
	}
	var subtotal, member int64
	isMember, err := s.memberPricing(ctx, q, inv.PatientID)
	if err != nil {
		return inv, err
	}
	for _, it := range items {
		subtotal += it.Amount
		if isMember && it.Kind == db.ItemKindService && it.ServiceID != nil {
			sv, err := q.GetService(ctx, *it.ServiceID)
			if err == nil && sv.MemberPrice != nil && *sv.MemberPrice < it.UnitPrice {
				member += int64(it.Qty) * (it.UnitPrice - *sv.MemberPrice)
			}
		}
	}
	voucherID, manual, manualReason, points := inv.VoucherID, inv.ManualDiscount, inv.ManualDiscountReason, inv.PointsUsed
	manualStatus := "none"
	if inv.ManualDiscountStatus != nil {
		manualStatus = *inv.ManualDiscountStatus
	}
	if ch != nil {
		if ch.setVoucher {
			voucherID = ch.voucherID
		}
		if ch.setManual {
			manual, manualReason, manualStatus = ch.manualAmount, ch.manualReason, ch.manualStatus
		}
		if ch.setPoints {
			points = ch.pointsUsed
		}
	}
	base := subtotal - member
	var voucherDisc int64
	if voucherID != nil {
		v, err := q.GetVoucherForUpdate(ctx, *voucherID)
		if err != nil {
			return inv, err
		}
		voucherDisc = voucherAmount(v, base, items)
	}
	afterVoucher := max(base-voucherDisc, 0)
	if manual > afterVoucher {
		manual = afterVoucher
	}
	// Diskon yang ditolak tidak mengurangi total.
	effManual := manual
	if manualStatus == "rejected" {
		effManual = 0
	}
	beforePoints := afterVoucher - effManual
	rules := s.points(ctx)
	var pointsDisc int64
	if points > 0 {
		if rules.PointValue <= 0 {
			return inv, apperr.Field("points_to_use", "Aturan poin belum diatur owner.")
		}
		pointsDisc = int64(points) * rules.PointValue
		if limit := beforePoints * rules.MaxRedeemPercent / 100; pointsDisc > limit {
			return inv, apperr.New(422, "points_insufficient", fmt.Sprintf("Poin maksimal %d%% dari total.", rules.MaxRedeemPercent))
		}
	}
	total := max(beforePoints-pointsDisc, 0)
	return q.SaveInvoiceTotals(ctx, db.SaveInvoiceTotalsParams{ID: inv.ID, Subtotal: subtotal, MemberDiscount: member,
		VoucherID: voucherID, VoucherDiscount: voucherDisc, ManualDiscount: manual, ManualDiscountReason: manualReason,
		ManualDiscountStatus: &manualStatus, PointsUsed: points, PointsDiscount: pointsDisc, Total: total})
}

func voucherAmount(v db.Voucher, base int64, items []db.InvoiceItem) int64 {
	eligible := base
	if len(v.ServiceIds) > 0 {
		eligible = 0
		for _, it := range items {
			if it.ServiceID == nil {
				continue
			}
			for _, sid := range v.ServiceIds {
				if sid == *it.ServiceID {
					eligible += it.Amount
				}
			}
		}
		eligible = min(eligible, base)
	}
	var d int64
	if v.Type == db.DiscountTypePercent {
		d = eligible * v.Value / 100
	} else {
		d = v.Value
	}
	return min(d, eligible)
}

// checkVoucher: aktif, periode, cabang, layanan, minimum, kuota total & per pasien (§8 Voucher).
func (s *Service) checkVoucher(ctx context.Context, q *db.Queries, code string, inv db.Invoice) (db.Voucher, int64, error) {
	v, err := q.GetVoucherByCode(ctx, strings.ToUpper(strings.TrimSpace(code)))
	if app.IsNoRows(err) {
		return v, 0, apperr.Field("voucher_code", "Kode voucher tidak dikenal.")
	}
	if err != nil {
		return v, 0, err
	}
	now := s.d.Now()
	switch {
	case !v.IsActive || now.Before(v.StartsAt) || !now.Before(v.EndsAt):
		return v, 0, apperr.Field("voucher_code", "Voucher tidak berlaku saat ini.")
	case len(v.BranchIds) > 0 && !containsID(v.BranchIds, inv.BranchID):
		return v, 0, apperr.Field("voucher_code", "Voucher tidak berlaku di cabang ini.")
	case inv.Subtotal < v.MinAmount:
		return v, 0, apperr.Field("voucher_code", fmt.Sprintf("Minimal belanja Rp%d.", v.MinAmount))
	}
	u, err := q.VoucherUsage(ctx, db.VoucherUsageParams{VoucherID: v.ID, PatientID: inv.PatientID})
	if err != nil {
		return v, 0, err
	}
	if v.QuotaTotal != nil && u.Total >= *v.QuotaTotal {
		return v, 0, apperr.Field("voucher_code", "Kuota voucher habis.")
	}
	if v.QuotaPerPatient != nil && u.ByPatient >= *v.QuotaPerPatient {
		return v, 0, apperr.Field("voucher_code", "Pasien ini sudah memakai voucher ini.")
	}
	items, err := q.ListInvoiceItems(ctx, inv.ID)
	if err != nil {
		return v, 0, err
	}
	d := voucherAmount(v, inv.Subtotal-inv.MemberDiscount, items)
	if d == 0 {
		return v, 0, apperr.Field("voucher_code", "Voucher tidak berlaku untuk layanan ini.")
	}
	return v, d, nil
}

func containsID(a []uuid.UUID, id uuid.UUID) bool {
	for _, x := range a {
		if x == id {
			return true
		}
	}
	return false
}

// ValidateVoucher (GET /vouchers/validate).
func (s *Service) ValidateVoucher(ctx context.Context, code string, invoiceID uuid.UUID) (bool, int64, string, error) {
	inv, err := s.Get(ctx, invoiceID)
	if err != nil {
		return false, 0, "", err
	}
	_, d, err := s.checkVoucher(ctx, s.d.Q, code, inv.Invoice)
	if e, ok := err.(*apperr.Error); ok && e.Code == "validation" {
		return false, 0, e.Message, nil
	}
	if err != nil {
		return false, 0, "", err
	}
	return true, d, "", nil
}

// ---- ubah (draft; diskon & poin juga saat belum bayar) ----

type UpdateItem struct {
	Kind        string
	ServiceID   *uuid.UUID
	Qty         int
	Description *string
	UnitPrice   *int64 // hanya untuk adjustment
}

type ManualDiscount struct {
	Type   string
	Value  int64
	Reason string
}

type UpdateInput struct {
	Items          *[]UpdateItem
	VoucherCode    **string
	ManualDiscount **ManualDiscount
	PointsToUse    **int
}

func (s *Service) closedFor(ctx context.Context, q *db.Queries, inv db.Invoice) error {
	p := principal.From(ctx)
	if p.HasRole(principal.Owner) || inv.BusinessDate == nil {
		return nil
	}
	closed, err := q.CashClosingExists(ctx, db.CashClosingExistsParams{BranchID: inv.BranchID, BusinessDate: *inv.BusinessDate})
	if err != nil {
		return err
	}
	if closed {
		return apperr.Conflict("cash_closed", "Kas hari itu sudah ditutup. Minta owner untuk koreksi.")
	}
	return nil
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in UpdateInput, ifMatch *int) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(principal.BillingWrite) {
		return nil, apperr.Forbidden("")
	}
	var out *Detail
	var approvalNeeded *db.Invoice
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		inv, err := q.GetInvoiceForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && !p.InBranch(inv.BranchID)) {
			return apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if ifMatch != nil && int32(*ifMatch) != inv.Version {
			return apperr.Conflict("edit_conflict", "Tagihan sudah diubah. Muat ulang dulu.")
		}
		draft := inv.Status == db.InvoiceStatusDraft
		unpaid := inv.Status == db.InvoiceStatusUnpaid
		if in.Items != nil && !draft {
			return apperr.Conflict("invalid_transition", "Item terkunci setelah tagihan diterbitkan.")
		}
		if !draft && !unpaid {
			return apperr.Conflict("invalid_transition", "Tagihan ini tidak bisa diubah lagi.")
		}
		if in.Items != nil {
			if err := q.DeleteInvoiceItems(ctx, id); err != nil {
				return err
			}
			for i, it := range *in.Items {
				if it.Qty < 1 {
					it.Qty = 1
				}
				desc := strings.TrimSpace(deref(it.Description))
				var unit int64
				var svcID *uuid.UUID
				switch it.Kind {
				case "service", "extra_point", "injury_surcharge":
					if it.ServiceID == nil {
						return apperr.Field("items", "Pilih layanan.")
					}
					sv, err := q.GetService(ctx, *it.ServiceID)
					if app.IsNoRows(err) {
						return apperr.Field("items", "Layanan tidak ditemukan.")
					}
					if err != nil {
						return err
					}
					svcID = &sv.ID
					unit = map[string]int64{"service": sv.Price, "extra_point": sv.PricePerExtraPoint, "injury_surcharge": sv.InjurySurcharge}[it.Kind]
					if desc == "" {
						desc = map[string]string{"service": sv.Name, "extra_point": "Titik tambahan", "injury_surcharge": "Tambahan cedera"}[it.Kind]
					}
				case "transport", "adjustment":
					if it.UnitPrice == nil {
						return apperr.Field("items", "Isi nominal.")
					}
					unit = *it.UnitPrice
					if desc == "" {
						return apperr.Field("items", "Isi keterangan item.")
					}
				default:
					return apperr.Field("items", "Jenis item tidak dikenal.")
				}
				if unit < 0 {
					return apperr.Field("items", "Nominal tidak boleh negatif.")
				}
				if err := q.AddInvoiceItem(ctx, db.AddInvoiceItemParams{InvoiceID: id, Kind: db.ItemKind(it.Kind), ServiceID: svcID,
					Description: desc, Qty: int32(it.Qty), UnitPrice: unit, Amount: int64(it.Qty) * unit, SortOrder: int32(i)}); err != nil {
					return err
				}
			}
			if inv, err = s.recalc(ctx, q, inv, nil); err != nil {
				return err
			}
		}
		ch := &discountChange{}
		if in.VoucherCode != nil {
			ch.setVoucher = true
			if *in.VoucherCode != nil && strings.TrimSpace(**in.VoucherCode) != "" {
				v, _, err := s.checkVoucher(ctx, q, **in.VoucherCode, inv)
				if err != nil {
					return err
				}
				ch.voucherID = &v.ID
			}
		}
		if in.ManualDiscount != nil {
			ch.setManual = true
			ch.manualStatus = "none"
			if md := *in.ManualDiscount; md != nil && md.Value > 0 {
				if !p.Can(principal.DiscountManual) {
					return apperr.Forbidden("")
				}
				reason := strings.TrimSpace(md.Reason)
				if reason == "" {
					return apperr.Field("manual_discount.reason", "Tulis alasan diskon.")
				}
				base := inv.Subtotal - inv.MemberDiscount - inv.VoucherDiscount
				amount := md.Value
				pct := int64(0)
				if md.Type == "percent" {
					if md.Value > 100 {
						return apperr.Field("manual_discount.value", "Maksimal 100%.")
					}
					amount, pct = base*md.Value/100, md.Value
				} else if base > 0 {
					pct = md.Value * 100 / base
				}
				ch.manualAmount, ch.manualReason = amount, &reason
				ch.manualStatus = "approved"
				// Di atas batas → persetujuan owner; owner sendiri langsung disetujui (§8 Diskon manual).
				var th struct {
					Percent int64 `json:"percent"`
					Amount  int64 `json:"amount"`
				}
				_, _ = s.d.ConfigValue(ctx, "discount_approval_threshold", &th)
				over := (th.Percent > 0 && pct > th.Percent) || (th.Amount > 0 && amount > th.Amount)
				if over && !p.Can(principal.ApprovalsDecide) {
					ch.manualStatus = "pending_approval"
				}
			}
		}
		if in.PointsToUse != nil {
			ch.setPoints = true
			if pts := *in.PointsToUse; pts != nil && *pts > 0 {
				bal, err := q.PointsBalance(ctx, inv.PatientID)
				if err != nil {
					return err
				}
				if int32(*pts) > bal {
					return apperr.New(422, "points_insufficient", fmt.Sprintf("Poin belum cukup. Saldo: %d poin.", bal)).
						WithDetails(map[string]any{"balance": bal})
				}
				ch.pointsUsed = int32(*pts)
			}
		}
		if inv, err = s.recalc(ctx, q, inv, ch); err != nil {
			return err
		}
		if ch.setManual && ch.manualStatus == "pending_approval" {
			cp := inv
			approvalNeeded = &cp
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "invoice", ObjectID: id.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"total": inv.Total, "manual_discount": inv.ManualDiscount}}); err != nil {
			return err
		}
		if approvalNeeded != nil {
			if err := s.requestApproval(ctx, q, db.ApprovalTypeManualDiscount, inv.BranchID, "invoice", inv.ID, map[string]any{
				"invoice_number": inv.Number, "amount": inv.ManualDiscount, "reason": deref(inv.ManualDiscountReason), "total": inv.Total}); err != nil {
				return err
			}
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// ---- terbit & batal ----

func (s *Service) issue(ctx context.Context, q *db.Queries, inv db.Invoice) (db.Invoice, error) {
	p := principal.From(ctx)
	items, err := q.ListInvoiceItems(ctx, inv.ID)
	if err != nil {
		return inv, err
	}
	if len(items) == 0 {
		return inv, apperr.Conflict("invalid_transition", "Tagihan belum punya item.")
	}
	br, err := q.GetBranch(ctx, inv.BranchID)
	if err != nil {
		return inv, err
	}
	prefix := fmt.Sprintf("INV-%s-%s-", br.Code, s.d.Now().In(Jakarta).Format("0601"))
	if err := q.LockKey(ctx, prefix); err != nil {
		return inv, err
	}
	n, err := q.NextInvoiceSeq(ctx, db.NextInvoiceSeqParams{BranchID: inv.BranchID, Prefix: prefix})
	if err != nil {
		return inv, err
	}
	number := fmt.Sprintf("%s%05d", prefix, n)
	var by *uuid.UUID
	if p.IsStaff() {
		by = &p.ID
	}
	inv, err = q.IssueInvoice(ctx, db.IssueInvoiceParams{ID: inv.ID, Number: &number, IssuedBy: by})
	if err != nil {
		return inv, err
	}
	// Tagihan Rp0 (mis. diskon penuh) langsung lunas.
	if inv.Total == 0 {
		inv, err = q.AddInvoicePaid(ctx, db.AddInvoicePaidParams{ID: inv.ID, Amount: 0, BusinessDate: day(s.d.Now())})
		if err != nil {
			return inv, err
		}
		if err := s.afterPaid(ctx, q, inv); err != nil {
			return inv, err
		}
	}
	return inv, app.Audit(ctx, q, app.AuditEntry{Action: "issue", ObjectType: "invoice", ObjectID: inv.ID.String(),
		PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"number": number, "total": inv.Total}})
}

func (s *Service) Issue(ctx context.Context, id uuid.UUID) (*Detail, error) {
	p := principal.From(ctx)
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		inv, err := q.GetInvoiceForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if err := canSee(p, q, ctx, inv); err != nil {
			return err
		}
		if !p.Can(principal.BillingWrite) && !p.Can(principal.TransitionStartFinish) {
			return apperr.Forbidden("")
		}
		if inv.Status != db.InvoiceStatusDraft {
			return apperr.Conflict("invalid_transition", "Tagihan sudah diterbitkan.")
		}
		if inv, err = s.issue(ctx, q, inv); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}

func (s *Service) Cancel(ctx context.Context, id uuid.UUID, reason string) (*Detail, error) {
	p := principal.From(ctx)
	reason = strings.TrimSpace(reason)
	if !p.Can(principal.BillingWrite) {
		return nil, apperr.Forbidden("")
	}
	if reason == "" {
		return nil, apperr.Field("reason", "Tulis alasan pembatalan.")
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		inv, err := q.GetInvoiceForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && !p.InBranch(inv.BranchID)) {
			return apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if inv.Status != db.InvoiceStatusDraft && inv.Status != db.InvoiceStatusUnpaid {
			return apperr.Conflict("invalid_transition", "Tagihan yang sudah dibayar dibatalkan lewat refund.")
		}
		if pending, err := q.PendingPaymentExists(ctx, id); err != nil {
			return err
		} else if pending {
			return apperr.Conflict("payment_double_guard", "Masih ada pembayaran yang menunggu. Batalkan QR/VA dulu.")
		}
		if err := s.closedFor(ctx, q, inv); err != nil {
			return err
		}
		if inv, err = q.CancelInvoice(ctx, db.CancelInvoiceParams{ID: id, CancelReason: &reason}); err != nil {
			return err
		}
		if inv.Kind == db.InvoiceKindPackage {
			if err := q.RefundOwnershipsForInvoice(ctx, &inv.ID); err != nil {
				return err
			}
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "cancel", ObjectType: "invoice", ObjectID: id.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"reason": reason}}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}

func (s *Service) requestApproval(ctx context.Context, q *db.Queries, t db.ApprovalType, branch uuid.UUID, subjectType string, subject uuid.UUID, payload map[string]any) error {
	p := principal.From(ctx)
	if exists, err := q.PendingApprovalExists(ctx, db.PendingApprovalExistsParams{Type: t, SubjectID: subject}); err != nil || exists {
		return err
	}
	raw, _ := json.Marshal(payload)
	var by *uuid.UUID
	if p != nil {
		by = &p.ID
	}
	apID, err := q.CreateApproval(ctx, db.CreateApprovalParams{Type: t, BranchID: &branch, SubjectType: subjectType, SubjectID: subject, Payload: raw, RequestedBy: by})
	if err != nil {
		return err
	}
	owners, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleOwner, BranchID: &branch})
	if err != nil {
		return err
	}
	title := map[db.ApprovalType]string{db.ApprovalTypeManualDiscount: "Persetujuan diskon", db.ApprovalTypeRefund: "Persetujuan refund",
		db.ApprovalTypeCashDifference: "Selisih kas", db.ApprovalTypeTransferVerification: "Verifikasi transfer"}[t]
	return notifyStaff(ctx, q, owners, "approval.new", title, "Ada permintaan yang menunggu keputusanmu.", "onelotus://approvals/"+apID.String(),
		map[string]any{"approval_id": apID})
}

// PatientInvoices: tagihan milik pasien (aplikasi pasien, PS-13), tanpa draft.
// PatientInvoice: satu tagihan milik pasien yang sedang dilayani (halaman bayar form web).
func (s *Service) PatientInvoice(ctx context.Context, id uuid.UUID) (*Detail, error) {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return nil, apperr.Forbidden("")
	}
	inv, err := s.d.Q.GetInvoice(ctx, id)
	if app.IsNoRows(err) || (err == nil && inv.PatientID != *p.PatientID) {
		return nil, apperr.NotFound("Tagihan tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, s.d.Q, inv)
}

func (s *Service) PatientInvoices(ctx context.Context, status *string) ([]*Detail, error) {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return nil, apperr.Forbidden("")
	}
	var st []string
	if status != nil && *status != "" {
		st = strings.Split(*status, ",")
	}
	rows, err := s.d.Q.PatientInvoices(ctx, db.PatientInvoicesParams{PatientID: *p.PatientID, Statuses: st})
	if err != nil {
		return nil, err
	}
	// Rincian tiap tagihan (item, pembayaran, struk, …) dimuat paralel: berurutan = ±6 query × N tagihan
	// bolak-balik ke database, yang membuat layar Paket & pembayaran lambat.
	out := make([]*Detail, len(rows))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4) // pool DB = 10 koneksi; sisakan untuk request lain
	for i, inv := range rows {
		g.Go(func() error {
			d, err := s.detail(gctx, s.d.Q, inv)
			if err != nil {
				return err
			}
			out[i] = d
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

// PurchasePackage (PS-15): tagihan paket diterbitkan untuk pasien; paket aktif setelah lunas.
func (s *Service) PurchasePackage(ctx context.Context, packageID uuid.UUID) (*Detail, error) {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return nil, apperr.Forbidden("")
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pk, err := q.GetPackage(ctx, packageID)
		if app.IsNoRows(err) || (err == nil && !pk.IsActive) {
			return apperr.Field("package_id", "Paket tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		pt, err := q.GetPatient(ctx, *p.PatientID)
		if err != nil {
			return err
		}
		branch := uuid.Nil
		if pt.HomeBranchID != nil {
			branch = *pt.HomeBranchID
		}
		if branch == uuid.Nil {
			bs, err := q.ActiveBranches(ctx)
			if err != nil || len(bs) == 0 {
				return apperr.Conflict("conflict", "Cabang tidak tersedia.")
			}
			branch = bs[0].ID
		}
		inv, err := q.CreateInvoice(ctx, db.CreateInvoiceParams{ID: uuid.New(), BranchID: branch, PatientID: pt.ID, Kind: db.InvoiceKindPackage})
		if err != nil {
			return err
		}
		if err := q.AddInvoiceItem(ctx, db.AddInvoiceItemParams{InvoiceID: inv.ID, Kind: db.ItemKindPackage, PackageID: &pk.ID,
			Description: pk.Name, Qty: 1, UnitPrice: pk.Price, Amount: pk.Price}); err != nil {
			return err
		}
		start := day(s.d.Now())
		if _, err := q.CreateOwnership(ctx, db.CreateOwnershipParams{PatientID: pt.ID, PackageID: pk.ID, BranchID: branch, InvoiceID: &inv.ID,
			SessionsTotal: pk.SessionCount, StartsOn: start, ExpiresOn: start.AddDate(0, 0, int(pk.ValidDays)-1)}); err != nil {
			return err
		}
		if inv, err = s.recalc(ctx, q, inv, nil); err != nil {
			return err
		}
		if inv, err = s.issue(ctx, q, inv); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}

// CreateForSession: menerbitkan tagihan sesi langsung saat pasien booking di klinik agar pasien bisa langsung bayar via PG (Tripay).
func (s *Service) CreateForSession(ctx context.Context, sessionID uuid.UUID) (*Detail, error) {
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if existing, err := q.GetInvoiceBySession(ctx, &sessionID); err == nil {
			out, err = s.detail(ctx, q, existing)
			return err
		}
		v, err := q.GetSessionView(ctx, sessionID)
		if err != nil {
			return err
		}
		sv, err := q.GetService(ctx, v.Session.ServiceID)
		if err != nil {
			return err
		}
		inv, err := q.CreateInvoice(ctx, db.CreateInvoiceParams{
			ID:        uuid.New(),
			BranchID:  v.Session.BranchID,
			PatientID: v.Session.PatientID,
			SessionID: &sessionID,
			Kind:      db.InvoiceKindSession,
		})
		if err != nil {
			return err
		}
		if err := q.AddInvoiceItem(ctx, db.AddInvoiceItemParams{
			InvoiceID:   inv.ID,
			Kind:        db.ItemKindService,
			ServiceID:   &sv.ID,
			Description: sv.Name,
			Qty:         1,
			UnitPrice:   sv.Price,
			Amount:      sv.Price,
		}); err != nil {
			return err
		}
		if inv, err = s.recalc(ctx, q, inv, nil); err != nil {
			return err
		}
		if inv, err = s.issue(ctx, q, inv); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, inv)
		return err
	})
	return out, err
}
