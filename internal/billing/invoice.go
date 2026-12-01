// Package billing: tagihan, pembayaran (tunai/paket/poin/transfer/Tripay), struk, refund, piutang (§7.2, §8, §10).
package billing

import (
	"context"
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
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/storage"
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
	if r, err := q.GetReceiptByInvoice(ctx, inv.ID); err == nil {
		out.Receipt = &r
	}
	return out, nil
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

// ---- hitung ulang: subtotal → harga member → diskon manual → total ----

type discountChange struct {
	manualAmount int64
	manualReason *string
	manualStatus string
	setManual    bool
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
	manual, manualReason := inv.ManualDiscount, inv.ManualDiscountReason
	manualStatus := "none"
	if inv.ManualDiscountStatus != nil {
		manualStatus = *inv.ManualDiscountStatus
	}
	if ch != nil && ch.setManual {
		manual, manualReason, manualStatus = ch.manualAmount, ch.manualReason, ch.manualStatus
	}
	// Tanpa voucher & poin (fitur tidak dipakai): total = subtotal − harga member − diskon manual.
	base := subtotal - member
	if manual > base {
		manual = base
	}
	// Diskon yang ditolak tidak mengurangi total.
	effManual := manual
	if manualStatus == "rejected" {
		effManual = 0
	}
	total := max(base-effManual, 0)
	return q.SaveInvoiceTotals(ctx, db.SaveInvoiceTotalsParams{ID: inv.ID, Subtotal: subtotal, MemberDiscount: member,
		VoucherID: nil, VoucherDiscount: 0, ManualDiscount: manual, ManualDiscountReason: manualReason,
		ManualDiscountStatus: &manualStatus, PointsUsed: 0, PointsDiscount: 0, Total: total})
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
	// Rincian tiap tagihan (item, pembayaran, sesi, struk) dimuat sekaligus dalam satu batch: dulu ±5 query × N
	// tagihan bolak-balik ke database, yang membuat layar Paket & pembayaran lambat. Isi sama dengan [detail];
	// pasien semua tagihan sama (milik pemanggil) sehingga cukup dimuat sekali.
	out := make([]*Detail, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	type errs struct{ items, pays, sess, rc error }
	e := make([]errs, len(rows))
	var ptErr error
	var pt db.Patient
	calls := []db.Call{func(q *db.Queries) { pt, ptErr = q.GetPatient(ctx, *p.PatientID) }}
	for i, inv := range rows {
		d := &Detail{Invoice: inv}
		out[i] = d
		var sv db.GetSessionViewRow
		var rc db.Receipt
		calls = append(calls,
			func(q *db.Queries) { d.Items, e[i].items = q.ListInvoiceItems(ctx, inv.ID) },
			func(q *db.Queries) { d.Payments, e[i].pays = q.ListInvoicePayments(ctx, inv.ID) },
			func(q *db.Queries) {
				if rc, e[i].rc = q.GetReceiptByInvoice(ctx, inv.ID); e[i].rc == nil {
					d.Receipt = &rc
				}
			})
		if inv.SessionID != nil {
			calls = append(calls, func(q *db.Queries) {
				if sv, e[i].sess = q.GetSessionView(ctx, *inv.SessionID); e[i].sess == nil {
					d.Session = &sv
				}
			})
		}
	}
	if err := s.d.Q.Pipeline(ctx, calls...); err != nil {
		return nil, err
	}
	if ptErr != nil {
		return nil, ptErr
	}
	for i, d := range out {
		if e[i].items != nil {
			return nil, e[i].items
		}
		if e[i].pays != nil {
			return nil, e[i].pays
		}
		d.Patient = pt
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
