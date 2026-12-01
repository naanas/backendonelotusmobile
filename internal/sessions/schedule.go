package sessions

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

var dayKeys = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// Opening: jam buka cabang pada tanggal (WIB) dari branches.opening_hours {"mon":[["08:00","20:00"]],…}.
func Opening(raw json.RawMessage, day time.Time) [][2]time.Time {
	var m map[string][][]string
	_ = json.Unmarshal(raw, &m)
	d := DayStart(day)
	var out [][2]time.Time
	for _, r := range m[dayKeys[d.Weekday()]] {
		if len(r) != 2 {
			continue
		}
		a, err1 := time.Parse("15:04", r[0])
		b, err2 := time.Parse("15:04", r[1])
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, [2]time.Time{
			d.Add(time.Duration(a.Hour())*time.Hour + time.Duration(a.Minute())*time.Minute),
			d.Add(time.Duration(b.Hour())*time.Hour + time.Duration(b.Minute())*time.Minute)})
	}
	return out
}

func withinOpening(raw json.RawMessage, start, end time.Time) bool {
	for _, r := range Opening(raw, start.In(Jakarta)) {
		if !start.Before(r[0]) && !end.After(r[1]) {
			return true
		}
	}
	return false
}

type span struct{ a, b time.Time }

func overlaps(list []span, a, b time.Time) bool {
	for _, x := range list {
		if x.a.Before(b) && x.b.After(a) {
			return true
		}
	}
	return false
}

type SlotInput struct {
	BranchID     *uuid.UUID
	ServiceID    uuid.UUID
	Date         time.Time
	TherapistID  *uuid.UUID
	LocationType string
}

type Slot struct {
	Start, End   time.Time
	Available    bool
	TherapistIDs []uuid.UUID
	RoomID       *uuid.UUID
}

// Slots (§8): jam buka ∩ durasi layanan ∩ terapis kosong (tanpa sesi bentrok, blok, cuti) ∩ ruang. Langkah 15 menit.
func (s *Service) Slots(ctx context.Context, in SlotInput) ([]Slot, error) {
	p := principal.From(ctx)
	branchID, err := s.branch(p, in.BranchID)
	if err != nil {
		return nil, err
	}
	day := DayStart(in.Date)
	from, to := day, day.AddDate(0, 0, 1)
	// Semua data jadwal dimuat sekaligus (satu kali bolak-balik ke database); urutan pengecekan error tetap.
	var (
		svc                                          db.Service
		branch                                       db.Branch
		therapists                                   []db.BranchTherapistsRow
		sess                                         []db.BusySessionsRow
		blocks                                       []db.BusyBlocksRow
		leaves                                       []db.BusyLeavesRow
		rooms                                        []db.Room
		svcErr, brErr, thErr, sessErr, blkErr, lvErr error
		roomErr                                      error
	)
	calls := []db.Call{
		func(q *db.Queries) { svc, svcErr = q.GetService(ctx, in.ServiceID) },
		func(q *db.Queries) { branch, brErr = q.GetBranch(ctx, branchID) },
		func(q *db.Queries) { therapists, thErr = q.BranchTherapists(ctx, branchID) },
		func(q *db.Queries) {
			sess, sessErr = q.BusySessions(ctx, db.BusySessionsParams{BranchID: branchID, StartsAt: from, EndsAt: to})
		},
		func(q *db.Queries) {
			blocks, blkErr = q.BusyBlocks(ctx, db.BusyBlocksParams{BranchID: branchID, StartsAt: from, EndsAt: to})
		},
		func(q *db.Queries) {
			leaves, lvErr = q.BusyLeaves(ctx, db.BusyLeavesParams{StartsAt: from, EndsAt: to})
		},
	}
	if in.LocationType != "home_visit" {
		calls = append(calls, func(q *db.Queries) { rooms, roomErr = q.ListRooms(ctx, branchID) })
	}
	if err := s.d.Q.Pipeline(ctx, calls...); err != nil {
		return nil, err
	}
	if app.IsNoRows(svcErr) || (svcErr == nil && !svc.IsActive) {
		return nil, apperr.Field("service_id", "Layanan tidak ditemukan.")
	}
	if svcErr != nil {
		return nil, svcErr
	}
	if in.LocationType == "home_visit" && !svc.HomeVisitAllowed {
		return nil, apperr.Field("location_type", "Layanan ini tidak tersedia untuk home visit.")
	}
	if brErr != nil {
		return nil, brErr
	}
	if thErr != nil {
		return nil, thErr
	}
	if in.TherapistID != nil {
		var keep []db.BranchTherapistsRow
		for _, t := range therapists {
			if t.ID == *in.TherapistID {
				keep = append(keep, t)
			}
		}
		therapists = keep
	}
	busy := map[uuid.UUID][]span{}
	roomBusy := map[uuid.UUID][]span{}
	if sessErr != nil {
		return nil, sessErr
	}
	for _, x := range sess {
		if x.TherapistID != nil {
			busy[*x.TherapistID] = append(busy[*x.TherapistID], span{x.ScheduledStart, x.ScheduledEnd})
		}
		if x.RoomID != nil {
			roomBusy[*x.RoomID] = append(roomBusy[*x.RoomID], span{x.ScheduledStart, x.ScheduledEnd})
		}
	}
	if blkErr != nil {
		return nil, blkErr
	}
	for _, b := range blocks {
		busy[b.StaffID] = append(busy[b.StaffID], span{b.StartsAt, b.EndsAt})
	}
	if lvErr != nil {
		return nil, lvErr
	}
	for _, l := range leaves {
		busy[l.StaffID] = append(busy[l.StaffID], span{l.StartsAt, l.EndsAt})
	}
	if roomErr != nil {
		return nil, roomErr
	}
	dur := time.Duration(svc.DurationMin) * time.Minute
	now := s.d.Now()
	out := []Slot{}
	for _, r := range Opening(branch.OpeningHours, day) {
		for start := r[0]; !start.Add(dur).After(r[1]); start = start.Add(slotStep) {
			end := start.Add(dur)
			sl := Slot{Start: start.UTC(), End: end.UTC(), TherapistIDs: []uuid.UUID{}}
			for _, t := range therapists {
				if !overlaps(busy[t.ID], start, end) {
					sl.TherapistIDs = append(sl.TherapistIDs, t.ID)
				}
			}
			roomOK := len(rooms) == 0
			for _, rm := range rooms {
				n := 0
				for _, x := range roomBusy[rm.ID] {
					if x.a.Before(end) && x.b.After(start) {
						n++
					}
				}
				if int32(n) < rm.Capacity {
					id := rm.ID
					sl.RoomID, roomOK = &id, true
					break
				}
			}
			sl.Available = len(sl.TherapistIDs) > 0 && roomOK && start.After(now)
			out = append(out, sl)
		}
	}
	return out, nil
}

// ---- minggu terapis (TR-02) ----

type Day struct {
	Date     time.Time
	Opening  [][]string
	Sessions []View
	Blocks   []db.AvailabilityBlock
	Leave    *db.LeaveRequest
}

// ---- blok jam & cuti (terapis) ----

type Leave struct {
	db.LeaveRequest
	AffectedSessions int
}
