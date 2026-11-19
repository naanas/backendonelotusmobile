package sessions

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// HomeVisitView: TR-09/10 (kartu home visit, check-in GPS, checklist alat).
type HomeVisitView struct {
	View         View
	Visit        db.HomeVisit
	MedicalAlert *string
	CallVia      *string
}

func (s *Service) homeVisit(ctx context.Context, q *db.Queries, id uuid.UUID) (*HomeVisitView, error) {
	v, err := q.GetSessionView(ctx, id)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Sesi tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	if err := CanSee(principal.From(ctx), v.Session); err != nil {
		return nil, err
	}
	if v.Session.LocationType != db.LocationTypeHomeVisit {
		return nil, apperr.NotFound("Sesi ini bukan home visit.")
	}
	hv, err := q.GetHomeVisit(ctx, id)
	if app.IsNoRows(err) {
		hv = db.HomeVisit{SessionID: id, Checklist: json.RawMessage("[]")}
	} else if err != nil {
		return nil, err
	}
	pt, err := q.GetPatient(ctx, v.Session.PatientID)
	if err != nil {
		return nil, err
	}
	br, err := q.GetBranch(ctx, v.Session.BranchID)
	if err != nil {
		return nil, err
	}
	return &HomeVisitView{View: v, Visit: hv, MedicalAlert: pt.MedicalAlert, CallVia: br.PhoneWa}, nil
}

func (s *Service) HomeVisit(ctx context.Context, id uuid.UUID) (*HomeVisitView, error) {
	return s.homeVisit(ctx, s.d.Q, id)
}

// ownVisit: sesi home visit milik terapis pemanggil, dikunci untuk diubah.
func ownVisit(ctx context.Context, q *db.Queries, id uuid.UUID) (db.Session, db.HomeVisit, error) {
	p := principal.From(ctx)
	ss, err := q.GetSessionForUpdate(ctx, id)
	if app.IsNoRows(err) || (err == nil && (ss.TherapistID == nil || *ss.TherapistID != p.ID || ss.LocationType != db.LocationTypeHomeVisit)) {
		return ss, db.HomeVisit{}, apperr.NotFound("Sesi home visit tidak ditemukan.")
	}
	if err != nil {
		return ss, db.HomeVisit{}, err
	}
	hv, err := q.GetHomeVisitForUpdate(ctx, id)
	if app.IsNoRows(err) {
		if err := q.InsertHomeVisit(ctx, db.InsertHomeVisitParams{SessionID: id}); err != nil {
			return ss, hv, err
		}
		hv, err = q.GetHomeVisitForUpdate(ctx, id)
	}
	return ss, hv, err
}

type CheckInInput struct {
	Lat, Lng, AccuracyM float64
	ManualReason        *string
}

// CheckIn (§8): jarak ≤ checkin_radius_m dan akurasi ≤ 100 m; selain itu 422 checkin_out_of_range
// kecuali manual_reason diisi (tetap dicatat).
func (s *Service) CheckIn(ctx context.Context, id uuid.UUID, in CheckInInput) (*HomeVisitView, error) {
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		ss, hv, err := ownVisit(ctx, q, id)
		if err != nil {
			return err
		}
		if hv.CheckinAt != nil {
			return nil // sinkron ulang
		}
		if ss.Status != db.SessionStatusScheduled && ss.Status != db.SessionStatusArrived {
			return errTransition("Sesi ini tidak menunggu check-in.")
		}
		br, err := q.GetBranch(ctx, ss.BranchID)
		if err != nil {
			return err
		}
		var addr map[string]any
		_ = json.Unmarshal(ss.Address, &addr)
		dist := -1.0
		if lat, lng, ok := latLng(addr); ok {
			dist = Haversine(lat, lng, in.Lat, in.Lng) * 1000
		}
		reason := strings.TrimSpace(deref(in.ManualReason))
		if (dist < 0 || dist > float64(br.CheckinRadiusM) || in.AccuracyM > 100) && reason == "" {
			return apperr.New(422, "checkin_out_of_range", "Kamu di luar radius lokasi pasien. Tulis alasan untuk check-in manual.").
				WithDetails(map[string]any{"distance_m": int(dist), "radius_m": br.CheckinRadiusM, "accuracy_m": in.AccuracyM})
		}
		now := s.d.Now()
		var reasonPtr *string
		if reason != "" {
			reasonPtr = &reason
		}
		acc := float32(in.AccuracyM)
		var distPtr *float32
		if dist >= 0 {
			d := float32(dist)
			distPtr = &d
		}
		if _, err := q.HomeVisitCheckIn(ctx, db.HomeVisitCheckInParams{SessionID: id, CheckinAt: &now, CheckinLat: &in.Lat,
			CheckinLng: &in.Lng, CheckinAccuracyM: &acc, CheckinDistanceM: distPtr, CheckinManualReason: reasonPtr}); err != nil {
			return err
		}
		// Pasien dikabari terapis sudah sampai (lonceng + push).
		if err := notify.ToPatient(ctx, q, ss.PatientID, notify.Message{Type: "session.arrived", Title: "Terapis sudah tiba",
			Body: "Terapis One Lotus sudah sampai di alamat Anda.", DeepLink: "onelotus://pasien/jadwal",
			Data: map[string]any{"session_id": id}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "checkin", ObjectType: "home_visit", ObjectID: id.String(),
			PatientID: &ss.PatientID, BranchID: &ss.BranchID, Meta: map[string]any{"distance_m": int(dist), "manual_reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return s.HomeVisit(ctx, id)
}

func (s *Service) CheckOut(ctx context.Context, id uuid.UUID) (*HomeVisitView, error) {
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		ss, hv, err := ownVisit(ctx, q, id)
		if err != nil {
			return err
		}
		if hv.CheckoutAt != nil {
			return nil
		}
		if hv.CheckinAt == nil {
			return errTransition("Belum check-in.")
		}
		now := s.d.Now()
		if _, err := q.HomeVisitCheckOut(ctx, db.HomeVisitCheckOutParams{SessionID: id, CheckoutAt: &now}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "checkout", ObjectType: "home_visit", ObjectID: id.String(),
			PatientID: &ss.PatientID, BranchID: &ss.BranchID})
	})
	if err != nil {
		return nil, err
	}
	return s.HomeVisit(ctx, id)
}

type ChecklistItem struct {
	Item    string `json:"item"`
	Checked bool   `json:"checked"`
}

func (s *Service) SetChecklist(ctx context.Context, id uuid.UUID, items []ChecklistItem) (*HomeVisitView, error) {
	if len(items) > 50 {
		return nil, apperr.Field("checklist", "Maksimal 50 item.")
	}
	clean := make([]ChecklistItem, 0, len(items))
	for _, it := range items {
		if it.Item = strings.TrimSpace(it.Item); it.Item != "" {
			clean = append(clean, it)
		}
	}
	raw, _ := json.Marshal(clean)
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if _, _, err := ownVisit(ctx, q, id); err != nil {
			return err
		}
		_, err := q.HomeVisitChecklist(ctx, db.HomeVisitChecklistParams{SessionID: id, Checklist: raw})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.HomeVisit(ctx, id)
}

// CancelOnSite: pasien tidak ada/menolak di lokasi → sesi dibatalkan, alasan tercatat.
// TODO(workshop): ongkos transport tetap ditagih atau tidak.
func (s *Service) CancelOnSite(ctx context.Context, id uuid.UUID, reason string) (*HomeVisitView, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, apperr.Field("reason", "Tulis alasan pembatalan.")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		ss, _, err := ownVisit(ctx, q, id)
		if err != nil {
			return err
		}
		if ss.Status != db.SessionStatusScheduled && ss.Status != db.SessionStatusArrived {
			return errTransition("Sesi ini tidak bisa dibatalkan di lokasi.")
		}
		if _, err := q.HomeVisitCancel(ctx, db.HomeVisitCancelParams{SessionID: id, CancelReason: &reason}); err != nil {
			return err
		}
		at := s.d.Now()
		r := "Batal di lokasi: " + reason
		if _, err := q.SetSessionStatus(ctx, db.SetSessionStatusParams{ID: id, Status: db.SessionStatusCancelled, Reason: &r, At: &at}); err != nil {
			return err
		}
		from := ss.Status
		if err := event(ctx, q, id, &from, db.SessionStatusCancelled, &r); err != nil {
			return err
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &ss.BranchID})
		if err != nil {
			return err
		}
		if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "session.cancelled", Title: "Home visit batal di lokasi",
			Body: reason, DeepLink: "onelotus://sessions/" + id.String(), Data: map[string]any{"session_id": id}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "cancel_on_site", ObjectType: "home_visit", ObjectID: id.String(),
			PatientID: &ss.PatientID, BranchID: &ss.BranchID, Meta: map[string]any{"reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return s.HomeVisit(ctx, id)
}
