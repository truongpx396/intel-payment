//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/internal/pgtest"
	pgadapter "github.com/truongpx396/intel-payment/metering/adapters/driven/postgres"
	"github.com/truongpx396/intel-payment/metering/contracts"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// A statement that names one row reaches it by its primary key, at any size, and an id that is not a UUID is still only
// "not found" rather than an error of the database's.
func TestADeadLetterAndAnOperationAreFoundByTheirPrimaryKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := pgtest.Traced(t, pg.NewDB(t))
	clock := contracts.NewFakeClock(time.Now())
	letters, ops := pgadapter.NewDeadLetters(tr.Pool, clock), pgadapter.NewAdminOps(tr.Pool, clock)
	// Enough requests that the planner knows a realm is not one row: it has a second index to be tempted by.
	exec(t, tr.Pool, `INSERT INTO admin_operations (realm, kind, params, actor, reason, key)
		SELECT 'acme', 'reconcile', '{}', 'op', 'why', 'k' || n FROM generate_series(1, 2000) n`)
	exec(t, tr.Pool, `ANALYZE admin_operations`)
	tr.Forget()

	for _, id := range []string{"0190b6a0-0000-7000-8000-000000000000", "not-a-uuid", ""} {
		_, gerr := letters.Get(ctx, id)
		_, _, cerr := letters.ClaimReplay(ctx, id, time.Minute)
		_, oerr := ops.Get(ctx, "acme", id)
		for op, err := range map[string]error{
			"Get": gerr, "ClaimReplay": cerr, "FinishReplay": letters.FinishReplay(ctx, id), "ReleaseReplay": letters.ReleaseReplay(ctx, id), "operation Get": oerr,
		} {
			if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("%s(%q) = %v, want ErrNotFound", op, id, err)
			}
		}
		if ok, err := ops.Finish(ctx, id, 1, ports.AdminSucceeded, nil, ""); ok || err != nil {
			t.Fatalf("Finish(%q) = %v, %v; want nothing recorded and no error", id, ok, err)
		}
	}

	for _, table := range []string{"dead_letters", "admin_operations"} {
		checked, unkeyed := tr.Unkeyed(t, table, "id")
		if checked == 0 {
			t.Fatalf("no statement on %s was recorded: the check checked nothing", table)
		}
		for _, sql := range unkeyed {
			t.Errorf("does not search %s by its primary key: %s", table, sql)
		}
	}
}

// The drift read asks for the findings of a handful of runs, out of a table that only grows: it searches them by run.
func TestDriftFindingsAreSearchedByTheirRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := pgtest.Traced(t, pg.NewDB(t))
	exec(t, tr.Pool, `INSERT INTO reconcile_runs (shard, kind, started_at) SELECT 0, 'full', now() - n * interval '1 minute' FROM generate_series(1, 500) n`)
	exec(t, tr.Pool, `INSERT INTO reconcile_findings (run_id, realm, scope_kind, scope_id, pool, outcome, hot_seq, applied_seq)
		SELECT r.id, 'acme', 'workspace', 'w' || n, 'general', 'drift', 1, 1 FROM reconcile_runs r, generate_series(1, 10) n`)
	exec(t, tr.Pool, `ANALYZE reconcile_runs, reconcile_findings`)
	tr.Forget()

	runs, err := pgadapter.NewDrift(tr.Pool).RecentRuns(ctx, ports.DriftQuery{Realm: "acme", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 5 || len(runs[0].Findings) != 10 {
		t.Fatalf("read %d runs, want 5 with 10 findings each", len(runs))
	}

	checked, unkeyed := tr.Unkeyed(t, "reconcile_findings", "run_id")
	if checked == 0 {
		t.Fatal("no statement on reconcile_findings was recorded: the check checked nothing")
	}
	for _, sql := range unkeyed {
		t.Errorf("does not search the findings by run: %s", sql)
	}
}
