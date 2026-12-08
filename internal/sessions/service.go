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

// View: baris sesi + data tampilan (pasien, layanan, terapis, ruang, tagihan).
type View = db.GetSessionViewRow

func ErrSlot(msg string) error {
	if msg == "" {
		msg = "Jam ini sudah terisi. Pilih jam lain."
	}
	return apperr.Conflict("slot_unavailable", msg)
}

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
	// AllowPast: boleh menjadwalkan di jam yang sudah lewat (persetujuan web booking yang terlambat).
	// Beda dengan WalkIn: status tetap "terjadwal", jam buka tetap dicek.
	AllowPast bool
	Note      *string
	Notify    bool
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
		if !in.WalkIn && !in.AllowPast && start.Before(s.d.Now().Add(-5*time.Minute)) {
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

// ---- transisi status (§7.1) ----

type snapshot struct {
	Price              int64  `json:"price"`
	PricePerExtraPoint int64  `json:"price_per_extra_point"`
	InjurySurcharge    int64  `json:"injury_surcharge"`
	ServiceName        string `json:"service_name"`
}

// ---- permintaan pindah jadwal (terapis, TR-01) ----

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
