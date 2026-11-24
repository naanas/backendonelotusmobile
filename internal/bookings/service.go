// Package bookings: booking dari website (WB-03) & aplikasi pasien (PS-05), diproses kasir (KS-09):
// terima → sesi dijadwalkan, usulkan jam lain, tolak (§7.3).
package bookings

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

type Service struct {
	d        *app.Deps
	sessions *sessions.Service
	bus      *events.Bus
}

func New(d *app.Deps, s *sessions.Service, bus *events.Bus) *Service {
	return &Service{d: d, sessions: s, bus: bus}
}

type Item struct {
	db.ListBookingsRow
	SlotStillFree bool
}

func (s *Service) List(ctx context.Context, status *string, branch *uuid.UUID) ([]Item, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return nil, apperr.Forbidden("")
	}
	b := p.BranchID
	if branch != nil {
		if !p.InBranch(*branch) {
			return nil, apperr.Forbidden("")
		}
		b = *branch
	}
	rows, err := s.d.Q.ListBookings(ctx, db.ListBookingsParams{BranchID: &b, Status: status})
	if err != nil {
		return nil, err
	}
	return s.withSlots(ctx, rows), nil
}

// ForPatient: booking milik pasien (aplikasi pasien, fase 3).
func (s *Service) ForPatient(ctx context.Context, patientID uuid.UUID) ([]Item, error) {
	rows, err := s.d.Q.ListBookings(ctx, db.ListBookingsParams{PatientID: &patientID})
	if err != nil {
		return nil, err
	}
	return s.withSlots(ctx, rows), nil
}

func (s *Service) withSlots(ctx context.Context, rows []db.ListBookingsRow) []Item {
	out := make([]Item, len(rows))
	cache := map[string][]sessions.Slot{}
	for i, r := range rows {
		out[i] = Item{ListBookingsRow: r}
		if r.Status != db.BookingStatusPending && r.Status != db.BookingStatusProposed {
			continue
		}
		start := r.RequestedStart
		if r.Status == db.BookingStatusProposed && r.ProposedStart != nil {
			start = *r.ProposedStart
		}
		day := start.In(sessions.Jakarta)
		key := r.BranchID.String() + r.ServiceID.String() + day.Format("2006-01-02")
		slots, ok := cache[key]
		if !ok {
			bid := r.BranchID
			slots, _ = s.sessions.Slots(ctx, sessions.SlotInput{BranchID: &bid, ServiceID: r.ServiceID, Date: day,
				LocationType: string(r.LocationType)})
			cache[key] = slots
		}
		for _, sl := range slots {
			if sl.Start.Equal(start.UTC()) && sl.Available {
				out[i].SlotStillFree = true
			}
		}
	}
	return out
}

func (s *Service) get(ctx context.Context, id uuid.UUID) (Item, error) {
	p := principal.From(ctx)
	rows, err := s.d.Q.ListBookings(ctx, db.ListBookingsParams{BranchID: &p.BranchID})
	if err != nil {
		return Item{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return s.withSlots(ctx, []db.ListBookingsRow{r})[0], nil
		}
	}
	return Item{}, apperr.NotFound("Booking tidak ditemukan.")
}

type Decision struct {
	ProposedStart *time.Time
	TherapistID   *uuid.UUID
	RoomID        *uuid.UUID
	Reason        *string
}

func (s *Service) message(ctx context.Context, q *db.Queries, b db.Booking, key string, vars map[string]any) error {
	if b.PatientID != nil {
		if m, ok := bookingNotice(key, vars); ok {
			m.Data = map[string]any{"booking_id": b.ID}
			if err := notify.ToPatient(ctx, q, *b.PatientID, m); err != nil {
				return err
			}
		}
	}
	var to string
	if b.PatientID != nil {
		if pt, err := q.GetPatient(ctx, *b.PatientID); err == nil && pt.Phone != nil {
			to = *pt.Phone
			vars["nama"] = pt.Name
		}
	}
	if to == "" && len(b.Guest) > 0 {
		var g struct {
			Name  string `json:"name"`
			Phone string `json:"phone"`
		}
		_ = json.Unmarshal(b.Guest, &g)
		to, vars["nama"] = g.Phone, g.Name
	}
	if to == "" {
		return nil
	}
	raw, _ := json.Marshal(vars)
	rt := "booking"
	return q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: to, TemplateKey: &key, Variables: raw,
		RelatedType: &rt, RelatedID: &b.ID})
}

// bookingNotice: isi lonceng aplikasi pasien untuk keputusan booking (sama dengan pesan WA-nya).
func bookingNotice(key string, vars map[string]any) (notify.Message, bool) {
	jam, _ := vars["jam"].(string)
	switch key {
	case "booking_accepted":
		return notify.Message{Type: "booking.accepted", Title: "Booking dikonfirmasi",
			Body: "Jadwal terapi Anda " + jam + " WIB sudah terkonfirmasi.", DeepLink: "onelotus://pasien/jadwal"}, true
	case "booking_proposed":
		return notify.Message{Type: "booking.proposed", Title: "Klinik mengusulkan jam lain",
			Body:     "Jam yang Anda pilih penuh. Usulan klinik: " + jam + " WIB. Buka untuk menerima atau memilih jam lain.",
			DeepLink: "onelotus://pasien/jadwal"}, true
	case "booking_rejected":
		alasan, _ := vars["alasan"].(string)
		return notify.Message{Type: "booking.rejected", Title: "Booking tidak dapat diterima",
			Body: strings.TrimSpace("Maaf, booking Anda tidak dapat diterima. " + alasan), DeepLink: "onelotus://pasien/jadwal"}, true
	}
	return notify.Message{}, false
}

// Accept: booking → sesi `scheduled` (slot dicek & dikunci oleh modul sesi). Tamu website harus didaftarkan dulu
// sebagai pasien (dicocokkan lewat nomor HP).
func (s *Service) Accept(ctx context.Context, id uuid.UUID, in Decision) (Item, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return Item{}, apperr.Forbidden("")
	}
	var b db.Booking
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		b, err = q.GetBookingForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && b.BranchID != p.BranchID) {
			return apperr.NotFound("Booking tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if b.Status != db.BookingStatusPending && b.Status != db.BookingStatusProposed {
			return apperr.Conflict("invalid_transition", "Booking ini sudah diproses.")
		}
		if b.PatientID == nil {
			var g struct {
				Name  string `json:"name"`
				Phone string `json:"phone"`
			}
			_ = json.Unmarshal(b.Guest, &g)
			pt, err := q.FindPatientByPhone(ctx, &g.Phone)
			if app.IsNoRows(err) {
				return apperr.Conflict("conflict", "Daftarkan pasien dulu (nama & tanggal lahir), lalu terima booking.").
					WithDetails(map[string]any{"reason": "guest_not_registered", "guest": g})
			}
			if err != nil {
				return err
			}
			if err := q.SetBookingPatient(ctx, db.SetBookingPatientParams{ID: id, PatientID: &pt.ID}); err != nil {
				return err
			}
			b.PatientID = &pt.ID
		}
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	start := b.RequestedStart
	if b.Status == db.BookingStatusProposed && b.ProposedStart != nil {
		start = *b.ProposedStart
	}
	if in.ProposedStart != nil {
		start = *in.ProposedStart
	}
	therapist := in.TherapistID
	if therapist == nil {
		therapist = b.PreferredStaffID
	}
	var addr map[string]any
	_ = json.Unmarshal(b.Address, &addr)
	v, err := s.sessions.Create(ctx, sessions.CreateInput{PatientID: *b.PatientID, ServiceID: b.ServiceID, TherapistID: therapist,
		AnyTherapist: therapist == nil, RoomID: in.RoomID, LocationType: string(b.LocationType), Address: addr, Start: start, Note: b.Note})
	if err != nil {
		return Item{}, err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetSessionBooking(ctx, db.SetSessionBookingParams{ID: v.Session.ID, BookingID: &id}); err != nil {
			return err
		}
		if b, err = q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: id, Status: db.BookingStatusAccepted, SessionID: &v.Session.ID, RespondedBy: &p.ID}); err != nil {
			return err
		}
		if err := s.message(ctx, q, b, "booking_accepted", map[string]any{"jam": start.In(sessions.Jakarta).Format("02/01 15:04")}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "accept", ObjectType: "booking", ObjectID: id.String(), BranchID: &b.BranchID,
			PatientID: b.PatientID, Meta: map[string]any{"session_id": v.Session.ID}})
	})
	if err != nil {
		return Item{}, err
	}
	return s.get(ctx, id)
}

// AcceptProposal: pasien menyetujui jam usulan klinik → langsung jadi sesi (tanpa menunggu front desk lagi).
// Slot dicek ulang; bila sudah terisi, pasien diminta memilih jam lain.
func (s *Service) AcceptProposal(ctx context.Context, id, patientID uuid.UUID) error {
	var b db.Booking
	if err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		b, err = q.GetBookingForUpdate(ctx, id)
		return err
	}); app.IsNoRows(err) || (err == nil && (b.PatientID == nil || *b.PatientID != patientID)) {
		return apperr.NotFound("Jadwal tidak ditemukan.")
	} else if err != nil {
		return err
	}
	if b.Status != db.BookingStatusProposed || b.ProposedStart == nil {
		return apperr.Conflict("invalid_transition", "Usulan jam ini sudah tidak berlaku.")
	}
	if !b.ProposedStart.After(s.d.Now()) {
		return apperr.Conflict("invalid_transition", "Jam usulan sudah lewat. Pilih jam lain.")
	}
	var addr map[string]any
	_ = json.Unmarshal(b.Address, &addr)
	v, err := s.sessions.Create(ctx, sessions.CreateInput{BranchID: &b.BranchID, AutoConfirm: true, PatientID: patientID,
		ServiceID: b.ServiceID, TherapistID: b.PreferredStaffID, AnyTherapist: b.PreferredStaffID == nil,
		LocationType: string(b.LocationType), Address: addr, Start: *b.ProposedStart, Note: b.Note})
	if err != nil {
		return err // slot terisi → 409 slot_unavailable "Jam ini sudah terisi. Pilih jam lain."
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetBookingForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if cur.Status != db.BookingStatusProposed {
			return apperr.Conflict("invalid_transition", "Usulan jam ini sudah tidak berlaku.")
		}
		if err := q.SetSessionBooking(ctx, db.SetSessionBookingParams{ID: v.Session.ID, BookingID: &id}); err != nil {
			return err
		}
		if _, err := q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: id, Status: db.BookingStatusAccepted, SessionID: &v.Session.ID,
			ProposedStart: cur.ProposedStart}); err != nil {
			return err
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &b.BranchID})
		if err != nil {
			return err
		}
		when := b.ProposedStart.In(sessions.Jakarta).Format("02/01 15:04")
		if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "booking.new", Title: "Pasien menerima jam usulan",
			Body: "Jadwal " + when + " WIB terkonfirmasi.", DeepLink: "onelotus://sessions/" + v.Session.ID.String(),
			Data: map[string]any{"booking_id": id, "session_id": v.Session.ID}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "accept_proposal", ObjectType: "booking", ObjectID: id.String(), BranchID: &b.BranchID,
			PatientID: b.PatientID, Meta: map[string]any{"session_id": v.Session.ID}})
	})
}

func (s *Service) Propose(ctx context.Context, id uuid.UUID, in Decision) (Item, error) {
	if in.ProposedStart == nil {
		return Item{}, apperr.Field("proposed_start", "Pilih jam usulan.")
	}
	if !in.ProposedStart.After(s.d.Now()) {
		return Item{}, apperr.Field("proposed_start", "Jam usulan sudah lewat.")
	}
	return s.respond(ctx, id, db.BookingStatusProposed, in, "booking_proposed",
		map[string]any{"jam": in.ProposedStart.In(sessions.Jakarta).Format("02/01 15:04")})
}

// Reject: alasan wajib. TODO(workshop): DP booking dikembalikan otomatis bila DP diwajibkan (§18 no. 6).
func (s *Service) Reject(ctx context.Context, id uuid.UUID, in Decision) (Item, error) {
	if in.Reason == nil || strings.TrimSpace(*in.Reason) == "" {
		return Item{}, apperr.Field("reason", "Tulis alasan penolakan.")
	}
	return s.respond(ctx, id, db.BookingStatusRejected, in, "booking_rejected", map[string]any{"alasan": *in.Reason})
}

func (s *Service) respond(ctx context.Context, id uuid.UUID, st db.BookingStatus, in Decision, tmpl string, vars map[string]any) (Item, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return Item{}, apperr.Forbidden("")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		b, err := q.GetBookingForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && b.BranchID != p.BranchID) {
			return apperr.NotFound("Booking tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if b.Status != db.BookingStatusPending && b.Status != db.BookingStatusProposed {
			return apperr.Conflict("invalid_transition", "Booking ini sudah diproses.")
		}
		if b, err = q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: id, Status: st, ProposedStart: in.ProposedStart,
			Reason: in.Reason, RespondedBy: &p.ID}); err != nil {
			return err
		}
		if err := s.message(ctx, q, b, tmpl, vars); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: string(st), ObjectType: "booking", ObjectID: id.String(), BranchID: &b.BranchID,
			PatientID: b.PatientID, Meta: map[string]any{"reason": in.Reason, "proposed_start": in.ProposedStart}})
	})
	if err != nil {
		return Item{}, err
	}
	return s.get(ctx, id)
}

type CreateInput struct {
	Source       db.BookingSource
	BranchID     uuid.UUID
	PatientID    *uuid.UUID
	GuestName    string
	GuestPhone   string
	ServiceID    uuid.UUID
	LocationType string
	Address      map[string]any
	Start        time.Time
	Note         *string
	// PreferredStaffID: terapis pilihan pasien (opsional).
	PreferredStaffID *uuid.UUID
	// ManualConfirm: booking klinik pasien terdaftar tetap `pending` menunggu konfirmasi klinik
	// (form web saat pembayaran online nonaktif).
	ManualConfirm bool
}

// Create: booking baru (website tanpa akun, atau pasien).
// Untuk booking di klinik (location_type == "clinic") oleh pasien terdaftar, slot langsung dikunci & dikonfirmasi otomatis menjadi sesi `scheduled`.
// Untuk Home Visit atau tamu website tanpa akun, status tetap `pending` menunggu konfirmasi kasir.
func (s *Service) Create(ctx context.Context, in CreateInput) (db.Booking, error) {
	var out db.Booking
	f := map[string]string{}
	if in.LocationType == "" {
		in.LocationType = "clinic"
	}
	if in.PatientID == nil {
		in.GuestName = strings.TrimSpace(in.GuestName)
		if len([]rune(in.GuestName)) < 2 {
			f["name"] = "Isi nama."
		}
		if ph, ok := phone.Normalize(in.GuestPhone); !ok || ph == "" {
			f["phone"] = "Nomor HP belum lengkap."
		} else {
			in.GuestPhone = ph
		}
	}
	if !in.Start.After(s.d.Now()) {
		f["start"] = "Pilih jam yang akan datang."
	}
	if len(f) > 0 {
		return out, apperr.Validation(f)
	}
	var rules struct {
		MaxActive int `json:"max_active_per_patient"`
	}
	_, _ = s.d.ConfigValue(ctx, "booking_rules", &rules)

	autoConfirm := in.LocationType == "clinic" && in.PatientID != nil && !in.ManualConfirm
	var sessView *sessions.View
	if autoConfirm {
		if rules.MaxActive > 0 {
			if n, err := s.d.Q.ActiveBookingsOfPatient(ctx, in.PatientID); err != nil {
				return out, err
			} else if n >= int32(rules.MaxActive) {
				return out, apperr.Conflict("conflict", "Masih ada jadwal aktif yang melebihi batas.")
			}
		}
		var err error
		sessView, err = s.sessions.Create(ctx, sessions.CreateInput{
			BranchID:     &in.BranchID,
			AutoConfirm:  true,
			PatientID:    *in.PatientID,
			ServiceID:    in.ServiceID,
			TherapistID:  in.PreferredStaffID,
			AnyTherapist: in.PreferredStaffID == nil,
			LocationType: "clinic",
			Start:        in.Start,
			Note:         in.Note,
		})
		if err != nil {
			return out, err
		}
	}

	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		br, err := q.GetBranch(ctx, in.BranchID)
		if app.IsNoRows(err) || (err == nil && !br.IsActive) {
			return apperr.Field("branch_id", "Cabang tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		svc, err := q.GetService(ctx, in.ServiceID)
		if app.IsNoRows(err) || (err == nil && !svc.IsActive) {
			return apperr.Field("service_id", "Layanan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if ok, err := q.ServiceInBranch(ctx, db.ServiceInBranchParams{ServiceID: svc.ID, BranchID: br.ID}); err != nil {
			return err
		} else if !ok {
			return apperr.Field("service_id", "Layanan tidak tersedia di cabang ini.")
		}
		var guest json.RawMessage
		pid := in.PatientID
		if pid == nil {
			if pt, err := q.FindPatientByPhone(ctx, &in.GuestPhone); err == nil {
				pid = &pt.ID
			}
			guest, _ = json.Marshal(map[string]string{"name": in.GuestName, "phone": in.GuestPhone})
		}
		if !autoConfirm && pid != nil && rules.MaxActive > 0 {
			n, err := q.ActiveBookingsOfPatient(ctx, pid)
			if err != nil {
				return err
			}
			if n >= int32(rules.MaxActive) {
				return apperr.Conflict("conflict", "Masih ada booking aktif. Tunggu konfirmasi klinik dulu.")
			}
		}
		var addr json.RawMessage
		if in.Address != nil {
			addr, _ = json.Marshal(in.Address)
		}
		if out, err = q.CreateBooking(ctx, db.CreateBookingParams{Source: in.Source, BranchID: br.ID, PatientID: pid, Guest: guest,
			ServiceID: svc.ID, LocationType: db.LocationType(in.LocationType), Address: addr, PreferredStaffID: in.PreferredStaffID,
			RequestedStart: in.Start, Note: in.Note}); err != nil {
			return err
		}
		if sessView != nil {
			if err := q.SetSessionBooking(ctx, db.SetSessionBookingParams{ID: sessView.Session.ID, BookingID: &out.ID}); err != nil {
				return err
			}
			if out, err = q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: out.ID, Status: db.BookingStatusAccepted, SessionID: &sessView.Session.ID}); err != nil {
				return err
			}
			if err := s.message(ctx, q, out, "booking_accepted", map[string]any{"jam": in.Start.In(sessions.Jakarta).Format("02/01 15:04")}); err != nil {
				return err
			}
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &br.ID})
		if err != nil {
			return err
		}
		name := in.GuestName
		if pid != nil {
			if pt, err := q.GetPatient(ctx, *pid); err == nil {
				name = pt.Name
			}
		}
		title := "Booking baru"
		if sessView != nil {
			title = "Jadwal klinik baru"
		}
		if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "booking.new", Title: title,
			Body:     name + " · " + svc.Name + " · " + in.Start.In(sessions.Jakarta).Format("02/01 15:04"),
			DeepLink: "onelotus://bookings/" + out.ID.String(), Data: map[string]any{"booking_id": out.ID}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "booking", ObjectID: out.ID.String(), BranchID: &br.ID,
			PatientID: pid, ActorType: map[bool]string{true: "public", false: ""}[in.Source == db.BookingSourceWebsite]})
	})
	if err == nil {
		s.bus.Publish(events.Event{Type: "booking.new", BranchID: out.BranchID, Data: map[string]any{"booking_id": out.ID}})
	}
	return out, err
}

// Expire (job tiap 5 menit): booking yang jamnya lewat tanpa respons.
func (s *Service) Expire(ctx context.Context) error {
	_, err := s.d.Q.ExpireBookings(ctx)
	return err
}
