package uploads

// Unggahan dari form booking web (tanpa login): rontgen / hasil pemeriksaan pasien.
// Sama amannya dengan lampiran klinis lain: isi dienkripsi AES-256-GCM (filecrypt, kunci FILE_ENCRYPTION_KEY)
// sebelum disimpan sebagai ciphertext di bucket privat `clinical`; tidak ada URL publik, staf membuka lewat API
// (login + hak attachments.xray.read) dan setiap lihat diaudit.

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// IntakeMaxBytes: batas satu file dari form web (gambar diperkecil di browser sebelum dikirim).
const IntakeMaxBytes = 8 << 20

// intakeMimes: hanya gambar & PDF (bukan audio/video) dari pengunjung tanpa login.
var intakeMimes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/heic": true, "application/pdf": true}

// PublicUpload: simpan satu file rontgen dari form web. Lampiran belum punya pemilik (owner_id = id sendiri)
// sampai form dikirim (ClaimIntake); yang tidak pernah diklaim dihapus oleh CleanupIntake.
func (s *Service) PublicUpload(ctx context.Context, mime string, data []byte) (db.Attachment, error) {
	return s.intakeUpload(ctx, mime, data, db.SubjectTypePublic, nil)
}

// PatientUpload: rontgen dari aplikasi pasien saat booking (diklaim ke booking milik pasien itu sendiri).
func (s *Service) PatientUpload(ctx context.Context, mime string, data []byte) (db.Attachment, error) {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return db.Attachment{}, apperr.Forbidden("")
	}
	id := p.ID
	return s.intakeUpload(ctx, mime, data, db.SubjectTypePatient, &id)
}

func (s *Service) intakeUpload(ctx context.Context, mime string, data []byte, byType db.SubjectType, by *uuid.UUID) (db.Attachment, error) {
	return s.storeXray(ctx, mime, data, byType, by, db.AttachmentOwnerIntake, nil)
}

// StaffPatientXray: foto rontgen/MRI yang diunggah terapis/admin langsung ke data pasien (menu klinik).
// Aturan file sama dengan form web (foto/PDF, maks. 8 MB, dienkripsi sebelum disimpan).
func (s *Service) StaffPatientXray(ctx context.Context, patientID uuid.UUID, mime string, data []byte) (db.Attachment, error) {
	p := principal.From(ctx)
	if !p.IsStaff() || !p.Can(principal.XrayRead) {
		return db.Attachment{}, apperr.Forbidden("")
	}
	id := p.ID
	return s.storeXray(ctx, mime, data, db.SubjectTypeStaff, &id, db.AttachmentOwnerPatient, &patientID)
}

// storeXray: owner nil = lampiran intake menunggu diklaim (owner_id = id sendiri).
func (s *Service) storeXray(ctx context.Context, mime string, data []byte, byType db.SubjectType, by *uuid.UUID,
	ownerType db.AttachmentOwner, owner *uuid.UUID) (db.Attachment, error) {
	if err := s.ready(); err != nil {
		return db.Attachment{}, err
	}
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	if !intakeMimes[mime] {
		return db.Attachment{}, apperr.Field("file", "Format file harus foto (JPG/PNG/HEIC) atau PDF.")
	}
	if len(data) == 0 || len(data) > IntakeMaxBytes {
		return db.Attachment{}, apperr.Field("file", "Ukuran file maksimal 8 MB.")
	}
	if !sniffOK(mime, data) {
		return db.Attachment{}, apperr.Field("file", "Isi file tidak sesuai jenisnya.")
	}
	id := uuid.New()
	ownerID, folder := id, "intake/"
	if owner != nil {
		ownerID, folder = *owner, "patient/"
	}
	object := folder + id.String() + "." + mimeExt[mime] + ".enc"
	sealed, err := s.box.Seal(data, id.String())
	if err != nil {
		return db.Attachment{}, err
	}
	if err := s.st.Upload(ctx, clinicalBucketName, object, "application/octet-stream", sealed); err != nil {
		return db.Attachment{}, err
	}
	_, err = s.d.Q.CreateAttachment(ctx, db.CreateAttachmentParams{ID: id, OwnerType: ownerType, OwnerID: ownerID,
		Kind: db.AttachmentKindXray, StoragePath: clinicalBucketName + "/" + object, Mime: mime, SizeBytes: int64(len(data)),
		UploadedByType: byType, UploadedBy: by})
	if err != nil {
		_ = s.st.Delete(context.WithoutCancel(ctx), clinicalBucketName, object)
		return db.Attachment{}, err
	}
	return s.d.Q.MarkAttachment(ctx, db.MarkAttachmentParams{ID: id, Status: db.UploadStatusUploaded})
}

// ClaimIntake: kaitkan unggahan form web (token sudah diverifikasi pemanggil) ke booking.
func (s *Service) ClaimIntake(ctx context.Context, ids []uuid.UUID, bookingID uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.d.Q.ClaimIntakeAttachments(ctx, ids, bookingID, db.SubjectTypePublic, nil)
	return err
}

// MaxIntakeFiles: jumlah rontgen per booking (form web & aplikasi pasien).
const MaxIntakeFiles = 3

// ClaimPatientIntake: aplikasi pasien mengaitkan unggahannya sendiri ke booking miliknya.
func (s *Service) ClaimPatientIntake(ctx context.Context, bookingID uuid.UUID, ids []uuid.UUID) (int64, error) {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return 0, apperr.Forbidden("")
	}
	if len(ids) == 0 || len(ids) > MaxIntakeFiles {
		return 0, apperr.Field("ids", "Pilih 1–3 file rontgen.")
	}
	_, pid, err := s.d.Q.BookingOwner(ctx, bookingID)
	if app.IsNoRows(err) || (err == nil && (pid == nil || *pid != *p.PatientID)) {
		return 0, apperr.NotFound("Booking tidak ditemukan.")
	}
	if err != nil {
		return 0, err
	}
	acc := p.ID
	return s.d.Q.ClaimIntakeAttachments(ctx, ids, bookingID, db.SubjectTypePatient, &acc)
}

// BookingAttachments: file dari form web untuk sebuah booking (staf cabang booking itu).
func (s *Service) BookingAttachments(ctx context.Context, bookingID uuid.UUID) ([]db.Attachment, error) {
	if _, _, err := s.owner(ctx, s.d.Q, "intake", bookingID, false); err != nil {
		return nil, err
	}
	list, err := s.d.Q.ListOwnerAttachments(ctx, db.ListOwnerAttachmentsParams{OwnerType: db.AttachmentOwnerIntake, OwnerID: bookingID})
	if err != nil {
		return nil, err
	}
	if !principal.From(ctx).Can(principal.XrayRead) {
		return []db.Attachment{}, nil // ada file tapi peran ini tidak boleh melihat rontgen
	}
	return list, nil
}

// SessionIntakeAttachments: file form web dari booking asal sesi (dibuka terapis di rekam sesi).
func (s *Service) SessionIntakeAttachments(ctx context.Context, sessionID uuid.UUID) ([]db.Attachment, error) {
	v, err := s.d.Q.GetSessionView(ctx, sessionID)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Sesi tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	if v.Session.BookingID == nil {
		return []db.Attachment{}, nil
	}
	return s.BookingAttachments(ctx, *v.Session.BookingID)
}

// intakeOwner: hak lihat lampiran form web = staf di cabang booking (rontgen tetap butuh xray.read).
func (s *Service) intakeOwner(ctx context.Context, q *db.Queries, bookingID uuid.UUID, write bool) (patientID, branchID uuid.UUID, err error) {
	p := principal.From(ctx)
	if write || !p.IsStaff() {
		return uuid.Nil, uuid.Nil, apperr.Forbidden("")
	}
	branch, pid, err := q.BookingOwner(ctx, bookingID)
	if app.IsNoRows(err) || (err == nil && !p.InBranch(branch)) {
		return uuid.Nil, uuid.Nil, apperr.NotFound("Lampiran tidak ditemukan.")
	}
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if pid != nil {
		patientID = *pid
	}
	return patientID, branch, nil
}

// CleanupIntake (job): hapus unggahan form web yang tidak pernah dikirim setelah 24 jam (objek + baris).
func (s *Service) CleanupIntake(ctx context.Context) error {
	if !s.st.Enabled() {
		return nil
	}
	list, err := s.d.Q.OrphanIntakeAttachments(ctx, s.d.Now().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	for _, a := range list {
		bucket, object := split(a.StoragePath)
		if err := s.st.Delete(ctx, bucket, object); err != nil {
			slog.Warn("hapus unggahan form web gagal", "id", a.ID, "err", err)
			continue
		}
		if err := s.d.Q.DeleteOrphanIntake(ctx, a.ID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteStaffXray: hapus foto rontgen yang diunggah staf ke data pasien (salah unggah). Unggahan pasien
// (form web / aplikasi) tidak bisa dihapus dari sini.
func (s *Service) DeleteStaffXray(ctx context.Context, patientID, id uuid.UUID) error {
	p := principal.From(ctx)
	if !p.IsStaff() || !p.Can(principal.XrayRead) {
		return apperr.Forbidden("")
	}
	a, err := s.d.Q.GetAttachment(ctx, id)
	if app.IsNoRows(err) || (err == nil && (a.OwnerType != db.AttachmentOwnerPatient || a.OwnerID != patientID ||
		a.UploadedByType != db.SubjectTypeStaff)) {
		return apperr.NotFound("Foto tidak ditemukan.")
	}
	if err != nil {
		return err
	}
	if _, err := s.d.Pool.Exec(ctx, `DELETE FROM attachments WHERE id = $1`, id); err != nil {
		return err
	}
	bucket, object := split(a.StoragePath)
	if err := s.st.Delete(context.WithoutCancel(ctx), bucket, object); err != nil {
		slog.Warn("hapus file rontgen di storage gagal", "id", id, "err", err)
	}
	return nil
}
