package mobile

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Config aplikasi mobile (dari .env, lihat config.Config).
type Config struct {
	MinAppVersion    string
	Maintenance      bool
	MaintenanceUntil *time.Time
	TokenTTL         time.Duration // 0 = tidak kedaluwarsa (seperti Sanctum)
	// OTPSender mengirim kode masuk pasien lewat WhatsApp; nil = fitur masuk pasien belum aktif (503).
	OTPSender OTPSender
	// PolicyVersion = versi kebijakan privasi; berubah → pasien diminta setuju ulang (PS-04).
	PolicyVersion string
}

type Handler struct {
	store         *Store
	cfg           Config
	intakeLimiter *ipLimiter
}

const (
	defaultPerPage = 20
	maxPerPage     = 100
	maxRangeDays   = 62
)

// Register memasang API aplikasi One Lotus Mobile di /v1 (kontrak: onelotusmobile/docs/api-kontrak.md).
func Register(r *gin.Engine, pool *pgxpool.Pool, cfg Config) {
	h := &Handler{store: NewStore(pool), cfg: cfg, intakeLimiter: newIPLimiter(intakePerIPPerHour)}

	v1 := r.Group("/v1", RequestRef(), noStore)
	v1.GET("/app/status", h.appStatus)
	v1.POST("/auth/login", h.login)
	v1.POST("/auth/password-reset-requests", h.requestPasswordReset)

	a := v1.Group("", h.requireAuth)
	a.POST("/auth/logout", h.logout)
	a.POST("/auth/password", h.changePassword)

	desk := requireRole(RoleKasir, RoleOwner)
	owner := requireRole(RoleOwner)

	// Jadwal & sesi (TR-01, KS-01, KS-06, KS-08, OW-02)
	a.GET("/sessions", h.listSessions)
	a.POST("/sessions", desk, h.createSession)
	a.POST("/sessions/bulk-move", desk, h.bulkMoveSessions)
	a.GET("/sessions/:id", h.getSession)
	a.PATCH("/sessions/:id", desk, h.updateSession)
	a.PATCH("/sessions/:id/status", h.updateSessionStatus)
	a.POST("/sessions/:id/reschedule-requests", requireRole(RoleTerapis), h.requestReschedule)
	a.GET("/sessions/:id/record", h.getSessionRecord)
	a.GET("/sessions/:id/invoice", h.getInvoice)
	a.GET("/slots", desk, h.listSlots)
	a.GET("/reschedule-requests", desk, h.listRescheduleRequests)
	a.POST("/reschedule-requests/:id/handle", desk, h.handleRescheduleRequest)

	// Pasien (TR-05, TR-06, KS-03..05, OW-03)
	a.GET("/patients", h.searchPatients)
	a.POST("/patients", desk, h.createPatient)
	a.GET("/patients/:id", h.getPatient)
	a.PUT("/patients/:id", desk, h.updatePatient)
	a.POST("/patients/:id/archive", desk, h.archivePatient(true))
	a.POST("/patients/:id/restore", owner, h.archivePatient(false))
	a.GET("/patients/:id/records", h.patientRecords)
	a.GET("/patients/:id/legacy-records", requireRole(RoleTerapis, RoleOwner), h.legacyRecords)

	a.PUT("/session-records/:id", requireRole(RoleTerapis), h.putSessionRecord)

	a.GET("/services", h.listServices)

	// Cabang, ruang, terapis (KS-06, OW-17)
	a.GET("/branches/:id", h.getBranch)
	a.PUT("/branches/:id", owner, h.updateBranch)
	a.GET("/branches/:id/rooms", h.listRooms)
	a.POST("/branches/:id/rooms", owner, h.saveRoom)
	a.PUT("/branches/:id/rooms/:room_id", owner, h.saveRoom)
	a.GET("/branches/:id/therapists", desk, h.listTherapists)

	// Ketersediaan terapis & cuti (TR-02, TR-03, OW-06)
	a.GET("/therapist-blocks", h.listBlocks)
	a.POST("/therapist-blocks", requireRole(RoleTerapis), h.createBlock)
	a.DELETE("/therapist-blocks/:id", requireRole(RoleTerapis), h.deleteBlock)
	a.GET("/leave-requests", h.listLeaves)
	a.POST("/leave-requests", requireRole(RoleTerapis), h.createLeave)
	a.POST("/leave-requests/:id/cancel", requireRole(RoleTerapis), h.cancelLeave)
	a.POST("/leave-requests/:id/decision", owner, h.decideLeave)
	a.GET("/password-reset-requests", owner, h.listPasswordResets)
	a.POST("/password-reset-requests/:id/decision", owner, h.resolvePasswordReset)

	// Intake pasien baru via QR (WB-01 publik → KS-02 kasir)
	pub := v1.Group("/public")
	pub.GET("/intake/:code", h.publicIntakeInfo)
	pub.POST("/intake/:code", h.publicIntakeSubmit)
	a.GET("/intake", desk, h.listIntakes)
	a.GET("/intake/:id", desk, h.getIntake)
	a.GET("/intake/:id/attachments/:att", desk, h.getIntakeAttachment)
	a.POST("/intake/:id/process", desk, h.processIntake)
	a.POST("/intake/:id/discard", desk, h.discardIntake)
	a.GET("/branches/:id/intake-link", desk, h.intakeLink(false))
	a.POST("/branches/:id/intake-link/rotate", desk, h.intakeLink(true))

	// Kelola staf (OW-08)
	a.GET("/staff", owner, h.listStaff)
	a.POST("/staff", owner, h.createStaff)
	a.PUT("/staff/:id", owner, h.updateStaff)
	a.POST("/staff/:id/activate", owner, h.setStaffActive(true))
	a.POST("/staff/:id/deactivate", owner, h.setStaffActive(false))
	a.POST("/staff/:id/reset-password", owner, h.resetStaffPassword)
	a.POST("/staff/:id/revoke-tokens", owner, h.revokeStaffTokens)

	// Pasien di aplikasi yang sama (UM-04 nomor HP, PS-02..04, PS-10, PS-20). Token pasien terpisah dari staf.
	ps := v1.Group("/pasien")
	ps.POST("/otp", h.requestOTP)
	ps.POST("/otp/verify", h.verifyOTP)
	pa := ps.Group("", h.requirePatient)
	pa.GET("/me", h.patientMe)
	pa.POST("/logout", h.patientLogout)
	pa.GET("/link-candidates", h.patientLinkCandidates)
	pa.POST("/link", h.patientLink)
	pa.POST("/register", h.patientRegister)
	pa.POST("/consent", h.patientConsent)
	pa.POST("/account/deletion-otp", h.patientDeletionOTP)
	pa.POST("/account/deletion", h.patientDeletion)
	pa.GET("/sessions", requireLinked, h.patientSessionList)

	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/v1/") {
			RequestRef()(c)
			notFound(c)
		}
	})
}

// Data pasien & medis tidak boleh di-cache perantara.
func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Next()
}

func mustID(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// parseTime menerima ISO-8601 (`2026-10-06T03:30:00Z`) atau tanggal saja (`2026-10-06`, tengah malam WIB).
func parseTime(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", s, wib); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func pageParams(c *gin.Context) (page, perPage int) {
	page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
	perPage, _ = strconv.Atoi(c.DefaultQuery("per_page", strconv.Itoa(defaultPerPage)))
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > maxPerPage {
		perPage = defaultPerPage
	}
	return
}

// canSeeSession: terapis-saja hanya sesinya sendiri; kasir/owner sesi di cabangnya (§7).
func canSeeSession(u *StaffUser, s *Session) bool {
	if u.OnlyTherapist() {
		return s.TherapistID == u.ID
	}
	return u.InBranch(s.BranchID)
}

// loadSession mengambil sesi dan memeriksa akses; false = respons error sudah dikirim.
func (h *Handler) loadSession(c *gin.Context, id string) (*Session, bool) {
	s, err := h.store.session(c.Request.Context(), strings.ToLower(id))
	if errors.Is(err, errNotFound) {
		notFound(c)
		return nil, false
	}
	if err != nil {
		serverError(c, err)
		return nil, false
	}
	if !canSeeSession(currentUser(c), s) {
		forbidden(c)
		return nil, false
	}
	return s, true
}

// ---------- Jadwal & sesi ----------

// GET /v1/sessions?branch_id=&from=&to=&therapist_id=
func (h *Handler) listSessions(c *gin.Context) {
	u := currentUser(c)
	branchID := c.Query("branch_id")
	from, okFrom := parseTime(c.Query("from"))
	to, okTo := parseTime(c.Query("to"))
	errs := map[string][]string{}
	if branchID == "" {
		errs["branch_id"] = []string{"Cabang wajib diisi."}
	}
	if !okFrom {
		errs["from"] = []string{"Tanggal mulai tidak valid."}
	}
	if !okTo || (okFrom && !to.After(from)) {
		errs["to"] = []string{"Tanggal akhir harus setelah tanggal mulai."}
	} else if okFrom && to.Sub(from) > maxRangeDays*24*time.Hour {
		errs["to"] = []string{"Rentang maksimal 62 hari."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	if !u.InBranch(branchID) {
		forbidden(c)
		return
	}

	var therapist *int64
	if t := c.Query("therapist_id"); t != "" {
		id, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			badRequest(c, map[string][]string{"therapist_id": {"Terapis tidak dikenal."}})
			return
		}
		therapist = &id
	}
	// Terapis hanya melihat jadwal miliknya sendiri (§7).
	if u.OnlyTherapist() {
		me := mustID(u.ID)
		if therapist != nil && *therapist != me {
			forbidden(c)
			return
		}
		therapist = &me
	}

	list, err := h.store.sessions(c.Request.Context(), branchID, from, to, therapist)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// GET /v1/sessions/{id} — detail satu sesi (rekam sesi TR-04, home visit TR-09). Akses sama dengan daftar.
func (h *Handler) getSession(c *gin.Context) {
	if s, ok := h.loadSession(c, c.Param("id")); ok {
		data(c, http.StatusOK, s)
	}
}

type statusRequest struct {
	Status string  `json:"status"`
	At     string  `json:"at"`
	Reason *string `json:"reason"`
}

// PATCH /v1/sessions/{id}/status — dikirim lewat outbox, bisa terlambat. Waktu kejadian = `at` dari HP.
func (h *Handler) updateSessionStatus(c *gin.Context) {
	var req statusRequest
	_ = c.ShouldBindJSON(&req)
	at, okAt := parseTime(req.At)
	if !sessionStatuses[req.Status] {
		badRequest(c, map[string][]string{"status": {"Status sesi tidak dikenal."}})
		return
	}
	if req.At == "" {
		at, okAt = time.Now(), true
	}
	if !okAt {
		badRequest(c, map[string][]string{"at": {"Waktu tidak valid."}})
		return
	}
	// Jam HP bisa sedikit maju; jangan terima waktu jauh di masa depan.
	if at.After(time.Now().Add(10 * time.Minute)) {
		at = time.Now()
	}
	if req.Status == "no_show" || req.Status == "cancelled" {
		if req.Reason == nil || strings.TrimSpace(*req.Reason) == "" {
			badRequest(c, map[string][]string{"reason": {"Alasan wajib diisi."}})
			return
		}
	}

	s, ok := h.loadSession(c, c.Param("id"))
	if !ok {
		return
	}
	// Aturan perpindahan & peran (§6.2, §7) diperiksa di dalam transaksi terhadap status terbaru.
	if err := h.store.setSessionStatus(c.Request.Context(), currentUser(c), s.ID, req.Status, at, req.Reason, staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	updated, err := h.store.session(c.Request.Context(), s.ID)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, updated)
}

type rescheduleRequest struct {
	Reason   string  `json:"reason"`
	Proposal *string `json:"proposal"`
	At       string  `json:"at"`
}

// POST /v1/sessions/{id}/reschedule-requests — terapis minta pindah jadwal, diteruskan ke front desk (TR-01).
func (h *Handler) requestReschedule(c *gin.Context) {
	var req rescheduleRequest
	_ = c.ShouldBindJSON(&req)
	if strings.TrimSpace(req.Reason) == "" {
		badRequest(c, map[string][]string{"reason": {"Alasan wajib diisi."}})
		return
	}
	at, ok := parseTime(req.At)
	if !ok {
		at = time.Now()
	}
	s, ok := h.loadSession(c, c.Param("id"))
	if !ok {
		return
	}
	u := currentUser(c)
	if s.TherapistID != u.ID {
		forbidden(c)
		return
	}
	if err := h.store.createRescheduleRequest(c.Request.Context(), s.ID, mustID(u.ID), strings.TrimSpace(req.Reason), req.Proposal, at); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusCreated)
}

// ---------- Pasien ----------

// redactPatient: telepon & alamat disaring di server, bukan di HP (§7, §10).
// Terapis: alamat hanya saat ada home visit aktif hari ini; telepon tidak pernah.
func (h *Handler) redactPatient(c *gin.Context, p *Patient) error {
	u := currentUser(c)
	if !u.OnlyTherapist() {
		return nil
	}
	p.Phone = nil
	ok, err := h.store.hasHomeVisitWith(c.Request.Context(), mustID(u.ID), mustID(p.ID))
	if err != nil {
		return err
	}
	if !ok {
		p.Address = nil
	}
	return nil
}

// GET /v1/patients?q=&page=&per_page=20&scope=mine&archived=&has_package=&away=&unpaid=
func (h *Handler) searchPatients(c *gin.Context) {
	u := currentUser(c)
	page, perPage := pageParams(c)
	var mine *int64
	if c.Query("scope") == "mine" {
		id := mustID(u.ID)
		mine = &id
	}
	f := patientFilter{
		Archived:   c.Query("archived") == "true",
		HasPackage: c.Query("has_package") == "true",
		Away:       c.Query("away") == "true",
		Unpaid:     c.Query("unpaid") == "true",
	}
	// Arsip hanya untuk owner (OW-03); tagihan bukan urusan terapis (§7).
	if f.Archived && !u.Has(RoleOwner) || f.Unpaid && u.OnlyTherapist() {
		forbidden(c)
		return
	}
	list, total, err := h.store.searchPatients(c.Request.Context(), c.Query("q"), mine, f, page, perPage)
	if err != nil {
		serverError(c, err)
		return
	}
	for i := range list {
		if err := h.redactPatient(c, &list[i]); err != nil {
			serverError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, newPage(list, page, perPage, total))
}

func (h *Handler) loadPatient(c *gin.Context) (*Patient, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		notFound(c)
		return nil, false
	}
	p, err := h.store.patient(c.Request.Context(), id, currentUser(c).Has(RoleOwner))
	if errors.Is(err, errNotFound) {
		notFound(c)
		return nil, false
	}
	if err != nil {
		serverError(c, err)
		return nil, false
	}
	return p, true
}

// GET /v1/patients/{id}
func (h *Handler) getPatient(c *gin.Context) {
	p, ok := h.loadPatient(c)
	if !ok {
		return
	}
	if err := h.redactPatient(c, p); err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, p)
}

// GET /v1/patients/{id}/records?page= — riwayat rekam sesi, terbaru dulu.
func (h *Handler) patientRecords(c *gin.Context) {
	p, ok := h.loadPatient(c)
	if !ok {
		return
	}
	page, perPage := pageParams(c)
	list, total, err := h.store.recordHistory(c.Request.Context(), mustID(p.ID), page, perPage)
	if err != nil {
		serverError(c, err)
		return
	}
	h.applyRecordAccess(c, list)
	c.JSON(http.StatusOK, newPage(list, page, perPage, total))
}

// GET /v1/patients/{id}/legacy-records — catatan sistem lama apa adanya.
func (h *Handler) legacyRecords(c *gin.Context) {
	p, ok := h.loadPatient(c)
	if !ok {
		return
	}
	list, err := h.store.legacyRecords(c.Request.Context(), mustID(p.ID))
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// ---------- Rekam sesi ----------

// Kasir (tanpa peran terapis/owner) hanya melihat ringkasan (§7).
func (h *Handler) applyRecordAccess(c *gin.Context, records []SessionRecord) {
	u := currentUser(c)
	if u.Has(RoleTerapis) || u.Has(RoleOwner) {
		return
	}
	for i := range records {
		records[i].summaryOnly()
	}
}

// GET /v1/sessions/{id}/record — 404 bila belum ada.
func (h *Handler) getSessionRecord(c *gin.Context) {
	s, ok := h.loadSession(c, c.Param("id"))
	if !ok {
		return
	}
	rec, err := h.store.recordForSession(c.Request.Context(), s.ID)
	if errors.Is(err, errNotFound) {
		notFound(c)
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	list := []SessionRecord{*rec}
	h.applyRecordAccess(c, list)
	data(c, http.StatusOK, list[0])
}

// PUT /v1/session-records/{id} — upsert idempoten; id dibuat di HP.
// base_version < versi server → 409 edit_conflict + salinan server (§8.4).
func (h *Handler) putSessionRecord(c *gin.Context) {
	id := strings.ToLower(c.Param("id"))
	if !isUUID(id) {
		badRequest(c, map[string][]string{"id": {"ID rekam sesi harus UUID."}})
		return
	}
	var in SessionRecordInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	in.SessionID = strings.ToLower(in.SessionID)
	if errs := in.validate(); errs != nil {
		badRequest(c, errs)
		return
	}
	s, ok := h.loadSession(c, in.SessionID)
	if !ok {
		return
	}
	u := currentUser(c)
	if s.TherapistID != u.ID {
		forbidden(c)
		return
	}
	if in.PatientID != "" && in.PatientID != s.PatientID {
		badRequest(c, map[string][]string{"patient_id": {"Pasien tidak sesuai dengan sesi."}})
		return
	}

	saved, err := h.store.upsertRecord(c.Request.Context(), id, mustID(u.ID), &in)
	var conflict *errConflict
	switch {
	case errors.As(err, &conflict):
		c.AbortWithStatusJSON(http.StatusConflict, apiError{
			Code: "edit_conflict", Message: "Catatan ini sudah diubah di perangkat lain.", Ref: ref(c), Server: conflict.server,
		})
	case errors.Is(err, errForbidden):
		forbidden(c)
	case errors.Is(err, errSessionMismatch):
		badRequest(c, map[string][]string{"session_id": {"Rekam sesi ini milik sesi lain."}})
	case errors.Is(err, errNotFound):
		notFound(c)
	case err != nil:
		serverError(c, err)
	default:
		data(c, http.StatusOK, saved)
	}
}

// ---------- Layanan & tagihan ----------

// GET /v1/services?branch_id=
func (h *Handler) listServices(c *gin.Context) {
	branchID := c.Query("branch_id")
	if branchID == "" {
		badRequest(c, map[string][]string{"branch_id": {"Cabang wajib diisi."}})
		return
	}
	if !currentUser(c).InBranch(branchID) {
		forbidden(c)
		return
	}
	list, err := h.store.services(c.Request.Context(), branchID)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// GET /v1/sessions/{id}/invoice — 404 bila belum ada tagihan.
// Terapis-saja hanya untuk sesi home visit miliknya (tagih di lokasi, §7).
func (h *Handler) getInvoice(c *gin.Context) {
	s, ok := h.loadSession(c, c.Param("id"))
	if !ok {
		return
	}
	if currentUser(c).OnlyTherapist() && s.HomeVisit == nil {
		forbidden(c)
		return
	}
	inv, err := h.store.invoiceForSession(c.Request.Context(), s.ID)
	if errors.Is(err, errNotFound) {
		notFound(c)
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, inv)
}
