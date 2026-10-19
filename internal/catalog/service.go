// Package catalog: data referensi (area tubuh, layanan, cabang & ruang, template) untuk staf (OW-11/12/17).
package catalog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

func (s *Service) BodyAreas(ctx context.Context) ([]db.ListBodyAreasRow, error) {
	return s.d.Q.ListBodyAreas(ctx)
}

// Services: staf melihat layanan aktif cabangnya; owner (settings.manage) melihat semua termasuk nonaktif.
func (s *Service) Services(ctx context.Context) ([]db.ListServicesRow, error) {
	p := principal.From(ctx)
	if p.Can(principal.SettingsManage) {
		return s.d.Q.ListServices(ctx, db.ListServicesParams{IncludeInactive: true})
	}
	return s.d.Q.ListServices(ctx, db.ListServicesParams{BranchID: &p.BranchID})
}

type ServiceInput struct {
	Name               string
	Category           *string
	DurationMin        int
	Price              int64
	PricePerExtraPoint int64
	InjurySurcharge    int64
	MemberPrice        *int64
	HomeVisitAllowed   bool
	IsActive           bool
	BranchIDs          *[]uuid.UUID
}

func (in *ServiceInput) validate() error {
	f := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	if n := len([]rune(in.Name)); n < 2 || n > 100 {
		f["name"] = "Nama layanan 2–100 karakter."
	}
	if in.DurationMin <= 0 || in.DurationMin%15 != 0 {
		f["duration_min"] = "Durasi kelipatan 15 menit."
	}
	if in.Price < 0 {
		f["price"] = "Harga tidak boleh negatif."
	}
	if in.PricePerExtraPoint < 0 {
		f["price_per_extra_point"] = "Harga tidak boleh negatif."
	}
	if in.InjurySurcharge < 0 {
		f["injury_surcharge"] = "Harga tidak boleh negatif."
	}
	if in.MemberPrice != nil && *in.MemberPrice < 0 {
		f["member_price"] = "Harga tidak boleh negatif."
	}
	if len(f) > 0 {
		return apperr.Validation(f)
	}
	return nil
}

func (s *Service) setBranches(ctx context.Context, q *db.Queries, id uuid.UUID, ids *[]uuid.UUID) error {
	if ids == nil {
		return nil
	}
	if err := q.ClearServiceBranches(ctx, id); err != nil {
		return err
	}
	for _, b := range *ids {
		ok, err := q.BranchExists(ctx, b)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Field("branch_ids", "Cabang tidak ditemukan.")
		}
		if err := q.AddServiceBranch(ctx, db.AddServiceBranchParams{ServiceID: id, BranchID: b}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) findService(ctx context.Context, q *db.Queries, id uuid.UUID) (db.ListServicesRow, error) {
	rows, err := q.ListServices(ctx, db.ListServicesParams{IncludeInactive: true})
	if err != nil {
		return db.ListServicesRow{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return db.ListServicesRow{}, apperr.NotFound("Layanan tidak ditemukan.")
}

func (s *Service) CreateService(ctx context.Context, in ServiceInput) (db.ListServicesRow, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SettingsManage) {
		return db.ListServicesRow{}, apperr.Forbidden("")
	}
	if err := in.validate(); err != nil {
		return db.ListServicesRow{}, err
	}
	var out db.ListServicesRow
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		sv, err := q.CreateService(ctx, db.CreateServiceParams{Name: in.Name, Category: in.Category, DurationMin: int32(in.DurationMin),
			Price: in.Price, PricePerExtraPoint: in.PricePerExtraPoint, InjurySurcharge: in.InjurySurcharge,
			MemberPrice: in.MemberPrice, HomeVisitAllowed: in.HomeVisitAllowed, IsActive: in.IsActive})
		if err != nil {
			return err
		}
		branches := in.BranchIDs
		if branches == nil {
			branches = &p.BranchIDs
		}
		if err := s.setBranches(ctx, q, sv.ID, branches); err != nil {
			return err
		}
		if err := q.InsertPriceHistory(ctx, db.InsertPriceHistoryParams{ServiceID: sv.ID, Price: sv.Price,
			PricePerExtraPoint: sv.PricePerExtraPoint, InjurySurcharge: sv.InjurySurcharge, MemberPrice: sv.MemberPrice, ChangedBy: &p.ID}); err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "service", ObjectID: sv.ID.String()}); err != nil {
			return err
		}
		out, err = s.findService(ctx, q, sv.ID)
		return err
	})
	return out, err
}

func (s *Service) UpdateService(ctx context.Context, id uuid.UUID, in ServiceInput, ifMatch *int) (db.ListServicesRow, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SettingsManage) {
		return db.ListServicesRow{}, apperr.Forbidden("")
	}
	if err := in.validate(); err != nil {
		return db.ListServicesRow{}, err
	}
	var out db.ListServicesRow
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetServiceForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Layanan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if ifMatch != nil && int32(*ifMatch) != cur.Version {
			return apperr.Conflict("edit_conflict", "Layanan sudah diubah orang lain. Muat ulang dulu.").
				WithDetails(map[string]any{"server_version": cur.Version})
		}
		sv, err := q.UpdateService(ctx, db.UpdateServiceParams{ID: id, Name: in.Name, Category: in.Category,
			DurationMin: int32(in.DurationMin), Price: in.Price, PricePerExtraPoint: in.PricePerExtraPoint,
			InjurySurcharge: in.InjurySurcharge, MemberPrice: in.MemberPrice, HomeVisitAllowed: in.HomeVisitAllowed, IsActive: in.IsActive})
		if err != nil {
			return err
		}
		// Harga dikunci di sesi (price_snapshot); riwayat disimpan bila berubah.
		if cur.Price != sv.Price || cur.PricePerExtraPoint != sv.PricePerExtraPoint || cur.InjurySurcharge != sv.InjurySurcharge ||
			deref(cur.MemberPrice) != deref(sv.MemberPrice) || (cur.MemberPrice == nil) != (sv.MemberPrice == nil) {
			if err := q.InsertPriceHistory(ctx, db.InsertPriceHistoryParams{ServiceID: id, Price: sv.Price,
				PricePerExtraPoint: sv.PricePerExtraPoint, InjurySurcharge: sv.InjurySurcharge, MemberPrice: sv.MemberPrice, ChangedBy: &p.ID}); err != nil {
				return err
			}
		}
		if err := s.setBranches(ctx, q, id, in.BranchIDs); err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "service", ObjectID: id.String(),
			Meta: map[string]any{"price_from": cur.Price, "price_to": sv.Price}}); err != nil {
			return err
		}
		out, err = s.findService(ctx, q, id)
		return err
	})
	return out, err
}

// ---- cabang ----

type Branch struct {
	db.Branch
	Rooms []db.Room
}

func (s *Service) Branches(ctx context.Context) ([]Branch, error) {
	p := principal.From(ctx)
	rows, err := s.d.Q.ListBranchesFor(ctx, p.BranchIDs)
	if err != nil {
		return nil, err
	}
	rooms, err := s.d.Q.ListAllRooms(ctx, p.BranchIDs)
	if err != nil {
		return nil, err
	}
	out := make([]Branch, len(rows))
	for i, b := range rows {
		out[i] = Branch{Branch: b, Rooms: []db.Room{}}
		for _, r := range rooms {
			if r.BranchID == b.ID {
				out[i].Rooms = append(out[i].Rooms, r)
			}
		}
	}
	return out, nil
}

// IntakeToken: token QR yang sedang berlaku (KS-02).
func (s *Service) IntakeToken(ctx context.Context, branchID uuid.UUID) (string, error) {
	p := principal.From(ctx)
	if !p.Can(principal.IntakeProcess) || !p.InBranch(branchID) {
		return "", apperr.Forbidden("")
	}
	b, err := s.d.Q.GetBranch(ctx, branchID)
	if app.IsNoRows(err) {
		return "", apperr.NotFound("Cabang tidak ditemukan.")
	}
	return b.IntakeToken, err
}

// RotateIntakeToken: QR form pendaftaran (WB-01) lama tidak berlaku lagi.
func (s *Service) RotateIntakeToken(ctx context.Context, branchID uuid.UUID) (string, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SettingsManage) || !p.InBranch(branchID) {
		return "", apperr.Forbidden("")
	}
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var tok string
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		tok, err = q.RotateIntakeToken(ctx, db.RotateIntakeTokenParams{ID: branchID, IntakeToken: hex.EncodeToString(b)})
		if app.IsNoRows(err) {
			return apperr.NotFound("Cabang tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "rotate_intake_token", ObjectType: "branch", ObjectID: branchID.String(), BranchID: &branchID})
	})
	return tok, err
}

// ---- template ----

func (s *Service) Templates(ctx context.Context) ([]db.Template, error) {
	p := principal.From(ctx)
	if !p.Can(principal.TemplatesRead) {
		return nil, apperr.Forbidden("")
	}
	return s.d.Q.ListTemplates(ctx, p.Can(principal.SettingsManage))
}

type TemplateInput struct {
	Kind      string
	ServiceID *uuid.UUID
	Key       string
	Title     string
	Content   map[string]any
	IsActive  bool
}

func (in *TemplateInput) validate() (json.RawMessage, error) {
	f := map[string]string{}
	if !db.TemplateKind(in.Kind).Valid() {
		f["kind"] = "Jenis template tidak dikenal."
	}
	in.Key, in.Title = strings.TrimSpace(in.Key), strings.TrimSpace(in.Title)
	if in.Key == "" {
		f["key"] = "Isi kunci template."
	}
	if in.Title == "" {
		f["title"] = "Isi judul template."
	}
	if in.Content == nil {
		f["content"] = "Isi konten template."
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	return json.Marshal(in.Content)
}

func (s *Service) SaveTemplate(ctx context.Context, id *uuid.UUID, in TemplateInput) (db.Template, error) {
	p := principal.From(ctx)
	var out db.Template
	if !p.Can(principal.SettingsManage) {
		return out, apperr.Forbidden("")
	}
	content, err := in.validate()
	if err != nil {
		return out, err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if id == nil {
			out, err = q.CreateTemplate(ctx, db.CreateTemplateParams{Kind: db.TemplateKind(in.Kind), ServiceID: in.ServiceID,
				Key: in.Key, Title: in.Title, Content: content, IsActive: in.IsActive})
		} else {
			out, err = q.UpdateTemplate(ctx, db.UpdateTemplateParams{ID: *id, Kind: db.TemplateKind(in.Kind), ServiceID: in.ServiceID,
				Key: in.Key, Title: in.Title, Content: content, IsActive: in.IsActive})
		}
		if app.IsNoRows(err) {
			return apperr.NotFound("Template tidak ditemukan.")
		}
		if err != nil {
			if strings.Contains(err.Error(), "23505") {
				return apperr.Field("key", "Kunci template sudah dipakai.")
			}
			return err
		}
		action := "update"
		if id == nil {
			action = "create"
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: action, ObjectType: "template", ObjectID: out.ID.String()})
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
