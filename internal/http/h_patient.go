package http

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/exercises"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/patientapp"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

// ---- auth pasien (§4) ----

func (s *Server) PostAuthPatientOtp(ctx context.Context, req api.PostAuthPatientOtpRequestObject) (api.PostAuthPatientOtpResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	if err := s.svc.PatientApp.RequestOTP(ctx, req.Body.Phone, string(req.Body.Purpose)); err != nil {
		return nil, err
	}
	return api.PostAuthPatientOtp202Response{}, nil
}

func patientAuthOut(r *patientapp.VerifyResult) api.PatientAuthResult {
	out := api.PatientAuthResult{Tokens: tokenPair(r.Tokens), LinkStatus: api.PatientAuthResultLinkStatus(r.LinkStatus)}
	if len(r.Candidates) > 0 {
		c := make([]struct {
			CandidateId *string `json:"candidate_id,omitempty"`
			MaskedName  *string `json:"masked_name,omitempty"`
		}, len(r.Candidates))
		for i, x := range r.Candidates {
			c[i].CandidateId, c[i].MaskedName = ptr(x.ID), ptr(x.MaskedName)
		}
		out.Candidates = &c
	}
	return out
}

func (s *Server) PostAuthPatientOtpVerify(ctx context.Context, req api.PostAuthPatientOtpVerifyRequestObject) (api.PostAuthPatientOtpVerifyResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	tok, exp, err := s.svc.PatientApp.VerifyCode(ctx, b.Phone, string(b.Purpose), b.Code)
	if err != nil {
		return nil, err
	}
	return api.PostAuthPatientOtpVerify200JSONResponse{Data: api.OtpCheckResult{VerificationToken: tok, ExpiresAt: exp.UTC()}}, nil
}

func (s *Server) PostAuthPatientRegister(ctx context.Context, req api.PostAuthPatientRegisterRequestObject) (api.PostAuthPatientRegisterResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	platform := ""
	if b.Platform != nil {
		platform = string(*b.Platform)
	}
	r, err := s.svc.PatientApp.Register(ctx, b.Phone, b.VerificationToken, b.Password, b.DeviceId, platform)
	if err != nil {
		return nil, err
	}
	return api.PostAuthPatientRegister201JSONResponse{Data: patientAuthOut(r)}, nil
}

func (s *Server) PostAuthPatientLogin(ctx context.Context, req api.PostAuthPatientLoginRequestObject) (api.PostAuthPatientLoginResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	platform := ""
	if b.Platform != nil {
		platform = string(*b.Platform)
	}
	r, err := s.svc.PatientApp.Login(ctx, b.Phone, b.Password, b.DeviceId, platform)
	if err != nil {
		return nil, err
	}
	return api.PostAuthPatientLogin200JSONResponse{Data: patientAuthOut(r)}, nil
}

func (s *Server) PostAuthPatientPasswordReset(ctx context.Context, req api.PostAuthPatientPasswordResetRequestObject) (api.PostAuthPatientPasswordResetResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	if err := s.svc.PatientApp.ResetPassword(ctx, b.Phone, b.VerificationToken, b.Password); err != nil {
		return nil, err
	}
	return api.PostAuthPatientPasswordReset204Response{}, nil
}

func (s *Server) PostPatientLink(ctx context.Context, req api.PostPatientLinkRequestObject) (api.PostPatientLinkResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	d, err := s.svc.PatientApp.Link(ctx, req.Body.CandidateId, req.Body.BirthDate.Time)
	if err != nil {
		return nil, err
	}
	return api.PostPatientLink200JSONResponse{Data: ownPatientOut(ctx, d)}, nil
}

func (s *Server) PostPatientRegister(ctx context.Context, req api.PostPatientRegisterRequestObject) (api.PostPatientRegisterResponseObject, error) {
	in, err := patientInput(req.Body)
	if err != nil {
		return nil, err
	}
	d, err := s.svc.PatientApp.RegisterPatient(ctx, in)
	if err != nil {
		return nil, err
	}
	return api.PostPatientRegister201JSONResponse{Data: ownPatientOut(ctx, d)}, nil
}

// ownPatientOut: data diri pasien sendiri (kontak tidak disamarkan).
func ownPatientOut(ctx context.Context, d *patients.Detail) api.Patient {
	out := patientOut(ctx, d)
	out.Phone, out.Address = d.Patient.Phone, d.Patient.Address
	out.AddressLat, out.AddressLng = f32(d.Patient.AddressLat), f32(d.Patient.AddressLng)
	return out
}

// ---- beranda (PS-03) ----

func dose(sets, reps *int16, dur *int32, perDay int16) string {
	var s string
	switch {
	case sets != nil && reps != nil:
		s = fmt.Sprintf("%d × %d", *sets, *reps)
	case dur != nil:
		s = fmt.Sprintf("%d detik", *dur)
	}
	if perDay > 1 {
		s += fmt.Sprintf(" · %d×/hari", perDay)
	}
	return s
}

func (s *Server) GetPatientHome(ctx context.Context, _ api.GetPatientHomeRequestObject) (api.GetPatientHomeResponseObject, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	q := s.d.Q
	pt, err := q.GetPatient(ctx, pid)
	if err != nil {
		return nil, err
	}
	first := pt.Name
	if f := []rune(pt.Name); len(f) > 0 {
		for i, r := range f {
			if r == ' ' {
				first = string(f[:i])
				break
			}
		}
	}
	out := api.PatientHome{GreetingName: ptr(first)}
	if sid, err := q.NextPatientSession(ctx, pid); err == nil {
		if v, err := q.GetSessionView(ctx, sid); err == nil {
			out.NextSession = ptr(s.sessionOut(ctx, &v))
		}
	}
	rec, err := q.InjuryRecovery(ctx, pid)
	if err != nil {
		return nil, err
	}
	recovery := make([]struct {
		Injury      *api.Injury `json:"injury,omitempty"`
		PainFirst   *int        `json:"pain_first"`
		PainLast    *int        `json:"pain_last"`
		ProgressPct *int        `json:"progress_pct,omitempty"`
		Sessions    *int        `json:"sessions,omitempty"`
	}, len(rec))
	for i, r := range rec {
		inj := injuryOut(db.Injury{ID: r.ID, PatientID: r.PatientID, Title: r.Title, Cause: r.Cause, CauseNote: r.CauseNote,
			DurationValue: r.DurationValue, DurationUnit: r.DurationUnit, FirstSeenOn: r.FirstSeenOn, ResolvedOn: r.ResolvedOn})
		recovery[i].Injury, recovery[i].Sessions = &inj, ptr(int(r.Sessions))
		if r.PainFirst >= 0 {
			recovery[i].PainFirst = ptr(int(r.PainFirst))
		}
		if r.PainLast >= 0 {
			recovery[i].PainLast = ptr(int(r.PainLast))
		}
		if r.PainFirst > 0 && r.PainLast >= 0 {
			recovery[i].ProgressPct = ptr(max(0, int((r.PainFirst-r.PainLast)*100/r.PainFirst)))
		}
	}
	out.Recovery = &recovery
	progs, err := s.svc.Exercises.Programs(ctx, q, pid)
	if err != nil {
		return nil, err
	}
	today := []struct {
		Done          *bool               `json:"done,omitempty"`
		Dose          *string             `json:"dose,omitempty"`
		Name          *string             `json:"name,omitempty"`
		ProgramItemId *openapi_types.UUID `json:"program_item_id,omitempty"`
	}{}
	now := s.d.Now().In(sessions.Jakarta)
	todayDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for _, pr := range progs {
		if pr.Status != db.ProgramStatusActive || todayDate.Before(pr.StartsOn) || todayDate.After(pr.EndsOn) {
			continue
		}
		for _, it := range pr.Items {
			id := it.ID
			today = append(today, struct {
				Done          *bool               `json:"done,omitempty"`
				Dose          *string             `json:"dose,omitempty"`
				Name          *string             `json:"name,omitempty"`
				ProgramItemId *openapi_types.UUID `json:"program_item_id,omitempty"`
			}{Done: ptr(it.DoneToday), Dose: ptr(dose(it.Sets, it.Reps, it.DurationSec, it.PerDay)), Name: ptr(it.ExerciseName), ProgramItemId: &id})
		}
	}
	out.TodayExercises = &today
	if bal, err := q.PointsBalance(ctx, pid); err == nil {
		out.Points = ptr(int(bal))
	}
	if u, err := q.FirstUnpaid(ctx, pid); err == nil {
		out.Unpaid = &struct {
			Balance   *int64              `json:"balance,omitempty"`
			InvoiceId *openapi_types.UUID `json:"invoice_id,omitempty"`
		}{Balance: u.Balance, InvoiceId: ptr(u.ID)}
	}
	if pks, err := q.ListPatientPackages(ctx, pid); err == nil {
		for _, pk := range pks {
			if pk.Status == db.OwnershipStatusActive && pk.SessionsTotal-pk.SessionsUsed <= patients.PackageLowRemaining {
				out.PackageLow = ptr(ownershipOut(pk))
				break
			}
		}
	}
	last, err := q.LastVisit(ctx, pid)
	out.IsNewPatient = ptr(err == nil && last.Year() <= 1970)
	return api.GetPatientHome200JSONResponse{Data: out}, nil
}

// ---- profil, persetujuan, alamat ----

func (s *Server) GetPatientProfile(ctx context.Context, _ api.GetPatientProfileRequestObject) (api.GetPatientProfileResponseObject, error) {
	d, err := s.svc.PatientApp.Profile(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetPatientProfile200JSONResponse{Data: ownPatientOut(ctx, d)}, nil
}

func (s *Server) PatchPatientProfile(ctx context.Context, req api.PatchPatientProfileRequestObject) (api.PatchPatientProfileResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	in := patientapp.ProfileInput{Name: b.Name, BirthPlace: b.BirthPlace, Address: b.Address, HeightCm: b.HeightCm, WeightKg: f64(b.WeightKg),
		Occupation: b.Occupation, Hobby: b.Hobby, EmergencyContact: b.EmergencyContact, PromoOptIn: b.PromoOptIn}
	d, err := s.svc.PatientApp.UpdateProfile(ctx, in)
	if err != nil {
		return nil, err
	}
	return api.PatchPatientProfile200JSONResponse{Data: ownPatientOut(ctx, d)}, nil
}

func consentOut(c *db.LatestConsentRow) api.Consent {
	if c == nil {
		return api.Consent{}
	}
	return api.Consent{AcceptedAt: ptr(c.AcceptedAt.UTC()), HealthData: ptr(c.HealthData), PolicyVersion: ptr(c.PolicyVersion),
		Promo: ptr(c.Promo), Reminders: ptr(c.Reminders), Source: ptr(c.Source)}
}

func (s *Server) GetPatientConsent(ctx context.Context, _ api.GetPatientConsentRequestObject) (api.GetPatientConsentResponseObject, error) {
	c, err := s.svc.PatientApp.Consent(ctx, nil)
	if err != nil {
		return nil, err
	}
	return api.GetPatientConsent200JSONResponse{Data: consentOut(c)}, nil
}

func (s *Server) PostPatientConsent(ctx context.Context, req api.PostPatientConsentRequestObject) (api.PostPatientConsentResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	c, err := s.svc.PatientApp.Consent(ctx, &patients.ConsentInput{PolicyVersion: b.PolicyVersion, HealthData: b.HealthData,
		Reminders: b.Reminders, Promo: deref(b.Promo)})
	if err != nil {
		return nil, err
	}
	return api.PostPatientConsent201JSONResponse{Data: consentOut(c)}, nil
}

func (s *Server) addressOut(ctx context.Context, a db.PatientAddress) api.PatientAddress {
	return api.PatientAddress{Id: ptr(a.ID), Label: a.Label, Address: a.Address, Lat: float32(a.Lat), Lng: float32(a.Lng), Landmark: a.Landmark,
		IsDefault: ptr(a.IsDefault), InServiceArea: ptr(s.svc.PatientApp.InServiceArea(ctx, a.Lat, a.Lng))}
}

func (s *Server) GetPatientAddresses(ctx context.Context, _ api.GetPatientAddressesRequestObject) (api.GetPatientAddressesResponseObject, error) {
	rows, err := s.svc.PatientApp.Addresses(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.PatientAddress, len(rows))
	for i, a := range rows {
		out[i] = s.addressOut(ctx, a)
	}
	return api.GetPatientAddresses200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func addressIn(b *api.PatientAddress) (patientapp.AddressInput, error) {
	if b == nil {
		return patientapp.AddressInput{}, apperr.ErrBadRequest
	}
	return patientapp.AddressInput{Label: b.Label, Address: b.Address, Lat: float64(b.Lat), Lng: float64(b.Lng), Landmark: b.Landmark,
		IsDefault: deref(b.IsDefault)}, nil
}

func (s *Server) PostPatientAddresses(ctx context.Context, req api.PostPatientAddressesRequestObject) (api.PostPatientAddressesResponseObject, error) {
	in, err := addressIn(req.Body)
	if err != nil {
		return nil, err
	}
	a, err := s.svc.PatientApp.SaveAddress(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	return api.PostPatientAddresses201JSONResponse{Data: s.addressOut(ctx, a)}, nil
}

func (s *Server) PatchPatientAddressesId(ctx context.Context, req api.PatchPatientAddressesIdRequestObject) (api.PatchPatientAddressesIdResponseObject, error) {
	in, err := addressIn(req.Body)
	if err != nil {
		return nil, err
	}
	a, err := s.svc.PatientApp.SaveAddress(ctx, &req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchPatientAddressesId200JSONResponse{Data: s.addressOut(ctx, a)}, nil
}

func (s *Server) DeletePatientAddressesId(ctx context.Context, req api.DeletePatientAddressesIdRequestObject) (api.DeletePatientAddressesIdResponseObject, error) {
	if err := s.svc.PatientApp.DeleteAddress(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.DeletePatientAddressesId204Response{}, nil
}

// ---- katalog & booking ----

func (s *Server) GetPatientCatalog(ctx context.Context, req api.GetPatientCatalogRequestObject) (api.GetPatientCatalogResponseObject, error) {
	if _, err := patientapp.Me(ctx); err != nil {
		if p := principal.From(ctx); !p.IsPatient() {
			return nil, err
		}
	}
	var branch *uuid.UUID
	if req.Params.BranchId != nil {
		branch = req.Params.BranchId
	} else if bs, err := s.d.Q.ActiveBranches(ctx); err == nil && len(bs) > 0 {
		branch = &bs[0].ID
	}
	svcs, err := s.d.Q.ListServices(ctx, db.ListServicesParams{BranchID: branch})
	if err != nil {
		return nil, err
	}
	pkgs, err := s.d.Q.ListPackages(ctx, db.ListPackagesParams{BranchID: branch})
	if err != nil {
		return nil, err
	}
	var out api.GetPatientCatalog200JSONResponse
	out.Data.Services = make([]api.Service, len(svcs))
	for i, x := range svcs {
		out.Data.Services[i] = serviceOut(x)
	}
	out.Data.Packages = make([]api.Package, len(pkgs))
	for i, x := range pkgs {
		out.Data.Packages[i] = packageOut(x)
	}
	return out, nil
}

func (s *Server) GetPatientBookings(ctx context.Context, req api.GetPatientBookingsRequestObject) (api.GetPatientBookingsResponseObject, error) {
	scope := "upcoming"
	if req.Params.Scope != nil {
		scope = string(*req.Params.Scope)
	}
	list, err := s.svc.PatientApp.Bookings(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]api.Booking, len(list))
	for i, b := range list {
		out[i] = s.bookingOut(ctx, b)
	}
	return api.GetPatientBookings200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostPatientBookings(ctx context.Context, req api.PostPatientBookingsRequestObject) (api.PostPatientBookingsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	type result struct {
		Booking   api.Booking  `json:"booking"`
		DpInvoice *api.Invoice `json:"dp_invoice"`
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/patient/bookings", b, func() (result, error) {
		bk, err := s.svc.PatientApp.CreateBooking(ctx, patientapp.BookingInput{ServiceID: b.ServiceId, BranchID: b.BranchId,
			LocationType: string(b.LocationType), AddressID: b.AddressId, TherapistID: b.PreferredTherapistId, Start: b.Start, Note: b.Note})
		if err != nil {
			return result{}, err
		}
		var dpInv *api.Invoice
		if bk.SessionID != nil {
			if invDetail, err := s.svc.Billing.CreateForSession(ctx, *bk.SessionID); err == nil && invDetail != nil {
				inv := s.invoiceOut(ctx, invDetail)
				dpInv = &inv
			}
		}
		list, err := s.svc.PatientApp.Bookings(ctx, "upcoming")
		if err != nil {
			return result{}, err
		}
		for _, x := range list {
			if x.ID == bk.ID {
				return result{Booking: s.bookingOut(ctx, x), DpInvoice: dpInv}, nil
			}
		}
		return result{}, apperr.NotFound("Booking tidak ditemukan.")
	})
	if err != nil {
		return nil, err
	}
	var resp api.PostPatientBookings201JSONResponse
	resp.Data.Booking, resp.Data.DpInvoice = out.Booking, out.DpInvoice
	return resp, nil
}

func (s *Server) PostPatientBookingsIdReschedule(ctx context.Context, req api.PostPatientBookingsIdRescheduleRequestObject) (api.PostPatientBookingsIdRescheduleResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	b, err := s.svc.PatientApp.Reschedule(ctx, req.Id, req.Body.Start)
	if err != nil {
		return nil, err
	}
	return api.PostPatientBookingsIdReschedule200JSONResponse{Data: s.bookingOut(ctx, b)}, nil
}

func (s *Server) PostPatientBookingsIdCancel(ctx context.Context, req api.PostPatientBookingsIdCancelRequestObject) (api.PostPatientBookingsIdCancelResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	b, err := s.svc.PatientApp.CancelBooking(ctx, req.Id, req.Body.Reason)
	if err != nil {
		return nil, err
	}
	return api.PostPatientBookingsIdCancel200JSONResponse{Data: s.bookingOut(ctx, b)}, nil
}

// ---- sesi versi pasien (tanpa analisa) ----

func (s *Server) patientSessions(ctx context.Context, sessionID *uuid.UUID) ([]api.PatientSessionSummary, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Q.PatientCompletedSessions(ctx, db.PatientCompletedSessionsParams{PatientID: pid, SessionID: sessionID})
	if err != nil {
		return nil, err
	}
	out := make([]api.PatientSessionSummary, len(rows))
	for i, r := range rows {
		out[i] = api.PatientSessionSummary{SessionId: r.ID, Date: r.ScheduledStart.UTC(), ServiceName: ptr(r.ServiceName),
			TherapistName: ptr(r.TherapistName), PainBefore: i16(r.PainBefore), PainAfter: i16(r.PainAfter), Treatments: ptr(r.Treatments),
			Conclusion: r.Conclusion}
		if r.ProgramID != uuid.Nil {
			out[i].ExerciseProgramId = ptr(r.ProgramID)
		}
		if sessionID != nil {
			areas, err := s.d.Q.ListRecordAreas(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			marks := make([]api.BodyAreaMark, len(areas))
			for j, a := range areas {
				marks[j] = api.BodyAreaMark{AreaCode: a.AreaCode, Side: api.BodyAreaMarkSide(a.Side), Mode: api.BodyAreaMarkMode(a.Mode)}
			}
			out[i].BodyAreas = &marks
		}
	}
	return out, nil
}

func (s *Server) GetPatientSessions(ctx context.Context, _ api.GetPatientSessionsRequestObject) (api.GetPatientSessionsResponseObject, error) {
	out, err := s.patientSessions(ctx, nil)
	if err != nil {
		return nil, err
	}
	return api.GetPatientSessions200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) GetPatientSessionsId(ctx context.Context, req api.GetPatientSessionsIdRequestObject) (api.GetPatientSessionsIdResponseObject, error) {
	out, err := s.patientSessions(ctx, &req.Id)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, apperr.NotFound("Sesi tidak ditemukan.")
	}
	return api.GetPatientSessionsId200JSONResponse{Data: out[0]}, nil
}

// ---- latihan ----

func exerciseOut(id uuid.UUID, name string, areas []string, level, video *string, steps json.RawMessage, sets, reps *int16, dur *int32, warn *string, status string) api.Exercise {
	var st []string
	_ = json.Unmarshal(steps, &st)
	if areas == nil {
		areas = []string{}
	}
	out := api.Exercise{Id: id, Name: name, BodyAreaCodes: ptr(areas), VideoUrl: video, Steps: ptr(st), DefaultSets: i16(sets),
		DefaultReps: i16(reps), DefaultDurationSec: i32(dur), Warnings: warn, Status: ptr(api.ExerciseStatus(status))}
	if level != nil {
		out.Level = ptr(api.ExerciseLevel(*level))
	}
	return out
}

func programOut(p exercises.Program) api.ExerciseProgram {
	out := api.ExerciseProgram{Id: p.ID, StartsOn: datePtr(&p.StartsOn), EndsOn: datePtr(&p.EndsOn), Note: p.Note,
		Status: ptr(api.ExerciseProgramStatus(p.Status)), TherapistName: ptr(p.TherapistName), AdherenceWeekPct: ptr(p.AdherencePct)}
	for _, it := range p.Items {
		id := it.ID
		ex := exerciseOut(it.ExerciseID, it.ExerciseName, it.BodyAreaCodes, it.Level, it.VideoUrl, it.Steps, it.DefaultSets, it.DefaultReps,
			it.DefaultDurationSec, it.Warnings, it.ExerciseStatus)
		out.Items = append(out.Items, struct {
			DoneToday   *bool               `json:"done_today,omitempty"`
			DurationSec *int                `json:"duration_sec"`
			Exercise    *api.Exercise       `json:"exercise,omitempty"`
			Id          *openapi_types.UUID `json:"id,omitempty"`
			PerDay      *int                `json:"per_day,omitempty"`
			Reps        *int                `json:"reps"`
			Sets        *int                `json:"sets"`
		}{DoneToday: ptr(it.DoneToday), DurationSec: i32(it.DurationSec), Exercise: &ex, Id: &id, PerDay: ptr(int(it.PerDay)),
			Reps: i16(it.Reps), Sets: i16(it.Sets)})
	}
	return out
}

func programsOut(list []exercises.Program) []api.ExerciseProgram {
	out := make([]api.ExerciseProgram, len(list))
	for i, p := range list {
		out[i] = programOut(p)
	}
	return out
}

func (s *Server) GetPatientExercises(ctx context.Context, _ api.GetPatientExercisesRequestObject) (api.GetPatientExercisesResponseObject, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.svc.Exercises.Programs(ctx, s.d.Q, pid)
	if err != nil {
		return nil, err
	}
	return api.GetPatientExercises200JSONResponse{Data: programsOut(list), Page: api.PageInfo{}}, nil
}

func (s *Server) PostPatientExerciseLogs(ctx context.Context, req api.PostPatientExerciseLogsRequestObject) (api.PostPatientExerciseLogsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	if _, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/patient/exercise-logs", b, func() (bool, error) {
		return true, s.svc.Exercises.Log(ctx, b.ProgramItemId, b.Date.Time, b.Done, b.Note)
	}); err != nil {
		return nil, err
	}
	return api.PostPatientExerciseLogs201Response{}, nil
}

func (s *Server) GetExercises(ctx context.Context, _ api.GetExercisesRequestObject) (api.GetExercisesResponseObject, error) {
	rows, err := s.svc.Exercises.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Exercise, len(rows))
	for i, e := range rows {
		out[i] = exerciseOut(e.ID, e.Name, e.BodyAreaCodes, e.Level, e.VideoUrl, e.Steps, e.DefaultSets, e.DefaultReps, e.DefaultDurationSec, e.Warnings, e.Status)
	}
	return api.GetExercises200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func exerciseIn(b *api.Exercise) (exercises.Input, error) {
	if b == nil {
		return exercises.Input{}, apperr.ErrBadRequest
	}
	in := exercises.Input{Name: b.Name, BodyAreaCodes: deref(b.BodyAreaCodes), VideoURL: b.VideoUrl, Steps: deref(b.Steps),
		DefaultSets: b.DefaultSets, DefaultReps: b.DefaultReps, DefaultDurationSec: b.DefaultDurationSec, Warnings: b.Warnings}
	if b.Level != nil {
		in.Level = ptr(string(*b.Level))
	}
	if b.Status != nil {
		in.Status = ptr(string(*b.Status))
	}
	return in, nil
}

func (s *Server) PostExercises(ctx context.Context, req api.PostExercisesRequestObject) (api.PostExercisesResponseObject, error) {
	in, err := exerciseIn(req.Body)
	if err != nil {
		return nil, err
	}
	e, err := s.svc.Exercises.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	return api.PostExercises201JSONResponse{Data: exerciseOut(e.ID, e.Name, e.BodyAreaCodes, e.Level, e.VideoUrl, e.Steps, e.DefaultSets,
		e.DefaultReps, e.DefaultDurationSec, e.Warnings, e.Status)}, nil
}

func (s *Server) PatchExercisesId(ctx context.Context, req api.PatchExercisesIdRequestObject) (api.PatchExercisesIdResponseObject, error) {
	in, err := exerciseIn(req.Body)
	if err != nil {
		return nil, err
	}
	e, err := s.svc.Exercises.Update(ctx, req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchExercisesId200JSONResponse{Data: exerciseOut(e.ID, e.Name, e.BodyAreaCodes, e.Level, e.VideoUrl, e.Steps, e.DefaultSets,
		e.DefaultReps, e.DefaultDurationSec, e.Warnings, e.Status)}, nil
}

func (s *Server) GetPatientsIdExercisePrograms(ctx context.Context, req api.GetPatientsIdExerciseProgramsRequestObject) (api.GetPatientsIdExerciseProgramsResponseObject, error) {
	list, err := s.svc.Exercises.PatientPrograms(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPatientsIdExercisePrograms200JSONResponse{Data: programsOut(list), Page: api.PageInfo{}}, nil
}

func (s *Server) PostPatientsIdExercisePrograms(ctx context.Context, req api.PostPatientsIdExerciseProgramsRequestObject) (api.PostPatientsIdExerciseProgramsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	in := exercises.ProgramInput{SessionID: b.SessionId, StartsOn: b.StartsOn.Time, EndsOn: b.EndsOn.Time, Note: b.Note}
	for _, it := range b.Items {
		in.Items = append(in.Items, exercises.ProgramItemInput{ExerciseID: it.ExerciseId, Sets: it.Sets, Reps: it.Reps,
			DurationSec: it.DurationSec, PerDay: deref(it.PerDay)})
	}
	p, err := s.svc.Exercises.CreateProgram(ctx, req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PostPatientsIdExercisePrograms201JSONResponse{Data: programOut(*p)}, nil
}

// ---- tagihan, paket, poin, hapus akun ----

func (s *Server) GetPatientInvoices(ctx context.Context, req api.GetPatientInvoicesRequestObject) (api.GetPatientInvoicesResponseObject, error) {
	list, err := s.svc.Billing.PatientInvoices(ctx, req.Params.Status)
	if err != nil {
		return nil, err
	}
	out := make([]api.Invoice, len(list))
	for i, d := range list {
		out[i] = s.invoiceOut(ctx, d)
	}
	return api.GetPatientInvoices200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostPatientInvoicesIdPay(ctx context.Context, req api.PostPatientInvoicesIdPayRequestObject) (api.PostPatientInvoicesIdPayResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/patient/invoices/"+req.Id.String()+"/pay", b, func() (api.PaymentResult, error) {
		if b.UsePoints != nil && *b.UsePoints > 0 {
			if _, err := s.svc.Billing.Pay(ctx, req.Id, billing.PayInput{Method: "points", Points: b.UsePoints}); err != nil {
				return api.PaymentResult{}, err
			}
		}
		inv, err := s.d.Q.GetInvoice(ctx, req.Id)
		if err != nil {
			return api.PaymentResult{}, err
		}
		r, err := s.svc.Billing.Pay(ctx, req.Id, billing.PayInput{Method: string(b.Method), Amount: inv.Total - inv.PaidAmount,
			VaBank: b.VaBank, Ewallet: b.Ewallet})
		if err != nil {
			return api.PaymentResult{}, err
		}
		return s.payResult(ctx, r), nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostPatientInvoicesIdPay201JSONResponse{Data: out}, nil
}

func (s *Server) GetPatientPackages(ctx context.Context, _ api.GetPatientPackagesRequestObject) (api.GetPatientPackagesResponseObject, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Q.ListPatientPackages(ctx, pid)
	if err != nil {
		return nil, err
	}
	out := make([]api.PackageOwnership, 0, len(rows))
	for _, x := range rows {
		if x.Status != db.OwnershipStatusPendingPayment {
			out = append(out, ownershipOut(x))
		}
	}
	return api.GetPatientPackages200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostPatientPackagesPurchase(ctx context.Context, req api.PostPatientPackagesPurchaseRequestObject) (api.PostPatientPackagesPurchaseResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/patient/packages/purchase", req.Body, func() (api.Invoice, error) {
		d, err := s.svc.Billing.PurchasePackage(ctx, req.Body.PackageId)
		if err != nil {
			return api.Invoice{}, err
		}
		return s.invoiceOut(ctx, d), nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostPatientPackagesPurchase201JSONResponse{Data: out}, nil
}

func (s *Server) GetPatientPoints(ctx context.Context, _ api.GetPatientPointsRequestObject) (api.GetPatientPointsResponseObject, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.svc.Billing.PatientPoints(ctx, pid)
	if err != nil {
		return nil, err
	}
	return api.GetPatientPoints200JSONResponse{Data: pointsOut(p)}, nil
}

func (s *Server) PostPatientAccountDeletion(ctx context.Context, req api.PostPatientAccountDeletionRequestObject) (api.PostPatientAccountDeletionResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	at, err := s.svc.PatientApp.DeleteAccount(ctx, req.Body.OtpCode)
	if err != nil {
		return nil, err
	}
	var out api.PostPatientAccountDeletion202JSONResponse
	out.Data.Status, out.Data.RequestedAt = "requested", at.UTC()
	return out, nil
}
