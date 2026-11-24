// Package uploads: lampiran klinis (§12): minta tiket → aplikasi PUT isi file ke API → server mengenkripsi
// (AES-256-GCM, filecrypt) lalu menyimpan ciphertext di bucket privat. File tidak pernah tersimpan polos dan
// tidak ada URL publik: aplikasi mengunduh lewat API (login + hak akses), server mendekripsi. Setiap lihat diaudit.
package uploads

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/filecrypt"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/storage"
)

const (
	maxClinicalBytes = 10 << 20
	// MaxBytes: batas isi PUT /v1/uploads/{id}/content.
	MaxBytes           = maxClinicalBytes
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
	d   *app.Deps
	st  *storage.Client
	box *filecrypt.Box
}

func New(d *app.Deps, st *storage.Client, box *filecrypt.Box) *Service {
	return &Service{d: d, st: st, box: box}
}

var errCryptoOff = apperr.New(http.StatusServiceUnavailable, "storage_unavailable", "Enkripsi file belum dikonfigurasi.")

func (s *Service) ready() error {
	if !s.st.Enabled() {
		return storage.ErrDisabled
	}
	if !s.box.Enabled() {
		return errCryptoOff
	}
	return nil
}

// UploadPath / ContentPath: alamat API untuk mengunggah (PUT) / mengunduh (GET) isi lampiran.
func UploadPath(id uuid.UUID) string  { return "/v1/uploads/" + id.String() + "/content" }
func ContentPath(id uuid.UUID) string { return "/v1/attachments/" + id.String() + "/content" }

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
	case "intake":
		return s.intakeOwner(ctx, q, ownerID, write)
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
	}
	// payment/refund/exercise: fase 2–3.
	return uuid.Nil, uuid.Nil, apperr.ErrNotImpl
}

func (s *Service) RequestUpload(ctx context.Context, in Request) (*Ticket, error) {
	p, err := staff(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.ready(); err != nil {
		return nil, err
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
	// Ekstensi .enc: isi objek adalah ciphertext, jenis asli disimpan di kolom mime.
	object := patientID.String() + "/" + sessionPart + "/" + id.String() + "." + ext + ".enc"
	if in.OwnerType == "payment" {
		bucket, object = "payments", in.OwnerID.String()+"/"+id.String()+"."+ext+".enc"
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
	return &Ticket{Attachment: a, UploadURL: UploadPath(id), ExpiresAt: s.d.Now().Add(uploadTTL)}, nil
}

func split(path string) (bucket, object string) {
	bucket, object, _ = strings.Cut(path, "/")
	return
}

// own: lampiran yang diunggah pemanggil.
func (s *Service) own(ctx context.Context, id uuid.UUID) (db.Attachment, error) {
	p, err := staff(ctx)
	if err != nil {
		return db.Attachment{}, err
	}
	a, err := s.d.Q.GetAttachment(ctx, id)
	if app.IsNoRows(err) || (err == nil && (a.UploadedBy == nil || *a.UploadedBy != p.ID)) {
		return db.Attachment{}, apperr.NotFound("Lampiran tidak ditemukan.")
	}
	return a, err
}

// sniffOK: isi file harus cocok dengan jenis yang diminta (cegah HTML/skrip menyamar jadi gambar).
// Jenis yang tak dikenali DetectContentType (HEIC, AAC, M4A) diterima apa adanya.
func sniffOK(declared string, data []byte) bool {
	got := http.DetectContentType(data)
	return got == declared || got == "application/octet-stream" ||
		(declared == "audio/mp4" && got == "video/mp4") || (declared == "audio/webm" && got == "video/webm")
}

// PutContent: terima isi file dari aplikasi, enkripsi, simpan ciphertext. Ukuran harus sama dengan tiket.
func (s *Service) PutContent(ctx context.Context, id uuid.UUID, data []byte) (db.Attachment, error) {
	if err := s.ready(); err != nil {
		return db.Attachment{}, err
	}
	a, err := s.own(ctx, id)
	if err != nil {
		return db.Attachment{}, err
	}
	if a.Status == db.UploadStatusUploaded {
		return db.Attachment{}, apperr.Conflict("conflict", "File sudah terunggah.")
	}
	if int64(len(data)) != a.SizeBytes {
		return db.Attachment{}, apperr.Field("size_bytes", "Ukuran file tidak sama dengan yang diminta.")
	}
	if !sniffOK(a.Mime, data) {
		_, _ = s.d.Q.MarkAttachment(ctx, db.MarkAttachmentParams{ID: id, Status: db.UploadStatusFailed})
		return db.Attachment{}, apperr.Field("mime", "Isi file tidak sesuai jenisnya.")
	}
	sealed, err := s.box.Seal(data, a.ID.String())
	if err != nil {
		return db.Attachment{}, err
	}
	bucket, object := split(a.StoragePath)
	if err := s.st.Upload(ctx, bucket, object, "application/octet-stream", sealed); err != nil {
		return db.Attachment{}, err
	}
	return s.d.Q.MarkAttachment(ctx, db.MarkAttachmentParams{ID: id, Status: db.UploadStatusUploaded})
}

// Complete: konfirmasi (kompatibel dengan alur lama); isi sudah tersimpan oleh PutContent.
func (s *Service) Complete(ctx context.Context, id uuid.UUID) (db.Attachment, error) {
	a, err := s.own(ctx, id)
	if err != nil {
		return db.Attachment{}, err
	}
	if a.Status != db.UploadStatusUploaded {
		return db.Attachment{}, apperr.Conflict("upload_failed", "File belum terunggah. Ulangi unggah.")
	}
	return a, nil
}

// viewable: lampiran terunggah yang boleh dilihat pemanggil. Rontgen butuh attachments.xray.read.
func (s *Service) viewable(ctx context.Context, id uuid.UUID) (a db.Attachment, patientID, branchID uuid.UUID, err error) {
	p, err := staff(ctx)
	if err != nil {
		return
	}
	q := s.d.Q
	a, err = q.GetAttachment(ctx, id)
	if app.IsNoRows(err) {
		err = apperr.NotFound("Lampiran tidak ditemukan.")
		return
	}
	if err != nil {
		return
	}
	if a.Status != db.UploadStatusUploaded {
		err = apperr.Conflict("conflict", "File belum selesai diunggah.")
		return
	}
	if a.Kind == db.AttachmentKindXray && !p.Can(principal.XrayRead) {
		err = apperr.Forbidden("")
		return
	}
	patientID, branchID, err = s.owner(ctx, q, string(a.OwnerType), a.OwnerID, false)
	return
}

// URL: alamat API isi lampiran (bukan URL storage). Membukanya tetap butuh login + hak akses.
func (s *Service) URL(ctx context.Context, id uuid.UUID) (string, time.Time, error) {
	if _, _, _, err := s.viewable(ctx, id); err != nil {
		return "", time.Time{}, err
	}
	return ContentPath(id), s.d.Now().Add(downloadTTL), nil
}

// Content: unduh ciphertext, dekripsi, catat di audit log. Hasil: mime + isi asli.
func (s *Service) Content(ctx context.Context, id uuid.UUID) (string, []byte, error) {
	if err := s.ready(); err != nil {
		return "", nil, err
	}
	a, patientID, branchID, err := s.viewable(ctx, id)
	if err != nil {
		return "", nil, err
	}
	bucket, object := split(a.StoragePath)
	sealed, err := s.st.Download(ctx, bucket, object, a.SizeBytes+1024)
	if err != nil {
		return "", nil, err
	}
	plain, err := s.box.Open(sealed, a.ID.String())
	if err != nil {
		return "", nil, fmt.Errorf("lampiran %s: %w", a.ID, err)
	}
	var pid *uuid.UUID
	if patientID != uuid.Nil {
		pid = &patientID
	}
	if err := app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "view", ObjectType: "attachment", ObjectID: id.String(),
		PatientID: pid, BranchID: &branchID, Meta: map[string]any{"kind": a.Kind}}); err != nil {
		return "", nil, err
	}
	return a.Mime, plain, nil
}

func staff(ctx context.Context) (*principal.Principal, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, apperr.ErrNotImpl // unggahan pasien: fase 3
	}
	return p, nil
}
