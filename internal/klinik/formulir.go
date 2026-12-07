package klinik

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Formulir = pengganti halaman "Formulir" Laravel (hasil Google Form). Isinya kiriman yang menunggu persetujuan
// terapis/admin:
//   - formulir website (onelotusweb, pengganti Google Form), dan
//   - booking dari aplikasi pasien.
// Kiriman yang memakai pembayaran online baru muncul setelah lunas. Menyetujui = pasien mendapat nomor pasien
// (bila belum punya; Laravel: max(nomor) + 1), booking yang masih menunggu diterima, lalu aplikasi membuka
// Tambah Pemeriksaan dengan keluhan dari formulir.

// Intake: isian keluhan formulir (bookings.intake).
type Intake struct {
	Keluhan    *string `json:"keluhan"`
	Penyebab   *string `json:"penyebab"`
	LamaCedera *string `json:"lama_cedera"`
	Rontgen    *string `json:"rontgen"`
	Catatan    *string `json:"catatan"`
}

type FormulirPasien struct {
	ID          uuid.UUID `json:"id"`
	Nomor       *int32    `json:"nomor"`
	Nama        string    `json:"nama"`
	TTL         *string   `json:"ttl"`
	TempatLahir *string   `json:"tempat_lahir"`
	Gender      string    `json:"gender"`
	Tlp         *string   `json:"tlp"`
	Alamat      *string   `json:"alamat"`
	Instansi    *string   `json:"instansi"`
	Hobi        *string   `json:"hobi"`
	TB          *int16    `json:"tb"`
	BB          *float64  `json:"bb"`
}

type Formulir struct {
	ID          uuid.UUID       `json:"id"`
	Sumber      string          `json:"sumber"` // website / patient_app
	Status      string          `json:"status"` // status booking: pending, proposed, accepted
	Dikirim     string          `json:"dikirim"`
	Jadwal      *string         `json:"jadwal"`
	Layanan     string          `json:"layanan"`
	Lokasi      string          `json:"lokasi"`     // clinic / home_visit
	Pembayaran  string          `json:"pembayaran"` // lunas / tanpa_pembayaran
	Total       *int64          `json:"total"`
	Pasien      *FormulirPasien `json:"pasien"`
	Tamu        *string         `json:"tamu"` // nama tamu bila belum tertaut ke pasien
	Intake      Intake          `json:"intake"`
	FileRontgen int64           `json:"file_rontgen"`
	Cabang      SesiRef         `json:"cabang"`
	SesiID      *uuid.UUID      `json:"sesi_id"`
	Terapis     *SesiRef        `json:"terapis"` // terapis sesi (bila sudah terjadwal) atau pilihan pasien
}

// formulirFrom: kiriman yang belum disetujui. Tagihan (bila ada) harus sudah lunas.
const formulirFrom = `FROM bookings b
  JOIN services sv ON sv.id = b.service_id
  LEFT JOIN patients p ON p.id = b.patient_id
  JOIN branches br ON br.id = b.branch_id
  LEFT JOIN sessions se ON se.id = b.session_id
  LEFT JOIN staff st ON st.id = coalesce(se.therapist_id, b.preferred_staff_id)
  LEFT JOIN LATERAL (SELECT i.status, i.total FROM invoices i
                     WHERE i.id = b.dp_invoice_id OR (b.session_id IS NOT NULL AND i.session_id = b.session_id)
                     ORDER BY i.created_at DESC LIMIT 1) inv ON true
  WHERE b.source IN ('website', 'patient_app') AND b.approved_at IS NULL
    AND b.status IN ('pending', 'proposed', 'accepted')
    AND (inv.status IS NULL OR inv.status = 'paid')
    AND (se.id IS NULL OR se.status <> 'cancelled')
    AND b.branch_id = ANY($1)`

const formulirCols = `b.id, b.source::text, b.status::text, b.created_at, coalesce(se.scheduled_start, b.proposed_start, b.requested_start),
  sv.name, b.location_type::text, inv.status::text, inv.total, b.note, b.intake, b.guest,
  p.id, p.number, p.name, p.birth_date, p.birth_place, p.gender::text, p.phone, p.address, p.occupation, p.hobby,
  p.height_cm, p.weight_kg::float8,
  (SELECT count(*) FROM attachments a WHERE a.owner_type = 'intake' AND a.owner_id = b.id AND a.status = 'uploaded'),
  br.id, br.name, se.id, st.id, st.name`

func scanFormulir(row pgx.Row, admin bool) (Formulir, error) {
	var f Formulir
	var created, jadwal time.Time
	var invStatus, note *string
	var intake, guest []byte
	var pid *uuid.UUID
	var pNama, pGender *string
	var p FormulirPasien
	var ttl *time.Time
	var tlp *string
	var stID *uuid.UUID
	var stNama *string
	err := row.Scan(&f.ID, &f.Sumber, &f.Status, &created, &jadwal, &f.Layanan, &f.Lokasi, &invStatus, &f.Total, &note,
		&intake, &guest, &pid, &p.Nomor, &pNama, &ttl, &p.TempatLahir, &pGender, &tlp, &p.Alamat, &p.Instansi, &p.Hobi,
		&p.TB, &p.BB, &f.FileRontgen, &f.Cabang.ID, &f.Cabang.Nama, &f.SesiID, &stID, &stNama)
	if err != nil {
		return f, err
	}
	if stID != nil {
		f.Terapis = &SesiRef{ID: *stID, Nama: val(stNama)}
	}
	f.Dikirim = *fmtTime(&created)
	f.Jadwal = fmtTime(&jadwal)
	f.Pembayaran = "tanpa_pembayaran"
	if invStatus != nil {
		f.Pembayaran = "lunas"
	}
	if pid != nil {
		p.ID, p.Nama, p.TTL = *pid, val(pNama), fmtDate(ttl)
		p.Gender = genderOut(val(pGender))
		if admin {
			p.Tlp = localPhone(tlp)
		}
		f.Pasien = &p
	} else if len(guest) > 0 {
		var g struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(guest, &g)
		f.Tamu = &g.Name
	}
	f.Intake = intakeOf(intake, note)
	return f, nil
}

// intakeOf: bookings.intake; kiriman lama tanpa intake dibaca dari catatan booking
// ("Keluhan: … · sejak … · penyebab: … · rontgen: … · Catatan: … (form web)").
func intakeOf(raw []byte, note *string) Intake {
	var in Intake
	if len(raw) > 0 && string(raw) != "null" {
		_ = json.Unmarshal(raw, &in)
		in.Keluhan, in.Penyebab, in.LamaCedera = clean(in.Keluhan), clean(in.Penyebab), clean(in.LamaCedera)
		in.Rontgen, in.Catatan = clean(in.Rontgen), clean(in.Catatan)
		return in
	}
	n := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(val(note)), "(form web)"))
	if n == "" {
		return in
	}
	if !strings.HasPrefix(n, "Keluhan:") {
		in.Keluhan = clean(&n) // booking aplikasi: catatan bebas = keluhan
		return in
	}
	for _, part := range strings.Split(n, " · ") {
		part = strings.TrimSpace(part)
		cut := func(prefix string) *string {
			if strings.HasPrefix(strings.ToLower(part), strings.ToLower(prefix)) {
				v := strings.TrimSpace(part[len(prefix):])
				return clean(&v)
			}
			return nil
		}
		switch {
		case cut("Keluhan:") != nil:
			in.Keluhan = cut("Keluhan:")
		case cut("sejak") != nil:
			in.LamaCedera = cut("sejak")
		case cut("penyebab:") != nil:
			in.Penyebab = cut("penyebab:")
		case cut("rontgen:") != nil:
			in.Rontgen = cut("rontgen:")
		case cut("Catatan:") != nil:
			in.Catatan = cut("Catatan:")
		}
	}
	return in
}

// GET /v1/klinik/formulir?page=&per_page= — kiriman yang menunggu persetujuan, terbaru dulu.
// per_page=1 cukup untuk badge jumlah (meta.total).
func (s *Service) formulirList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	admin := isAdmin(ctx)
	page, per := paging(r, 20)
	branches := principal.From(ctx).BranchIDs
	var total int64
	if err := s.d.Pool.QueryRow(ctx, `SELECT count(*) `+formulirFrom, branches).Scan(&total); err != nil {
		apperr.Write(w, r, err)
		return
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT `+formulirCols+` `+formulirFrom+`
		ORDER BY (b.status IN ('pending', 'proposed')) DESC, b.created_at DESC LIMIT $2 OFFSET $3`, branches, per, (page-1)*per)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []Formulir{}
	for rows.Next() {
		f, err := scanFormulir(rows, admin)
		if err != nil {
			apperr.Write(w, r, err)
			return
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "meta": map[string]any{"page": page, "per_page": per, "total": total}})
}

func (s *Service) loadFormulir(ctx context.Context, id uuid.UUID) (Formulir, error) {
	return scanFormulir(s.d.Pool.QueryRow(ctx, `SELECT `+formulirCols+` `+formulirFrom+` AND b.id = $2`,
		principal.From(ctx).BranchIDs, id), isAdmin(ctx))
}

// GET /v1/klinik/formulir/{id}
func (s *Service) formulirGet(w http.ResponseWriter, r *http.Request) {
	id, okID := uuidParam(w, r, "Formulir tidak ditemukan.")
	if !okID {
		return
	}
	f, err := s.loadFormulir(r.Context(), id)
	if err != nil {
		fail(w, r, err, "Formulir tidak ditemukan atau sudah diproses.")
		return
	}
	ok(w, f)
}

type approveInput struct {
	Nomor *flexStr `json:"nomor"` // opsional: nomor pasien pilihan; kosong = nomor terbesar + 1
	// TerapisID: terapis yang menangani (opsional). Kosong = pilihan pasien / terapis kosong pertama.
	TerapisID *uuid.UUID `json:"terapis_id"`
}

// POST /v1/klinik/formulir/{id}/setujui — terapis/admin menyetujui kiriman → nomor pasien terbit.
func (s *Service) formulirApprove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Formulir tidak ditemukan.")
	if !okID {
		return
	}
	var in approveInput
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	var want *int32
	if no := clean(in.Nomor.ptr()); no != nil {
		v, fields := pasienInput{Nomor: in.Nomor}.validate(false, false)
		if msg, bad := fields["nomor"]; bad {
			apperr.Write(w, r, apperr.Field("nomor", msg))
			return
		}
		want = v.nomor
	}
	f, err := s.loadFormulir(ctx, id)
	if err != nil {
		fail(w, r, err, "Formulir tidak ditemukan atau sudah diproses.")
		return
	}
	// Booking yang masih menunggu (formulir web tanpa pembayaran) diterima dulu: sesi terjadwal & pasien diberi tahu.
	// Gagal (mis. jam sudah terisi) = persetujuan dibatalkan, belum ada yang berubah.
	if f.Status == "pending" || f.Status == "proposed" {
		if _, err := s.bookings.Accept(ctx, id, bookings.Decision{TherapistID: in.TerapisID}); err != nil {
			apperr.Write(w, r, err)
			return
		}
	} else if in.TerapisID != nil && f.SesiID != nil && (f.Terapis == nil || f.Terapis.ID != *in.TerapisID) {
		// Sudah terjadwal (dibayar online): terapis sesi diganti sesuai pilihan.
		if err := s.gantiTerapis(ctx, *f.SesiID, *in.TerapisID); err != nil {
			apperr.Write(w, r, err)
			return
		}
	}
	actor := principal.From(ctx).ID
	var pid uuid.UUID
	err = pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		if err := lockNomor(ctx, tx); err != nil {
			return err
		}
		var number *int32
		err := tx.QueryRow(ctx, `SELECT p.id, p.number FROM bookings b JOIN patients p ON p.id = b.patient_id
			WHERE b.id = $1 AND b.approved_at IS NULL FOR UPDATE OF b, p`, id).Scan(&pid, &number)
		if err != nil {
			return err
		}
		if number == nil {
			n, err := nomorPasien(ctx, tx, want, pid)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE patients SET number = $2, is_archived = false, archived_at = NULL, archived_by = NULL,
				updated_at = now(), version = version + 1 WHERE id = $1`, pid, n); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE bookings SET approved_at = now(), approved_by = $2 WHERE id = $1`, id, actor)
		return err
	})
	if err != nil {
		fail(w, r, err, "Formulir tidak ditemukan atau sudah diproses.")
		return
	}
	p, err := scanPasien(s.d.Pool.QueryRow(ctx, `SELECT `+pasienCols+` FROM patients p WHERE p.id = $1`, pid), isAdmin(ctx))
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, map[string]any{"booking_id": id, "pasien": p, "intake": f.Intake})
}

type rejectInput struct {
	Alasan *string `json:"alasan"`
}

// POST /v1/klinik/formulir/{id}/tolak — hanya kiriman yang belum diterima (belum ada pembayaran).
func (s *Service) formulirReject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Formulir tidak ditemukan.")
	if !okID {
		return
	}
	var in rejectInput
	if !decode(w, r, &in) {
		return
	}
	alasan := clean(in.Alasan)
	if alasan == nil {
		apperr.Write(w, r, apperr.Field("alasan", "Tulis alasan penolakan."))
		return
	}
	f, err := s.loadFormulir(ctx, id)
	if err != nil {
		fail(w, r, err, "Formulir tidak ditemukan atau sudah diproses.")
		return
	}
	if f.Status != "pending" && f.Status != "proposed" {
		apperr.Write(w, r, apperr.Conflict("invalid_transition", "Kiriman ini sudah dibayar/terjadwal sehingga tidak bisa ditolak dari sini."))
		return
	}
	if _, err := s.bookings.Reject(ctx, id, bookings.Decision{Reason: alasan}); err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, map[string]any{"rejected": true})
}
