package http

import (
	"context"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/patientapp"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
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

// ---- riwayat jadwal pasien ----

// GET /v1/patient/sessions — sesi yang sudah selesai (Jadwal saya → Riwayat): tanggal, layanan, terapis.
func (s *Server) GetPatientSessions(ctx context.Context, _ api.GetPatientSessionsRequestObject) (api.GetPatientSessionsResponseObject, error) {
	pid, err := patientapp.Me(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Q.PatientCompletedSessions(ctx, pid)
	if err != nil {
		return nil, err
	}
	out := make([]api.PatientSessionSummary, len(rows))
	for i, r := range rows {
		out[i] = api.PatientSessionSummary{SessionId: r.ID, Date: r.ScheduledStart.UTC(), ServiceName: ptr(r.ServiceName),
			TherapistName: ptr(r.TherapistName)}
	}
	return api.GetPatientSessions200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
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
