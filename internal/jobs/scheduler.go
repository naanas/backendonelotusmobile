package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
)

var jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

// Task: dijalankan tiap Every, atau sekali sehari pada jam WIB At ("10:00").
type Task struct {
	Name  string
	Every time.Duration
	At    string
	Run   func(ctx context.Context) error
}

// Run menjalankan semua task sampai ctx selesai. Satu instance server (Render); bila nanti >1 instance,
// pindahkan ke River sesuai §15.
func Run(ctx context.Context, tasks []Task) {
	var wg sync.WaitGroup
	for _, t := range tasks {
		wg.Add(1)
		go func(t Task) {
			defer wg.Done()
			loop(ctx, t)
		}(t)
	}
	wg.Wait()
}

func loop(ctx context.Context, t Task) {
	tick := t.Every
	if t.At != "" {
		tick = 30 * time.Second
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if t.At != "" {
			now := time.Now().In(jakarta)
			today := now.Format("2006-01-02")
			if now.Format("15:04") < t.At || lastDay == today {
				continue
			}
			lastDay = today
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := t.Run(rctx); err != nil {
			slog.Error("job gagal", "job", t.Name, "err", err)
		}
		cancel()
	}
}

// Reminders: pengingat H-1 (10.00 WIB) & follow-up H+3 (§15) ke pasien yang setuju diingatkan.
// Teks dari template WA (OW-14) `reminder_h1` / `followup_h3`; tanpa template, pesan tetap diantre dengan variabel.
func Reminders(d *app.Deps, key string, offsetDays int) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		now := time.Now().In(jakarta)
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, offsetDays)
		var body string
		if tpl, err := d.Q.TemplateByKey(ctx, key); err == nil {
			var c struct {
				Body string `json:"body"`
			}
			_ = json.Unmarshal(tpl.Content, &c)
			body = c.Body
		}
		type row struct {
			id                      uuid.UUID
			start                   time.Time
			name, branch, therapist string
			phone                   *string
		}
		var rows []row
		if offsetDays > 0 {
			rs, err := d.Q.SessionsForReminder(ctx, db.SessionsForReminderParams{Day: day, TemplateKey: key})
			if err != nil {
				return err
			}
			for _, r := range rs {
				rows = append(rows, row{r.ID, r.ScheduledStart, r.Name, r.BranchName, r.TherapistName, r.Phone})
			}
		} else {
			rs, err := d.Q.SessionsForFollowup(ctx, db.SessionsForFollowupParams{Day: day, TemplateKey: key})
			if err != nil {
				return err
			}
			for _, r := range rs {
				rows = append(rows, row{r.ID, r.ScheduledStart, r.Name, r.BranchName, r.TherapistName, r.Phone})
			}
		}
		return d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
			for _, r := range rows {
				vars := map[string]string{"nama": r.name, "jam": r.start.In(jakarta).Format("02/01 15:04"), "cabang": r.branch, "terapis": r.therapist}
				if body != "" {
					text := body
					for k, v := range vars {
						text = strings.ReplaceAll(text, "{"+k+"}", v)
					}
					vars["body"] = text
				}
				raw, _ := json.Marshal(vars)
				rt, id, k := "session", r.id, key
				if err := q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *r.phone, TemplateKey: &k,
					Variables: raw, RelatedType: &rt, RelatedID: &id}); err != nil {
					return err
				}
				if offsetDays > 0 {
					if err := notify.ToSessionPatient(ctx, q, r.id, notify.Message{Type: "session.reminder", Title: "Pengingat jadwal besok",
						Body:     fmt.Sprintf("Terapi Anda besok %s WIB di %s.", r.start.In(jakarta).Format("15:04"), r.branch),
						DeepLink: "onelotus://pasien/jadwal", Data: map[string]any{"session_id": r.id}}); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}
}
