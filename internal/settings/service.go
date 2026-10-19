// Package settings: pengaturan owner (OW-10..17): paket, voucher, aturan komisi, pengumuman, cabang & ruang, poin.
// Angka bisnis (harga, komisi, poin) diisi owner; tidak ada nilai bawaan yang dikarang (§18).
package settings

import (
	"context"
	"encoding/json"
	"regexp"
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

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

func manage(ctx context.Context) (*principal.Principal, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SettingsManage) {
		return nil, apperr.Forbidden("")
	}
	return p, nil
}

func isUnique(err error) bool { return err != nil && strings.Contains(err.Error(), "23505") }

// ---- paket ----

type PackageInput struct {
	Name         string
	ServiceIDs   []uuid.UUID
	BranchIDs    []uuid.UUID
	SessionCount int
	ValidDays    int
	Price        int64
	IsActive     bool
}

func (s *Service) Packages(ctx context.Context) ([]db.ListPackagesRow, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, apperr.Forbidden("")
	}
	if p.Can(principal.SettingsManage) {
		return s.d.Q.ListPackages(ctx, db.ListPackagesParams{IncludeInactive: true})
	}
	return s.d.Q.ListPackages(ctx, db.ListPackagesParams{BranchID: &p.BranchID})
}

func (s *Service) findPackage(ctx context.Context, q *db.Queries, id uuid.UUID) (db.ListPackagesRow, error) {
	rows, err := q.ListPackages(ctx, db.ListPackagesParams{IncludeInactive: true})
	if err != nil {
		return db.ListPackagesRow{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return db.ListPackagesRow{}, apperr.NotFound("Paket tidak ditemukan.")
}

func (s *Service) SavePackage(ctx context.Context, id *uuid.UUID, in PackageInput, ifMatch *int) (db.ListPackagesRow, error) {
	p, err := manage(ctx)
	if err != nil {
		return db.ListPackagesRow{}, err
	}
	f := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	if len([]rune(in.Name)) < 2 {
		f["name"] = "Isi nama paket."
	}
	if in.SessionCount < 1 {
		f["session_count"] = "Minimal 1 sesi."
	}
	if in.ValidDays < 1 {
		f["valid_days"] = "Masa berlaku minimal 1 hari."
	}
	if in.Price < 0 {
		f["price"] = "Harga tidak boleh negatif."
	}
	if len(in.ServiceIDs) == 0 {
		f["service_ids"] = "Pilih minimal 1 layanan."
	}
	if len(f) > 0 {
		return db.ListPackagesRow{}, apperr.Validation(f)
	}
	if len(in.BranchIDs) == 0 {
		in.BranchIDs = p.BranchIDs
	}
	var out db.ListPackagesRow
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var pkgID uuid.UUID
		if id == nil {
			pk, err := q.CreatePackage(ctx, db.CreatePackageParams{Name: in.Name, SessionCount: int32(in.SessionCount),
				ValidDays: int32(in.ValidDays), Price: in.Price, IsActive: in.IsActive})
			if err != nil {
				return err
			}
			pkgID = pk.ID
		} else {
			cur, err := q.GetPackageForUpdate(ctx, *id)
			if app.IsNoRows(err) {
				return apperr.NotFound("Paket tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			if ifMatch != nil && int32(*ifMatch) != cur.Version {
				return apperr.Conflict("edit_conflict", "Paket sudah diubah orang lain. Muat ulang dulu.")
			}
			if _, err := q.UpdatePackage(ctx, db.UpdatePackageParams{ID: *id, Name: in.Name, SessionCount: int32(in.SessionCount),
				ValidDays: int32(in.ValidDays), Price: in.Price, IsActive: in.IsActive}); err != nil {
				return err
			}
			pkgID = *id
			if err := q.ClearPackageLinks(ctx, pkgID); err != nil {
				return err
			}
		}
		for _, sv := range in.ServiceIDs {
			if _, err := q.GetService(ctx, sv); err != nil {
				if app.IsNoRows(err) {
					return apperr.Field("service_ids", "Layanan tidak ditemukan.")
				}
				return err
			}
			if err := q.AddPackageService(ctx, db.AddPackageServiceParams{PackageID: pkgID, ServiceID: sv}); err != nil {
				return err
			}
		}
		for _, b := range in.BranchIDs {
			if ok, err := q.BranchExists(ctx, b); err != nil {
				return err
			} else if !ok {
				return apperr.Field("branch_ids", "Cabang tidak ditemukan.")
			}
			if err := q.AddPackageBranch(ctx, db.AddPackageBranchParams{PackageID: pkgID, BranchID: b}); err != nil {
				return err
			}
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "create", false: "update"}[id == nil],
			ObjectType: "package", ObjectID: pkgID.String(), Meta: map[string]any{"price": in.Price}}); err != nil {
			return err
		}
		var err error
		out, err = s.findPackage(ctx, q, pkgID)
		return err
	})
	return out, err
}

// ---- voucher ----

var voucherCode = regexp.MustCompile(`^[A-Z0-9]{3,20}$`)

type VoucherInput struct {
	Code             string
	Type             string
	Value            int64
	MinAmount        int64
	ServiceIDs       []uuid.UUID
	BranchIDs        []uuid.UUID
	StartsAt, EndsAt time.Time
	QuotaTotal       *int
	QuotaPerPatient  *int
	IsActive         bool
}

func (s *Service) Vouchers(ctx context.Context) ([]db.ListVouchersRow, error) {
	if _, err := manage(ctx); err != nil {
		return nil, err
	}
	return s.d.Q.ListVouchers(ctx)
}

func i32p(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func (s *Service) SaveVoucher(ctx context.Context, id *uuid.UUID, in VoucherInput) (db.ListVouchersRow, error) {
	if _, err := manage(ctx); err != nil {
		return db.ListVouchersRow{}, err
	}
	f := map[string]string{}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if !voucherCode.MatchString(in.Code) {
		f["code"] = "Kode 3–20 huruf besar/angka."
	}
	if in.Type != "percent" && in.Type != "amount" {
		f["type"] = "Jenis potongan: persen atau nominal."
	}
	if in.Value <= 0 || (in.Type == "percent" && in.Value > 100) {
		f["value"] = "Nilai potongan tidak valid."
	}
	if in.MinAmount < 0 {
		f["min_amount"] = "Minimal belanja tidak boleh negatif."
	}
	if !in.EndsAt.After(in.StartsAt) {
		f["ends_at"] = "Tanggal selesai harus setelah tanggal mulai."
	}
	if len(f) > 0 {
		return db.ListVouchersRow{}, apperr.Validation(f)
	}
	var out db.ListVouchersRow
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var vid uuid.UUID
		var err error
		nilIfEmpty := func(a []uuid.UUID) []uuid.UUID {
			if len(a) == 0 {
				return nil
			}
			return a
		}
		if id == nil {
			vid, err = q.CreateVoucher(ctx, db.CreateVoucherParams{Code: in.Code, Type: db.DiscountType(in.Type), Value: in.Value,
				MinAmount: in.MinAmount, ServiceIds: nilIfEmpty(in.ServiceIDs), BranchIds: nilIfEmpty(in.BranchIDs),
				StartsAt: in.StartsAt, EndsAt: in.EndsAt, QuotaTotal: i32p(in.QuotaTotal), QuotaPerPatient: i32p(in.QuotaPerPatient), IsActive: in.IsActive})
		} else {
			vid, err = q.UpdateVoucher(ctx, db.UpdateVoucherParams{ID: *id, Code: in.Code, Type: db.DiscountType(in.Type), Value: in.Value,
				MinAmount: in.MinAmount, ServiceIds: nilIfEmpty(in.ServiceIDs), BranchIds: nilIfEmpty(in.BranchIDs),
				StartsAt: in.StartsAt, EndsAt: in.EndsAt, QuotaTotal: i32p(in.QuotaTotal), QuotaPerPatient: i32p(in.QuotaPerPatient), IsActive: in.IsActive})
		}
		if app.IsNoRows(err) {
			return apperr.NotFound("Voucher tidak ditemukan.")
		}
		if isUnique(err) {
			return apperr.Field("code", "Kode voucher sudah dipakai.")
		}
		if err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "create", false: "update"}[id == nil],
			ObjectType: "voucher", ObjectID: vid.String(), Meta: map[string]any{"code": in.Code}}); err != nil {
			return err
		}
		rows, err := q.ListVouchers(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.ID == vid {
				out = r
			}
		}
		return nil
	})
	return out, err
}

// ---- aturan komisi ----

type RuleInput struct {
	Scope         string
	ServiceID     *uuid.UUID
	StaffID       *uuid.UUID
	Type          string
	Value         int64
	EffectiveFrom time.Time
}

func (s *Service) CommissionRules(ctx context.Context) ([]db.CommissionRule, error) {
	p := principal.From(ctx)
	if !p.Can(principal.CommissionsManage) {
		return nil, apperr.Forbidden("")
	}
	return s.d.Q.ListCommissionRules(ctx)
}

func (s *Service) SaveCommissionRule(ctx context.Context, id *uuid.UUID, in RuleInput) (db.CommissionRule, error) {
	p := principal.From(ctx)
	var out db.CommissionRule
	if !p.Can(principal.CommissionsManage) {
		return out, apperr.Forbidden("")
	}
	f := map[string]string{}
	if !db.CommissionScope(in.Scope).Valid() {
		f["scope"] = "Cakupan tidak dikenal."
	}
	if in.Type != "percent" && in.Type != "amount" {
		f["type"] = "Jenis: persen atau nominal."
	}
	if in.Value < 0 || (in.Type == "percent" && in.Value > 100) {
		f["value"] = "Nilai komisi tidak valid."
	}
	if in.EffectiveFrom.IsZero() {
		f["effective_from"] = "Isi tanggal mulai berlaku."
	}
	if len(f) > 0 {
		return out, apperr.Validation(f)
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if id == nil {
			out, err = q.CreateCommissionRule(ctx, db.CreateCommissionRuleParams{Scope: db.CommissionScope(in.Scope), ServiceID: in.ServiceID,
				StaffID: in.StaffID, Type: db.DiscountType(in.Type), Value: in.Value, EffectiveFrom: in.EffectiveFrom, CreatedBy: &p.ID})
		} else {
			out, err = q.UpdateCommissionRule(ctx, db.UpdateCommissionRuleParams{ID: *id, Scope: db.CommissionScope(in.Scope),
				ServiceID: in.ServiceID, StaffID: in.StaffID, Type: db.DiscountType(in.Type), Value: in.Value, EffectiveFrom: in.EffectiveFrom})
		}
		if app.IsNoRows(err) {
			return apperr.NotFound("Aturan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "create", false: "update"}[id == nil],
			ObjectType: "commission_rule", ObjectID: out.ID.String(), Meta: map[string]any{"type": in.Type, "value": in.Value}})
	})
	return out, err
}

// ---- pengumuman ----

type AnnouncementInput struct {
	Title, Body string
	Roles       []string
	BranchIDs   []uuid.UUID
	SendAt      *time.Time
}

func (s *Service) Announcements(ctx context.Context) ([]db.ListAnnouncementsRow, error) {
	if _, err := manage(ctx); err != nil {
		return nil, err
	}
	return s.d.Q.ListAnnouncements(ctx)
}

func (s *Service) SaveAnnouncement(ctx context.Context, id *uuid.UUID, in AnnouncementInput) (db.ListAnnouncementsRow, error) {
	p, err := manage(ctx)
	if err != nil {
		return db.ListAnnouncementsRow{}, err
	}
	f := map[string]string{}
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	if in.Title == "" {
		f["title"] = "Isi judul."
	}
	if in.Body == "" {
		f["body"] = "Isi pesan."
	}
	if len(in.Roles) == 0 {
		f["roles"] = "Pilih penerima."
	}
	for _, r := range in.Roles {
		if !db.StaffRole(r).Valid() {
			f["roles"] = "Peran tidak dikenal."
		}
	}
	if len(f) > 0 {
		return db.ListAnnouncementsRow{}, apperr.Validation(f)
	}
	sendAt := s.d.Now()
	if in.SendAt != nil {
		sendAt = *in.SendAt
	}
	var branches []uuid.UUID
	if len(in.BranchIDs) > 0 {
		branches = in.BranchIDs
	}
	var out db.ListAnnouncementsRow
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if id == nil {
			r, err := q.CreateAnnouncement(ctx, db.CreateAnnouncementParams{Title: in.Title, Body: in.Body, Roles: in.Roles,
				BranchIds: branches, SendAt: sendAt, CreatedBy: p.ID})
			if err != nil {
				return err
			}
			out = db.ListAnnouncementsRow(r)
		} else {
			r, err := q.UpdateAnnouncement(ctx, db.UpdateAnnouncementParams{ID: *id, Title: in.Title, Body: in.Body, Roles: in.Roles,
				BranchIds: branches, SendAt: sendAt})
			if app.IsNoRows(err) {
				return apperr.Conflict("conflict", "Pengumuman sudah terkirim atau tidak ada.")
			}
			if err != nil {
				return err
			}
			out = db.ListAnnouncementsRow(r)
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "create", false: "update"}[id == nil],
			ObjectType: "announcement", ObjectID: out.ID.String()})
	})
	if err != nil {
		return out, err
	}
	if !sendAt.After(s.d.Now()) {
		_ = s.SendDueAnnouncements(ctx)
	}
	return out, nil
}

// SendDueAnnouncements: kirim pengumuman yang jadwalnya sudah lewat (dipanggil job tiap menit).
func (s *Service) SendDueAnnouncements(ctx context.Context) error {
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		due, err := q.DueAnnouncements(ctx)
		if err != nil {
			return err
		}
		for _, a := range due {
			ids, err := q.StaffForAnnouncement(ctx, db.StaffForAnnouncementParams{Roles: a.Roles, BranchIds: a.BranchIds})
			if err != nil {
				return err
			}
			if err := notify.Staff(ctx, q, ids, notify.Message{Type: "announcement", Title: a.Title, Body: a.Body,
				Data: map[string]any{"announcement_id": a.ID}}); err != nil {
				return err
			}
			if err := q.MarkAnnouncementSent(ctx, a.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- cabang ----

var branchCode = regexp.MustCompile(`^[A-Z]{2,5}$`)

type RoomInput struct {
	ID       *uuid.UUID
	Name     string
	Capacity int
	IsActive bool
}

type BranchInput struct {
	Code, Name, Address string
	Lat, Lng            float64
	PhoneWa             *string
	OpeningHours        map[string]any
	CheckinRadiusM      int
	TransportRatePerKm  int64
	IsActive            bool
	Rooms               *[]RoomInput
}

func (s *Service) SaveBranch(ctx context.Context, id *uuid.UUID, in BranchInput) (db.Branch, error) {
	p, err := manage(ctx)
	if err != nil {
		return db.Branch{}, err
	}
	if id != nil && !p.InBranch(*id) {
		return db.Branch{}, apperr.Forbidden("")
	}
	f := map[string]string{}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if !branchCode.MatchString(in.Code) {
		f["code"] = "Kode cabang 2–5 huruf besar (mis. MLG)."
	}
	if strings.TrimSpace(in.Name) == "" {
		f["name"] = "Isi nama cabang."
	}
	if strings.TrimSpace(in.Address) == "" {
		f["address"] = "Isi alamat."
	}
	if in.Lat < -90 || in.Lat > 90 || in.Lng < -180 || in.Lng > 180 {
		f["lat"] = "Koordinat tidak valid."
	}
	if in.CheckinRadiusM == 0 {
		in.CheckinRadiusM = 200
	}
	if in.CheckinRadiusM < 50 || in.CheckinRadiusM > 1000 {
		f["checkin_radius_m"] = "Radius check-in 50–1000 m."
	}
	if in.TransportRatePerKm < 0 {
		f["transport_rate_per_km"] = "Tarif tidak boleh negatif."
	}
	hours, herr := normalizeHours(in.OpeningHours)
	if herr != "" {
		f["opening_hours"] = herr
	}
	if len(f) > 0 {
		return db.Branch{}, apperr.Validation(f)
	}
	var out db.Branch
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if id == nil {
			out, err = q.CreateBranch(ctx, db.CreateBranchParams{Code: in.Code, Name: in.Name, Address: in.Address, Lat: in.Lat, Lng: in.Lng,
				PhoneWa: in.PhoneWa, OpeningHours: hours, CheckinRadiusM: int32(in.CheckinRadiusM), TransportRatePerKm: in.TransportRatePerKm, IsActive: in.IsActive})
			if err == nil {
				// Pembuat langsung owner cabang baru.
				err = q.InsertStaffRole(ctx, db.InsertStaffRoleParams{StaffID: p.ID, BranchID: out.ID, Role: db.StaffRoleOwner})
			}
		} else {
			out, err = q.UpdateBranch(ctx, db.UpdateBranchParams{ID: *id, Code: in.Code, Name: in.Name, Address: in.Address, Lat: in.Lat, Lng: in.Lng,
				PhoneWa: in.PhoneWa, OpeningHours: hours, CheckinRadiusM: int32(in.CheckinRadiusM), TransportRatePerKm: in.TransportRatePerKm, IsActive: in.IsActive})
		}
		if app.IsNoRows(err) {
			return apperr.NotFound("Cabang tidak ditemukan.")
		}
		if isUnique(err) {
			return apperr.Field("code", "Kode cabang sudah dipakai.")
		}
		if err != nil {
			return err
		}
		if in.Rooms != nil {
			keep := []uuid.UUID{}
			for _, r := range *in.Rooms {
				rid := uuid.New()
				if r.ID != nil {
					rid = *r.ID
				}
				if r.Capacity < 1 {
					r.Capacity = 1
				}
				if strings.TrimSpace(r.Name) == "" {
					return apperr.Field("rooms", "Isi nama ruang.")
				}
				if _, err := q.UpsertRoom(ctx, db.UpsertRoomParams{ID: rid, BranchID: out.ID, Name: strings.TrimSpace(r.Name),
					Capacity: int32(r.Capacity), IsActive: r.IsActive}); err != nil {
					if isUnique(err) {
						return apperr.Field("rooms", "Nama ruang tidak boleh sama.")
					}
					return err
				}
				keep = append(keep, rid)
			}
			if err := q.DeactivateMissingRooms(ctx, db.DeactivateMissingRoomsParams{BranchID: out.ID, Keep: keep}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "create", false: "update"}[id == nil],
			ObjectType: "branch", ObjectID: out.ID.String(), BranchID: &out.ID})
	})
	return out, err
}

var dayKeys = map[string]bool{"mon": true, "tue": true, "wed": true, "thu": true, "fri": true, "sat": true, "sun": true}
var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// normalizeHours: {"mon":[["08:00","20:00"]]} — hari tanpa kunci = tutup.
func normalizeHours(m map[string]any) (json.RawMessage, string) {
	out := map[string][][2]string{}
	for k, v := range m {
		if !dayKeys[k] {
			return nil, "Hari tidak dikenal: " + k
		}
		ranges, ok := v.([]any)
		if !ok {
			return nil, "Format jam buka tidak valid."
		}
		for _, r := range ranges {
			pair, ok := r.([]any)
			if !ok || len(pair) != 2 {
				return nil, "Format jam buka tidak valid."
			}
			a, _ := pair[0].(string)
			b, _ := pair[1].(string)
			if !hhmm.MatchString(a) || !hhmm.MatchString(b) || a >= b {
				return nil, "Jam buka harus HH:MM dan jam tutup setelah jam buka."
			}
			out[k] = append(out[k], [2]string{a, b})
		}
	}
	raw, _ := json.Marshal(out)
	return raw, ""
}

// ---- poin ----

// PointsRules: §8 Poin. Nilai dari owner (workshop §18 no. 5); key app_config `points_rules`.
type PointsRules struct {
	EarnPerRupiah          int64 `json:"earn_per_rupiah"`
	PointValue             int64 `json:"point_value"`
	MaxRedeemPercent       int   `json:"max_redeem_percent"`
	ExpiryDays             int   `json:"expiry_days"`
	ReferralRewardReferrer int   `json:"referral_reward_referrer"`
	ReferralRewardReferee  int   `json:"referral_reward_referee"`
}

func (s *Service) Points(ctx context.Context) (PointsRules, error) {
	var r PointsRules
	if _, err := manage(ctx); err != nil {
		return r, err
	}
	_, err := s.d.ConfigValue(ctx, "points_rules", &r)
	return r, err
}

func (s *Service) SetPoints(ctx context.Context, r PointsRules) (PointsRules, error) {
	p, err := manage(ctx)
	if err != nil {
		return r, err
	}
	if r.EarnPerRupiah < 0 || r.PointValue < 0 || r.MaxRedeemPercent < 0 || r.MaxRedeemPercent > 100 || r.ExpiryDays < 0 ||
		r.ReferralRewardReferrer < 0 || r.ReferralRewardReferee < 0 {
		return r, apperr.Field("points_rules", "Nilai aturan poin tidak valid.")
	}
	raw, _ := json.Marshal(r)
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetAppConfig(ctx, db.SetAppConfigParams{Key: "points_rules", Value: raw, UpdatedBy: &p.ID}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "app_config", ObjectID: "points_rules", Meta: map[string]any{"value": r}})
	})
	s.d.ForgetConfig()
	return r, err
}
