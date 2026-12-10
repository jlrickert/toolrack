package testutil

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Statement is one statement a pool sent to the database.
type Statement struct {
	SQL  string
	Args []any
}

// Trace counts and keeps the statements a test pool sends, so a test can
// say what a workflow costs: each statement is a trip to the database.
// Every pool this package opens has one.
type Trace struct {
	mu   sync.Mutex
	sent []Statement
}

// TraceOf returns the trace of a pool this package opened.
func TraceOf(t testing.TB, pool *pgxpool.Pool) *Trace {
	t.Helper()
	tr, ok := pool.Config().ConnConfig.Tracer.(*Trace)
	if !ok {
		t.Fatal("the pool was not opened by testutil, so it has no trace")
	}
	return tr
}

// During returns the statements sent while do ran. A test that counts
// them runs nothing else against the pool meanwhile.
func (tr *Trace) During(do func()) []Statement {
	tr.mu.Lock()
	tr.sent = nil
	tr.mu.Unlock()
	do()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]Statement(nil), tr.sent...)
}

func (tr *Trace) add(sql string, args []any) {
	tr.mu.Lock()
	tr.sent = append(tr.sent, Statement{SQL: sql, Args: args})
	tr.mu.Unlock()
}

// TraceQueryStart implements pgx.QueryTracer.
func (tr *Trace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	tr.add(data.SQL, data.Args)
	return ctx
}

// TraceQueryEnd implements pgx.QueryTracer.
func (*Trace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TraceBatchStart implements pgx.BatchTracer. A batch is one trip, however
// many statements it holds.
func (tr *Trace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	tr.add("batch", nil)
	return ctx
}

// TraceBatchQuery implements pgx.BatchTracer.
func (*Trace) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

// TraceBatchEnd implements pgx.BatchTracer.
func (*Trace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}
