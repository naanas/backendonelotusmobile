package http

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

// ---- serializer pasien (§5 penyamaran: tanpa patients.contact.read → phone/address null, phone_masked) ----

func contactAllowed(ctx context.Context) bool {
	return principal.From(ctx).Can(principal.PatientsContactRead)
}

func age(birth *time.Time, now time.Time) *int {
	if birth == nil {
		return nil
	}
	n := now.In(sessions.Jakarta)
	a := n.Year() - birth.Year()
	if n.Month() < birth.Month() || (n.Month() == birth.Month() && n.Day() < birth.Day()) {
		a--
	}
	return &a
}

func maskedPhone(ctx context.Context, p *string) *string {
	if p == nil {
		return nil
	}
	if contactAllowed(ctx) {
		return p
	}
	return ptr(phone.Mask(*p))
}

func dateOf(t *time.Time) openapi_types.Date {
	if t == nil {
		return openapi_types.Date{}
	}
	return openapi_types.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)}
}

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := dateOf(t)
	return &d
}

type listItemSrc struct {
	ID          uuid.UUID
	Number      *int32
	Name        string
	BirthDate   *time.Time
	Gender      db.Gender
	Phone       *string
	Archived    bool
	LastVisit   *time.Time
	Injury      string
	PackageName string
	Remaining   int32
	HasUnpaid   *bool
}

func (s *Server) listItem(ctx context.Context, x listItemSrc) api.PatientListItem {
	g := api.PatientListItemGender(x.Gender)
	out := api.PatientListItem{Id: x.ID, Number: int(deref(x.Number)), Name: x.Name, Age: age(x.BirthDate, s.d.Now()),
		Gender: &g, PhoneMasked: maskedPhone(ctx, x.Phone), IsArchived: ptr(x.Archived), HasUnpaid: x.HasUnpaid,
		LastVisitAt: x.LastVisit}
	if x.Injury != "" {
		out.ActiveInjury = &x.Injury
	}
	if x.PackageName != "" {
		out.ActivePackage = &struct {
			Name      *string `json:"name,omitempty"`
			Remaining *int    `json:"remaining,omitempty"`
		}{Name: ptr(x.PackageName), Remaining: ptr(int(x.Remaining))}
	}
	return out
}

func f32(p *float64) *float32 {
	if p == nil {
		return nil
	}
	v := float32(*p)
	return &v
}

func f64(p *float32) *float64 {
	if p == nil {
		return nil
	}
	v := float64(*p)
	return &v
}

func patientOut(ctx context.Context, d *patients.Detail) api.Patient {
	pt := d.Patient
	out := api.Patient{Id: pt.ID, Number: int(deref(pt.Number)), Name: pt.Name, BirthDate: dateOf(pt.BirthDate),
		BirthPlace: pt.BirthPlace, Gender: api.PatientGender(pt.Gender), Phone: pt.Phone, Address: pt.Address,
		AddressLat: f32(pt.AddressLat), AddressLng: f32(pt.AddressLng), Occupation: pt.Occupation, Hobby: pt.Hobby,
		ReferralSource: pt.ReferralSource, MedicalAlert: pt.MedicalAlert, HomeBranchId: pt.HomeBranchID,
		PromoOptIn: ptr(pt.PromoOptIn), IsArchived: ptr(pt.IsArchived), CreatedAt: ptr(pt.CreatedAt.UTC()),
		UpdatedAt: ptr(pt.UpdatedAt.UTC()), Version: int(pt.Version)}
	if pt.HeightCm != nil {
		out.HeightCm = ptr(int(*pt.HeightCm))
	}
	if w, err := pt.WeightKg.Float64Value(); err == nil && w.Valid {
		out.WeightKg = ptr(float32(w.Float64))
	}
	if len(pt.EmergencyContact) > 0 && string(pt.EmergencyContact) != "null" {
		ec, _ := rawTo[struct {
			Name     *string `json:"name,omitempty"`
			Phone    *string `json:"phone,omitempty"`
			Relation *string `json:"relation,omitempty"`
		}](pt.EmergencyContact)
		out.EmergencyContact = &ec
	}
	if !contactAllowed(ctx) {
		out.Phone = maskedPhone(ctx, pt.Phone)
		out.Address, out.AddressLat, out.AddressLng = nil, nil, nil
		if out.EmergencyContact != nil {
			out.EmergencyContact.Phone = maskedPhone(ctx, out.EmergencyContact.Phone)
		}
	}
	if d.Consent != nil {
		c := d.Consent
		out.Consent = &api.Consent{AcceptedAt: ptr(c.AcceptedAt.UTC()), HealthData: ptr(c.HealthData),
			PolicyVersion: ptr(c.PolicyVersion), Promo: ptr(c.Promo), Reminders: ptr(c.Reminders), Source: ptr(c.Source)}
	}
	return out
}

func patientInput(b *api.PatientInput) (patients.Input, error) {
	if b == nil {
		return patients.Input{}, apperr.ErrBadRequest
	}
	in := patients.Input{Name: b.Name, BirthDate: b.BirthDate.Time, BirthPlace: b.BirthPlace, Gender: string(b.Gender),
		Phone: b.Phone, Address: b.Address, AddressLat: f64(b.AddressLat), AddressLng: f64(b.AddressLng),
		HeightCm: b.HeightCm, WeightKg: f64(b.WeightKg), Occupation: b.Occupation, Hobby: b.Hobby,
		ReferralSource: b.ReferralSource, MedicalAlert: b.MedicalAlert, ForceCreate: deref(b.ForceCreate)}
	if b.EmergencyContact != nil {
		in.EmergencyContact = *b.EmergencyContact
	}
	if b.Consent != nil {
		in.Consent = &patients.ConsentInput{PolicyVersion: b.Consent.PolicyVersion, HealthData: b.Consent.HealthData,
			Reminders: b.Consent.Reminders, Promo: deref(b.Consent.Promo)}
	}
	return in, nil
}

// ---- endpoint ----
