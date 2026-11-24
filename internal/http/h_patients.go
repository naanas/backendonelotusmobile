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

func epochNil(t time.Time) *time.Time {
	if t.Year() <= 1970 {
		return nil
	}
	t = t.UTC()
	return &t
}

func (s *Server) listRow(ctx context.Context, r db.ListPatientsRow) api.PatientListItem {
	return s.listItem(ctx, listItemSrc{ID: r.ID, Number: r.Number, Name: r.Name, BirthDate: r.BirthDate, Gender: r.Gender,
		Phone: r.Phone, Archived: r.IsArchived, LastVisit: epochNil(r.LastVisitAt), Injury: r.ActiveInjury,
		PackageName: r.PackageName, Remaining: r.PackageRemaining, HasUnpaid: ptr(r.HasUnpaid)})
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

func (s *Server) GetPatients(ctx context.Context, req api.GetPatientsRequestObject) (api.GetPatientsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	pr := req.Params
	rows, info, err := s.svc.Patients.List(ctx, patients.ListInput{Q: pr.Q, Filter: pr.Filter, BranchID: pr.BranchId,
		Archived: deref(pr.Archived), Cursor: pr.Cursor, Limit: pr.Limit})
	if err != nil {
		return nil, err
	}
	out := make([]api.PatientListItem, len(rows))
	for i, r := range rows {
		out[i] = s.listRow(ctx, r)
	}
	return api.GetPatients200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostPatients(ctx context.Context, req api.PostPatientsRequestObject) (api.PostPatientsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	in, err := patientInput(req.Body)
	if err != nil {
		return nil, err
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/patients", req.Body, func() (api.Patient, error) {
		d, err := s.svc.Patients.Create(ctx, in)
		if err != nil {
			return api.Patient{}, err
		}
		return patientOut(ctx, d), nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostPatients201JSONResponse{Data: out}, nil
}

func (s *Server) PostPatientsDuplicatesCheck(ctx context.Context, req api.PostPatientsDuplicatesCheckRequestObject) (api.PostPatientsDuplicatesCheckResponseObject, error) {
	if _, err := can(ctx, principal.PatientsWrite); err != nil {
		return nil, err
	}
	in, err := patientInput(req.Body)
	if err != nil {
		return nil, err
	}
	c, err := s.svc.Patients.CheckDuplicates(ctx, in)
	if err != nil {
		return nil, err
	}
	out := make([]api.DuplicateCandidate, 0, len(c))
	for _, x := range c {
		on := make([]api.DuplicateCandidateMatchOn, len(x.MatchOn))
		for i, m := range x.MatchOn {
			on[i] = api.DuplicateCandidateMatchOn(m)
		}
		r := x.Row
		out = append(out, api.DuplicateCandidate{MatchOn: on, Patient: s.listItem(ctx, listItemSrc{ID: r.ID, Number: r.Number,
			Name: r.Name, BirthDate: r.BirthDate, Gender: r.Gender, Phone: r.Phone, Archived: r.IsArchived})})
	}
	return api.PostPatientsDuplicatesCheck200JSONResponse{Data: out}, nil
}

func (s *Server) GetPatientsId(ctx context.Context, req api.GetPatientsIdRequestObject) (api.GetPatientsIdResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	d, err := s.svc.Patients.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPatientsId200JSONResponse{Data: patientOut(ctx, d)}, nil
}

func (s *Server) PatchPatientsId(ctx context.Context, req api.PatchPatientsIdRequestObject) (api.PatchPatientsIdResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	in, err := patientInput(req.Body)
	if err != nil {
		return nil, err
	}
	ver, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	d, err := s.svc.Patients.Update(ctx, req.Id, in, ver)
	if err != nil {
		return nil, err
	}
	return api.PatchPatientsId200JSONResponse{Data: patientOut(ctx, d)}, nil
}

func (s *Server) PostPatientsIdArchive(ctx context.Context, req api.PostPatientsIdArchiveRequestObject) (api.PostPatientsIdArchiveResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	reason := ""
	if req.Body != nil {
		reason = deref(req.Body.Reason)
	}
	d, err := s.svc.Patients.Archive(ctx, req.Id, reason)
	if err != nil {
		return nil, err
	}
	return api.PostPatientsIdArchive200JSONResponse{Data: patientOut(ctx, d)}, nil
}

func (s *Server) PostPatientsIdRestore(ctx context.Context, req api.PostPatientsIdRestoreRequestObject) (api.PostPatientsIdRestoreResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	d, err := s.svc.Patients.Restore(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostPatientsIdRestore200JSONResponse{Data: patientOut(ctx, d)}, nil
}

func (s *Server) PostPatientsIdMerge(ctx context.Context, req api.PostPatientsIdMergeRequestObject) (api.PostPatientsIdMergeResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	d, err := s.svc.Patients.Merge(ctx, req.Id, req.Body.SourcePatientId, deref(req.Body.KeepFieldsFromSource))
	if err != nil {
		return nil, err
	}
	return api.PostPatientsIdMerge200JSONResponse{Data: patientOut(ctx, d)}, nil
}

func (s *Server) GetPatientsIdLegacyRecords(ctx context.Context, req api.GetPatientsIdLegacyRecordsRequestObject) (api.GetPatientsIdLegacyRecordsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	rows, err := s.svc.Patients.LegacyRecords(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := make([]api.LegacyRecord, len(rows))
	for i, r := range rows {
		out[i] = api.LegacyRecord{Id: ptr(int(r.ID)), RecordDate: datePtr(r.RecordDate), Complaint: r.Complaint,
			Cause: r.Cause, InjuryDuration: r.InjuryDuration, Analysis: r.Analysis, Treatment: r.Treatment, Area: r.Area,
			CalmingArea: r.CalmingArea, Conclusion: r.Conclusion, TherapistName: r.TherapistName, XrayUrl: r.XrayUrl}
	}
	return api.GetPatientsIdLegacyRecords200JSONResponse{Data: out}, nil
}

func (s *Server) GetPatientsIdSessions(ctx context.Context, req api.GetPatientsIdSessionsRequestObject) (api.GetPatientsIdSessionsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if _, err := s.svc.Patients.Get(ctx, req.Id); err != nil {
		return nil, err
	}
	rows, info, err := s.svc.Sessions.PatientSessions(ctx, req.Id, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return api.GetPatientsIdSessions200JSONResponse{Data: s.sessionsOut(ctx, rows), Page: pageInfo(info)}, nil
}

func (s *Server) GetPatientsIdOverview(ctx context.Context, req api.GetPatientsIdOverviewRequestObject) (api.GetPatientsIdOverviewResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	o, err := s.svc.Patients.Overview(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := api.PatientOverview{Patient: patientOut(ctx, &o.Detail), PointsBalance: ptr(int(o.Points)),
		UnpaidTotal: ptr(o.UnpaidTotal)}
	inj := make([]api.Injury, len(o.Injuries))
	for i, x := range o.Injuries {
		inj[i] = injuryOut(x)
	}
	out.Injuries = &inj
	trend := make([]struct {
		After  *int                `json:"after"`
		Before *int                `json:"before,omitempty"`
		Date   *openapi_types.Date `json:"date,omitempty"`
	}, len(o.PainTrend))
	for i, x := range o.PainTrend {
		day := x.Day
		trend[i].Date = datePtr(&day)
		trend[i].Before = i16(x.PainBefore)
		trend[i].After = i16(x.PainAfter)
	}
	out.PainTrend = &trend
	pk := make([]api.PackageOwnership, len(o.Packages))
	for i, x := range o.Packages {
		pk[i] = api.PackageOwnership{Id: x.ID, Remaining: int(x.SessionsTotal - x.SessionsUsed),
			SessionsTotal: ptr(int(x.SessionsTotal)), SessionsUsed: ptr(int(x.SessionsUsed)),
			StartsOn: datePtr(&x.StartsOn), ExpiresOn: datePtr(&x.ExpiresOn), Status: api.PackageOwnershipStatus(x.Status),
			Package: &struct {
				Id   *openapi_types.UUID `json:"id,omitempty"`
				Name *string             `json:"name,omitempty"`
			}{Id: ptr(x.PackageID), Name: ptr(x.PackageName)}}
	}
	out.Packages = &pk
	if o.Program != nil {
		out.ActiveProgram = &struct {
			AdherencePct *int                `json:"adherence_pct,omitempty"`
			EndsOn       *openapi_types.Date `json:"ends_on,omitempty"`
			Id           *openapi_types.UUID `json:"id,omitempty"`
		}{AdherencePct: ptr(o.AdherencePct), EndsOn: datePtr(&o.Program.EndsOn), Id: ptr(o.Program.ID)}
	}
	up := make([]sessions.View, len(o.Upcoming))
	for i, r := range o.Upcoming {
		up[i] = sessions.View(r)
	}
	out.UpcomingSessions = ptr(s.sessionsOut(ctx, up))
	flags := make([]api.PatientOverviewFlags, len(o.Flags))
	for i, f := range o.Flags {
		flags[i] = api.PatientOverviewFlags(f)
	}
	out.Flags = &flags
	return api.GetPatientsIdOverview200JSONResponse{Data: out}, nil
}

func injuryOut(x db.Injury) api.Injury {
	out := api.Injury{Id: x.ID, Title: x.Title, FirstSeenOn: datePtr(&x.FirstSeenOn), ResolvedOn: datePtr(x.ResolvedOn),
		DurationValue: i16(x.DurationValue)}
	if x.Cause.Valid {
		out.Cause = ptr(api.InjuryCause(x.Cause.InjuryCause))
	}
	if x.DurationUnit.Valid {
		out.DurationUnit = ptr(api.InjuryDurationUnit(x.DurationUnit.DurationUnit))
	}
	return out
}

func i16(p *int16) *int {
	if p == nil {
		return nil
	}
	return ptr(int(*p))
}

// GET /v1/search (UM-10): pasien (nama, #nomor, 4 digit HP), sesi hari ini, transaksi (fase 2).
func (s *Server) GetSearch(ctx context.Context, req api.GetSearchRequestObject) (api.GetSearchResponseObject, error) {
	p, err := asStaff(ctx)
	if err != nil {
		return nil, err
	}
	if len([]rune(req.Params.Q)) < 2 {
		return nil, apperr.Field("q", "Ketik minimal 2 karakter.")
	}
	out := api.SearchResult{Patients: &[]api.PatientListItem{}, SessionsToday: &[]api.Session{}}
	if p.Can(principal.PatientsRead) || p.Can(principal.PatientsReadAssigned) {
		rows, _, err := s.svc.Patients.List(ctx, patients.ListInput{Q: &req.Params.Q, Limit: ptr(10)})
		if err != nil {
			return nil, err
		}
		list := make([]api.PatientListItem, len(rows))
		ids := map[uuid.UUID]bool{}
		for i, r := range rows {
			list[i] = s.listRow(ctx, r)
			ids[r.ID] = true
		}
		out.Patients = &list
		today := s.d.Now()
		views, _, err := s.svc.Sessions.List(ctx, sessions.ListInput{Date: &today, Limit: ptr(100)})
		if err != nil {
			return nil, err
		}
		var match []sessions.View
		for _, v := range views {
			if ids[v.Session.PatientID] {
				match = append(match, v)
			}
		}
		out.SessionsToday = ptr(s.sessionsOut(ctx, match))
	}
	// TODO(fase 2): transaksi (nomor tagihan/struk) setelah modul tagihan ada.
	out.Transactions = &[]struct {
		InvoiceId   *openapi_types.UUID                 `json:"invoice_id,omitempty"`
		Number      *string                             `json:"number,omitempty"`
		PatientName *string                             `json:"patient_name,omitempty"`
		Status      *api.SearchResultTransactionsStatus `json:"status,omitempty"`
		Total       *int64                              `json:"total,omitempty"`
	}{}
	return api.GetSearch200JSONResponse{Data: out}, nil
}
