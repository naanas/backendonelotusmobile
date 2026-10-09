package mobile

import (
	"bytes"
	"encoding/json"
	"time"
)

// Bentuk JSON mengikuti model di onelotusmobile/lib/data/models (snake_case, ID string,
// waktu ISO-8601 UTC, tanggal lahir YYYY-MM-DD, uang rupiah bulat).

type Branch struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

type StaffUser struct {
	ID                 string   `json:"id"`
	Username           string   `json:"username"`
	Name               string   `json:"name"`
	Roles              []string `json:"roles"`
	Branches           []Branch `json:"branches"`
	MustChangePassword bool     `json:"must_change_password"`
}

func (u *StaffUser) Has(role string) bool {
	for _, r := range u.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// OnlyTherapist = terapis tanpa peran kasir/owner → akses dibatasi ke miliknya sendiri (§7).
func (u *StaffUser) OnlyTherapist() bool {
	return u.Has(RoleTerapis) && !u.Has(RoleKasir) && !u.Has(RoleOwner)
}

func (u *StaffUser) InBranch(id string) bool {
	for _, b := range u.Branches {
		if b.ID == id {
			return true
		}
	}
	return false
}

const (
	RoleTerapis = "terapis"
	RoleKasir   = "kasir"
	RoleOwner   = "owner"
)

type HomeVisit struct {
	Address    string   `json:"address"`
	Landmark   *string  `json:"landmark"`
	DistanceKm *float64 `json:"distance_km"`
	Lat        *float64 `json:"lat"`
	Lng        *float64 `json:"lng"`
}

type Session struct {
	ID            string     `json:"id"`
	PatientID     string     `json:"patient_id"`
	PatientName   string     `json:"patient_name"`
	PatientNumber int64      `json:"patient_number"`
	TherapistID   string     `json:"therapist_id"`
	TherapistName string     `json:"therapist_name"`
	ServiceID     string     `json:"service_id"`
	ServiceName   string     `json:"service_name"`
	BranchID      string     `json:"branch_id"`
	StartAt       time.Time  `json:"start_at"`
	DurationMin   int        `json:"duration_min"`
	Status        string     `json:"status"`
	Room          *string    `json:"room"`
	HomeVisit     *HomeVisit `json:"home_visit"`
	IsNewPatient  bool       `json:"is_new_patient"`
	Note          *string    `json:"note"`
	ArrivedAt     *time.Time `json:"arrived_at"`
	StartedAt     *time.Time `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at"`
	Source        string     `json:"source"`       // front_desk | walk_in | app | website
	NeedsAction   bool       `json:"needs_action"` // KS-08: belum dapat pengganti
}

// Siklus status sesi (§6.2).
var sessionStatuses = map[string]bool{
	"awaiting_confirmation": true, "scheduled": true, "arrived": true, "running": true,
	"done": true, "unpaid": true, "paid": true, "no_show": true, "cancelled": true,
}

type PackageSummary struct {
	Name      string     `json:"name"`
	Remaining int        `json:"remaining"`
	Total     int        `json:"total"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type Patient struct {
	ID            string          `json:"id"`
	Number        int64           `json:"number"`
	Name          string          `json:"name"`
	BirthDate     *Day            `json:"birth_date"`
	BirthPlace    *string         `json:"birth_place"`
	Phone         *string         `json:"phone"`
	Address       *string         `json:"address"`
	Gender        *string         `json:"gender"`
	Institution   *string         `json:"institution"`
	Hobby         *string         `json:"hobby"`
	HeightCm      *float64        `json:"height_cm"`
	WeightKg      *float64        `json:"weight_kg"`
	MedicalAlert  *string         `json:"medical_alert"`
	ActivePackage *PackageSummary `json:"active_package"`
	LastVisitAt   *time.Time      `json:"last_visit_at"`
	ArchivedAt    *time.Time      `json:"archived_at"`
}

// Day = tanggal tanpa jam, diserialisasi `YYYY-MM-DD`.
type Day time.Time

func (d Day) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(d).Format("2006-01-02"))
}

type Attachment struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	URL         *string `json:"url"`
	UploadState string  `json:"upload_state"`
}

type SessionRecord struct {
	ID                 string       `json:"id"`
	SessionID          string       `json:"session_id"`
	PatientID          string       `json:"patient_id"`
	TherapistID        string       `json:"therapist_id"`
	Complaint          string       `json:"complaint"`
	Cause              *string      `json:"cause"`
	CauseNote          *string      `json:"cause_note"`
	InjuryDuration     *int         `json:"injury_duration"`
	InjuryDurationUnit *string      `json:"injury_duration_unit"`
	TreatedAreas       []string     `json:"treated_areas"`
	CalmingAreas       []string     `json:"calming_areas"`
	PainBefore         *int         `json:"pain_before"`
	PainAfter          *int         `json:"pain_after"`
	Analysis           string       `json:"analysis"`
	AnalysisTags       []string     `json:"analysis_tags"`
	Treatments         []string     `json:"treatments"`
	TreatmentNote      string       `json:"treatment_note"`
	Conclusion         string       `json:"conclusion"`
	ConclusionTags     []string     `json:"conclusion_tags"`
	Attachments        []Attachment `json:"attachments"`
	Version            int          `json:"version"`
	UpdatedAt          *time.Time   `json:"updated_at"`
}

// Kasir hanya melihat ringkasan (§7): tanpa analisa (catatan internal) dan tanpa rontgen.
func (r *SessionRecord) summaryOnly() {
	r.Analysis = ""
	r.AnalysisTags = []string{}
	kept := []Attachment{}
	for _, a := range r.Attachments {
		if a.Kind != "xray" {
			kept = append(kept, a)
		}
	}
	r.Attachments = kept
}

// Body PUT /v1/session-records/{id}.
type SessionRecordInput struct {
	SessionID          string       `json:"session_id"`
	PatientID          string       `json:"patient_id"`
	Complaint          string       `json:"complaint"`
	Cause              *string      `json:"cause"`
	CauseNote          *string      `json:"cause_note"`
	InjuryDuration     *int         `json:"injury_duration"`
	InjuryDurationUnit *string      `json:"injury_duration_unit"`
	TreatedAreas       []string     `json:"treated_areas"`
	CalmingAreas       []string     `json:"calming_areas"`
	PainBefore         *int         `json:"pain_before"`
	PainAfter          *int         `json:"pain_after"`
	Analysis           string       `json:"analysis"`
	AnalysisTags       []string     `json:"analysis_tags"`
	Treatments         []string     `json:"treatments"`
	TreatmentNote      string       `json:"treatment_note"`
	Conclusion         string       `json:"conclusion"`
	ConclusionTags     []string     `json:"conclusion_tags"`
	Attachments        []Attachment `json:"attachments"`
	BaseVersion        int          `json:"base_version"`
}

var (
	injuryCauses  = map[string]bool{"olahraga": true, "jatuh": true, "kerja": true, "kecelakaan": true, "lainnya": true}
	durationUnits = map[string]bool{"day": true, "week": true, "month": true, "year": true}
	attachKinds   = map[string]bool{"photo": true, "xray": true, "voice": true}
)

func (in *SessionRecordInput) validate() map[string][]string {
	errs := map[string][]string{}
	if in.SessionID == "" {
		errs["session_id"] = []string{"Sesi wajib diisi."}
	}
	if in.Cause != nil && !injuryCauses[*in.Cause] {
		errs["cause"] = []string{"Pilih penyebab dari daftar."}
	}
	if in.InjuryDurationUnit != nil && !durationUnits[*in.InjuryDurationUnit] {
		errs["injury_duration_unit"] = []string{"Satuan lama cedera tidak dikenal."}
	}
	if in.InjuryDuration != nil && *in.InjuryDuration < 0 {
		errs["injury_duration"] = []string{"Lama cedera tidak boleh negatif."}
	}
	for field, v := range map[string]*int{"pain_before": in.PainBefore, "pain_after": in.PainAfter} {
		if v != nil && (*v < 0 || *v > 10) {
			errs[field] = []string{"Skala nyeri 0–10."}
		}
	}
	for _, a := range in.Attachments {
		if !attachKinds[a.Kind] {
			errs["attachments"] = []string{"Jenis lampiran tidak dikenal."}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// LegacyRecord = baris `perawatan` sistem lama, ditampilkan apa adanya (§5.3).
type LegacyRecord struct {
	Date   time.Time    `json:"date"`
	Fields orderedPairs `json:"fields"`
}

// orderedPairs menjaga urutan kolom seperti sistem lama (map Go diserialisasi urut abjad).
type orderedPairs [][2]string

func (p orderedPairs) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, kv := range p {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(kv[0])
		v, _ := json.Marshal(kv[1])
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

type Service struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DurationMin int    `json:"duration_min"`
	Price       int64  `json:"price"`
}

type InvoiceItem struct {
	Label  string `json:"label"`
	Amount int64  `json:"amount"`
}

type InvoiceAdjustment struct {
	Kind   string  `json:"kind"`
	Label  string  `json:"label"`
	Amount int64   `json:"amount"`
	Reason *string `json:"reason"`
}

type Invoice struct {
	ID          string              `json:"id"`
	SessionID   string              `json:"session_id"`
	PatientID   string              `json:"patient_id"`
	Items       []InvoiceItem       `json:"items"`
	Adjustments []InvoiceAdjustment `json:"adjustments"`
	Status      string              `json:"status"`
	Total       int64               `json:"total"`
	PaidAmount  int64               `json:"paid_amount"`
	PaidAt      *time.Time          `json:"paid_at"`
}

// Paginated mengikuti Laravel paginator: { data: [...], meta: {...} }.
type Paginated[T any] struct {
	Data []T      `json:"data"`
	Meta PageMeta `json:"meta"`
}

type PageMeta struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	PerPage     int `json:"per_page"`
	Total       int `json:"total"`
}

func newPage[T any](items []T, page, perPage, total int) Paginated[T] {
	if items == nil {
		items = []T{}
	}
	last := (total + perPage - 1) / perPage
	if last < 1 {
		last = 1
	}
	return Paginated[T]{Data: items, Meta: PageMeta{CurrentPage: page, LastPage: last, PerPage: perPage, Total: total}}
}
