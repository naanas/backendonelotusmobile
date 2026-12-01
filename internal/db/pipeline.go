package db

// Ditulis manual (bukan sqlc).

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Call: satu pemanggilan query sqlc (tepat satu query DB) terhadap q yang diberikan. Hasil & error-nya
// disimpan pemanggil lewat closure, mis. `func(q *db.Queries) { pt, ptErr = q.GetPatient(ctx, id) }`.
type Call func(q *Queries)

type batcher interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

var errRecording = errors.New("db: pipeline recording")

// Pipeline menjalankan beberapa query sqlc sekaligus dalam satu kali bolak-balik ke database (pgx batch),
// memakai SQL & kode scan hasil sqlc yang sama persis. Urutan eksekusi = urutan calls; hasil sama dengan
// memanggilnya satu per satu. Setiap call wajib menjalankan tepat satu query; bila tidak (atau koneksi
// tidak mendukung batch), dijalankan berurutan seperti biasa.
//
// Error per query dikembalikan lewat closure masing-masing; error yang dikembalikan Pipeline hanya
// kegagalan batch itu sendiri (jaringan, transaksi batal).
func (q *Queries) Pipeline(ctx context.Context, calls ...Call) error {
	bt, ok := q.db.(batcher)
	if !ok || len(calls) < 2 {
		return q.sequential(calls)
	}
	// Tahap 1: rekam SQL + argumen tiap call tanpa menyentuh database.
	rec := &recorder{}
	rq := &Queries{db: rec}
	for _, c := range calls {
		before := rec.b.Len()
		c(rq)
		if rec.b.Len() != before+1 {
			return q.sequential(calls)
		}
	}
	// Tahap 2: kirim sekaligus, lalu jalankan ulang call yang sama terhadap hasil batch (urutan sama).
	br := bt.SendBatch(ctx, &rec.b)
	rp := &Queries{db: replayer{br}}
	for _, c := range calls {
		c(rp)
	}
	return br.Close()
}

func (q *Queries) sequential(calls []Call) error {
	for _, c := range calls {
		c(q)
	}
	return nil
}

type recorder struct{ b pgx.Batch }

func (r *recorder) Exec(_ context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	r.b.Queue(sql, args...)
	return pgconn.CommandTag{}, errRecording
}

func (r *recorder) Query(_ context.Context, sql string, args ...interface{}) (pgx.Rows, error) {
	r.b.Queue(sql, args...)
	return nil, errRecording
}

func (r *recorder) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	r.b.Queue(sql, args...)
	return errRow{}
}

type errRow struct{}

func (errRow) Scan(...any) error { return errRecording }

type replayer struct{ br pgx.BatchResults }

func (r replayer) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return r.br.Exec()
}

func (r replayer) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return r.br.Query()
}

func (r replayer) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return r.br.QueryRow()
}
