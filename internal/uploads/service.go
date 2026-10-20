// Package uploads: lampiran klinis (§12): minta tiket unggah → klien PUT → complete (server cek objek) →
// unduh lewat signed URL 5 menit. Akses rontgen dicatat di audit log.
package uploads

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/storage"
)

const (
	maxClinicalBytes   = 10 << 20
	maxPerOwner        = 10
	maxVoiceSec        = 120
	uploadTTL          = 10 * time.Minute
	downloadTTL        = 5 * time.Minute
	clinicalBucketName = "clinical"
)

var mimeExt = map[string]string{
	"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/heic": "heic",
	"application/pdf": "pdf", "audio/mp4": "m4a", "audio/aac": "aac", "audio/mpeg": "mp3", "audio/ogg": "ogg",
	"audio/webm": "webm", "video/mp4": "mp4",
}

type Service struct {
	d  *app.Deps
	st *storage.Client
}

func New(d *app.Deps, st *storage.Client) *Service { return &Service{d: d, st: st} }

type Request struct {
	ID          *uuid.UUID
	OwnerType   string
	OwnerID     uuid.UUID
	Kind        string
	Mime        string
	SizeBytes   int64
	DurationSec *int
}

type Ticket struct {
	Attachment db.Attachment
	UploadURL  string
	ExpiresAt  time.Time
}

// owner: cek hak unggah/lihat pada pemilik lampiran; hasil = patient_id + branch untuk path & audit.
func (s *Service) owner(ctx context.Context, q *db.Queries, ownerType string, ownerID uuid.UUID, write bool) (patientID, branchID uuid.UUID, err error) {
	p := principal.From(ctx)
	switch ownerType {
	case "session", "home_visit":
		v, err := q.GetSessionView(ctx, ownerID)
		if app.IsNoRows(err) {
			return uuid.Nil, uuid.Nil, apperr.NotFound("Sesi tidak ditemukan.")
		}
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		ss := v.Session
		own := ss.TherapistID != nil && *ss.TherapistID == p.ID
		if write && !own {
			return uuid.Nil, uuid.Nil, apperr.Forbidden("Hanya terapis sesi ini yang bisa mengunggah.")
		}
		if !write && sessions.CanSee(p, ss) != nil {
			ok, err := q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: ss.PatientID, TherapistID: &p.ID})
			if err != nil {
				return uuid.Nil, uuid.Nil, err
			}
			if !ok {
				return uuid.Nil, uuid.Nil, apperr.NotFound("Lampiran tidak ditemukan.")
			}
		}
		return ss.PatientID, ss.BranchID, nil
	case "patient":
		if write && !p.Can(principal.PatientsWrite) && !p.Can(principal.RecordsWrite) {
			return uuid.Nil, uuid.Nil, apperr.Forbidden("")
		}
		if !p.Can(principal.PatientsRead) {
			ok, err := q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: ownerID, TherapistID: &p.ID})
			if err != nil {
				return uuid.Nil, uuid.Nil, err
			}
			if !ok {
				return uuid.Nil, uuid.Nil, apperr.NotFound("Pasien tidak ditemukan.")
			}
		}
		return ownerID, p.BranchID, nil
	case "payment":
		// Bukti transfer manual: owner_id = id tagihan (KS-10 Transfer).
		inv, err := q.GetInvoice(ctx, ownerID)
		if app.IsNoRows(err) || (err == nil && !p.InBranch(inv.BranchID)) {
			return uuid.Nil, uuid.Nil, apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		if !p.Can(principal.PaymentsCreate) && !p.Can(principal.PaymentsVerifyTransfer) && !p.Can(principal.TransitionStartFinish) {
			return uuid.Nil, uuid.Nil, apperr.Forbidden("")
		}
		return inv.PatientID, inv.BranchID, nil
	case "intake":
		// Rontgen dari form WB-01 yang belum diproses: kasir/owner cabang.
		if write || !p.Can(principal.IntakeProcess) {
			return uuid.Nil, uuid.Nil, apperr.Forbidden("")
		}
		return uuid.Nil, p.BranchID, nil
	}
	// payment/refund/exercise: fase 2–3.
	return uuid.Nil, uuid.Nil, apperr.ErrNotImpl
}

func (s *Service) RequestUpload(ctx context.Context, in Request) (*Ticket, error) {
	p, err := staff(ctx)
	if err != nil {
		return nil, err
	}
	if !s.st.Enabled() {
		return nil, storage.ErrDisabled
	}
	f := map[string]string{}
	in.Mime = strings.ToLower(strings.TrimSpace(in.Mime))
	ext, okMime := mimeExt[in.Mime]
	if !okMime {
		f["mime"] = "Jenis file tidak didukung."
	}
	if !db.AttachmentKind(in.Kind).Valid() || (in.Kind == "transfer_proof") != (in.OwnerType == "payment") {
		f["kind"] = "Jenis lampiran tidak dikenal."
	}
	if in.SizeBytes <= 0 || in.SizeBytes > maxClinicalBytes {
		f["size_bytes"] = "Ukuran file maksimal 10 MB."
	}
	if in.Kind == "voice" && (in.DurationSec == nil || *in.DurationSec <= 0 || *in.DurationSec > maxVoiceSec) {
		f["duration_sec"] = "Rekaman suara maksimal 2 menit."
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	q := s.d.Q
	patientID, _, err := s.owner(ctx, q, in.OwnerType, in.OwnerID, true)
	if err != nil {
		return nil, err
	}
	ownerType := db.AttachmentOwner(in.OwnerType)
	n, err := q.CountOwnerAttachments(ctx, db.CountOwnerAttachmentsParams{OwnerType: ownerType, OwnerID: in.OwnerID})
	if err != nil {
		return nil, err
	}
	if n >= maxPerOwner {
		return nil, apperr.Field("owner_id", "Maksimal 10 lampiran per sesi.")
	}
	id := uuid.New()
	if in.ID != nil {
		id = *in.ID
	}
	sessionPart := in.OwnerID.String()
	if in.OwnerType == "patient" {
		sessionPart = "profile"
	}
	bucket := clinicalBucketName
	object := patientID.String() + "/" + sessionPart + "/" + id.String() + "." + ext
	if in.OwnerType == "payment" {
		bucket, object = "payments", in.OwnerID.String()+"/"+id.String()+"."+ext
	}
	url, err := s.st.SignUpload(ctx, bucket, object)
	if err != nil {
		return nil, err
	}
	var dur *int32
	if in.DurationSec != nil {
		d := int32(*in.DurationSec)
		dur = &d
	}
	a, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{ID: id, OwnerType: ownerType, OwnerID: in.OwnerID,
		Kind: db.AttachmentKind(in.Kind), StoragePath: bucket + "/" + object, Mime: in.Mime, SizeBytes: in.SizeBytes,
		DurationSec: dur, UploadedByType: db.SubjectTypeStaff, UploadedBy: &p.ID})
	if err != nil {
		if strings.Contains(err.Error(), "23505") {
			return nil, apperr.Conflict("conflict", "Lampiran dengan id ini sudah ada.")
		}
		return nil, err
	}
	return &Ticket{Attachment: a, UploadURL: url, ExpiresAt: s.d.Now().Add(uploadTTL)}, nil
}

func split(path string) (bucket, object string) {
	bucket, object, _ = strings.Cut(path, "/")
	return
}

// Complete: objek harus ada di Storage dengan ukuran sama dengan yang diminta.
func (s *Service) Complete(ctx context.Context, id uuid.UUID) (db.Attachment, error) {
	p, err := staff(ctx)
	if err != nil {
		return db.Attachment{}, err
	}
	q := s.d.Q
	a, err := q.GetAttachment(ctx, id)
	if app.IsNoRows(err) || (err == nil && (a.UploadedBy == nil || *a.UploadedBy != p.ID)) {
		return db.Attachment{}, apperr.NotFound("Lampiran tidak ditemukan.")
	}
	if err != nil {
		return db.Attachment{}, err
	}
	if a.Status == db.UploadStatusUploaded {
		return a, nil
	}
	bucket, object := split(a.StoragePath)
	size, ok, err := s.st.Stat(ctx, bucket, object)
	if err != nil {
		return db.Attachment{}, err
	}
	if !ok {
		return db.Attachment{}, apperr.Conflict("conflict", "File belum terunggah. Ulangi unggah.")
	}
	if size > 0 && size != a.SizeBytes {
		_, _ = q.MarkAttachment(ctx, db.MarkAttachmentParams{ID: id, Status: db.UploadStatusFailed})
		return db.Attachment{}, apperr.Field("size_bytes", "Ukuran file tidak sama dengan yang diminta.")
	}
	return q.MarkAttachment(ctx, db.MarkAttachmentParams{ID: id, Status: db.UploadStatusUploaded})
}

// URL: signed URL 5 menit. Rontgen butuh attachments.xray.read dan selalu diaudit.
func (s *Service) URL(ctx context.Context, id uuid.UUID) (string, time.Time, error) {
	p, err := staff(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	q := s.d.Q
	a, err := q.GetAttachment(ctx, id)
	if app.IsNoRows(err) {
		return "", time.Time{}, apperr.NotFound("Lampiran tidak ditemukan.")
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if a.Status != db.UploadStatusUploaded {
		return "", time.Time{}, apperr.Conflict("conflict", "File belum selesai diunggah.")
	}
	if a.Kind == db.AttachmentKindXray && !p.Can(principal.XrayRead) {
		return "", time.Time{}, apperr.Forbidden("")
	}
	patientID, branchID, err := s.owner(ctx, q, string(a.OwnerType), a.OwnerID, false)
	if err != nil {
		return "", time.Time{}, err
	}
	bucket, object := split(a.StoragePath)
	url, err := s.st.SignDownload(ctx, bucket, object, downloadTTL)
	if err != nil {
		return "", time.Time{}, err
	}
	var pid *uuid.UUID
	if patientID != uuid.Nil {
		pid = &patientID
	}
	if err := app.Audit(ctx, q, app.AuditEntry{Action: "view", ObjectType: "attachment", ObjectID: id.String(),
		PatientID: pid, BranchID: &branchID, Meta: map[string]any{"kind": a.Kind}}); err != nil {
		return "", time.Time{}, err
	}
	return url, s.d.Now().Add(downloadTTL), nil
}

func staff(ctx context.Context) (*principal.Principal, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, apperr.ErrNotImpl // unggahan pasien: fase 3
	}
	return p, nil
}
