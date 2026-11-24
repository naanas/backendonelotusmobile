// Package webform: formulir booking publik di website (tanpa login), pengganti Google Form lama.
//
// Alur:
//   - Pasien mengisi data diri + keluhan (isian sama dengan Google Form Laravel), memilih cabang, layanan, dan jam.
//   - Data pasien dicocokkan (nama mirip + tanggal lahir sama) atau dibuat baru. Nomor HP yang sama saja tidak
//     cukup untuk dianggap orang yang sama: lansia sering memakai nomor HP anaknya.
//   - Pembayaran web (app_config `web_booking.payment_enabled`, diatur owner):
//     on  → slot dikunci, sesi terjadwal, tagihan terbit, dan pembayaran PG dibuat saat itu juga.
//     off → booking `pending`, menunggu konfirmasi klinik (tanpa pembayaran online).
//   - Halaman bayar memakai token bertanda tangan (HMAC) yang mengikat tagihan ke pasien: tanpa login,
//     tapi orang lain tidak bisa membuka tagihan dengan menebak id.
package webform

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/uploads"
)

// ConfigKey: pengaturan form web di app_config.
const ConfigKey = "web_booking"

// Settings: diatur owner dari aplikasi (Pengaturan → Booking web).
type Settings struct {
	PaymentEnabled bool `json:"payment_enabled"`
}

type Service struct {
	d        *app.Deps
	patients *patients.Service
	bookings *bookings.Service
	sessions *sessions.Service
	billing  *billing.Service
	uploads  *uploads.Service
	key      []byte

	mu    sync.Mutex
	hits  map[string][]time.Time
	avail map[string]availEntry
}

// New: [key] = rahasia untuk menandatangani token halaman bayar (wajib, ≥ 32 byte disarankan).
func New(d *app.Deps, p *patients.Service, b *bookings.Service, s *sessions.Service, bl *billing.Service, up *uploads.Service, key []byte) *Service {
	return &Service{d: d, patients: p, bookings: b, sessions: s, billing: bl, uploads: up, key: key, hits: map[string][]time.Time{}, avail: map[string]availEntry{}}
}

// ---- pengaturan ----

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	var out Settings
	_, err := s.d.ConfigValue(ctx, ConfigKey, &out)
	return out, err
}

// SetSettings: khusus owner/pengelola pengaturan.
func (s *Service) SetSettings(ctx context.Context, in Settings) (Settings, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SettingsManage) {
		return in, apperr.Forbidden("Hanya owner yang dapat mengubah pengaturan ini.")
	}
	raw, _ := json.Marshal(in)
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetAppConfig(ctx, db.SetAppConfigParams{Key: ConfigKey, Value: raw, UpdatedBy: &p.ID}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "app_config", ObjectID: ConfigKey, Meta: map[string]any{"value": in}})
	})
	s.d.ForgetConfig()
	return in, err
}

// ---- katalog publik ----

type Branch struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Address string    `json:"address"`
}

type Product struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Category    *string   `json:"category,omitempty"`
	DurationMin int       `json:"duration_min"`
	Price       int64     `json:"price"`
}

type Slot struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Available bool      `json:"available"`
}

func (s *Service) Branches(ctx context.Context) ([]Branch, error) {
	rows, err := s.d.Q.ActiveBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Branch, 0, len(rows))
	for _, b := range rows {
		out = append(out, Branch{ID: b.ID, Name: b.Name, Address: b.Address})
	}
	return out, nil
}

// Products: layanan aktif di cabang + harga umum (harga member hanya berlaku di klinik).
func (s *Service) Products(ctx context.Context, branchID uuid.UUID) ([]Product, error) {
	rows, err := s.d.Q.ListServices(ctx, db.ListServicesParams{BranchID: &branchID})
	if err != nil {
		return nil, err
	}
	out := make([]Product, 0, len(rows))
	for _, r := range rows {
		if !r.IsActive {
			continue
		}
		out = append(out, Product{ID: r.ID, Name: r.Name, Category: r.Category, DurationMin: int(r.DurationMin), Price: r.Price})
	}
	return out, nil
}

// visitor: konteks "pasien" tanpa akun untuk memakai aturan jadwal/booking/bayar yang sama dengan aplikasi pasien.
func visitor(ctx context.Context, patientID *uuid.UUID) context.Context {
	p := &principal.Principal{Type: "patient", PatientID: patientID}
	if patientID != nil {
		p.ID = *patientID
	}
	return principal.With(ctx, p)
}

// Slots: jam kosong (tanpa data terapis).
func (s *Service) Slots(ctx context.Context, branchID, serviceID uuid.UUID, day time.Time) ([]Slot, error) {
	list, err := s.sessions.Slots(visitor(ctx, nil), sessions.SlotInput{BranchID: &branchID, ServiceID: serviceID, Date: day, LocationType: "clinic"})
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	out := make([]Slot, 0, len(list))
	for _, x := range list {
		out = append(out, Slot{Start: x.Start.UTC(), End: x.End.UTC(), Available: x.Available && x.Start.After(now)})
	}
	return out, nil
}

// DayAvailability: jumlah jam kosong per tanggal (kalender form: tanggal penuh/tutup dinonaktifkan).
type DayAvailability struct {
	Date      string `json:"date"` // YYYY-MM-DD (WIB)
	Available int    `json:"available"`
}

type availEntry struct {
	at   time.Time
	data []DayAvailability
}

// MaxDaysAhead: batas tanggal booking dari form web.
const MaxDaysAhead = 60

// Availability: ketersediaan [from, to] (dipotong ke hari ini … hari ini + MaxDaysAhead). Disimpan 60 detik
// karena kalender dibuka berulang oleh banyak pengunjung; jam pasti tetap dicek ulang saat tanggal dipilih & saat kirim.
func (s *Service) Availability(ctx context.Context, branchID, serviceID uuid.UUID, from, to time.Time) ([]DayAvailability, error) {
	today := sessions.DayStart(s.d.Now().In(sessions.Jakarta))
	if from.Before(today) {
		from = today
	}
	if last := today.AddDate(0, 0, MaxDaysAhead); to.After(last) {
		to = last
	}
	if to.Before(from) {
		return []DayAvailability{}, nil
	}
	key := branchID.String() + serviceID.String() + from.Format("20060102") + to.Format("20060102")
	s.mu.Lock()
	if e, ok := s.avail[key]; ok && time.Since(e.at) < time.Minute {
		s.mu.Unlock()
		return e.data, nil
	}
	s.mu.Unlock()

	var days []time.Time
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		days = append(days, d)
	}
	out := make([]DayAvailability, len(days))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(3) // pool DB = 10 koneksi; sisakan untuk request lain
	for i, d := range days {
		g.Go(func() error {
			list, err := s.Slots(gctx, branchID, serviceID, d)
			if err != nil {
				return err
			}
			n := 0
			for _, x := range list {
				if x.Available {
					n++
				}
			}
			out[i] = DayAvailability{Date: d.Format("2006-01-02"), Available: n}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.avail) > 500 {
		s.avail = map[string]availEntry{}
	}
	s.avail[key] = availEntry{at: time.Now(), data: out}
	s.mu.Unlock()
	return out, nil
}

// ---- kirim formulir ----

type Input struct {
	// Data diri (Google Form lama).
	Name       string
	BirthPlace *string
	BirthDate  time.Time
	Gender     string
	Phone      string
	Address    *string
	Occupation *string // instansi / pekerjaan
	Hobby      *string
	HeightCm   *int
	WeightKg   *float64
	// Keluhan.
	Complaint string
	Cause     string
	Since     string
	XRay      string // "ada" / "tidak"
	// Files: token unggahan rontgen (dari Upload), maks. MaxFiles.
	Files []string
	Note  string
	// Jadwal & produk.
	BranchID  uuid.UUID
	ServiceID uuid.UUID
	Start     time.Time
	// Pembayaran (hanya bila pembayaran web aktif).
	Method          string
	VaBank, Ewallet *string
	// PolicyVersion: versi kebijakan privasi yang disetujui di form.
	PolicyVersion string
	Consent       bool
	IP            string
}

type Result struct {
	Booking   db.Booking
	PatientID uuid.UUID
	Invoice   *billing.Detail
	Pay       *billing.PayResult
	// PayError: tagihan terbit tapi pembayaran gagal dibuat (mis. PG sibuk) — pasien bisa mencoba lagi dari halaman bayar.
	PayError error
	Token    string
}

// limit: maks. 5 kiriman / 10 menit per IP (form publik tanpa captcha).
func (s *Service) limit(ip string) error { return s.limitN(ip, 5) }

// limitN: maks. [max] percobaan / 10 menit per kunci.
func (s *Service) limitN(ip string, max int) error {
	if ip == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	keep := s.hits[ip][:0]
	for _, t := range s.hits[ip] {
		if now.Sub(t) < 10*time.Minute {
			keep = append(keep, t)
		}
	}
	if len(keep) >= max {
		s.hits[ip] = keep
		return apperr.New(429, "rate_limited", "Terlalu banyak percobaan. Coba lagi beberapa menit lagi.")
	}
	s.hits[ip] = append(keep, now)
	if len(s.hits) > 10000 { // jaga memori
		s.hits = map[string][]time.Time{ip: s.hits[ip]}
	}
	return nil
}

func (in *Input) note() *string {
	parts := []string{"Keluhan: " + strings.TrimSpace(in.Complaint)}
	if v := strings.TrimSpace(in.Since); v != "" {
		parts = append(parts, "sejak "+v)
	}
	if v := strings.TrimSpace(in.Cause); v != "" {
		parts = append(parts, "penyebab: "+strings.ToLower(v))
	}
	if v := strings.TrimSpace(in.XRay); v != "" {
		parts = append(parts, "rontgen: "+v)
	}
	if v := strings.TrimSpace(in.Note); v != "" {
		parts = append(parts, "Catatan: "+v)
	}
	n := strings.Join(parts, " · ") + " (form web)"
	return &n
}

func (s *Service) Submit(ctx context.Context, in Input) (*Result, error) {
	f := map[string]string{}
	if len([]rune(strings.TrimSpace(in.Complaint))) < 3 {
		f["complaint"] = "Ceritakan singkat keluhan Anda."
	}
	if !in.Consent {
		f["consent"] = "Setujui pengolahan data kesehatan untuk melanjutkan."
	}
	var files []uuid.UUID
	if len(in.Files) > MaxFiles {
		f["files"] = "Maksimal 3 file rontgen."
	}
	for _, t := range in.Files {
		id, ok := s.openFile(t)
		if !ok {
			f["files"] = "File rontgen tidak valid atau sudah kedaluwarsa. Unggah ulang."
			break
		}
		files = append(files, id)
	}
	if in.BranchID == uuid.Nil {
		f["branch_id"] = "Pilih cabang."
	}
	if in.ServiceID == uuid.Nil {
		f["service_id"] = "Pilih layanan."
	}
	if in.Start.IsZero() {
		f["start"] = "Pilih jam terapi."
	}
	cfg, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.PaymentEnabled {
		switch in.Method {
		case "qris", "va", "ewallet":
		default:
			f["method"] = "Pilih metode pembayaran."
		}
	}
	pin := patients.Input{Name: in.Name, BirthDate: in.BirthDate, BirthPlace: in.BirthPlace, Gender: in.Gender, Phone: in.Phone,
		Address: in.Address, Occupation: in.Occupation, Hobby: in.Hobby, HeightCm: in.HeightCm, WeightKg: in.WeightKg,
		Consent: &patients.ConsentInput{PolicyVersion: in.PolicyVersion, HealthData: true, Reminders: true}, ForceCreate: true}
	if pin.Consent.PolicyVersion == "" {
		pin.Consent.PolicyVersion = "web"
	}
	if err := s.patients.Validate(&pin); err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Fields != nil {
			for k, v := range ae.Fields {
				f[k] = v
			}
		} else {
			return nil, err
		}
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	if err := s.limit(in.IP); err != nil {
		return nil, err
	}

	pid, err := s.patientFor(ctx, pin)
	if err != nil {
		return nil, err
	}
	vctx := visitor(ctx, &pid)
	bk, err := s.bookings.Create(vctx, bookings.CreateInput{Source: db.BookingSourceWebsite, BranchID: in.BranchID, PatientID: &pid,
		ServiceID: in.ServiceID, LocationType: "clinic", Start: in.Start, Note: in.note(), ManualConfirm: !cfg.PaymentEnabled})
	if err != nil {
		return nil, err
	}
	// Isian keluhan disimpan terpisah untuk menu Formulir staf (diisi ke Tambah Pemeriksaan setelah disetujui).
	intake, _ := json.Marshal(map[string]string{"keluhan": strings.TrimSpace(in.Complaint), "penyebab": strings.TrimSpace(in.Cause),
		"lama_cedera": strings.TrimSpace(in.Since), "rontgen": strings.TrimSpace(in.XRay), "catatan": strings.TrimSpace(in.Note)})
	if _, err := s.d.Pool.Exec(ctx, `UPDATE bookings SET intake = $2 WHERE id = $1`, bk.ID, intake); err != nil {
		slog.Warn("simpan isian keluhan form web gagal", "booking", bk.ID, "err", err)
	}
	if err := s.uploads.ClaimIntake(ctx, files, bk.ID); err != nil {
		// Booking sudah tercatat; file bisa diminta ulang oleh klinik. Jangan gagalkan kiriman pasien.
		slog.Warn("kaitkan rontgen form web gagal", "booking", bk.ID, "err", err)
	}
	out := &Result{Booking: bk, PatientID: pid}
	if !cfg.PaymentEnabled || bk.SessionID == nil {
		return out, nil
	}
	inv, err := s.billing.CreateForSession(vctx, *bk.SessionID)
	if err != nil {
		return nil, err
	}
	out.Invoice = inv
	out.Token = s.sign(inv.Invoice.ID, pid)
	if inv.Invoice.Total-inv.Invoice.PaidAmount <= 0 {
		return out, nil
	}
	out.Pay, out.PayError = s.billing.Pay(vctx, inv.Invoice.ID, billing.PayInput{Method: in.Method,
		Amount: inv.Invoice.Total - inv.Invoice.PaidAmount, VaBank: in.VaBank, Ewallet: in.Ewallet})
	if out.Pay != nil {
		out.Invoice = out.Pay.Invoice
	}
	return out, nil
}

// patientFor: pasien lama bila nama mirip + tanggal lahir sama; selain itu data pasien baru (persetujuan dari form web).
func (s *Service) patientFor(ctx context.Context, in patients.Input) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cands, err := s.patients.Duplicates(ctx, q, in.Name, in.BirthDate, in.Phone, nil)
		if err != nil {
			return err
		}
		for _, c := range cands {
			for _, on := range c.MatchOn {
				if on == "name_birth_date" {
					id = c.Row.ID
					return nil
				}
			}
		}
		d, err := s.patients.CreateTx(ctx, q, in, "intake_web")
		if err != nil {
			return err
		}
		id = d.Patient.ID
		return nil
	})
	return id, err
}

// ---- unggah rontgen ----

// MaxFiles: jumlah file rontgen per kiriman form.
const MaxFiles = uploads.MaxIntakeFiles

type Upload struct {
	ID    uuid.UUID `json:"id"`
	Token string    `json:"token"`
	Mime  string    `json:"mime"`
	Size  int64     `json:"size"`
}

// Upload: simpan satu file rontgen (terenkripsi) sebelum form dikirim → token untuk disertakan saat kirim.
// Maks. 15 file / 10 menit per IP.
func (s *Service) Upload(ctx context.Context, ip, mime string, data []byte) (*Upload, error) {
	if err := s.limitN("up:"+ip, 15); err != nil {
		return nil, err
	}
	a, err := s.uploads.PublicUpload(ctx, mime, data)
	if err != nil {
		return nil, err
	}
	return &Upload{ID: a.ID, Token: s.mac("file." + a.ID.String()), Mime: a.Mime, Size: a.SizeBytes}, nil
}

func (s *Service) mac(body string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// openFile: token unggahan → id lampiran (hanya token buatan server ini).
func (s *Service) openFile(token string) (uuid.UUID, bool) {
	i := strings.LastIndexByte(token, '.')
	if i < 0 || len(s.key) == 0 || !hmac.Equal([]byte(s.mac(token[:i])), []byte(token)) {
		return uuid.Nil, false
	}
	rest, ok := strings.CutPrefix(token[:i], "file.")
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(rest)
	return id, err == nil
}

// ---- halaman bayar (token) ----

type claims struct {
	Invoice uuid.UUID `json:"i"`
	Patient uuid.UUID `json:"p"`
	Exp     int64     `json:"e"`
}

func (s *Service) sign(invoiceID, patientID uuid.UUID) string {
	raw, _ := json.Marshal(claims{Invoice: invoiceID, Patient: patientID, Exp: s.d.Now().Add(30 * 24 * time.Hour).Unix()})
	body := base64.RawURLEncoding.EncodeToString(raw)
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

var errToken = apperr.NotFound("Tautan pembayaran tidak valid atau sudah kedaluwarsa.")

// open: token → konteks pasien pemilik tagihan.
func (s *Service) open(ctx context.Context, invoiceID uuid.UUID, token string) (context.Context, error) {
	body, sig, ok := strings.Cut(token, ".")
	if !ok || len(s.key) == 0 {
		return nil, errToken
	}
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(body))
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, m.Sum(nil)) {
		return nil, errToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return nil, errToken
	}
	var c claims
	if json.Unmarshal(raw, &c) != nil || c.Invoice != invoiceID || c.Exp < s.d.Now().Unix() {
		return nil, errToken
	}
	return visitor(ctx, &c.Patient), nil
}

// Invoice: status tagihan untuk halaman bayar (dipantau berkala sampai lunas / gagal).
func (s *Service) Invoice(ctx context.Context, invoiceID uuid.UUID, token string) (context.Context, *billing.Detail, error) {
	vctx, err := s.open(ctx, invoiceID, token)
	if err != nil {
		return nil, nil, err
	}
	d, err := s.billing.PatientInvoice(vctx, invoiceID)
	return vctx, d, err
}

// Pay: bayar ulang dengan metode lain (percobaan sebelumnya gagal / kedaluwarsa).
func (s *Service) Pay(ctx context.Context, invoiceID uuid.UUID, token, method string, vaBank, ewallet *string) (context.Context, *billing.PayResult, error) {
	cfg, err := s.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !cfg.PaymentEnabled {
		return nil, nil, apperr.Conflict("conflict", "Pembayaran online sedang tidak aktif. Silakan bayar di klinik.")
	}
	vctx, d, err := s.Invoice(ctx, invoiceID, token)
	if err != nil {
		return nil, nil, err
	}
	due := d.Invoice.Total - d.Invoice.PaidAmount
	if due <= 0 {
		return nil, nil, apperr.Conflict("conflict", "Tagihan ini sudah lunas.")
	}
	r, err := s.billing.Pay(vctx, invoiceID, billing.PayInput{Method: method, Amount: due, VaBank: vaBank, Ewallet: ewallet})
	return vctx, r, err
}
