// Package patients: data pasien (KS-03/04/05, TR-05/06, OW-03): daftar, tambah dengan cek ganda,
// ubah (If-Match), arsip/pulihkan, gabung, catatan lama, ringkasan.
package patients

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// PackageLowRemaining: sisa sesi paket yang dianggap "hampir habis" (filter package_low, flag OW-03).
// TODO(workshop): angka pasti belum diputuskan.
const PackageLowRemaining = 1

var jakarta = mustLoc("Asia/Jakarta")

func mustLoc(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

// ---- akses ----

// CanRead: pemanggil boleh melihat pasien ini? Terapis hanya pasien yang pernah/akan ditanganinya.
// Pasien yang tidak boleh diketahui keberadaannya → 404 (§6).
func (s *Service) CanRead(ctx context.Context, q *db.Queries, patientID uuid.UUID) error {
	p := principal.From(ctx)
	if p.Can(principal.PatientsRead) {
		return nil
	}
	if p.Can(principal.PatientsReadAssigned) {
		ok, err := q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: patientID, TherapistID: &p.ID})
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		return apperr.NotFound("Pasien tidak ditemukan.")
	}
	return apperr.Forbidden("")
}

func (s *Service) load(ctx context.Context, q *db.Queries, id uuid.UUID) (db.Patient, error) {
	pt, err := q.GetPatient(ctx, id)
	if app.IsNoRows(err) {
		return pt, apperr.NotFound("Pasien tidak ditemukan.")
	}
	if err != nil {
		return pt, err
	}
	return pt, s.CanRead(ctx, q, id)
}

// ---- daftar ----

type ListInput struct {
	Q, Filter *string
	BranchID  *uuid.UUID
	Archived  bool
	Cursor    *string
	Limit     *int
}

func (s *Service) List(ctx context.Context, in ListInput) ([]db.ListPatientsRow, page.Info, error) {
	p := principal.From(ctx)
	c, err := page.Decode(in.Cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(in.Limit)
	params := db.ListPatientsParams{Archived: in.Archived, BranchID: in.BranchID, PackageLow: PackageLowRemaining,
		BeforeAt: c.At, BeforeID: c.ID, Lim: int32(lim + 1)}
	switch {
	case p.Can(principal.PatientsRead):
	case p.Can(principal.PatientsReadAssigned):
		params.TherapistID = &p.ID
	default:
		return nil, page.Info{}, apperr.Forbidden("")
	}
	if in.Archived && !p.Can(principal.PatientsArchive) {
		return nil, page.Info{}, apperr.Forbidden("")
	}
	if in.Filter != nil && *in.Filter != "" {
		switch *in.Filter {
		case "active_month", "inactive_30d", "package_low", "has_package", "unpaid":
			params.Filter = in.Filter
		default:
			return nil, page.Info{}, apperr.Field("filter", "Filter tidak dikenal.")
		}
	}
	SearchParams(deref(in.Q), &params.QName, &params.QNumber, &params.QPhone4)
	rows, err := s.d.Q.ListPatients(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	rows, info := page.Trim(rows, lim, func(r db.ListPatientsRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
	return rows, info, nil
}

// SearchParams: "#412"/"0412" → nomor pasien; 4 digit → juga 4 digit akhir HP; selain itu nama (ILIKE).
func SearchParams(q string, name **string, number **int32, phone4 **string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	*name = &like
	digits := strings.TrimLeft(strings.TrimPrefix(q, "#"), "0")
	if n, err := strconv.Atoi(digits); err == nil && n > 0 && n < 1<<31 {
		v := int32(n)
		*number = &v
	}
	if len(q) == 4 && isDigits(q) {
		*phone4 = &q
	}
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// ---- detail ----

type Detail struct {
	Patient db.Patient
	Consent *db.LatestConsentRow
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Detail, error) {
	pt, err := s.load(ctx, s.d.Q, id)
	if err != nil {
		return nil, err
	}
	// §13: lihat detail pasien dicatat (laporan akses data pasien, UU PDP).
	p := principal.From(ctx)
	if err := app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "view", ObjectType: "patient", ObjectID: id.String(),
		PatientID: &id, BranchID: &p.BranchID}); err != nil {
		return nil, err
	}
	return s.detail(ctx, s.d.Q, pt)
}

func (s *Service) detail(ctx context.Context, q *db.Queries, pt db.Patient) (*Detail, error) {
	out := &Detail{Patient: pt}
	c, err := q.LatestConsent(ctx, pt.ID)
	if err == nil {
		out.Consent = &c
	} else if !app.IsNoRows(err) {
		return nil, err
	}
	return out, nil
}

// ---- tambah / ubah ----

type ConsentInput struct {
	PolicyVersion         string
	HealthData, Reminders bool
	Promo                 bool
}

type Input struct {
	ID               *uuid.UUID // boleh dari klien (UUID v7, tulis offline)
	Name             string
	BirthDate        time.Time
	BirthPlace       *string
	Gender           string
	Phone            string
	Address          *string
	AddressLat       *float64
	AddressLng       *float64
	EmergencyContact map[string]any
	HeightCm         *int
	WeightKg         *float64
	Occupation       *string
	Hobby            *string
	ReferralSource   *string
	MedicalAlert     *string
	Consent          *ConsentInput
	ForceCreate      bool
}

func (s *Service) validate(in *Input) error {
	f := map[string]string{}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if n := len([]rune(in.Name)); n < 2 || n > 100 {
		f["name"] = "Nama 2–100 karakter."
	}
	today := s.d.Now().In(jakarta)
	bd := in.BirthDate
	if bd.IsZero() {
		f["birth_date"] = "Isi tanggal lahir."
	} else if bd.After(today) || bd.Before(today.AddDate(-120, 0, 0)) {
		f["birth_date"] = "Tanggal lahir tidak masuk akal."
	}
	if in.Gender != "male" && in.Gender != "female" {
		f["gender"] = "Pilih jenis kelamin."
	}
	if p, ok := phone.Normalize(in.Phone); !ok || p == "" {
		f["phone"] = "Nomor HP belum lengkap."
	} else {
		in.Phone = p
	}
	if in.HeightCm != nil && (*in.HeightCm < 50 || *in.HeightCm > 250) {
		f["height_cm"] = "Tinggi badan 50–250 cm."
	}
	if in.WeightKg != nil && (*in.WeightKg < 2 || *in.WeightKg > 300) {
		f["weight_kg"] = "Berat badan 2–300 kg."
	}
	if (in.AddressLat == nil) != (in.AddressLng == nil) {
		f["address_lat"] = "Koordinat alamat tidak lengkap."
	}
	if in.EmergencyContact != nil {
		if v, ok := in.EmergencyContact["phone"].(string); ok && v != "" {
			p, ok := phone.Normalize(v)
			if !ok {
				f["emergency_contact.phone"] = "Nomor HP kontak darurat belum lengkap."
			} else {
				in.EmergencyContact["phone"] = p
			}
		}
	}
	if in.Consent != nil {
		if strings.TrimSpace(in.Consent.PolicyVersion) == "" {
			f["consent.policy_version"] = "Versi kebijakan wajib diisi."
		}
		if !in.Consent.HealthData {
			f["consent.health_data"] = "Persetujuan pengolahan data kesehatan wajib."
		}
	}
	trim(&in.BirthPlace, &in.Address, &in.Occupation, &in.Hobby, &in.ReferralSource, &in.MedicalAlert)
	if len(f) > 0 {
		return apperr.Validation(f)
	}
	return nil
}

func trim(ps ...**string) {
	for _, p := range ps {
		if *p == nil {
			continue
		}
		v := strings.TrimSpace(**p)
		if v == "" {
			*p = nil
		} else {
			*p = &v
		}
	}
}

// Candidate: pasien yang mungkin sama (§8 cek ganda).
type Candidate struct {
	Row     db.DuplicateCandidatesRow
	MatchOn []string
}

// Duplicates: nama mirip (trigram ≥ 0,9, tanpa beda huruf besar) + tanggal lahir sama, atau HP sama.
func (s *Service) Duplicates(ctx context.Context, q *db.Queries, name string, birth time.Time, phoneNum string, exclude *uuid.UUID) ([]Candidate, error) {
	var ph *string
	if phoneNum != "" {
		ph = &phoneNum
	}
	rows, err := q.DuplicateCandidates(ctx, db.DuplicateCandidatesParams{ExcludeID: exclude, BirthDate: birth, Phone: ph})
	if err != nil {
		return nil, err
	}
	var out []Candidate
	for _, r := range rows {
		var on []string
		if r.BirthDate != nil && sameDate(*r.BirthDate, birth) && Similarity(r.Name, name) >= 0.9 {
			on = append(on, "name_birth_date")
		}
		if ph != nil && r.Phone != nil && *r.Phone == *ph {
			on = append(on, "phone")
		}
		if len(on) > 0 {
			out = append(out, Candidate{Row: r, MatchOn: on})
		}
	}
	return out, nil
}

// CheckDuplicates (POST /patients/duplicates/check): sama dengan validasi tambah, tanpa menyimpan.
func (s *Service) CheckDuplicates(ctx context.Context, in Input) ([]Candidate, error) {
	if err := s.validate(&in); err != nil {
		return nil, err
	}
	return s.Duplicates(ctx, s.d.Q, in.Name, in.BirthDate, in.Phone, nil)
}

func sameDate(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day()
}

func duplicateErr(c []Candidate) error {
	list := make([]map[string]any, 0, len(c))
	msg := "Pasien dengan nomor HP ini sudah ada."
	for _, x := range c {
		list = append(list, map[string]any{"id": x.Row.ID, "number": x.Row.Number, "name": x.Row.Name, "match_on": x.MatchOn})
		for _, m := range x.MatchOn {
			if m == "name_birth_date" {
				msg = "Pasien dengan nama & tanggal lahir ini sudah ada."
			}
		}
	}
	return apperr.Conflict("duplicate_patient", msg).WithDetails(map[string]any{"candidates": list})
}

func (s *Service) Create(ctx context.Context, in Input) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(principal.PatientsWrite) {
		return nil, apperr.Forbidden("")
	}
	if err := s.validate(&in); err != nil {
		return nil, err
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		out, err = s.CreateTx(ctx, q, in, "staff_form")
		return err
	})
	return out, err
}

// CreateTx: tambah pasien di transaksi pemanggil (dipakai juga oleh pemrosesan intake). Input sudah divalidasi.
func (s *Service) CreateTx(ctx context.Context, q *db.Queries, in Input, consentSource string) (*Detail, error) {
	p := principal.From(ctx)
	if !in.ForceCreate {
		c, err := s.Duplicates(ctx, q, in.Name, in.BirthDate, in.Phone, nil)
		if err != nil {
			return nil, err
		}
		if len(c) > 0 {
			return nil, duplicateErr(c)
		}
	}
	id := uuid.New()
	if in.ID != nil {
		id = *in.ID
	}
	params := db.CreatePatientParams{ID: id}
	if p.IsStaff() {
		params.HomeBranchID, params.CreatedBy = &p.BranchID, &p.ID
	}
	if err := fill(&in, &params.Name, &params.BirthDate, &params.BirthPlace, &params.Gender, &params.Phone,
		&params.Address, &params.AddressLat, &params.AddressLng, &params.EmergencyContact, &params.HeightCm,
		&params.WeightKg, &params.Occupation, &params.Hobby, &params.ReferralSource, &params.MedicalAlert); err != nil {
		return nil, err
	}
	if in.Consent != nil {
		params.PromoOptIn = in.Consent.Promo
	}
	pt, err := q.CreatePatient(ctx, params)
	if err != nil {
		return nil, err
	}
	if in.Consent != nil {
		if err := s.InsertConsent(ctx, q, pt.ID, *in.Consent, consentSource); err != nil {
			return nil, err
		}
	}
	if err := app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "patient", ObjectID: pt.ID.String(),
		PatientID: &pt.ID, BranchID: params.HomeBranchID, Meta: map[string]any{"force_create": in.ForceCreate, "source": consentSource}}); err != nil {
		return nil, err
	}
	return s.detail(ctx, q, pt)
}

// Validate: aturan isian pasien (dipakai intake sebelum CreateTx).
func (s *Service) Validate(in *Input) error { return s.validate(in) }

func (s *Service) InsertConsent(ctx context.Context, q *db.Queries, patientID uuid.UUID, c ConsentInput, source string) error {
	m := principal.MetaFrom(ctx)
	var ip, ua *string
	if m.IP != "" {
		ip = &m.IP
	}
	if m.UserAgent != "" {
		ua = &m.UserAgent
	}
	return q.InsertConsent(ctx, db.InsertConsentParams{PatientID: patientID, PolicyVersion: c.PolicyVersion,
		HealthData: c.HealthData, Reminders: c.Reminders, Promo: c.Promo, Source: source, Ip: ip, UserAgent: ua})
}

// fill memetakan Input ke kolom sqlc (dipakai Create & Update).
func fill(in *Input, name *string, birth **time.Time, birthPlace **string, gender *db.Gender, ph **string,
	address **string, lat, lng **float64, emergency *json.RawMessage, height **int16, weight *pgtype.Numeric,
	occupation, hobby, referral, alert **string) error {
	*name = in.Name
	bd := in.BirthDate
	*birth = &bd
	*birthPlace = in.BirthPlace
	*gender = db.Gender(in.Gender)
	pn := in.Phone
	*ph = &pn
	*address, *lat, *lng = in.Address, in.AddressLat, in.AddressLng
	if in.EmergencyContact != nil {
		raw, err := json.Marshal(in.EmergencyContact)
		if err != nil {
			return err
		}
		*emergency = raw
	}
	if in.HeightCm != nil {
		h := int16(*in.HeightCm)
		*height = &h
	}
	if in.WeightKg != nil {
		if err := weight.Scan(strconv.FormatFloat(*in.WeightKg, 'f', 1, 64)); err != nil {
			return err
		}
	}
	*occupation, *hobby, *referral, *alert = in.Occupation, in.Hobby, in.ReferralSource, in.MedicalAlert
	return nil
}

// Update (PATCH, If-Match: version). Versi berbeda → 409 edit_conflict dengan data server.
func (s *Service) Update(ctx context.Context, id uuid.UUID, in Input, ifMatch *int) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(principal.PatientsWrite) {
		return nil, apperr.Forbidden("")
	}
	if err := s.validate(&in); err != nil {
		return nil, err
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetPatientForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Pasien tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if cur.MergedIntoID != nil {
			return apperr.Conflict("conflict", "Pasien ini sudah digabung ke data lain.")
		}
		if ifMatch != nil && int32(*ifMatch) != cur.Version {
			return apperr.Conflict("edit_conflict", "Data pasien sudah diubah orang lain. Muat ulang dulu.").
				WithDetails(map[string]any{"server_version": cur.Version})
		}
		changedKey := cur.Name != in.Name || cur.BirthDate == nil || !sameDate(*cur.BirthDate, in.BirthDate) ||
			cur.Phone == nil || *cur.Phone != in.Phone
		if changedKey && !in.ForceCreate {
			c, err := s.Duplicates(ctx, q, in.Name, in.BirthDate, in.Phone, &id)
			if err != nil {
				return err
			}
			if len(c) > 0 {
				return duplicateErr(c)
			}
		}
		params := db.UpdatePatientParams{ID: id} // PATCH membawa PatientInput utuh: kolom kosong = dikosongkan
		if err := fill(&in, &params.Name, &params.BirthDate, &params.BirthPlace, &params.Gender, &params.Phone,
			&params.Address, &params.AddressLat, &params.AddressLng, &params.EmergencyContact, &params.HeightCm,
			&params.WeightKg, &params.Occupation, &params.Hobby, &params.ReferralSource, &params.MedicalAlert); err != nil {
			return err
		}
		pt, err := q.UpdatePatient(ctx, params)
		if err != nil {
			return err
		}
		if in.Consent != nil {
			if err := s.InsertConsent(ctx, q, id, *in.Consent, "staff_form"); err != nil {
				return err
			}
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "patient", ObjectID: id.String(),
			PatientID: &id, BranchID: &p.BranchID, Meta: map[string]any{"version": cur.Version}}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, pt)
		return err
	})
	return out, err
}

// ---- arsip / pulihkan / gabung ----

func (s *Service) Archive(ctx context.Context, id uuid.UUID, reason string) (*Detail, error) {
	return s.setArchived(ctx, id, true, strings.TrimSpace(reason), principal.PatientsArchive)
}

func (s *Service) Restore(ctx context.Context, id uuid.UUID) (*Detail, error) {
	return s.setArchived(ctx, id, false, "", principal.PatientsRestore)
}

func (s *Service) setArchived(ctx context.Context, id uuid.UUID, archived bool, reason, perm string) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(perm) {
		return nil, apperr.Forbidden("")
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetPatientForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Pasien tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if cur.MergedIntoID != nil {
			return apperr.Conflict("conflict", "Pasien ini sudah digabung ke data lain.")
		}
		if cur.IsArchived == archived {
			out, err = s.detail(ctx, q, cur)
			return err
		}
		pt, err := q.SetPatientArchived(ctx, db.SetPatientArchivedParams{ID: id, Archived: archived, Actor: &p.ID})
		if err != nil {
			return err
		}
		action := map[bool]string{true: "archive", false: "restore"}[archived]
		if err := app.Audit(ctx, q, app.AuditEntry{Action: action, ObjectType: "patient", ObjectID: id.String(),
			PatientID: &id, BranchID: &p.BranchID, Meta: map[string]any{"reason": reason}}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, pt)
		return err
	})
	return out, err
}

// Kolom yang boleh diambil dari pasien sumber saat gabung (keep_fields_from_source).
var mergeFields = map[string]func(dst, src *db.Patient){
	"name":              func(d, s *db.Patient) { d.Name = s.Name },
	"birth_date":        func(d, s *db.Patient) { d.BirthDate = s.BirthDate },
	"birth_place":       func(d, s *db.Patient) { d.BirthPlace = s.BirthPlace },
	"gender":            func(d, s *db.Patient) { d.Gender = s.Gender },
	"phone":             func(d, s *db.Patient) { d.Phone = s.Phone },
	"address":           func(d, s *db.Patient) { d.Address, d.AddressLat, d.AddressLng = s.Address, s.AddressLat, s.AddressLng },
	"emergency_contact": func(d, s *db.Patient) { d.EmergencyContact = s.EmergencyContact },
	"height_cm":         func(d, s *db.Patient) { d.HeightCm = s.HeightCm },
	"weight_kg":         func(d, s *db.Patient) { d.WeightKg = s.WeightKg },
	"occupation":        func(d, s *db.Patient) { d.Occupation = s.Occupation },
	"hobby":             func(d, s *db.Patient) { d.Hobby = s.Hobby },
	"referral_source":   func(d, s *db.Patient) { d.ReferralSource = s.ReferralSource },
	"medical_alert":     func(d, s *db.Patient) { d.MedicalAlert = s.MedicalAlert },
}

// Tabel yang menunjuk pasien dan dipindah ke pasien tujuan saat gabung.
var mergeRefs = []string{
	"sessions", "invoices", "injuries", "consents", "legacy_records", "package_ownerships", "points_ledger",
	"intake_submissions", "bookings", "patient_addresses", "exercise_programs", "voucher_redemptions",
}

// Merge menggabungkan pasien sumber ke {targetID}. Sumber tidak dihapus: merged_into_id + diarsipkan.
func (s *Service) Merge(ctx context.Context, targetID, sourceID uuid.UUID, keep []string) (*Detail, error) {
	p := principal.From(ctx)
	if !p.Can(principal.PatientsMerge) {
		return nil, apperr.Forbidden("")
	}
	if targetID == sourceID {
		return nil, apperr.Field("source_patient_id", "Pilih pasien lain untuk digabung.")
	}
	for _, k := range keep {
		if mergeFields[k] == nil {
			return nil, apperr.Field("keep_fields_from_source", "Kolom tidak dikenal: "+k)
		}
	}
	var out *Detail
	err := s.d.Tx(ctx, func(q *db.Queries, tx pgx.Tx) error {
		// Kunci dua baris dengan urutan tetap agar tidak deadlock.
		first, second := targetID, sourceID
		if second.String() < first.String() {
			first, second = second, first
		}
		locked := map[uuid.UUID]db.Patient{}
		for _, id := range []uuid.UUID{first, second} {
			pt, err := q.GetPatientForUpdate(ctx, id)
			if app.IsNoRows(err) {
				return apperr.NotFound("Pasien tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			if pt.MergedIntoID != nil {
				return apperr.Conflict("conflict", "Pasien #"+strconv.Itoa(int(pt.Number))+" sudah digabung sebelumnya.")
			}
			locked[id] = pt
		}
		dst, src := locked[targetID], locked[sourceID]
		for _, t := range mergeRefs {
			if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE %s SET patient_id = $1 WHERE patient_id = $2", t), targetID, sourceID); err != nil {
				return err
			}
		}
		stmts := []string{
			`UPDATE attachments SET owner_id = $1 WHERE owner_type = 'patient' AND owner_id = $2`,
			// Akun aplikasi pasien hanya dipindah bila tujuan belum punya akun.
			`UPDATE patient_accounts SET patient_id = $1 WHERE patient_id = $2
			   AND NOT EXISTS (SELECT 1 FROM patient_accounts WHERE patient_id = $1)`,
			`DELETE FROM referrals WHERE (referrer_patient_id = $2 AND referee_patient_id = $1)
			   OR (referrer_patient_id = $1 AND referee_patient_id = $2)`,
			`UPDATE referrals SET referrer_patient_id = $1 WHERE referrer_patient_id = $2`,
			`UPDATE referrals SET referee_patient_id = $1 WHERE referee_patient_id = $2
			   AND NOT EXISTS (SELECT 1 FROM referrals WHERE referee_patient_id = $1)`,
		}
		for _, st := range stmts {
			if _, err := tx.Exec(ctx, st, targetID, sourceID); err != nil {
				return err
			}
		}
		for _, k := range keep {
			mergeFields[k](&dst, &src)
		}
		if dst.MedicalAlert == nil {
			dst.MedicalAlert = src.MedicalAlert
		}
		pt, err := q.UpdatePatient(ctx, db.UpdatePatientParams{ID: dst.ID, Name: dst.Name, BirthDate: dst.BirthDate,
			BirthPlace: dst.BirthPlace, Gender: dst.Gender, Phone: dst.Phone, Address: dst.Address,
			AddressLat: dst.AddressLat, AddressLng: dst.AddressLng, EmergencyContact: dst.EmergencyContact,
			HeightCm: dst.HeightCm, WeightKg: dst.WeightKg, Occupation: dst.Occupation, Hobby: dst.Hobby,
			ReferralSource: dst.ReferralSource, MedicalAlert: dst.MedicalAlert})
		if err != nil {
			return err
		}
		if err := q.MarkPatientMerged(ctx, db.MarkPatientMergedParams{ID: sourceID, MergedIntoID: &targetID, ArchivedBy: &p.ID}); err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "merge", ObjectType: "patient", ObjectID: targetID.String(),
			PatientID: &targetID, BranchID: &p.BranchID,
			Meta: map[string]any{"source_patient_id": sourceID, "source_number": src.Number, "keep_fields": keep}}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, pt)
		return err
	})
	return out, err
}

// ---- catatan lama & ringkasan ----

func (s *Service) LegacyRecords(ctx context.Context, id uuid.UUID) ([]db.LegacyRecord, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsReadFull) {
		return nil, apperr.Forbidden("")
	}
	if _, err := s.load(ctx, s.d.Q, id); err != nil {
		return nil, err
	}
	rows, err := s.d.Q.ListLegacyRecords(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "view", ObjectType: "legacy_records", ObjectID: id.String(),
		PatientID: &id, BranchID: &p.BranchID}); err != nil {
		return nil, err
	}
	return rows, nil
}

type Overview struct {
	Detail       Detail
	Injuries     []db.Injury
	PainTrend    []db.PainTrendRow
	Packages     []db.ListPatientPackagesRow
	Program      *db.ActiveProgramRow
	AdherencePct int
	Points       int32
	UnpaidTotal  int64
	Upcoming     []db.ListSessionsRow
	Flags        []string
}

func (s *Service) Overview(ctx context.Context, id uuid.UUID) (*Overview, error) {
	p := principal.From(ctx)
	q := s.d.Q
	pt, err := s.load(ctx, q, id)
	if err != nil {
		return nil, err
	}
	d, err := s.detail(ctx, q, pt)
	if err != nil {
		return nil, err
	}
	out := &Overview{Detail: *d}
	if out.Injuries, err = q.ListActiveInjuries(ctx, id); err != nil {
		return nil, err
	}
	if out.PainTrend, err = q.PainTrend(ctx, id); err != nil {
		return nil, err
	}
	if out.Packages, err = q.ListPatientPackages(ctx, id); err != nil {
		return nil, err
	}
	if out.Points, err = q.PointsBalance(ctx, id); err != nil {
		return nil, err
	}
	unpaid, err := q.UnpaidSummary(ctx, id)
	if err != nil {
		return nil, err
	}
	out.UnpaidTotal = unpaid.Total
	now := s.d.Now()
	params := db.ListSessionsParams{PatientID: &id, FromAt: &now, Lim: 5,
		Statuses: []string{"pending_confirmation", "scheduled", "arrived"}}
	if !p.Can(principal.SessionsReadAll) {
		params.TherapistID = &p.ID
	}
	if out.Upcoming, err = q.ListSessions(ctx, params); err != nil {
		return nil, err
	}
	prog, err := q.ActiveProgram(ctx, id)
	if err == nil {
		out.Program = &prog
		days := int(now.In(jakarta).Sub(prog.StartsOn).Hours()/24) + 1
		if end := int(prog.EndsOn.Sub(prog.StartsOn).Hours()/24) + 1; days > end {
			days = end
		}
		if expected := days * int(prog.PerDayTotal); expected > 0 {
			out.AdherencePct = min(100, int(prog.DoneLogs)*100/expected)
		}
		if prog.PainFlag {
			out.Flags = append(out.Flags, "pain_reported_by_patient")
		}
	} else if !app.IsNoRows(err) {
		return nil, err
	}
	for _, pk := range out.Packages {
		if pk.Status == db.OwnershipStatusActive && pk.SessionsTotal-pk.SessionsUsed <= PackageLowRemaining {
			out.Flags = append(out.Flags, "package_low")
			break
		}
	}
	last, err := q.LastVisit(ctx, id)
	if err != nil {
		return nil, err
	}
	if last.Year() > 1970 && now.Sub(last) > 30*24*time.Hour {
		out.Flags = append(out.Flags, "inactive_30d")
	}
	if unpaid.Over7d {
		out.Flags = append(out.Flags, "unpaid_over_7d")
	}
	return out, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
