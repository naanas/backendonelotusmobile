// Package jobs: pekerja latar (§15) — pengirim outbox WA/push dan jadwal berkala, di dalam proses server.
package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
)

// Sender: penyedia pengiriman satu kanal. Penyedia WhatsApp & push menunggu workshop (§18 no. 7):
// sampai dipilih, `LogSender` (WA_PROVIDER=log / PUSH_PROVIDER=log) hanya mencatat pesan ke log.
type Sender interface {
	Channel() db.Channel
	Send(ctx context.Context, m db.MessageOutbox) (providerRef string, err error)
}

type LogSender struct{ Ch db.Channel }

func (l LogSender) Channel() db.Channel { return l.Ch }

func (l LogSender) Send(_ context.Context, m db.MessageOutbox) (string, error) {
	slog.Info("outbox (log)", "channel", m.Channel, "to", mask(m.Recipient), "template", deref(m.TemplateKey), "body", deref(m.Body),
		"vars", string(m.Variables))
	return "log-" + m.ID.String()[:8], nil
}

func mask(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

var backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 30 * time.Minute, 30 * time.Minute}

// SendOutbox: ambil ≤20 pesan siap kirim untuk kanal yang punya penyedia, kirim, catat hasil (retry 1/5/30 menit, maks 5×).
func SendOutbox(ctx context.Context, d *app.Deps, senders []Sender) error {
	if len(senders) == 0 {
		return nil
	}
	by := map[db.Channel]Sender{}
	var chans []string
	for _, s := range senders {
		by[s.Channel()] = s
		chans = append(chans, string(s.Channel()))
	}
	msgs, err := d.Q.ClaimOutbox(ctx, chans)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		ref, err := by[m.Channel].Send(ctx, m)
		if err == nil {
			if err := d.Q.OutboxSent(ctx, db.OutboxSentParams{ID: m.ID, ProviderRef: &ref}); err != nil {
				return err
			}
			continue
		}
		msg := err.Error()
		slog.Warn("outbox gagal kirim", "channel", m.Channel, "template", deref(m.TemplateKey), "attempt", m.Attempts, "err", msg)
		wait := backoff[min(int(m.Attempts)-1, len(backoff)-1)]
		if err := d.Q.OutboxFailed(ctx, db.OutboxFailedParams{ID: m.ID, LastError: &msg,
			RetryIn: pgtype.Interval{Microseconds: wait.Microseconds(), Valid: true}}); err != nil {
			return err
		}
	}
	return nil
}
