package mobile

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ---------- Data pendukung jadwal (KS-01, KS-06, OW-02) ----------

// requireBranch: cabang di path harus termasuk cabang staf.
func requireBranch(c *gin.Context) (string, bool) {
	id := c.Param("id")
	if !currentUser(c).InBranch(id) {
		forbidden(c)
		return "", false
	}
	return id, true
}

// GET /v1/branches/{id}/rooms
func (h *Handler) listRooms(c *gin.Context) {
	branchID, ok := requireBranch(c)
	if !ok {
		return
	}
	list, err := h.store.rooms(c.Request.Context(), branchID)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// GET /v1/branches/{id}/therapists?date= — dengan `date`, tiap terapis diberi tanda cuti hari itu.
func (h *Handler) listTherapists(c *gin.Context) {
	branchID, ok := requireBranch(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	list, err := h.store.therapists(ctx, h.store.pool, branchID)
	if err != nil {
		serverError(c, err)
		return
	}
	if d := c.Query("date"); d != "" && len(list) > 0 {
		day, ok := parseTime(d)
		if !ok {
			badRequest(c, map[string][]string{"date": {"Tanggal tidak valid."}})
			return
		}
		ids := make([]int64, len(list))
		for i, t := range list {
			ids[i] = mustID(t.ID)
		}
		from := dayStart(day)
		busyBy, err := h.store.busyIntervals(ctx, h.store.pool, ids, from, from.AddDate(0, 0, 1), nil)
		if err != nil {
			serverError(c, err)
			return
		}
		for i := range list {
			avail := true
			for _, b := range busyBy[list[i].ID] {
				// Hanya cuti yang membuat terapis tidak tersedia seharian; sesi & blok jam dilihat di slot.
				if b.reason == "Cuti" && !b.from.After(from) && !b.to.Before(from.AddDate(0, 0, 1)) {
					avail = false
					list[i].Reason = "Cuti"
				}
			}
			list[i].Available = &avail
		}
	}
	data(c, http.StatusOK, list)
}

// GET /v1/slots?branch_id=&date=&service_id=&therapist_id=&room=&exclude_session_id=&step=
func (h *Handler) listSlots(c *gin.Context) {
	u := currentUser(c)
	ctx := c.Request.Context()
	branchID := c.Query("branch_id")
	day, okDay := parseTime(c.Query("date"))
	errs := map[string][]string{}
	if branchID == "" {
		errs["branch_id"] = []string{"Cabang wajib diisi."}
	}
	if !okDay {
		errs["date"] = []string{"Tanggal tidak valid."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	if !u.InBranch(branchID) {
		forbidden(c)
		return
	}
	dur, err := h.store.serviceFor(ctx, h.store.pool, c.Query("service_id"), branchID)
	if err != nil {
		storeError(c, err)
		return
	}
	step, _ := strconv.Atoi(c.DefaultQuery("step", "60"))
	if step != 15 && step != 30 && step != 60 {
		step = 60
	}
	sq := slotQuery{BranchID: branchID, Day: day, DurationMin: dur, StepMin: step, Room: c.Query("room"), Now: time.Now()}
	if t := c.Query("therapist_id"); t != "" {
		id, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			badRequest(c, map[string][]string{"therapist_id": {"Terapis tidak dikenal."}})
			return
		}
		sq.TherapistID = &id
	}
	if ex := strings.ToLower(c.Query("exclude_session_id")); isUUID(ex) {
		sq.Exclude = &ex
	}
	list, err := h.store.slots(ctx, sq)
	if err != nil {
		storeError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// ---------- Buat / ubah jadwal ----------

type createSessionRequest struct {
	PatientID   string     `json:"patient_id"`
	ServiceID   string     `json:"service_id"`
	BranchID    string     `json:"branch_id"`
	TherapistID *string    `json:"therapist_id"` // null = siapa saja
	StartAt     string     `json:"start_at"`
	Room        *string    `json:"room"`
	HomeVisit   *HomeVisit `json:"home_visit"`
	Note        *string    `json:"note"`
	WalkIn      bool       `json:"walk_in"`
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

func validHomeVisit(hv *HomeVisit, errs map[string][]string) {
	if hv != nil && strings.TrimSpace(hv.Address) == "" {
		errs["home_visit.address"] = []string{"Alamat home visit wajib diisi."}
	}
}

// POST /v1/sessions — kasir/owner membuat jadwal (KS-06) atau walk-in tanpa jadwal (KS-01, langsung Hadir).
func (h *Handler) createSession(c *gin.Context) {
	var req createSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	u := currentUser(c)
	errs := map[string][]string{}
	pid, err := strconv.ParseInt(req.PatientID, 10, 64)
	if err != nil {
		errs["patient_id"] = []string{"Pilih pasien."}
	}
	if req.ServiceID == "" {
		errs["service_id"] = []string{"Pilih layanan."}
	}
	if req.BranchID == "" {
		errs["branch_id"] = []string{"Cabang wajib diisi."}
	}
	start := time.Now().Truncate(time.Minute)
	if !req.WalkIn || req.StartAt != "" {
		t, ok := parseTime(req.StartAt)
		switch {
		case !ok:
			errs["start_at"] = []string{"Pilih jam."}
		case !req.WalkIn && t.Before(time.Now().Add(-5*time.Minute)):
			errs["start_at"] = []string{"Jam sudah lewat. Pilih jam lain."}
		}
		start = t
	}
	validHomeVisit(req.HomeVisit, errs)
	if req.WalkIn && req.HomeVisit != nil {
		errs["home_visit"] = []string{"Walk-in hanya untuk pasien yang datang ke klinik."}
	}
	var therapist *int64
	if req.TherapistID != nil && *req.TherapistID != "" {
		id, err := strconv.ParseInt(*req.TherapistID, 10, 64)
		if err != nil {
			errs["therapist_id"] = []string{"Terapis tidak dikenal."}
		}
		therapist = &id
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	if !u.InBranch(req.BranchID) {
		forbidden(c)
		return
	}
	plan := &sessionPlan{
		PatientID: pid, ServiceID: strings.ToLower(req.ServiceID), BranchID: req.BranchID, TherapistID: therapist,
		StartAt: start, Room: trimPtr(req.Room), HomeVisit: req.HomeVisit, Note: trimPtr(req.Note),
		Status: "scheduled", Source: "front_desk", WalkIn: req.WalkIn,
	}
	if req.WalkIn {
		plan.Status, plan.Source = "arrived", "walk_in"
	}
	if plan.HomeVisit != nil {
		plan.Room = nil
	}
	ctx := c.Request.Context()
	id, err := h.store.createSession(ctx, plan, mustID(u.ID), staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	s, err := h.store.session(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusCreated, s)
}

// updateSessionRequest: hanya field yang dikirim yang diubah. `room: ""` / `home_visit: null` + `clear_*` menghapus.
type updateSessionRequest struct {
	StartAt        *string    `json:"start_at"`
	TherapistID    *string    `json:"therapist_id"`
	ServiceID      *string    `json:"service_id"`
	Room           *string    `json:"room"`
	HomeVisit      *HomeVisit `json:"home_visit"`
	ClearHomeVisit bool       `json:"clear_home_visit"`
	Note           *string    `json:"note"`
	Reason         *string    `json:"reason"`
}

func (req *updateSessionRequest) patch() (*sessionPatch, map[string][]string) {
	p := &sessionPatch{Note: req.Note, Reason: trimPtr(req.Reason), ClearHome: req.ClearHomeVisit, HomeVisit: req.HomeVisit}
	errs := map[string][]string{}
	if req.StartAt != nil {
		t, ok := parseTime(*req.StartAt)
		switch {
		case !ok:
			errs["start_at"] = []string{"Pilih jam."}
		case t.Before(time.Now().Add(-5 * time.Minute)):
			errs["start_at"] = []string{"Jam sudah lewat. Pilih jam lain."}
		}
		p.StartAt = &t
		p.ClearsAction = true
	}
	if req.TherapistID != nil {
		id, err := strconv.ParseInt(*req.TherapistID, 10, 64)
		if err != nil {
			errs["therapist_id"] = []string{"Terapis tidak dikenal."}
		}
		p.TherapistID = &id
		p.ClearsAction = true
	}
	if req.ServiceID != nil {
		sid := strings.ToLower(*req.ServiceID)
		p.ServiceID = &sid
	}
	if req.Room != nil {
		p.Room = trimPtr(req.Room)
		p.ClearRoom = p.Room == nil
	}
	validHomeVisit(req.HomeVisit, errs)
	return p, errs
}

// PATCH /v1/sessions/{id} — ubah jam, terapis, ruang, layanan, lokasi (KS-01, KS-06). Jadwal lama disimpan.
func (h *Handler) updateSession(c *gin.Context) {
	var req updateSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	p, errs := req.patch()
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	s, ok := h.loadSession(c, c.Param("id"))
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if err := h.store.updateSession(ctx, s.ID, p, mustID(currentUser(c).ID), staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	updated, err := h.store.session(ctx, s.ID)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, updated)
}

type bulkMoveRequest struct {
	Reason *string `json:"reason"`
	Moves  []struct {
		SessionID   string  `json:"session_id"`
		TherapistID *string `json:"therapist_id"`
		StartAt     *string `json:"start_at"`
	} `json:"moves"`
}

type bulkMoveResult struct {
	SessionID   string              `json:"session_id"`
	Status      string              `json:"status"` // moved | needs_action | failed
	Errors      map[string][]string `json:"errors,omitempty"`
	Session     *Session            `json:"session,omitempty"`
	NeedsAction bool                `json:"needs_action"`
}

// POST /v1/sessions/bulk-move — pindah sesi massal saat terapis berhalangan (KS-08).
// Tiap sesi diproses sendiri-sendiri: sesi tanpa pengganti (tanpa terapis & jam baru) ditandai
// "Perlu tindakan"; sesi yang gagal tidak membatalkan sesi lain.
func (h *Handler) bulkMoveSessions(c *gin.Context) {
	var req bulkMoveRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Moves) == 0 {
		badRequest(c, map[string][]string{"moves": {"Pilih sesi yang akan dipindah."}})
		return
	}
	if len(req.Moves) > 50 {
		badRequest(c, map[string][]string{"moves": {"Maksimal 50 sesi sekali pindah."}})
		return
	}
	ctx := c.Request.Context()
	u := currentUser(c)
	out := make([]bulkMoveResult, 0, len(req.Moves))
	for _, m := range req.Moves {
		id := strings.ToLower(m.SessionID)
		res := bulkMoveResult{SessionID: id}
		s, err := h.store.session(ctx, id)
		if err != nil || !canSeeSession(u, s) {
			res.Status, res.Errors = "failed", map[string][]string{"session_id": {"Sesi tidak ditemukan."}}
			out = append(out, res)
			continue
		}
		if m.TherapistID == nil && m.StartAt == nil {
			if err := h.store.markNeedsAction(ctx, id, staffActor(c)); err != nil {
				res.Status, res.Errors = "failed", errorFields(err)
			} else {
				res.Status, res.NeedsAction = "needs_action", true
			}
			out = append(out, res)
			continue
		}
		p, errs := (&updateSessionRequest{StartAt: m.StartAt, TherapistID: m.TherapistID, Reason: req.Reason}).patch()
		if len(errs) == 0 {
			if err := h.store.updateSession(ctx, id, p, mustID(u.ID), staffActor(c)); err != nil {
				errs = errorFields(err)
				if errs == nil {
					serverError(c, err)
					return
				}
			}
		}
		if len(errs) > 0 {
			res.Status, res.Errors = "failed", errs
		} else {
			res.Status = "moved"
			res.Session, _ = h.store.session(ctx, id)
		}
		out = append(out, res)
	}
	data(c, http.StatusOK, out)
}

// errorFields: error aturan bisnis → pesan per field; nil untuk error server.
func errorFields(err error) map[string][]string {
	var ue *errUser
	var te *errTransition
	switch {
	case errors.As(err, &ue):
		return map[string][]string{ue.Field: {ue.Message}}
	case errors.As(err, &te):
		return map[string][]string{"status": {te.Error()}}
	case errors.Is(err, errNotFound):
		return map[string][]string{"session_id": {"Sesi tidak ditemukan."}}
	}
	return nil
}

// ---------- Permintaan pindah jadwal (dari TR-01) ----------

// GET /v1/reschedule-requests?branch_id=&open=true
func (h *Handler) listRescheduleRequests(c *gin.Context) {
	branchID := c.Query("branch_id")
	if branchID == "" {
		badRequest(c, map[string][]string{"branch_id": {"Cabang wajib diisi."}})
		return
	}
	if !currentUser(c).InBranch(branchID) {
		forbidden(c)
		return
	}
	list, err := h.store.rescheduleRequests(c.Request.Context(), branchID, c.DefaultQuery("open", "true") == "true")
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// POST /v1/reschedule-requests/{id}/handle — { resolution: "moved" | "kept" | "cancelled" }
func (h *Handler) handleRescheduleRequest(c *gin.Context) {
	var req struct {
		Resolution string `json:"resolution"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Resolution != "moved" && req.Resolution != "kept" && req.Resolution != "cancelled" {
		badRequest(c, map[string][]string{"resolution": {"Pilih tindak lanjut."}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		notFound(c)
		return
	}
	u := currentUser(c)
	branches := make([]string, len(u.Branches))
	for i, b := range u.Branches {
		branches[i] = b.ID
	}
	if err := h.store.handleRescheduleRequest(c.Request.Context(), id, branches, mustID(u.ID), req.Resolution, staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}
