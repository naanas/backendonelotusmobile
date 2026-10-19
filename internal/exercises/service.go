// Package exercises: pustaka latihan (OW-16, TR-08) dan program latihan pasien (TR-08 → PS-10/11).
package exercises

import (
	"context"
	"encoding/json"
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

var jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

func (s *Service) today() time.Time {
	n := s.d.Now().In(jakarta)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// ---- pustaka ----

type Input struct {
	Name               string
	BodyAreaCodes      []string
	Level              *string
	VideoURL           *string
	Steps              []string
	DefaultSets        *int
	DefaultReps        *int
	DefaultDurationSec *int
	Warnings           *string
	Status             *string
}

func (s *Service) List(ctx context.Context) ([]db.Exercise, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsWrite) && !p.Can(principal.SettingsManage) {
		return nil, apperr.Forbidden("")
	}
	return s.d.Q.ListExercises(ctx, db.ListExercisesParams{AllStatuses: p.Can(principal.SettingsManage), Proposer: &p.ID})
}

func i16(v *int) *int16 {
	if v == nil {
		return nil
	}
	x := int16(*v)
	return &x
}

func i32(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func (in *Input) validate() (json.RawMessage, error) {
	f := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	if len([]rune(in.Name)) < 2 {
		f["name"] = "Isi nama latihan."
	}
	if in.Level != nil && *in.Level != "easy" && *in.Level != "medium" && *in.Level != "hard" {
		f["level"] = "Tingkat: easy, medium, atau hard."
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	if in.Steps == nil {
		in.Steps = []string{}
	}
	if in.BodyAreaCodes == nil {
		in.BodyAreaCodes = []string{}
	}
	return json.Marshal(in.Steps)
}

// Create: owner langsung approved; terapis → proposed + persetujuan owner (exercise_proposal).
func (s *Service) Create(ctx context.Context, in Input) (db.Exercise, error) {
	p := principal.From(ctx)
	var out db.Exercise
	owner := p.Can(principal.SettingsManage)
	if !owner && !p.Can(principal.RecordsWrite) {
		return out, apperr.Forbidden("")
	}
	steps, err := in.validate()
	if err != nil {
		return out, err
	}
	status := "proposed"
	if owner {
		status = "approved"
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if out, err = q.CreateExercise(ctx, db.CreateExerciseParams{Name: in.Name, BodyAreaCodes: in.BodyAreaCodes, Level: in.Level,
			VideoUrl: in.VideoURL, Steps: steps, DefaultSets: i16(in.DefaultSets), DefaultReps: i16(in.DefaultReps),
			DefaultDurationSec: i32(in.DefaultDurationSec), Warnings: in.Warnings, Status: status, ProposedBy: &p.ID}); err != nil {
			return err
		}
		if !owner {
			payload, _ := json.Marshal(map[string]any{"name": in.Name, "level": in.Level})
			apID, err := q.CreateApproval(ctx, db.CreateApprovalParams{Type: db.ApprovalTypeExerciseProposal, BranchID: &p.BranchID,
				SubjectType: "exercise", SubjectID: out.ID, Payload: payload, RequestedBy: &p.ID})
			if err != nil {
				return err
			}
			owners, err := notify.Owners(ctx, q, &p.BranchID)
			if err != nil {
				return err
			}
			if err := notify.Staff(ctx, q, owners, notify.Message{Type: "approval.new", Title: "Usulan latihan baru", Body: in.Name,
				DeepLink: "onelotus://approvals/" + apID.String(), Data: map[string]any{"approval_id": apID}}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "exercise", ObjectID: out.ID.String(), Meta: map[string]any{"status": status}})
	})
	return out, err
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in Input) (db.Exercise, error) {
	p := principal.From(ctx)
	var out db.Exercise
	if !p.Can(principal.SettingsManage) {
		return out, apperr.Forbidden("")
	}
	steps, err := in.validate()
	if err != nil {
		return out, err
	}
	cur, err := s.d.Q.GetExercise(ctx, id)
	if app.IsNoRows(err) {
		return out, apperr.NotFound("Latihan tidak ditemukan.")
	}
	if err != nil {
		return out, err
	}
	status := cur.Status
	if in.Status != nil {
		switch *in.Status {
		case "proposed", "approved", "rejected", "archived":
			status = *in.Status
		default:
			return out, apperr.Field("status", "Status tidak dikenal.")
		}
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if out, err = q.UpdateExercise(ctx, db.UpdateExerciseParams{ID: id, Name: in.Name, BodyAreaCodes: in.BodyAreaCodes, Level: in.Level,
			VideoUrl: in.VideoURL, Steps: steps, DefaultSets: i16(in.DefaultSets), DefaultReps: i16(in.DefaultReps),
			DefaultDurationSec: i32(in.DefaultDurationSec), Warnings: in.Warnings, Status: status}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "exercise", ObjectID: id.String()})
	})
	return out, err
}

// DecideProposal: hook approval exercise_proposal.
func (s *Service) DecideProposal(ctx context.Context, q *db.Queries, a db.Approval, approve bool) error {
	return q.SetExerciseStatus(ctx, db.SetExerciseStatusParams{ID: a.SubjectID, Status: map[bool]string{true: "approved", false: "rejected"}[approve]})
}

// ---- program ----

type ProgramItemInput struct {
	ExerciseID  uuid.UUID
	Sets, Reps  *int
	DurationSec *int
	PerDay      int
}

type ProgramInput struct {
	SessionID        *uuid.UUID
	StartsOn, EndsOn time.Time
	Note             *string
	Items            []ProgramItemInput
}

type Program struct {
	db.PatientProgramsRow
	Items        []db.ProgramItemsRow
	AdherencePct int
}

// Programs: program latihan pasien beserta item, centang hari ini, dan kepatuhan 7 hari.
func (s *Service) Programs(ctx context.Context, q *db.Queries, patientID uuid.UUID) ([]Program, error) {
	rows, err := q.PatientPrograms(ctx, patientID)
	if err != nil {
		return nil, err
	}
	today := s.today()
	out := make([]Program, 0, len(rows))
	for _, r := range rows {
		items, err := q.ProgramItems(ctx, db.ProgramItemsParams{Today: today, ProgramID: r.ID})
		if err != nil {
			return nil, err
		}
		pr := Program{PatientProgramsRow: r, Items: items}
		expected, done := 0, 0
		for _, it := range items {
			days := 7
			if d := int(today.Sub(r.StartsOn).Hours()/24) + 1; d < days {
				days = max(d, 0)
			}
			expected += days * int(it.PerDay)
			done += int(it.DoneWeek)
		}
		if expected > 0 {
			pr.AdherencePct = min(100, done*100/expected)
		}
		out = append(out, pr)
	}
	return out, nil
}

func (s *Service) access(ctx context.Context, patientID uuid.UUID) error {
	p := principal.From(ctx)
	if p.Can(principal.PatientsRead) && p.Can(principal.RecordsReadFull) {
		return nil
	}
	if p.Can(principal.PatientsReadAssigned) {
		ok, err := s.d.Q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: patientID, TherapistID: &p.ID})
		if err != nil || ok {
			return err
		}
	}
	return apperr.NotFound("Pasien tidak ditemukan.")
}

func (s *Service) PatientPrograms(ctx context.Context, patientID uuid.UUID) ([]Program, error) {
	if err := s.access(ctx, patientID); err != nil {
		return nil, err
	}
	return s.Programs(ctx, s.d.Q, patientID)
}

// CreateProgram (TR-08): program baru menggantikan program aktif sebelumnya; pasien diberi tahu (push + WA).
func (s *Service) CreateProgram(ctx context.Context, patientID uuid.UUID, in ProgramInput) (*Program, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RecordsWrite) {
		return nil, apperr.Forbidden("")
	}
	if err := s.access(ctx, patientID); err != nil {
		return nil, err
	}
	f := map[string]string{}
	if in.EndsOn.Before(in.StartsOn) {
		f["ends_on"] = "Tanggal selesai harus setelah tanggal mulai."
	}
	if len(in.Items) == 0 {
		f["items"] = "Pilih minimal 1 latihan."
	}
	if len(f) > 0 {
		return nil, apperr.Validation(f)
	}
	var progID uuid.UUID
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		prog, err := q.CreateProgram(ctx, db.CreateProgramParams{PatientID: patientID, SessionID: in.SessionID, StaffID: p.ID,
			StartsOn: in.StartsOn, EndsOn: in.EndsOn, Note: in.Note})
		if err != nil {
			return err
		}
		progID = prog.ID
		for i, it := range in.Items {
			ex, err := q.GetExercise(ctx, it.ExerciseID)
			if app.IsNoRows(err) || (err == nil && ex.Status != "approved" && (ex.ProposedBy == nil || *ex.ProposedBy != p.ID)) {
				return apperr.Field("items", "Latihan tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			per := it.PerDay
			if per < 1 {
				per = 1
			}
			if per > 10 {
				return apperr.Field("items", "Maksimal 10× per hari.")
			}
			sets, reps, dur := it.Sets, it.Reps, it.DurationSec
			if sets == nil && ex.DefaultSets != nil {
				sets = ptr(int(*ex.DefaultSets))
			}
			if reps == nil && ex.DefaultReps != nil {
				reps = ptr(int(*ex.DefaultReps))
			}
			if dur == nil && ex.DefaultDurationSec != nil {
				dur = ptr(int(*ex.DefaultDurationSec))
			}
			if err := q.AddProgramItem(ctx, db.AddProgramItemParams{ProgramID: prog.ID, ExerciseID: ex.ID, Sets: i16(sets), Reps: i16(reps),
				DurationSec: i32(dur), PerDay: int16(per), SortOrder: int32(i)}); err != nil {
				return err
			}
		}
		if err := q.EndOtherPrograms(ctx, db.EndOtherProgramsParams{PatientID: patientID, ID: prog.ID}); err != nil {
			return err
		}
		if acc, err := s.accountOf(ctx, q, patientID); err == nil {
			if err := notify.Patient(ctx, q, []uuid.UUID{acc}, notify.Message{Type: "exercise.program", Title: "Program latihan baru",
				Body: "Terapis mengirim program latihan untuk Anda.", DeepLink: "onelotus://pasien/latihan", Data: map[string]any{"program_id": prog.ID}}); err != nil {
				return err
			}
		}
		pt, err := q.GetPatient(ctx, patientID)
		if err == nil && pt.Phone != nil {
			vars, _ := json.Marshal(map[string]any{"nama": pt.Name, "mulai": in.StartsOn.Format("02/01"), "selesai": in.EndsOn.Format("02/01")})
			key, rt := "exercise_program", "exercise_program"
			if err := q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *pt.Phone, TemplateKey: &key,
				Variables: vars, RelatedType: &rt, RelatedID: &prog.ID}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "exercise_program", ObjectID: prog.ID.String(), PatientID: &patientID})
	})
	if err != nil {
		return nil, err
	}
	progs, err := s.Programs(ctx, s.d.Q, patientID)
	if err != nil {
		return nil, err
	}
	for i := range progs {
		if progs[i].ID == progID {
			return &progs[i], nil
		}
	}
	return nil, apperr.NotFound("Program tidak ditemukan.")
}

func (s *Service) accountOf(ctx context.Context, q *db.Queries, patientID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.d.Pool.QueryRow(ctx, `SELECT id FROM patient_accounts WHERE patient_id = $1 AND deleted_at IS NULL`, patientID).Scan(&id)
	return id, err
}

func ptr[T any](v T) *T { return &v }

// painWords: catatan pasien dengan kata kunci nyeri berat ditandai untuk terapis (TR-05).
var painWords = []string{"sakit sekali", "sangat sakit", "nyeri hebat", "nyeri sekali", "sakit banget", "bengkak", "tidak bisa jalan", "kesemutan"}

// Log (PS-11): centang latihan / catatan untuk terapis.
func (s *Service) Log(ctx context.Context, itemID uuid.UUID, date time.Time, done bool, note *string) error {
	p := principal.From(ctx)
	if !p.IsPatient() || p.PatientID == nil {
		return apperr.Forbidden("")
	}
	if note != nil && len([]rune(*note)) > 300 {
		return apperr.Field("note", "Catatan maksimal 300 karakter.")
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		own, err := q.ProgramItemOwner(ctx, itemID)
		if app.IsNoRows(err) || (err == nil && own.PatientID != *p.PatientID) {
			return apperr.NotFound("Latihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		d := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
		if d.After(s.today()) || d.Before(own.StartsOn) || d.After(own.EndsOn) {
			return apperr.Field("date", "Tanggal di luar masa program.")
		}
		pain := false
		if note != nil {
			low := strings.ToLower(*note)
			for _, w := range painWords {
				pain = pain || strings.Contains(low, w)
			}
		}
		if err := q.UpsertExerciseLog(ctx, db.UpsertExerciseLogParams{ProgramItemID: itemID, LogDate: d, Done: done, Note: note, PainFlag: pain}); err != nil {
			return err
		}
		if note != nil && strings.TrimSpace(*note) != "" {
			pt, _ := q.GetPatient(ctx, *p.PatientID)
			title := "Catatan latihan dari pasien"
			if pain {
				title = "⚠ Pasien melaporkan nyeri"
			}
			return notify.Staff(ctx, q, []uuid.UUID{own.StaffID}, notify.Message{Type: "exercise.note_from_patient", Title: title,
				Body: pt.Name + ": " + *note, DeepLink: "onelotus://patients/" + p.PatientID.String(),
				Data: map[string]any{"patient_id": p.PatientID, "pain_flag": pain}})
		}
		return nil
	})
}
