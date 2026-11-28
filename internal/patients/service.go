// Package patients: data pasien (KS-03/04/05, TR-05/06, OW-03): daftar, tambah dengan cek ganda,
// ubah (If-Match), arsip/pulihkan, gabung, catatan lama, ringkasan.
package patients

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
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

// ---- daftar ----

type ListInput struct {
	Q, Filter *string
	BranchID  *uuid.UUID
	Archived  bool
	Cursor    *string
	Limit     *int
}

// ---- detail ----

type Detail struct {
	Patient db.Patient
	Consent *db.LatestConsentRow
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

// CreateTx: tambah pasien di transaksi pemanggil. Input sudah divalidasi.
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

// Validate: aturan isian pasien (sebelum CreateTx).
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

// ---- arsip / pulihkan / gabung ----

// ---- catatan lama & ringkasan ----
