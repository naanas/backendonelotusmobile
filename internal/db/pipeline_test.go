package db

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// fakeDB: DBTX + SendBatch; mencatat isi batch & mengembalikan hasil Exec berurutan.
type fakeDB struct {
	sent     []string
	args     [][]any
	execErrs []error
	direct   int
}

func (f *fakeDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	f.direct++
	return pgconn.CommandTag{}, nil
}
func (f *fakeDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	f.direct++
	return nil, errors.New("not used")
}
func (f *fakeDB) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	f.direct++
	return errRow{}
}

func (f *fakeDB) SendBatch(_ context.Context, b *pgx.Batch) pgx.BatchResults {
	for _, qq := range b.QueuedQueries {
		f.sent = append(f.sent, qq.SQL)
		f.args = append(f.args, qq.Arguments)
	}
	return &fakeResults{errs: f.execErrs}
}

type fakeResults struct {
	errs []error
	i    int
}

func (r *fakeResults) Exec() (pgconn.CommandTag, error) {
	err := r.errs[r.i]
	r.i++
	return pgconn.CommandTag{}, err
}
func (r *fakeResults) Query() (pgx.Rows, error) { return nil, errors.New("not used") }
func (r *fakeResults) QueryRow() pgx.Row        { return errRow{} }
func (r *fakeResults) Close() error             { return nil }

func TestPipelineBatchesInOrder(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeDB{execErrs: []error{nil, boom, nil}}
	q := New(f)
	ctx := context.Background()
	errs := make([]error, 3)
	tokens := []string{"a", "b", "c"}
	var calls []Call
	for i, tk := range tokens {
		calls = append(calls, func(q *Queries) { errs[i] = q.ClearPushToken(ctx, tk) })
	}
	if err := q.Pipeline(ctx, calls...); err != nil {
		t.Fatal(err)
	}
	if f.direct != 0 {
		t.Fatalf("query langsung %d, seharusnya lewat batch", f.direct)
	}
	if len(f.sent) != 3 || f.sent[0] != clearPushToken {
		t.Fatalf("batch = %v", f.sent)
	}
	for i, tk := range tokens {
		if f.args[i][0] != tk {
			t.Fatalf("argumen %d = %v, mau %s", i, f.args[i], tk)
		}
	}
	if errs[0] != nil || !errors.Is(errs[1], boom) || errs[2] != nil {
		t.Fatalf("error per call salah: %v", errs)
	}
}

// Call yang tidak menjalankan tepat satu query → jalan berurutan biasa.
func TestPipelineFallsBackSequential(t *testing.T) {
	f := &fakeDB{}
	q := New(f)
	ctx := context.Background()
	err := q.Pipeline(ctx,
		func(q *Queries) { _ = q.ClearPushToken(ctx, "a") },
		func(q *Queries) { _ = q.ClearPushToken(ctx, "b"); _ = q.ClearPushToken(ctx, "c") },
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 0 || f.direct != 3 {
		t.Fatalf("sent=%d direct=%d", len(f.sent), f.direct)
	}
}
