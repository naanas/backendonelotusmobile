// Package records: rekam sesi klinis (TR-04, ST-09): simpan dengan If-Match (konflik offline → conflict_copy),
// jendela edit 24 jam lalu addendum, riwayat revisi, hapus lunak, kirim ringkasan ke pasien.
package records

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

type Record struct {
	db.GetRecordRow
	Areas         []db.ListRecordAreasRow
	Attachments   []db.Attachment
	EditableUntil time.Time
}

// ConflictError: If-Match berbeda (§9.4). Handler mengirim 409 edit_conflict + versi server.
type ConflictError struct{ Server *Record }

func (e *ConflictError) Error() string { return "edit_conflict" }

func (s *Service) window(ctx context.Context) time.Duration {
	h := 24
	_, _ = s.d.ConfigValue(ctx, "session_edit_window_hours", &h)
	return time.Duration(h) * time.Hour
}

// session: sesi + cek akses baca. Terapis boleh membuka rekam sesi pasien yang pernah/akan ditanganinya.
func (s *Service) session(ctx context.Context, q *db.Queries, id uuid.UUID) (db.Session, error) {
	p := principal.From(ctx)
	v, err := q.GetSessionView(ctx, id)
	if app.IsNoRows(err) {
		return db.Session{}, apperr.NotFound("Sesi tidak ditemukan.")
	}
	if err != nil {
		return db.Session{}, err
	}
	if err := sessions.CanSee(p, v.Session); err == nil {
		return v.Session, nil
	}
	if p.Can(principal.PatientsReadAssigned) && p.InBranch(v.Session.BranchID) {
		ok, err := q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: v.Session.PatientID, TherapistID: &p.ID})
		if err != nil {
			return db.Session{}, err
		}
		if ok {
			return v.Session, nil
		}
	}
	return db.Session{}, apperr.NotFound("Sesi tidak ditemukan.")
}

func (s *Service) load(ctx context.Context, q *db.Queries, id uuid.UUID) (*Record, error) {
	r, err := q.GetRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &Record{GetRecordRow: r, EditableUntil: r.CreatedAt.Add(s.window(ctx))}
	if out.Areas, err = q.ListRecordAreas(ctx, id); err != nil {
		return nil, err
	}
	if out.Attachments, err = q.ListOwnerAttachments(ctx, db.ListOwnerAttachmentsParams{OwnerType: db.AttachmentOwnerSession, OwnerID: id}); err != nil {
		return nil, err
	}
	return out, nil
}

// Get: penuh untuk records.read_full; ringkasan (tanpa analisa) untuk kasir. Setiap akses dicatat.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Record, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsReadFull) && !p.Can(principal.RecordsReadSummary) {
		return nil, apperr.Forbidden("")
	}
	sess, err := s.session(ctx, s.d.Q, id)
	if err != nil {
		return nil, err
	}
	r, err := s.load(ctx, s.d.Q, id)
	if app.IsNoRows(err) || (err == nil && r.DeletedAt != nil) {
		return nil, apperr.NotFound("Rekam sesi belum ada.")
	}
	if err != nil {
		return nil, err
	}
	if !p.Can(principal.RecordsReadFull) {
		r.Analysis = nil
	}
	if err := app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "view", ObjectType: "session_record", ObjectID: id.String(),
		PatientID: &sess.PatientID, BranchID: &sess.BranchID}); err != nil {
		return nil, err
	}
	return r, nil
}

type Area struct{ Code, Side, Mode string }

type Input struct {
	Complaint           string
	InjuryID            *uuid.UUID
	NewInjuryTitle      *string
	Cause               *string
	CauseNote           *string
	InjuryDurationValue *int
	InjuryDurationUnit  *string
	BodyAreas           []Area
	PainBefore          *int
	PainAfter           *int
	Analysis            *string
	Treatments          []string
	TreatmentNote       *string
	Conclusion          *string
	ExtraPoints         int
	InjurySurcharge     bool
	ClientUpdatedAt     *time.Time
}

func (s *Service) validate(ctx context.Context, q *db.Queries, in *Input) error {
	f := map[string]string{}
	in.Complaint = strings.TrimSpace(in.Complaint)
	if in.Complaint == "" {
		f["complaint"] = "Isi keluhan pasien."
	}
	for k, v := range map[string]*int{"pain_before": in.PainBefore, "pain_after": in.PainAfter} {
		if v != nil && (*v < 0 || *v > 10) {
			f[k] = "Skala nyeri 0–10."
		}
	}
	if in.Cause != nil && !db.InjuryCause(*in.Cause).Valid() {
		f["cause"] = "Penyebab tidak dikenal."
	}
	if in.InjuryDurationUnit != nil && !db.DurationUnit(*in.InjuryDurationUnit).Valid() {
		f["injury_duration_unit"] = "Satuan durasi tidak dikenal."
	}
	if in.InjuryDurationValue != nil && (*in.InjuryDurationValue <= 0 || *in.InjuryDurationValue > 1000) {
		f["injury_duration_value"] = "Durasi cedera tidak masuk akal."
	}
	if in.ExtraPoints < 0 || in.ExtraPoints > 50 {
		f["extra_points"] = "Titik tambahan 0–50."
	}
	for i, a := range in.BodyAreas {
		if !db.BodySide(a.Side).Valid() || !db.BodyMode(a.Mode).Valid() {
			f["body_areas"] = "Sisi/mode area tubuh tidak dikenal."
			break
		}
		ok, err := q.BodyAreaExists(ctx, a.Code)
		if err != nil {
			return err
		}
		if !ok {
			f["body_areas"] = "Area tubuh tidak dikenal: " + in.BodyAreas[i].Code
			break
		}
	}
	clean := in.Treatments[:0]
	for _, t := range in.Treatments {
		if t = strings.TrimSpace(t); t != "" {
			clean = append(clean, t)
		}
	}
	in.Treatments = clean
	if len(f) > 0 {
		return apperr.Validation(f)
	}
	return nil
}

// snapshot: isi record untuk revisi (sebelum perubahan, atau input yang kalah konflik).
func snapshot(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (s *Service) Put(ctx context.Context, id uuid.UUID, in Input, ifMatch *int) (*Record, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsWrite) {
		return nil, apperr.Forbidden("")
	}
	if in.Treatments == nil {
		in.Treatments = []string{}
	}
	var conflict *ConflictError
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		sess, err := q.GetSessionForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && (sess.TherapistID == nil || *sess.TherapistID != p.ID || !p.InBranch(sess.BranchID))) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		switch sess.Status {
		case db.SessionStatusArrived, db.SessionStatusInProgress, db.SessionStatusCompleted:
		case db.SessionStatusScheduled:
			if sess.LocationType != db.LocationTypeHomeVisit {
				return apperr.Conflict("invalid_transition", "Rekam sesi dibuka setelah pasien datang.")
			}
		default:
			return apperr.Conflict("invalid_transition", "Sesi ini tidak bisa diberi rekam.")
		}
		if err := s.validate(ctx, q, &in); err != nil {
			return err
		}
		dev := principal.MetaFrom(ctx).DeviceID
		var devPtr *string
		if dev != "" {
			devPtr = &dev
		}
		cur, err := q.GetRecordForUpdate(ctx, id)
		exists := err == nil && cur.DeletedAt == nil
		if err != nil && !app.IsNoRows(err) {
			return err
		}
		if exists {
			if cur.CreatedBy != p.ID {
				return apperr.Forbidden("Rekam sesi ini dibuat terapis lain.")
			}
			if s.d.Now().After(cur.CreatedAt.Add(s.window(ctx))) {
				return apperr.Conflict("conflict", "Lewat batas edit. Tambahkan addendum.").WithDetails(map[string]any{"reason": "edit_window_closed"})
			}
			if ifMatch != nil && int32(*ifMatch) != cur.Version {
				// Versi yang kalah disimpan agar tidak ada catatan medis yang hilang.
				v := int32(*ifMatch)
				if _, err := q.InsertRevision(ctx, db.InsertRevisionParams{SessionID: id, Kind: "conflict_copy", Version: &v,
					Snapshot: snapshot(in), ActorID: p.ID, DeviceID: devPtr}); err != nil {
					return err
				}
				server, err := s.load(ctx, q, id)
				if err != nil {
					return err
				}
				conflict = &ConflictError{Server: server}
				return nil // commit conflict_copy, lalu kembalikan 409
			}
			prev, err := s.load(ctx, q, id)
			if err != nil {
				return err
			}
			if _, err := q.InsertRevision(ctx, db.InsertRevisionParams{SessionID: id, Kind: "edit", Version: &cur.Version,
				Snapshot: snapshot(prev), ActorID: p.ID, DeviceID: devPtr}); err != nil {
				return err
			}
		}
		injury := in.InjuryID
		if injury != nil {
			ok, err := q.InjuryBelongsTo(ctx, db.InjuryBelongsToParams{ID: *injury, PatientID: sess.PatientID})
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Field("injury_id", "Cedera tidak ditemukan pada pasien ini.")
			}
		} else if in.NewInjuryTitle != nil && strings.TrimSpace(*in.NewInjuryTitle) != "" {
			newID, err := q.CreateInjury(ctx, db.CreateInjuryParams{PatientID: sess.PatientID, Title: strings.TrimSpace(*in.NewInjuryTitle),
				Cause: nullCause(in.Cause), CauseNote: in.CauseNote, DurationValue: i16(in.InjuryDurationValue), DurationUnit: nullUnit(in.InjuryDurationUnit)})
			if err != nil {
				return err
			}
			injury = &newID
		}
		if _, err := q.UpsertRecord(ctx, db.UpsertRecordParams{SessionID: id, Complaint: in.Complaint, InjuryID: injury,
			Cause: nullCause(in.Cause), CauseNote: in.CauseNote, InjuryDurationValue: i16(in.InjuryDurationValue),
			InjuryDurationUnit: nullUnit(in.InjuryDurationUnit), Analysis: in.Analysis, Conclusion: in.Conclusion,
			PainBefore: i16(in.PainBefore), PainAfter: i16(in.PainAfter), Treatments: in.Treatments, TreatmentNote: in.TreatmentNote,
			ExtraPoints: int16(in.ExtraPoints), InjurySurcharge: in.InjurySurcharge, CreatedBy: p.ID}); err != nil {
			return err
		}
		if err := q.DeleteRecordAreas(ctx, id); err != nil {
			return err
		}
		for _, a := range in.BodyAreas {
			if err := q.InsertRecordArea(ctx, db.InsertRecordAreaParams{SessionID: id, AreaCode: a.Code,
				Side: db.BodySide(a.Side), Mode: db.BodyMode(a.Mode)}); err != nil {
				return err
			}
		}
		meta := map[string]any{"new": !exists}
		if in.ClientUpdatedAt != nil {
			meta["client_updated_at"] = in.ClientUpdatedAt
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "save", ObjectType: "session_record", ObjectID: id.String(),
			PatientID: &sess.PatientID, BranchID: &sess.BranchID, Meta: meta})
	})
	if err != nil {
		return nil, err
	}
	if conflict != nil {
		return nil, conflict
	}
	return s.load(ctx, s.d.Q, id)
}

func nullCause(c *string) db.NullInjuryCause {
	if c == nil {
		return db.NullInjuryCause{}
	}
	return db.NullInjuryCause{InjuryCause: db.InjuryCause(*c), Valid: true}
}

func nullUnit(u *string) db.NullDurationUnit {
	if u == nil {
		return db.NullDurationUnit{}
	}
	return db.NullDurationUnit{DurationUnit: db.DurationUnit(*u), Valid: true}
}

func i16(v *int) *int16 {
	if v == nil {
		return nil
	}
	x := int16(*v)
	return &x
}

// Delete (hapus lunak): pembuat dalam jendela edit, atau owner/admin. Isi disimpan di revisi "delete".
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	p := principal.From(ctx)
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		sess, err := s.session(ctx, q, id)
		if err != nil {
			return err
		}
		cur, err := q.GetRecordForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && cur.DeletedAt != nil) {
			return apperr.NotFound("Rekam sesi belum ada.")
		}
		if err != nil {
			return err
		}
		manager := p.HasRole(principal.Owner) || p.HasRole(principal.Admin)
		ownInWindow := cur.CreatedBy == p.ID && !s.d.Now().After(cur.CreatedAt.Add(s.window(ctx)))
		if !manager && !ownInWindow {
			return apperr.Forbidden("Hanya pembuat (≤24 jam) atau owner yang bisa menghapus.")
		}
		if sess.Status == db.SessionStatusCompleted && !manager {
			return apperr.Conflict("invalid_transition", "Sesi sudah selesai. Minta owner untuk menghapus.")
		}
		prev, err := s.load(ctx, q, id)
		if err != nil {
			return err
		}
		if _, err := q.InsertRevision(ctx, db.InsertRevisionParams{SessionID: id, Kind: "delete", Version: &cur.Version,
			Snapshot: snapshot(prev), ActorID: p.ID}); err != nil {
			return err
		}
		if err := q.SoftDeleteRecord(ctx, db.SoftDeleteRecordParams{SessionID: id, DeletedBy: &p.ID}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "delete", ObjectType: "session_record", ObjectID: id.String(),
			PatientID: &sess.PatientID, BranchID: &sess.BranchID})
	})
}

// Addendum: tambahan catatan setelah jendela edit (tidak mengubah isi asli).
func (s *Service) Addendum(ctx context.Context, id uuid.UUID, text string) (db.ListRevisionsRow, error) {
	p := principal.From(ctx)
	var out db.ListRevisionsRow
	text = strings.TrimSpace(text)
	if !p.Can(principal.RecordsWrite) {
		return out, apperr.Forbidden("")
	}
	if text == "" {
		return out, apperr.Field("text", "Isi addendum.")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		sess, err := s.session(ctx, q, id)
		if err != nil {
			return err
		}
		cur, err := q.GetRecordForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && cur.DeletedAt != nil) {
			return apperr.NotFound("Rekam sesi belum ada.")
		}
		if err != nil {
			return err
		}
		if cur.CreatedBy != p.ID && (sess.TherapistID == nil || *sess.TherapistID != p.ID) {
			return apperr.Forbidden("Addendum hanya oleh terapis sesi ini.")
		}
		rev, err := q.InsertRevision(ctx, db.InsertRevisionParams{SessionID: id, Kind: "addendum", Version: &cur.Version,
			Snapshot: snapshot(map[string]string{"text": text}), ActorID: p.ID})
		if err != nil {
			return err
		}
		name, err := q.StaffName(ctx, p.ID)
		if err != nil {
			return err
		}
		out = db.ListRevisionsRow{ID: rev.ID, SessionID: rev.SessionID, Kind: rev.Kind, Version: rev.Version,
			Snapshot: rev.Snapshot, ActorID: rev.ActorID, DeviceID: rev.DeviceID, At: rev.At, ActorName: name}
		return app.Audit(ctx, q, app.AuditEntry{Action: "addendum", ObjectType: "session_record", ObjectID: id.String(),
			PatientID: &sess.PatientID, BranchID: &sess.BranchID})
	})
	return out, err
}

func (s *Service) Revisions(ctx context.Context, id uuid.UUID) ([]db.ListRevisionsRow, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsReadFull) {
		return nil, apperr.Forbidden("")
	}
	if _, err := s.session(ctx, s.d.Q, id); err != nil {
		return nil, err
	}
	return s.d.Q.ListRevisions(ctx, id)
}

// SendSummary: ringkasan TANPA analisa ke WA pasien (antre di message_outbox, dikirim worker fase 2).
func (s *Service) SendSummary(ctx context.Context, id uuid.UUID) error {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsWrite) {
		return apperr.Forbidden("")
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		sess, err := q.GetSessionForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && (sess.TherapistID == nil || *sess.TherapistID != p.ID)) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		r, err := s.load(ctx, q, id)
		if app.IsNoRows(err) || (err == nil && r.DeletedAt != nil) {
			return apperr.Conflict("invalid_transition", "Isi rekam sesi dulu.")
		}
		if err != nil {
			return err
		}
		pt, err := q.GetPatient(ctx, sess.PatientID)
		if err != nil {
			return err
		}
		if pt.Phone == nil {
			return apperr.Field("phone", "Pasien belum punya nomor HP.")
		}
		vars, _ := json.Marshal(map[string]any{"nama": pt.Name, "tanggal": sess.ScheduledStart.In(sessions.Jakarta).Format("02/01/2006"),
			"keluhan": r.Complaint, "kesimpulan": r.Conclusion, "treatments": r.Treatments,
			"nyeri_sebelum": r.PainBefore, "nyeri_sesudah": r.PainAfter})
		related := "session"
		if err := q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *pt.Phone,
			TemplateKey: ptr("session_summary"), Variables: vars, RelatedType: &related, RelatedID: &id}); err != nil {
			return err
		}
		if err := q.MarkSummarySent(ctx, id); err != nil {
			return err
		}
		if err := notify.ToPatient(ctx, q, sess.PatientID, notify.Message{Type: "session.summary", Title: "Ringkasan sesi tersedia",
			Body:     "Hasil terapi " + sess.ScheduledStart.In(sessions.Jakarta).Format("02/01") + " dan saran terapis sudah bisa dilihat.",
			DeepLink: "onelotus://pasien/riwayat", Data: map[string]any{"session_id": id}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "send_summary", ObjectType: "session_record", ObjectID: id.String(),
			PatientID: &sess.PatientID, BranchID: &sess.BranchID})
	})
}

func ptr[T any](v T) *T { return &v }
