package sessions

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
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

// OpeningStrings: bentuk tampilan [["08:00","20:00"]] untuk WeekSchedule.
func OpeningStrings(raw json.RawMessage, day time.Time) [][]string {
	out := [][]string{}
	for _, r := range Opening(raw, day) {
		out = append(out, []string{r[0].In(Jakarta).Format("15:04"), r[1].In(Jakarta).Format("15:04")})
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
	q := s.d.Q
	svc, err := q.GetService(ctx, in.ServiceID)
	if app.IsNoRows(err) || (err == nil && !svc.IsActive) {
		return nil, apperr.Field("service_id", "Layanan tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	if in.LocationType == "home_visit" && !svc.HomeVisitAllowed {
		return nil, apperr.Field("location_type", "Layanan ini tidak tersedia untuk home visit.")
	}
	branch, err := q.GetBranch(ctx, branchID)
	if err != nil {
		return nil, err
	}
	day := DayStart(in.Date)
	from, to := day, day.AddDate(0, 0, 1)
	therapists, err := q.BranchTherapists(ctx, branchID)
	if err != nil {
		return nil, err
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
	sess, err := q.BusySessions(ctx, db.BusySessionsParams{BranchID: branchID, StartsAt: from, EndsAt: to})
	if err != nil {
		return nil, err
	}
	for _, x := range sess {
		if x.TherapistID != nil {
			busy[*x.TherapistID] = append(busy[*x.TherapistID], span{x.ScheduledStart, x.ScheduledEnd})
		}
		if x.RoomID != nil {
			roomBusy[*x.RoomID] = append(roomBusy[*x.RoomID], span{x.ScheduledStart, x.ScheduledEnd})
		}
	}
	blocks, err := q.BusyBlocks(ctx, db.BusyBlocksParams{BranchID: branchID, StartsAt: from, EndsAt: to})
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		busy[b.StaffID] = append(busy[b.StaffID], span{b.StartsAt, b.EndsAt})
	}
	leaves, err := q.BusyLeaves(ctx, db.BusyLeavesParams{StartsAt: from, EndsAt: to})
	if err != nil {
		return nil, err
	}
	for _, l := range leaves {
		busy[l.StaffID] = append(busy[l.StaffID], span{l.StartsAt, l.EndsAt})
	}
	var rooms []db.Room
	if in.LocationType != "home_visit" {
		if rooms, err = q.ListRooms(ctx, branchID); err != nil {
			return nil, err
		}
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

func (s *Service) TherapistWeek(ctx context.Context, therapistID uuid.UUID, weekStart time.Time) ([]Day, error) {
	p := principal.From(ctx)
	if therapistID != p.ID && !p.Can(principal.SessionsReadAll) {
		return nil, apperr.Forbidden("")
	}
	q := s.d.Q
	branch, err := q.GetBranch(ctx, p.BranchID)
	if err != nil {
		return nil, err
	}
	from := DayStart(weekStart)
	to := from.AddDate(0, 0, 7)
	rows, err := q.ListSessions(ctx, db.ListSessionsParams{TherapistID: &therapistID, FromAt: &from, ToAt: &to, Lim: 500,
		Statuses: []string{"pending_confirmation", "scheduled", "arrived", "in_progress", "completed"}})
	if err != nil {
		return nil, err
	}
	blocks, err := q.ListStaffBlocks(ctx, db.ListStaffBlocksParams{StaffID: therapistID, StartsAt: from, EndsAt: to})
	if err != nil {
		return nil, err
	}
	leaves, err := q.ListStaffLeaves(ctx, db.ListStaffLeavesParams{StaffID: therapistID, StartsAt: from, EndsAt: to})
	if err != nil {
		return nil, err
	}
	days := make([]Day, 7)
	for i := range days {
		d := from.AddDate(0, 0, i)
		e := d.AddDate(0, 0, 1)
		days[i] = Day{Date: d, Opening: OpeningStrings(branch.OpeningHours, d), Sessions: []View{}, Blocks: []db.AvailabilityBlock{}}
		for _, r := range rows {
			if !r.Session.ScheduledStart.Before(d) && r.Session.ScheduledStart.Before(e) {
				days[i].Sessions = append(days[i].Sessions, View(r))
			}
		}
		for _, b := range blocks {
			if b.StartsAt.Before(e) && b.EndsAt.After(d) {
				days[i].Blocks = append(days[i].Blocks, b)
			}
		}
		for _, l := range leaves {
			if l.StartsAt.Before(e) && l.EndsAt.After(d) {
				lv := l
				days[i].Leave = &lv
				break
			}
		}
	}
	return days, nil
}

// ---- blok jam & cuti (terapis) ----

type BlockInput struct {
	ID               *uuid.UUID
	StartsAt, EndsAt time.Time
	Rrule, Reason    *string
}

func (s *Service) CreateBlock(ctx context.Context, in BlockInput) (db.AvailabilityBlock, error) {
	p := principal.From(ctx)
	var out db.AvailabilityBlock
	if !p.Can(principal.ScheduleOwn) {
		return out, apperr.Forbidden("")
	}
	if !in.EndsAt.After(in.StartsAt) {
		return out, apperr.Field("ends_at", "Jam selesai harus setelah jam mulai.")
	}
	if in.EndsAt.Sub(in.StartsAt) > 31*24*time.Hour {
		return out, apperr.Field("ends_at", "Blok maksimal 31 hari. Untuk libur panjang ajukan cuti.")
	}
	if in.Rrule != nil && !strings.HasPrefix(strings.ToUpper(*in.Rrule), "FREQ=") {
		return out, apperr.Field("rrule", "Format pengulangan tidak dikenal.")
	}
	n, err := s.d.Q.CountTherapistSessions(ctx, db.CountTherapistSessionsParams{TherapistID: &p.ID, StartsAt: in.StartsAt, EndsAt: in.EndsAt})
	if err != nil {
		return out, err
	}
	if n > 0 {
		return out, ErrSlot("Sudah ada sesi di jam ini. Minta kasir memindah sesinya dulu.")
	}
	id := uuid.New()
	if in.ID != nil {
		id = *in.ID
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		out, err = q.CreateBlock(ctx, db.CreateBlockParams{ID: id, StaffID: p.ID, BranchID: p.BranchID, StartsAt: in.StartsAt,
			EndsAt: in.EndsAt, Rrule: in.Rrule, Reason: in.Reason})
		if err != nil {
			if isUnique(err) {
				return apperr.Conflict("conflict", "Blok dengan id ini sudah ada.")
			}
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "availability_block", ObjectID: id.String(), BranchID: &p.BranchID})
	})
	return out, err
}

func (s *Service) DeleteBlock(ctx context.Context, id uuid.UUID) error {
	p := principal.From(ctx)
	b, err := s.d.Q.GetBlock(ctx, id)
	if app.IsNoRows(err) || (err == nil && b.StaffID != p.ID) {
		return apperr.NotFound("Blok jam tidak ditemukan.")
	}
	if err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.DeleteBlock(ctx, id); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "delete", ObjectType: "availability_block", ObjectID: id.String(), BranchID: &b.BranchID})
	})
}

type LeaveInput struct {
	StartsAt, EndsAt time.Time
	AllDay           bool
	ReasonCode       string
	Note             *string
}

type Leave struct {
	db.LeaveRequest
	AffectedSessions int
}

// CreateLeave: cuti → approval owner (approval.new). Sesi terdampak ditandai saat disetujui (approvals).
func (s *Service) CreateLeave(ctx context.Context, in LeaveInput) (*Leave, error) {
	p := principal.From(ctx)
	if !p.Can(principal.ScheduleOwn) {
		return nil, apperr.Forbidden("")
	}
	in.ReasonCode = strings.TrimSpace(in.ReasonCode)
	f := map[string]string{}
	if in.ReasonCode == "" {
		f["reason_code"] = "Pilih alasan cuti."
	}
	if in.AllDay {
		in.StartsAt = DayStart(in.StartsAt.In(Jakarta))
		in.EndsAt = DayStart(in.EndsAt.In(Jakarta))
		if !in.EndsAt.After(in.StartsAt) {
			in.EndsAt = in.EndsAt.AddDate(0, 0, 1) // ends_at = hari terakhir cuti (inklusif)
		}
	}
	if !in.EndsAt.After(in.StartsAt) {
		f["ends_at"] = "Tanggal selesai harus setelah tanggal mulai."
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	var out Leave
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		lv, err := q.CreateLeave(ctx, db.CreateLeaveParams{StaffID: p.ID, StartsAt: in.StartsAt, EndsAt: in.EndsAt,
			AllDay: in.AllDay, ReasonCode: in.ReasonCode, Note: in.Note})
		if err != nil {
			return err
		}
		n, err := q.CountTherapistSessions(ctx, db.CountTherapistSessionsParams{TherapistID: &p.ID, StartsAt: in.StartsAt, EndsAt: in.EndsAt})
		if err != nil {
			return err
		}
		name, err := q.StaffName(ctx, p.ID)
		if err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{"staff_name": name, "starts_at": in.StartsAt, "ends_at": in.EndsAt,
			"all_day": in.AllDay, "reason_code": in.ReasonCode, "note": in.Note, "affected_sessions": n})
		apID, err := q.CreateApproval(ctx, db.CreateApprovalParams{Type: db.ApprovalTypeLeave, BranchID: &p.BranchID,
			SubjectType: "leave_request", SubjectID: lv.ID, Payload: payload, RequestedBy: &p.ID})
		if err != nil {
			return err
		}
		if err := q.SetLeaveApproval(ctx, db.SetLeaveApprovalParams{ID: lv.ID, ApprovalID: &apID}); err != nil {
			return err
		}
		lv.ApprovalID = &apID
		owners, err := notify.Owners(ctx, q, &p.BranchID)
		if err != nil {
			return err
		}
		if err := notify.Staff(ctx, q, owners, notify.Message{Type: "approval.new", Title: "Pengajuan cuti",
			Body:     name + " mengajukan cuti " + in.StartsAt.In(Jakarta).Format("02/01") + "–" + in.EndsAt.Add(-time.Second).In(Jakarta).Format("02/01") + ".",
			DeepLink: "onelotus://approvals/" + apID.String(), Data: map[string]any{"approval_id": apID}}); err != nil {
			return err
		}
		out = Leave{LeaveRequest: lv, AffectedSessions: int(n)}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "leave_request", ObjectID: lv.ID.String(), BranchID: &p.BranchID})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) CancelLeave(ctx context.Context, id uuid.UUID) (*Leave, error) {
	p := principal.From(ctx)
	var out Leave
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		lv, err := q.GetLeave(ctx, id)
		if app.IsNoRows(err) || (err == nil && lv.StaffID != p.ID) {
			return apperr.NotFound("Cuti tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if lv.Status != db.LeaveStatusPending && lv.Status != db.LeaveStatusApproved {
			return errTransition("Cuti ini sudah tidak aktif.")
		}
		if lv.Status == db.LeaveStatusApproved && !lv.StartsAt.After(s.d.Now()) {
			return errTransition("Cuti yang sudah berjalan tidak bisa dibatalkan.")
		}
		if lv, err = q.SetLeaveStatus(ctx, db.SetLeaveStatusParams{ID: id, Status: db.LeaveStatusCancelled}); err != nil {
			return err
		}
		if lv.ApprovalID != nil {
			if err := q.CancelPendingApproval(ctx, *lv.ApprovalID); err != nil {
				return err
			}
		}
		out = Leave{LeaveRequest: lv}
		return app.Audit(ctx, q, app.AuditEntry{Action: "cancel", ObjectType: "leave_request", ObjectID: id.String(), BranchID: &p.BranchID})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SortViews: urut waktu mulai (dipakai pencarian).
func SortViews(v []View) {
	sort.Slice(v, func(i, j int) bool { return v[i].Session.ScheduledStart.Before(v[j].Session.ScheduledStart) })
}
