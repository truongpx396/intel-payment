package pgtest

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Trace is a pool that remembers every statement run on it, so that a test can ask PostgreSQL how it plans the ones an
// adapter really sends, rather than a copy of them written into the test.
type Trace struct {
	Pool *pgxpool.Pool

	mu   sync.Mutex
	seen []statement
}

type statement struct {
	sql  string
	args []any
}

// TraceQueryStart implements pgx.QueryTracer.
func (t *Trace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen = append(t.seen, statement{d.SQL, append([]any(nil), d.Args...)})
	return ctx
}

// TraceQueryEnd implements pgx.QueryTracer.
func (t *Trace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Traced opens a traced pool on dsn, closed with the test.
func Traced(tb testing.TB, dsn string) *Trace {
	tb.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		tb.Fatal(err)
	}
	t := &Trace{}
	cfg.ConnConfig.Tracer = t
	if t.Pool, err = pgxpool.NewWithConfig(context.Background(), cfg); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(t.Pool.Close)
	return t
}

// Forget drops what has been recorded, such as the statements that seeded the tables.
func (t *Trace) Forget() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen = nil
}

// Unkeyed plans every recorded statement that names table, with sequential scans priced out, and returns those that read
// it without searching one of its indexes by column. checked is how many plans read the table.
func (t *Trace) Unkeyed(tb testing.TB, table, column string) (checked int, unkeyed []string) {
	tb.Helper()
	t.mu.Lock()
	seen := append([]statement(nil), t.seen...)
	t.mu.Unlock()
	ctx := context.Background()
	named := regexp.MustCompile(`\b` + table + `\b`)
	searched := regexp.MustCompile(`\b` + column + `\)? = `)
	for _, s := range seen {
		if !named.MatchString(s.sql) {
			continue
		}
		tx, err := t.Pool.Begin(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		var raw []byte
		_, err = tx.Exec(ctx, `SET LOCAL enable_seqscan = off`)
		if err == nil {
			err = tx.QueryRow(ctx, `EXPLAIN (FORMAT JSON) `+s.sql, s.args...).Scan(&raw)
		}
		_ = tx.Rollback(ctx)
		if err != nil {
			tb.Fatalf("pgtest: explain %s: %v", strings.Join(strings.Fields(s.sql), " "), err)
		}
		var plan any
		if err := json.Unmarshal(raw, &plan); err != nil {
			tb.Fatal(err)
		}
		reads, searches := read(plan, table, searched)
		if !reads {
			continue // the planner found it did not need the table at all
		}
		checked++
		if !searches {
			unkeyed = append(unkeyed, strings.Join(strings.Fields(s.sql), " "))
		}
	}
	return checked, unkeyed
}

// read reports whether some node of a plan reads table, and whether one searches an index of it with a condition that
// matches cond.
func read(node any, table string, cond *regexp.Regexp) (reads, searches bool) {
	var children []any
	switch n := node.(type) {
	case []any:
		children = n
	case map[string]any:
		relation, _ := n["Relation Name"].(string)
		index, _ := n["Index Name"].(string)
		by, _ := n["Index Cond"].(string)
		mine := strings.HasPrefix(index, table+"_")
		reads, searches = relation == table || mine, mine && cond.MatchString(by)
		for _, c := range n {
			children = append(children, c)
		}
	}
	for _, c := range children {
		r, s := read(c, table, cond)
		reads, searches = reads || r, searches || s
	}
	return reads, searches
}
