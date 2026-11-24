// Package principal: identitas pemanggil (staf/pasien) di context request dan izin efektif (backend-spec §5).
package principal

import (
	"context"
	"slices"
	"sort"

	"github.com/google/uuid"
)

type Role string

const (
	Owner     Role = "owner"
	Admin     Role = "admin"
	Therapist Role = "therapist"
	Cashier   Role = "cashier"
)

// Izin (§5). Akhiran _own / _assigned = dibatasi data milik sendiri; dicek lagi di service.
const (
	SessionsReadAll        = "sessions.read_all"
	SessionsReadOwn        = "sessions.read_own"
	SessionsWrite          = "sessions.write"
	SessionsRequestMove    = "sessions.request_reschedule"
	TransitionArrive       = "sessions.transition.arrive"
	TransitionStartFinish  = "sessions.transition.start_complete" // hanya sesi sendiri
	TransitionNoShow       = "sessions.transition.no_show"
	TransitionCancel       = "sessions.transition.cancel"
	PatientsRead           = "patients.read"
	PatientsReadAssigned   = "patients.read_assigned"
	PatientsContactRead    = "patients.contact.read"
	PatientsWrite          = "patients.write"
	PatientsArchive        = "patients.archive"
	PatientsMerge          = "patients.merge"
	PatientsRestore        = "patients.restore"
	RecordsWrite           = "records.write"
	RecordsReadFull        = "records.read_full"
	RecordsReadSummary     = "records.read_summary"
	XrayRead               = "attachments.xray.read"
	BillingRead            = "billing.read"
	BillingWrite           = "billing.write"
	PaymentsCreate         = "payments.create"
	DiscountManual         = "discount.manual"
	PaymentsVerifyTransfer = "payments.verify_transfer"
	RefundsCreate          = "refunds.create"
	CashClose              = "cash.close"
	CashRead               = "cash.read"
	CommissionsReadOwn     = "commissions.read_own"
	CommissionsManage      = "commissions.manage"
	ReportsRead            = "reports.read"
	ExportsCreate          = "exports.create"
	SettingsManage         = "settings.manage"
	StaffManage            = "staff.manage"
	AuditRead              = "audit.read"
	ApprovalsDecide        = "approvals.decide"
	ScheduleOwn            = "schedule.own" // blok jam, cuti, minta pindah jadwal (terapis)
	TemplatesRead          = "templates.read"
)

// Peran Admin klinik menunggu workshop (§18 no. 1): sementara = owner tanpa laporan keuangan & harga.
// TODO(workshop): batas akses Admin.
var rolePerms = map[Role][]string{
	Owner: {
		SessionsReadAll, SessionsWrite, TransitionArrive, TransitionNoShow, TransitionCancel,
		PatientsRead, PatientsContactRead, PatientsWrite, PatientsArchive, PatientsMerge, PatientsRestore,
		RecordsReadFull, XrayRead, BillingRead, BillingWrite, PaymentsCreate, DiscountManual,
		PaymentsVerifyTransfer, RefundsCreate, CashRead, CommissionsManage, ReportsRead, ExportsCreate,
		SettingsManage, StaffManage, AuditRead, ApprovalsDecide, TemplatesRead,
	},
	Admin: {
		SessionsReadAll, SessionsWrite, TransitionArrive, TransitionNoShow, TransitionCancel,
		PatientsRead, PatientsContactRead, PatientsWrite, PatientsArchive, PatientsMerge, PatientsRestore,
		RecordsReadFull, XrayRead, BillingRead, BillingWrite, PaymentsCreate, DiscountManual,
		PaymentsVerifyTransfer, RefundsCreate, CashClose, CashRead, ExportsCreate, SettingsManage,
		StaffManage, AuditRead, TemplatesRead,
	},
	// Laravel: terapis (peran "user") membuka menu yang sama dengan admin kecuali User Management & nomor HP pasien.
	// Izin sesi/booking dibutuhkan untuk menyetujui Formulir (booking yang menunggu langsung diterima).
	Therapist: {
		SessionsReadAll, SessionsWrite, SessionsRequestMove, TransitionArrive, TransitionStartFinish, TransitionNoShow,
		TransitionCancel, PatientsRead, PatientsWrite, RecordsWrite, RecordsReadFull, XrayRead, CommissionsReadOwn,
		ScheduleOwn, TemplatesRead,
	},
	Cashier: {
		SessionsReadAll, SessionsWrite, TransitionArrive, TransitionNoShow, TransitionCancel,
		PatientsRead, PatientsContactRead, PatientsWrite, PatientsArchive, RecordsReadSummary,
		BillingRead, BillingWrite, PaymentsCreate, DiscountManual, PaymentsVerifyTransfer, RefundsCreate,
		CashClose, CashRead, TemplatesRead,
	},
}

// Permissions: gabungan izin dari peran yang dimiliki (terurut, tanpa duplikat).
func Permissions(roles []Role) []string {
	set := map[string]bool{}
	for _, r := range roles {
		for _, p := range rolePerms[r] {
			set[p] = true
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Principal: hasil autentikasi untuk satu request.
type Principal struct {
	Type      string // "staff" / "patient"
	ID        uuid.UUID
	SessionID uuid.UUID
	DeviceID  string
	// Staf: peran di cabang aktif (X-Branch-Id) dan cabang yang dipegang.
	BranchID           uuid.UUID
	Roles              []Role
	BranchIDs          []uuid.UUID
	MustChangePassword bool
	// Pasien: data pasien yang tertaut ke akun (nil = belum ditautkan / daftar).
	PatientID *uuid.UUID
	perms     map[string]bool
}

func (p *Principal) SetRoles(roles []Role) {
	p.Roles = roles
	p.perms = map[string]bool{}
	for _, s := range Permissions(roles) {
		p.perms[s] = true
	}
}

func (p *Principal) IsStaff() bool   { return p != nil && p.Type == "staff" }
func (p *Principal) IsPatient() bool { return p != nil && p.Type == "patient" }
func (p *Principal) Can(perm string) bool {
	return p != nil && p.perms[perm]
}
func (p *Principal) HasRole(r Role) bool { return p != nil && slices.Contains(p.Roles, r) }

// InBranch: staf memegang cabang ini (peran apa pun).
func (p *Principal) InBranch(id uuid.UUID) bool { return p != nil && slices.Contains(p.BranchIDs, id) }

type ctxKey struct{}

func With(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// Request meta untuk audit log.
type Meta struct {
	RequestID string
	IP        string
	DeviceID  string
	AppVer    string
	UserAgent string
}

type metaKey struct{}

func WithMeta(ctx context.Context, m Meta) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}
func MetaFrom(ctx context.Context) Meta {
	m, _ := ctx.Value(metaKey{}).(Meta)
	return m
}
