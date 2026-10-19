// Package intake: form pendaftaran pasien via QR cabang (WB-01) dan pemrosesan oleh kasir (KS-02).
package intake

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
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/storage"
)

const maxXray = 3

var mimeExt = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/heic": "heic", "application/pdf": "pdf"}

type Service struct {
	Bus      *events.Bus
	d        *app.Deps
	patients *patients.Service
	sessions *sessions.Service
	st       *storage.Client
}

func New(d *app.Deps, p *patients.Service, s *sessions.Service, st *storage.Client) *Service {
	return &Service{d: d, patients: p, sessions: s, st: st}
}

func (s *Service) branch(ctx context.Context, token string) (db.Branch, error) {
	b, err := s.d.Q.GetBranchByIntakeToken(ctx, strings.TrimSpace(token))
	if app.IsNoRows(err) {
		return b, apperr.NotFound("Kode QR tidak berlaku. Minta QR terbaru di kasir.")
	}
	return b, err
}

type BranchInfo struct{ Name, PolicyVersion, PolicyURL string }

func (s *Service) BranchInfo(ctx context.Context, token string) (*BranchInfo, error) {
	b, err := s.branch(ctx, token)
	if err != nil {
		return nil, err
	}
	out := &BranchInfo{Name: b.Name}
	_, _ = s.d.ConfigValue(ctx, "policy_version", &out.PolicyVersion)
	_, _ = s.d.ConfigValue(ctx, "policy_url", &out.PolicyURL)
	return out, nil
}

// PublicUpload: tiket unggah rontgen dari form publik (maks 3, 10 MB). Ditautkan saat form dikirim.
func (s *Service) PublicUpload(ctx context.Context, token, mime string, size int64) (db.Attachment, string, time.Time, error) {
	b, err := s.branch(ctx, token)
	if err != nil {
		return db.Attachment{}, "", time.Time{}, err
	}
	if !s.st.Enabled() {
		return db.Attachment{}, "", time.Time{}, storage.ErrDisabled
	}
	ext, ok := mimeExt[strings.ToLower(mime)]
	if !ok {
		return db.Attachment{}, "", time.Time{}, apperr.Field("mime", "Jenis file tidak didukung (JPG, PNG, PDF).")
	}
	if size <= 0 || size > 10<<20 {
		return db.Attachment{}, "", time.Time{}, apperr.Field("size_bytes", "Ukuran file maksimal 10 MB.")
	}
	id := uuid.New()
	object := b.ID.String() + "/" + id.String() + "." + ext
	url, err := s.st.SignUpload(ctx, "intake", object)
	if err != nil {
		return db.Attachment{}, "", time.Time{}, err
	}
	a, err := s.d.Q.CreateAttachment(ctx, db.CreateAttachmentParams{ID: id, OwnerType: db.AttachmentOwnerIntake, OwnerID: b.ID,
		Kind: db.AttachmentKindXray, StoragePath: "intake/" + object, Mime: strings.ToLower(mime), SizeBytes: size,
		UploadedByType: db.SubjectTypePublic})
	return a, url, s.d.Now().Add(10 * time.Minute), err
}

// Payload: isian form WB-01 (disimpan mentah di intake_submissions.payload).
type Payload struct {
	Name                string                `json:"name"`
	BirthDate           string                `json:"birth_date"`
	BirthPlace          *string               `json:"birth_place"`
	Gender              string                `json:"gender"`
	Phone               string                `json:"phone"`
	Address             *string               `json:"address"`
	Occupation          *string               `json:"occupation"`
	Hobby               *string               `json:"hobby"`
	HeightCm            *int                  `json:"height_cm"`
	WeightKg            *float64              `json:"weight_kg"`
	Complaint           string                `json:"complaint"`
	Cause               *string               `json:"cause"`
	InjuryDurationValue *int                  `json:"injury_duration_value"`
	InjuryDurationUnit  *string               `json:"injury_duration_unit"`
	XrayUploadIDs       []uuid.UUID           `json:"xray_upload_ids"`
	Consent             patients.ConsentInput `json:"-"`
	ConsentJSON         map[string]any        `json:"consent"`
}

func (p Payload) patientInput() (patients.Input, error) {
	bd, err := time.Parse("2006-01-02", p.BirthDate)
	if err != nil {
		return patients.Input{}, apperr.Field("birth_date", "Isi tanggal lahir.")
	}
	c := p.Consent
	return patients.Input{Name: p.Name, BirthDate: bd, BirthPlace: p.BirthPlace, Gender: p.Gender, Phone: p.Phone,
		Address: p.Address, Occupation: p.Occupation, Hobby: p.Hobby, HeightCm: p.HeightCm, WeightKg: p.WeightKg, Consent: &c}, nil
}

func consentFromJSON(m map[string]any) patients.ConsentInput {
	c := patients.ConsentInput{}
	c.PolicyVersion, _ = m["policy_version"].(string)
	c.HealthData, _ = m["health_data"].(bool)
	c.Reminders, _ = m["reminders"].(bool)
	c.Promo, _ = m["promo"].(bool)
	return c
}

// Submit (publik): validasi seperti tambah pasien + keluhan + persetujuan; nomor antrean A-01.. per cabang per hari.
func (s *Service) Submit(ctx context.Context, token string, in Payload) (db.CreateIntakeRow, error) {
	var out db.CreateIntakeRow
	b, err := s.branch(ctx, token)
	if err != nil {
		return out, err
	}
	in.Consent = consentFromJSON(in.ConsentJSON)
	pin, err := in.patientInput()
	if err != nil {
		return out, err
	}
	verr := s.patients.Validate(&pin)
	f := map[string]string{}
	if e, ok := verr.(*apperr.Error); ok && e != nil {
		for k, v := range e.Fields {
			f[k] = v
		}
	} else if verr != nil {
		return out, verr
	}
	if strings.TrimSpace(in.Complaint) == "" {
		f["complaint"] = "Ceritakan keluhanmu."
	}
	if !in.Consent.HealthData {
		f["consent.health_data"] = "Persetujuan pengolahan data kesehatan wajib."
	}
	if len(in.XrayUploadIDs) > maxXray {
		f["xray_upload_ids"] = "Maksimal 3 file rontgen."
	}
	if len(f) > 0 {
		return out, apperr.Validation(f)
	}
	// Simpan bentuk ternormalisasi (HP +62…).
	in.Name, in.Phone = pin.Name, pin.Phone
	raw, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	m := principal.MetaFrom(ctx)
	var ip *string
	if m.IP != "" {
		ip = &m.IP
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		day := sessions.DayStart(s.d.Now().In(sessions.Jakarta))
		n, err := q.NextQueueNumber(ctx, db.NextQueueNumberParams{BranchID: b.ID, DayStart: day, DayEnd: day.AddDate(0, 0, 1)})
		if err != nil {
			return err
		}
		id := uuid.New()
		if out, err = q.CreateIntake(ctx, db.CreateIntakeParams{ID: id, BranchID: b.ID, QueueNumber: fmt.Sprintf("A-%02d", n),
			Payload: raw, Ip: ip}); err != nil {
			return err
		}
		for _, up := range in.XrayUploadIDs {
			// Lampiran dipindah dari "milik cabang" ke submission ini.
			if _, err := q.ClaimIntakeUpload(ctx, db.ClaimIntakeUploadParams{ID: up, OwnerID: id, OwnerID_2: b.ID}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "intake_submission", ObjectID: id.String(),
			BranchID: &b.ID, ActorType: "public"})
	})
	if err == nil {
		s.Bus.Publish(events.Event{Type: "intake.new", BranchID: b.ID, Data: map[string]any{"intake_id": out.ID, "queue_number": out.QueueNumber}})
	}
	return out, err
}

// ---- kasir ----

type Item struct {
	Row        db.ListIntakeRow
	Payload    Payload
	Duplicates []patients.Candidate
	Overdue    bool
}

func (s *Service) List(ctx context.Context, status *string, cursor *string, limit *int) ([]Item, page.Info, error) {
	p := principal.From(ctx)
	if !p.Can(principal.IntakeProcess) {
		return nil, page.Info{}, apperr.Forbidden("")
	}
	c, err := page.Decode(cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(limit)
	params := db.ListIntakeParams{BranchID: p.BranchID, BeforeAt: c.At, BeforeID: c.ID, Lim: int32(lim + 1)}
	if status != nil && *status != "" {
		st := db.IntakeStatus(*status)
		if !st.Valid() {
			return nil, page.Info{}, apperr.Field("status", "Status tidak dikenal.")
		}
		params.Status = db.NullIntakeStatus{IntakeStatus: st, Valid: true}
	}
	rows, err := s.d.Q.ListIntake(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	rows, info := page.Trim(rows, lim, func(r db.ListIntakeRow) (time.Time, uuid.UUID) { return r.SubmittedAt, r.ID })
	out := make([]Item, len(rows))
	for i, r := range rows {
		out[i] = Item{Row: r, Overdue: r.Status == db.IntakeStatusNew && s.d.Now().Sub(r.SubmittedAt) > 24*time.Hour}
		_ = json.Unmarshal(r.Payload, &out[i].Payload)
		if r.Status == db.IntakeStatusNew {
			if bd, err := time.Parse("2006-01-02", out[i].Payload.BirthDate); err == nil {
				if out[i].Duplicates, err = s.patients.Duplicates(ctx, s.d.Q, out[i].Payload.Name, bd, out[i].Payload.Phone, nil); err != nil {
					return nil, page.Info{}, err
				}
			}
		}
	}
	return out, info, nil
}

type ProcessInput struct {
	Action            string
	Patient           *patients.Input
	ExistingPatientID *uuid.UUID
	Reason            *string
	Then              *string
}

type ProcessResult struct {
	Patient *patients.Detail
	Session *sessions.View
}

func (s *Service) Process(ctx context.Context, id uuid.UUID, in ProcessInput) (*ProcessResult, error) {
	p := principal.From(ctx)
	if !p.Can(principal.IntakeProcess) || !p.Can(principal.PatientsWrite) {
		return nil, apperr.Forbidden("")
	}
	var patientID uuid.UUID
	var sessionID *uuid.UUID
	var out ProcessResult
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		row, err := q.GetIntakeForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && row.BranchID != p.BranchID) {
			return apperr.NotFound("Formulir tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if row.Status != db.IntakeStatusNew {
			return apperr.Conflict("conflict", "Formulir ini sudah diproses.")
		}
		var payload Payload
		_ = json.Unmarshal(row.Payload, &payload)
		payload.Consent = consentFromJSON(payload.ConsentJSON)
		status := db.IntakeStatusProcessed
		switch in.Action {
		case "reject":
			if strings.TrimSpace(deref(in.Reason)) == "" {
				return apperr.Field("reason", "Tulis alasan penolakan.")
			}
			if err := q.SetIntakeStatus(ctx, db.SetIntakeStatusParams{ID: id, Status: db.IntakeStatusRejected, ProcessedBy: &p.ID}); err != nil {
				return err
			}
			return app.Audit(ctx, q, app.AuditEntry{Action: "reject", ObjectType: "intake_submission", ObjectID: id.String(),
				BranchID: &row.BranchID, Meta: map[string]any{"reason": deref(in.Reason)}})
		case "create_patient":
			pin, err := payload.patientInput()
			if in.Patient != nil {
				pin, err = *in.Patient, nil
				if pin.Consent == nil {
					c := payload.Consent
					pin.Consent = &c
				}
			}
			if err != nil {
				return err
			}
			if err := s.patients.Validate(&pin); err != nil {
				return err
			}
			d, err := s.patients.CreateTx(ctx, q, pin, "intake_web")
			if err != nil {
				return err
			}
			patientID = d.Patient.ID
		case "link_existing":
			if in.ExistingPatientID == nil {
				return apperr.Field("existing_patient_id", "Pilih pasien yang sudah ada.")
			}
			pt, err := q.GetPatient(ctx, *in.ExistingPatientID)
			if app.IsNoRows(err) || (err == nil && pt.MergedIntoID != nil) {
				return apperr.Field("existing_patient_id", "Pasien tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			patientID = pt.ID
			status = db.IntakeStatusMerged
			if err := s.patients.InsertConsent(ctx, q, pt.ID, payload.Consent, "intake_web"); err != nil {
				return err
			}
		default:
			return apperr.Field("action", "Aksi tidak dikenal.")
		}
		if err := q.SetIntakeStatus(ctx, db.SetIntakeStatusParams{ID: id, Status: status, PatientID: &patientID, ProcessedBy: &p.ID}); err != nil {
			return err
		}
		// Rontgen dari form menjadi lampiran pasien.
		if err := q.MoveAttachmentsOwner(ctx, db.MoveAttachmentsOwnerParams{OwnerType: db.AttachmentOwnerIntake, OwnerID: id,
			OwnerType_2: db.AttachmentOwnerPatient, OwnerID_2: patientID}); err != nil {
			return err
		}
		if in.Then != nil && *in.Then == "mark_arrived_walk_in" {
			day := sessions.DayStart(s.d.Now().In(sessions.Jakarta))
			sid, err := q.TodaySessionForPatient(ctx, db.TodaySessionForPatientParams{PatientID: patientID, BranchID: row.BranchID,
				DayStart: day, DayEnd: day.AddDate(0, 0, 1)})
			if err == nil {
				sessionID = &sid
			} else if !app.IsNoRows(err) {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "process", ObjectType: "intake_submission", ObjectID: id.String(),
			PatientID: &patientID, BranchID: &row.BranchID, Meta: map[string]any{"action": in.Action}})
	})
	if err != nil || in.Action == "reject" {
		return &out, err
	}
	if out.Patient, err = s.patients.Get(ctx, patientID); err != nil {
		return nil, err
	}
	// Pasien yang sudah punya jadwal hari ini langsung ditandai datang (KS-02 → KS-06).
	if sessionID != nil {
		if out.Session, err = s.sessions.Transition(ctx, *sessionID, sessions.TransitionInput{Action: "arrive"}); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
