// Package sessions: jadwal & sesi (KS-06/07/08, TR-01/02/03): daftar, buat (slot dikunci), pindah,
// transisi status (§7.1), permintaan pindah jadwal, pindah massal, slot kosong, minggu terapis.
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
)

var Jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

const slotStep = 15 * time.Minute

type Service struct {
	d *app.Deps
	// OnCompleted: efek tambahan saat sesi selesai (komisi estimasi), dalam transaksi transisi.
	OnCompleted func(ctx context.Context, q *db.Queries, s db.Session) error
	Bus         *events.Bus
}

func New(d *app.Deps) *Service { return &Service{d: d} }

func (s *Service) publish(branch, id uuid.UUID, status db.SessionStatus) {
	s.Bus.Publish(events.Event{Type: "session.updated", BranchID: branch, Data: map[string]any{"session_id": id, "status": status}})
}

// View: baris sesi + data tampilan (pasien, layanan, terapis, ruang, tagihan).
type View = db.GetSessionViewRow

func ErrSlot(msg string) error {
	if msg == "" {
		msg = "Jam ini sudah terisi. Pilih jam lain."
	}
	return apperr.Conflict("slot_unavailable", msg)
}

func errTransition(msg string) error { return apperr.Conflict("invalid_transition", msg) }

// ---- baca ----

type ListInput struct {
	Date, From, To *time.Time // tanggal (WIB)
	TherapistID    *uuid.UUID
	BranchID       *uuid.UUID
	Status         *string // dipisah koma
	NeedsAction    *bool
	Cursor         *string
	Limit          *int
}

func (s *Service) branch(p *principal.Principal, b *uuid.UUID) (uuid.UUID, error) {
	if b == nil {
		return p.BranchID, nil
	}
	// Pasien boleh melihat slot cabang mana pun (booking PS-08); tulis tetap lewat booking.
	if !p.InBranch(*b) && !p.IsPatient() {
		return uuid.Nil, apperr.Forbidden("Kamu tidak terdaftar di cabang ini.")
	}
	return *b, nil
}

func DayStart(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, Jakarta)
}

func (s *Service) List(ctx context.Context, in ListInput) ([]View, page.Info, error) {
	p := principal.From(ctx)
	branch, err := s.branch(p, in.BranchID)
	if err != nil {
		return nil, page.Info{}, err
	}
	c, err := page.Decode(in.Cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(in.Limit)
	if in.Limit == nil {
		lim = 100 // jadwal sehari jarang lebih dari ini
	}
	params := db.ListSessionsParams{BranchID: &branch, TherapistID: in.TherapistID, NeedsAction: in.NeedsAction,
		AfterAt: c.At, AfterID: c.ID, Lim: int32(lim + 1)}
	switch {
	case p.Can(principal.SessionsReadAll):
	case p.Can(principal.SessionsReadOwn):
		params.TherapistID = &p.ID
	default:
		return nil, page.Info{}, apperr.Forbidden("")
	}
	if in.Date != nil {
		f := DayStart(*in.Date)
		t := f.AddDate(0, 0, 1)
		params.FromAt, params.ToAt = &f, &t
	} else {
		if in.From != nil {
			f := DayStart(*in.From)
			params.FromAt = &f
		}
		if in.To != nil {
			t := DayStart(*in.To).AddDate(0, 0, 1)
			params.ToAt = &t
		}
	}
	if in.Status != nil && *in.Status != "" {
		for _, x := range strings.Split(*in.Status, ",") {
			st := db.SessionStatus(strings.TrimSpace(x))
			if !st.Valid() {
				return nil, page.Info{}, apperr.Field("status", "Status tidak dikenal: "+x)
			}
			params.Statuses = append(params.Statuses, string(st))
		}
	}
	rows, err := s.d.Q.ListSessions(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	out := make([]View, len(rows))
	for i, r := range rows {
		out[i] = View(r)
	}
	out, info := page.Trim(out, lim, func(v View) (time.Time, uuid.UUID) { return v.Session.ScheduledStart, v.Session.ID })
	return out, info, nil
}

// PatientSessions: riwayat sesi pasien (akses pasien dicek pemanggil).
func (s *Service) PatientSessions(ctx context.Context, patientID uuid.UUID, cursor *string, limit *int) ([]View, page.Info, error) {
	p := principal.From(ctx)
	c, err := page.Decode(cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(limit)
	params := db.ListPatientSessionsParams{PatientID: patientID, BeforeAt: c.At, BeforeID: c.ID, Lim: int32(lim + 1)}
	if !p.Can(principal.SessionsReadAll) {
		params.TherapistID = &p.ID
	}
	rows, err := s.d.Q.ListPatientSessions(ctx, params)
	if err != nil {
		return nil, page.Info{}, err
	}
	out := make([]View, len(rows))
	for i, r := range rows {
		out[i] = View(r)
	}
	out, info := page.Trim(out, lim, func(v View) (time.Time, uuid.UUID) { return v.Session.ScheduledStart, v.Session.ID })
	return out, info, nil
}

// Get + cek akses: cabang pemanggil; terapis hanya sesinya sendiri (lainnya 404).
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*View, error) {
	v, err := s.d.Q.GetSessionView(ctx, id)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Sesi tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	if err := CanSee(principal.From(ctx), v.Session); err != nil {
		return nil, err
	}
	return &v, nil
}

func CanSee(p *principal.Principal, s db.Session) error {
	if !p.InBranch(s.BranchID) {
		return apperr.NotFound("Sesi tidak ditemukan.")
	}
	if p.Can(principal.SessionsReadAll) {
		return nil
	}
	if p.Can(principal.SessionsReadOwn) && s.TherapistID != nil && *s.TherapistID == p.ID {
		return nil
	}
	return apperr.NotFound("Sesi tidak ditemukan.")
}

func (s *Service) view(ctx context.Context, q *db.Queries, id uuid.UUID) (*View, error) {
	v, err := q.GetSessionView(ctx, id)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ---- buat ----

type CreateInput struct {
	ID           *uuid.UUID
	BranchID     *uuid.UUID
	AutoConfirm  bool
	PatientID    uuid.UUID
	ServiceID    uuid.UUID
	TherapistID  *uuid.UUID
	AnyTherapist bool
	RoomID       *uuid.UUID
	LocationType string
	Address      map[string]any
	AddressID    *uuid.UUID
	Start        time.Time
	WalkIn       bool
	Note         *string
	Notify       bool
}

type slotCheck struct {
	branch      db.Branch
	start, end  time.Time
	therapistID *uuid.UUID
	roomID      *uuid.UUID
	excludeID   *uuid.UUID
	skipOpening bool
}

// checkSlot: jam buka cabang, terapis (bentrok/blok/cuti), ruang (kapasitas). Dipanggil dalam transaksi
// setelah LockTherapistDay.
func (s *Service) checkSlot(ctx context.Context, q *db.Queries, c slotCheck) error {
	if !c.skipOpening && !withinOpening(c.branch.OpeningHours, c.start, c.end) {
		return ErrSlot("Di luar jam buka cabang.")
	}
	if c.therapistID != nil {
		n, err := q.TherapistConflicts(ctx, db.TherapistConflictsParams{TherapistID: *c.therapistID, StartsAt: c.start, EndsAt: c.end, ExcludeID: c.excludeID})
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrSlot("Terapis sudah ada jadwal di jam ini.")
		}
		blocked, err := q.TherapistBlocked(ctx, db.TherapistBlockedParams{TherapistID: *c.therapistID, StartsAt: c.start, EndsAt: c.end})
		if err != nil {
			return err
		}
		if blocked {
			return ErrSlot("Terapis tidak tersedia (blok jam/cuti).")
		}
	}
	if c.roomID != nil {
		room, err := q.GetRoom(ctx, *c.roomID)
		if app.IsNoRows(err) || (err == nil && (room.BranchID != c.branch.ID || !room.IsActive)) {
			return apperr.Field("room_id", "Ruang tidak ditemukan di cabang ini.")
		}
		if err != nil {
			return err
		}
		load, err := q.RoomLoad(ctx, db.RoomLoadParams{RoomID: *c.roomID, StartsAt: c.start, EndsAt: c.end, ExcludeID: c.excludeID})
		if err != nil {
			return err
		}
		if load >= room.Capacity {
			return ErrSlot("Ruang penuh di jam ini.")
		}
	}
	return nil
}

func lockKey(therapist *uuid.UUID, branch uuid.UUID, start time.Time) string {
	who := "branch:" + branch.String()
	if therapist != nil {
		who = "therapist:" + therapist.String()
	}
	return who + ":" + start.In(Jakarta).Format("2006-01-02")
}

func (s *Service) Create(ctx context.Context, in CreateInput) (*View, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) && !in.AutoConfirm {
		return nil, apperr.Forbidden("")
	}
	branchID := p.BranchID
	if in.BranchID != nil {
		branchID = *in.BranchID
	}
	if in.LocationType == "" {
		in.LocationType = "clinic"
	}
	if in.LocationType != "clinic" && in.LocationType != "home_visit" {
		return nil, apperr.Field("location_type", "Lokasi tidak dikenal.")
	}
	if in.Start.IsZero() {
		return nil, apperr.Field("start", "Pilih jam mulai.")
	}
	if in.TherapistID != nil && in.AnyTherapist {
		in.AnyTherapist = false
	}
	var id uuid.UUID
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pt, err := q.GetPatient(ctx, in.PatientID)
		if app.IsNoRows(err) || (err == nil && pt.MergedIntoID != nil) {
			return apperr.Field("patient_id", "Pasien tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if pt.IsArchived {
			return apperr.Field("patient_id", "Pasien diarsipkan. Pulihkan dulu.")
		}
		svc, err := q.GetService(ctx, in.ServiceID)
		if app.IsNoRows(err) || (err == nil && !svc.IsActive) {
			return apperr.Field("service_id", "Layanan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if ok, err := q.ServiceInBranch(ctx, db.ServiceInBranchParams{ServiceID: svc.ID, BranchID: branchID}); err != nil {
			return err
		} else if !ok {
			return apperr.Field("service_id", "Layanan tidak tersedia di cabang ini.")
		}
		branch, err := q.GetBranch(ctx, branchID)
		if err != nil {
			return err
		}
		start := in.Start.UTC().Truncate(time.Minute)
		end := start.Add(time.Duration(svc.DurationMin) * time.Minute)
		if !in.WalkIn && start.Before(s.d.Now().Add(-5*time.Minute)) {
			return apperr.Field("start", "Jam mulai sudah lewat.")
		}
		var address json.RawMessage
		var distanceKm float64
		var transportFee int64
		if in.LocationType == "home_visit" {
			if !svc.HomeVisitAllowed {
				return apperr.Field("location_type", "Layanan ini tidak tersedia untuk home visit.")
			}
			addr, err := s.resolveAddress(ctx, q, in)
			if err != nil {
				return err
			}
			if address, err = json.Marshal(addr); err != nil {
				return err
			}
			if lat, lng, ok := latLng(addr); ok {
				var inArea bool
				distanceKm, transportFee, inArea = TransportEstimate(branch, lat, lng)
				if !inArea {
					return apperr.Field("address", "Alamat di luar jangkauan home visit cabang.")
				}
			}
		}
		therapist := in.TherapistID
		if therapist != nil {
			if ok, err := q.IsBranchTherapist(ctx, db.IsBranchTherapistParams{ID: *therapist, BranchID: branchID}); err != nil {
				return err
			} else if !ok {
				return apperr.Field("therapist_id", "Terapis tidak terdaftar di cabang ini.")
			}
		}
		if err := q.LockTherapistDay(ctx, lockKey(therapist, branchID, start)); err != nil {
			return err
		}
		roomID := in.RoomID
		if in.LocationType == "clinic" && roomID == nil {
			rooms, err := q.ListRooms(ctx, branchID)
			if err != nil {
				return err
			}
			if len(rooms) > 0 {
				for _, rm := range rooms {
					load, err := q.RoomLoad(ctx, db.RoomLoadParams{RoomID: rm.ID, StartsAt: start, EndsAt: end})
					if err != nil {
						return err
					}
					if load < rm.Capacity {
						rid := rm.ID
						roomID = &rid
						break
					}
				}
				if roomID == nil {
					return ErrSlot("Ruang penuh di jam ini.")
				}
			}
		}
		check := slotCheck{branch: branch, start: start, end: end, therapistID: therapist, roomID: roomID,
			skipOpening: in.WalkIn || in.LocationType == "home_visit"}
		if in.AnyTherapist {
			// Terapis pertama yang kosong di jam ini.
			list, err := q.BranchTherapists(ctx, branchID)
			if err != nil {
				return err
			}
			for _, t := range list {
				tid := t.ID
				check.therapistID = &tid
				if err := s.checkSlot(ctx, q, check); err == nil {
					therapist = &tid
					break
				} else if !isSlotErr(err) {
					return err
				}
			}
			if therapist == nil {
				return ErrSlot("Tidak ada terapis kosong di jam ini.")
			}
		} else if err := s.checkSlot(ctx, q, check); err != nil {
			return err
		}
		snapshot, err := json.Marshal(map[string]any{"price": svc.Price, "price_per_extra_point": svc.PricePerExtraPoint,
			"injury_surcharge": svc.InjurySurcharge, "member_price": svc.MemberPrice, "duration_min": svc.DurationMin,
			"service_name": svc.Name})
		if err != nil {
			return err
		}
		status := db.SessionStatusScheduled
		var arrived *time.Time
		if in.WalkIn {
			status = db.SessionStatusArrived
			now := s.d.Now()
			arrived = &now
		}
		id = uuid.New()
		if in.ID != nil {
			id = *in.ID
		}
		var createdBy *uuid.UUID
		if p.IsStaff() {
			createdBy = &p.ID
		}
		sess, err := q.CreateSession(ctx, db.CreateSessionParams{ID: id, BranchID: branchID, PatientID: pt.ID,
			ServiceID: svc.ID, TherapistID: therapist, RoomID: roomID, LocationType: db.LocationType(in.LocationType),
			Address: address, ScheduledStart: start, ScheduledEnd: end, Status: status, IsWalkIn: in.WalkIn,
			ArrivedAt: arrived, PriceSnapshot: snapshot, CreatedBy: createdBy, StatusReason: nil})
		if err != nil {
			if isUnique(err) {
				return apperr.Conflict("conflict", "Sesi dengan id ini sudah ada.")
			}
			return err
		}
		if in.LocationType == "home_visit" {
			var km pgtype.Numeric
			_ = km.Scan(strconv.FormatFloat(math.Round(distanceKm*100)/100, 'f', 2, 64))
			if err := q.InsertHomeVisit(ctx, db.InsertHomeVisitParams{SessionID: id, DistanceKm: km, TransportFee: transportFee}); err != nil {
				return err
			}
		}
		if err := event(ctx, q, sess.ID, nil, status, in.Note); err != nil {
			return err
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "session", ObjectID: id.String(),
			PatientID: &pt.ID, BranchID: &branchID, Meta: map[string]any{"walk_in": in.WalkIn, "note": deref(in.Note)}}); err != nil {
			return err
		}
		if therapist != nil {
			when := start.In(Jakarta).Format("02/01 15:04")
			if err := notify.Staff(ctx, q, []uuid.UUID{*therapist}, notify.Message{Type: "session.created",
				Title: "Jadwal baru", Body: pt.Name + " · " + svc.Name + " · " + when,
				DeepLink: "onelotus://sessions/" + id.String(), Data: map[string]any{"session_id": id}}); err != nil {
				return err
			}
		}
		// TODO(fase 2): WA ke pasien bila notify_patient (message_outbox + worker).
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.view(ctx, s.d.Q, id)
}

func (s *Service) resolveAddress(ctx context.Context, q *db.Queries, in CreateInput) (map[string]any, error) {
	if in.AddressID != nil {
		a, err := q.GetPatientAddress(ctx, db.GetPatientAddressParams{ID: *in.AddressID, PatientID: in.PatientID})
		if app.IsNoRows(err) {
			return nil, apperr.Field("address_id", "Alamat tidak ditemukan.")
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"text": a.Address, "lat": a.Lat, "lng": a.Lng, "landmark": a.Landmark}, nil
	}
	if in.Address == nil {
		return nil, apperr.Field("address", "Isi alamat home visit.")
	}
	if t, _ := in.Address["text"].(string); strings.TrimSpace(t) == "" {
		return nil, apperr.Field("address", "Isi alamat home visit.")
	}
	return in.Address, nil
}

func latLng(m map[string]any) (float64, float64, bool) {
	lat, ok1 := m["lat"].(float64)
	lng, ok2 := m["lng"].(float64)
	return lat, lng, ok1 && ok2
}

func numeric(n pgtype.Numeric) (float64, bool) {
	if !n.Valid {
		return 0, false
	}
	f, err := n.Float64Value()
	return f.Float64, err == nil && f.Valid
}

// Haversine: jarak km dua koordinat (§8 ongkos transport).
func Haversine(lat1, lng1, lat2, lng2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat, dLng := (lat2-lat1)*rad, (lng2-lng1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

func isSlotErr(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e) && e.Code == "slot_unavailable"
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func event(ctx context.Context, q *db.Queries, id uuid.UUID, from *db.SessionStatus, to db.SessionStatus, reason *string) error {
	// Riwayat transisi cukup di audit_logs (tabel session_status_events dihapus, migrasi 011).
	meta := map[string]any{"to": to}
	if from != nil {
		meta["from"] = *from
	}
	if reason != nil {
		meta["reason"] = *reason
	}
	return app.Audit(ctx, q, app.AuditEntry{Action: "session_status", ObjectType: "session", ObjectID: id.String(), Meta: meta})
}

// ---- ubah / pindah ----

type UpdateInput struct {
	Start       *time.Time
	TherapistID **uuid.UUID // nil = tidak diubah; &nil = kosongkan
	RoomID      **uuid.UUID
	Note        *string
	Notify      bool
}

// Update memindah jam/terapis/ruang selama sesi belum arrived (§7.1: update langsung, jejak di events).
func (s *Service) Update(ctx context.Context, id uuid.UUID, in UpdateInput, ifMatch *int) (*View, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return nil, apperr.Forbidden("")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		return s.move(ctx, q, id, in, ifMatch)
	})
	if err != nil {
		return nil, err
	}
	return s.view(ctx, s.d.Q, id)
}

func (s *Service) move(ctx context.Context, q *db.Queries, id uuid.UUID, in UpdateInput, ifMatch *int) error {
	p := principal.From(ctx)
	cur, err := q.GetSessionForUpdate(ctx, id)
	if app.IsNoRows(err) || (err == nil && !p.InBranch(cur.BranchID)) {
		return apperr.NotFound("Sesi tidak ditemukan.")
	}
	if err != nil {
		return err
	}
	if ifMatch != nil && int32(*ifMatch) != cur.Version {
		return apperr.Conflict("edit_conflict", "Sesi sudah diubah orang lain. Muat ulang dulu.").
			WithDetails(map[string]any{"server_version": cur.Version})
	}
	if cur.Status != db.SessionStatusScheduled && cur.Status != db.SessionStatusPendingConfirmation {
		return errTransition("Sesi yang sudah berjalan/selesai tidak bisa dipindah.")
	}
	therapist, room := cur.TherapistID, cur.RoomID
	if in.TherapistID != nil {
		therapist = *in.TherapistID
	}
	if in.RoomID != nil {
		room = *in.RoomID
	}
	start := cur.ScheduledStart
	if in.Start != nil {
		start = in.Start.UTC().Truncate(time.Minute)
		if start.Before(s.d.Now().Add(-5 * time.Minute)) {
			return apperr.Field("start", "Jam mulai sudah lewat.")
		}
	}
	end := start.Add(cur.ScheduledEnd.Sub(cur.ScheduledStart))
	if therapist != nil && (cur.TherapistID == nil || *therapist != *cur.TherapistID) {
		if ok, err := q.IsBranchTherapist(ctx, db.IsBranchTherapistParams{ID: *therapist, BranchID: cur.BranchID}); err != nil {
			return err
		} else if !ok {
			return apperr.Field("therapist_id", "Terapis tidak terdaftar di cabang ini.")
		}
	}
	branch, err := q.GetBranch(ctx, cur.BranchID)
	if err != nil {
		return err
	}
	if err := q.LockTherapistDay(ctx, lockKey(therapist, cur.BranchID, start)); err != nil {
		return err
	}
	if err := s.checkSlot(ctx, q, slotCheck{branch: branch, start: start, end: end, therapistID: therapist, roomID: room,
		excludeID: &cur.ID, skipOpening: cur.IsWalkIn || cur.LocationType == db.LocationTypeHomeVisit}); err != nil {
		return err
	}
	if _, err := q.RescheduleSession(ctx, db.RescheduleSessionParams{ID: id, TherapistID: therapist, RoomID: room,
		ScheduledStart: start, ScheduledEnd: end}); err != nil {
		return err
	}
	reason := "Dipindah"
	if in.Note != nil && strings.TrimSpace(*in.Note) != "" {
		reason = "Dipindah: " + strings.TrimSpace(*in.Note)
	}
	if err := event(ctx, q, id, &cur.Status, cur.Status, &reason); err != nil {
		return err
	}
	if err := app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "session", ObjectID: id.String(),
		PatientID: &cur.PatientID, BranchID: &cur.BranchID, Meta: map[string]any{
			"from": map[string]any{"start": cur.ScheduledStart, "therapist_id": cur.TherapistID, "room_id": cur.RoomID},
			"to":   map[string]any{"start": start, "therapist_id": therapist, "room_id": room}}}); err != nil {
		return err
	}
	var notifyIDs []uuid.UUID
	for _, t := range []*uuid.UUID{cur.TherapistID, therapist} {
		if t != nil {
			notifyIDs = append(notifyIDs, *t)
		}
	}
	return notify.Staff(ctx, q, notifyIDs, notify.Message{Type: "session.changed", Title: "Jadwal berubah",
		Body:     "Jadwal " + start.In(Jakarta).Format("02/01 15:04") + " diperbarui.",
		DeepLink: "onelotus://sessions/" + id.String(), Data: map[string]any{"session_id": id}})
}

type BulkItem struct {
	SessionID   uuid.UUID
	Start       *time.Time
	TherapistID *uuid.UUID
}

// BulkReassign (KS-08): pindah banyak sesi sekaligus (semua atau tidak sama sekali).
func (s *Service) BulkReassign(ctx context.Context, items []BulkItem, previewOnly bool) ([]View, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return nil, apperr.Forbidden("")
	}
	if len(items) == 0 || len(items) > 100 {
		return nil, apperr.Field("items", "Pilih 1–100 sesi.")
	}
	out := make([]View, 0, len(items))
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		for i, it := range items {
			in := UpdateInput{Start: it.Start}
			if it.TherapistID != nil {
				t := it.TherapistID
				in.TherapistID = &t
			}
			if err := s.move(ctx, q, it.SessionID, in, nil); err != nil {
				var e *apperr.Error
				if errors.As(err, &e) {
					return e.WithDetails(map[string]any{"index": i, "session_id": it.SessionID})
				}
				return err
			}
		}
		for _, it := range items {
			v, err := s.view(ctx, q, it.SessionID)
			if err != nil {
				return err
			}
			out = append(out, *v)
		}
		if previewOnly {
			return errPreview // hasil dihitung lalu dibatalkan
		}
		return nil
	})
	if err != nil && !errors.Is(err, errPreview) {
		return nil, err
	}
	return out, nil
}

var errPreview = errors.New("preview: rollback")

// ---- transisi status (§7.1) ----

type TransitionInput struct {
	Action string
	Reason *string
	At     *time.Time
}

func (s *Service) Transition(ctx context.Context, id uuid.UUID, in TransitionInput) (*View, error) {
	p := principal.From(ctx)
	reason := strings.TrimSpace(deref(in.Reason))
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetSessionForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if err := CanSee(p, cur); err != nil {
			return err
		}
		own := cur.TherapistID != nil && *cur.TherapistID == p.ID
		var to db.SessionStatus
		from := cur.Status
		allowed := func(st ...db.SessionStatus) bool {
			for _, x := range st {
				if from == x {
					return true
				}
			}
			return false
		}
		switch in.Action {
		case "confirm":
			if !p.Can(principal.SessionsWrite) {
				return apperr.Forbidden("")
			}
			if !allowed(db.SessionStatusPendingConfirmation) {
				return errTransition("Sesi ini tidak menunggu konfirmasi.")
			}
			to = db.SessionStatusScheduled
		case "arrive":
			if !p.Can(principal.TransitionArrive) {
				return apperr.Forbidden("")
			}
			if !allowed(db.SessionStatusScheduled) {
				return errTransition("Pasien hanya bisa ditandai datang dari status terjadwal.")
			}
			ok, err := q.PatientComplete(ctx, cur.PatientID)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Conflict("invalid_transition", "Lengkapi data pasien (HP & tanggal lahir) dulu.").
					WithDetails(map[string]any{"reason": "patient_incomplete", "patient_id": cur.PatientID})
			}
			to = db.SessionStatusArrived
		case "start":
			if !p.Can(principal.TransitionStartFinish) || !own {
				return apperr.Forbidden("Hanya terapis sesi ini yang bisa memulai.")
			}
			switch {
			case allowed(db.SessionStatusArrived):
			case allowed(db.SessionStatusScheduled) && cur.LocationType == db.LocationTypeHomeVisit:
				hv, err := q.GetHomeVisit(ctx, cur.ID)
				if err != nil && !app.IsNoRows(err) {
					return err
				}
				if err != nil || hv.CheckinAt == nil {
					return errTransition("Check-in di lokasi pasien dulu.")
				}
			default:
				return errTransition("Sesi belum bisa dimulai (pasien belum datang).")
			}
			to = db.SessionStatusInProgress
		case "complete":
			if !p.Can(principal.TransitionStartFinish) || !own {
				return apperr.Forbidden("Hanya terapis sesi ini yang bisa menyelesaikan.")
			}
			if !allowed(db.SessionStatusInProgress) {
				return errTransition("Sesi belum dimulai.")
			}
			if err := requireCompleteRecord(ctx, q, cur.ID); err != nil {
				return err
			}
			to = db.SessionStatusCompleted
		case "no_show":
			if !p.Can(principal.TransitionNoShow) || (!p.Can(principal.SessionsReadAll) && !own) {
				return apperr.Forbidden("")
			}
			if !allowed(db.SessionStatusScheduled, db.SessionStatusArrived) {
				return errTransition("Status sesi tidak bisa diubah ke tidak datang.")
			}
			if reason == "" {
				return apperr.Field("reason", "Tulis alasannya.")
			}
			to = db.SessionStatusNoShow
		case "cancel":
			if !p.Can(principal.TransitionCancel) {
				return apperr.Forbidden("")
			}
			if !allowed(db.SessionStatusPendingConfirmation, db.SessionStatusScheduled, db.SessionStatusArrived) {
				return errTransition("Sesi ini tidak bisa dibatalkan.")
			}
			if reason == "" {
				return apperr.Field("reason", "Tulis alasan pembatalan.")
			}
			to = db.SessionStatusCancelled
		default:
			return apperr.Field("action", "Aksi tidak dikenal.")
		}
		// Jam server untuk urutan; jam klien (offline) hanya dicatat (§9.5).
		at := s.d.Now()
		var reasonPtr *string
		if reason != "" {
			reasonPtr = &reason
		}
		if _, err := q.SetSessionStatus(ctx, db.SetSessionStatusParams{ID: id, Status: to, Reason: reasonPtr, At: &at}); err != nil {
			if isUnique(err) {
				return apperr.Conflict("invalid_transition", "Masih ada sesi lain yang sedang berjalan. Selesaikan dulu.")
			}
			return err
		}
		if err := event(ctx, q, id, &from, to, reasonPtr); err != nil {
			return err
		}
		meta := map[string]any{"from": from, "to": to, "reason": reason}
		if in.At != nil {
			meta["client_at"] = in.At
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "transition", ObjectType: "session", ObjectID: id.String(),
			PatientID: &cur.PatientID, BranchID: &cur.BranchID, Meta: meta}); err != nil {
			return err
		}
		return s.afterTransition(ctx, q, cur, to)
	})
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, s.d.Q, id)
	if err == nil {
		s.publish(v.Session.BranchID, id, v.Session.Status)
	}
	return v, err
}

// requireCompleteRecord: keluhan, ≥1 area, nyeri sebelum & sesudah, ≥1 treatment (§7.1 complete).
func requireCompleteRecord(ctx context.Context, q *db.Queries, id uuid.UUID) error {
	r, err := q.GetRecordBrief(ctx, id)
	missing := []string{}
	if app.IsNoRows(err) || (err == nil && r.DeletedAt != nil) {
		missing = append(missing, "record")
	} else if err != nil {
		return err
	} else {
		if strings.TrimSpace(r.Complaint) == "" {
			missing = append(missing, "complaint")
		}
		if r.AreaCount == 0 {
			missing = append(missing, "body_areas")
		}
		if r.PainBefore == nil {
			missing = append(missing, "pain_before")
		}
		if r.PainAfter == nil {
			missing = append(missing, "pain_after")
		}
		if r.TreatmentCount == 0 {
			missing = append(missing, "treatments")
		}
	}
	if len(missing) > 0 {
		return apperr.Conflict("invalid_transition", "Lengkapi rekam sesi dulu.").WithDetails(map[string]any{"missing": missing})
	}
	return nil
}

func (s *Service) afterTransition(ctx context.Context, q *db.Queries, cur db.Session, to db.SessionStatus) error {
	link := "onelotus://sessions/" + cur.ID.String()
	switch to {
	case db.SessionStatusArrived:
		if cur.TherapistID != nil {
			name, _ := patientName(ctx, q, cur.PatientID)
			return notify.Staff(ctx, q, []uuid.UUID{*cur.TherapistID}, notify.Message{Type: "session.patient_arrived",
				Title: "Pasien sudah datang", Body: name + " sudah di klinik.", DeepLink: link,
				Data: map[string]any{"session_id": cur.ID}})
		}
	case db.SessionStatusCompleted:
		if err := s.draftInvoice(ctx, q, cur); err != nil {
			return err
		}
		if s.OnCompleted != nil {
			done := cur
			done.Status = db.SessionStatusCompleted
			if err := s.OnCompleted(ctx, q, done); err != nil {
				return err
			}
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &cur.BranchID})
		if err != nil {
			return err
		}
		name, _ := patientName(ctx, q, cur.PatientID)
		return notify.Staff(ctx, q, cashiers, notify.Message{Type: "session.ready_to_bill", Title: "Sesi siap ditagih",
			Body: name + " selesai sesi.", DeepLink: link, Data: map[string]any{"session_id": cur.ID}})
	case db.SessionStatusCancelled:
		// Tagihan sesi / DP yang belum dibayar ikut batal (sebelumnya menggantung "belum bayar" selamanya).
		if err := app.VoidOpenInvoices(ctx, q, &cur.ID, cur.BookingID, &cur.PatientID, cur.BranchID,
			"Jadwal dibatalkan"); err != nil {
			return err
		}
		// TODO(fase 2): WA pembatalan ke pasien (message_outbox).
		if cur.TherapistID != nil {
			return notify.Staff(ctx, q, []uuid.UUID{*cur.TherapistID}, notify.Message{Type: "session.cancelled",
				Title: "Jadwal dibatalkan", Body: "Jadwal " + cur.ScheduledStart.In(Jakarta).Format("02/01 15:04") + " dibatalkan.",
				DeepLink: link, Data: map[string]any{"session_id": cur.ID}})
		}
	}
	return nil
}

func patientName(ctx context.Context, q *db.Queries, id uuid.UUID) (string, error) {
	pt, err := q.GetPatient(ctx, id)
	return pt.Name, err
}

type snapshot struct {
	Price              int64  `json:"price"`
	PricePerExtraPoint int64  `json:"price_per_extra_point"`
	InjurySurcharge    int64  `json:"injury_surcharge"`
	ServiceName        string `json:"service_name"`
}

// draftInvoice: tagihan Draft dari harga snapshot + titik tambahan + tambahan cedera + transport (§7.1).
// Harga member & potongan lain dihitung saat tagihan diterbitkan (fase 2).
func (s *Service) draftInvoice(ctx context.Context, q *db.Queries, cur db.Session) error {
	var snap snapshot
	_ = json.Unmarshal(cur.PriceSnapshot, &snap)
	if snap.ServiceName == "" {
		snap.ServiceName = "Layanan"
	}
	rec, err := q.GetRecordBrief(ctx, cur.ID)
	if err != nil {
		return err
	}
	type item struct {
		kind        db.ItemKind
		desc        string
		qty         int32
		unit        int64
		withService bool
	}
	items := []item{{db.ItemKindService, snap.ServiceName, 1, snap.Price, true}}
	if rec.ExtraPoints > 0 && snap.PricePerExtraPoint > 0 {
		items = append(items, item{db.ItemKindExtraPoint, "Titik tambahan", int32(rec.ExtraPoints), snap.PricePerExtraPoint, true})
	}
	if rec.InjurySurcharge && snap.InjurySurcharge > 0 {
		items = append(items, item{db.ItemKindInjurySurcharge, "Tambahan cedera", 1, snap.InjurySurcharge, true})
	}
	if cur.LocationType == db.LocationTypeHomeVisit {
		hv, err := q.GetHomeVisit(ctx, cur.ID)
		if err != nil && !app.IsNoRows(err) {
			return err
		}
		if err == nil && hv.TransportFee > 0 && !hv.CancelledOnSite {
			items = append(items, item{db.ItemKindTransport, "Transport home visit", 1, hv.TransportFee, false})
		}
	}
	var total int64
	for _, it := range items {
		total += int64(it.qty) * it.unit
	}
	invID, err := q.CreateDraftInvoice(ctx, db.CreateDraftInvoiceParams{BranchID: cur.BranchID, PatientID: cur.PatientID,
		SessionID: &cur.ID, Subtotal: total})
	if app.IsNoRows(err) {
		return nil // sudah ada (sinkron ulang)
	}
	if err != nil {
		return err
	}
	for i, it := range items {
		var svc *uuid.UUID
		if it.withService {
			svc = &cur.ServiceID
		}
		if err := q.InsertInvoiceItem(ctx, db.InsertInvoiceItemParams{InvoiceID: invID, Kind: it.kind, ServiceID: svc,
			Description: it.desc, Qty: it.qty, UnitPrice: it.unit, Amount: int64(it.qty) * it.unit, SortOrder: int32(i)}); err != nil {
			return err
		}
	}
	return nil
}

// ---- permintaan pindah jadwal (terapis, TR-01) ----

func (s *Service) RequestReschedule(ctx context.Context, id uuid.UUID, reason string, proposed *time.Time) (db.RescheduleRequest, error) {
	p := principal.From(ctx)
	var out db.RescheduleRequest
	reason = strings.TrimSpace(reason)
	if !p.Can(principal.SessionsRequestMove) {
		return out, apperr.Forbidden("")
	}
	if reason == "" {
		return out, apperr.Field("reason", "Tulis alasannya.")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := q.GetSessionForUpdate(ctx, id)
		if app.IsNoRows(err) || (err == nil && (cur.TherapistID == nil || *cur.TherapistID != p.ID)) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if cur.Status != db.SessionStatusScheduled && cur.Status != db.SessionStatusPendingConfirmation {
			return errTransition("Sesi ini tidak bisa dipindah lagi.")
		}
		if out, err = q.CreateRescheduleRequest(ctx, db.CreateRescheduleRequestParams{SessionID: id, RequestedBy: p.ID,
			Reason: reason, ProposedStart: proposed}); err != nil {
			return err
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &cur.BranchID})
		if err != nil {
			return err
		}
		if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "session.changed", Title: "Terapis minta pindah jadwal",
			Body: reason, DeepLink: "onelotus://sessions/" + id.String(), Data: map[string]any{"session_id": id, "request_id": out.ID}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "request_reschedule", ObjectType: "session", ObjectID: id.String(),
			PatientID: &cur.PatientID, BranchID: &cur.BranchID, Meta: map[string]any{"reason": reason}})
	})
	return out, err
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
