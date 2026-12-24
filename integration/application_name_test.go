//go:build integration

package integration

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"
)

// migratorLock is the advisory lock concurrent migrators queue on ("intelmig"), held here so that one stays connected
// long enough to be seen.
const migratorLock int64 = 0x696e74656c6d6967

// pg_stat_activity and a lock graph are read by name, usually in a hurry. Every binary says which one it is, and a DSN
// that names its connections keeps the name it chose.
func TestEveryBinaryNamesItsDatabaseConnections(t *testing.T) {
	t.Parallel()
	realm, dsn := seededRealm(t)
	pool := ledgerPool(t, dsn)
	names := func() []string {
		rows, err := pool.Query(context.Background(), `
			SELECT DISTINCT application_name FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() ORDER BY 1`)
		must(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var n string
			must(t, rows.Scan(&n))
			out = append(out, n)
		}
		must(t, rows.Err())
		return out
	}
	named := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !slices.Contains(names(), want); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no connection is named %q; the database sees %q", want, names())
			}
		}
	}

	redisURL := "redis://" + dedicatedRedis(t) + "/0"
	// One shard count for all of them: the books record the first one they are told.
	env := func(dsn string) map[string]string {
		return workerEnv(realm, dsn, "PAYMENT_BALANCE_REDIS_URL", redisURL)
	}
	startPaymentd(t, env(dsn))
	named("paymentd")
	startWorker(t, env(dsn))
	named("payment-worker")

	u, err := url.Parse(dsn)
	must(t, err)
	q := u.Query()
	q.Set("application_name", "billing-eu")
	u.RawQuery = q.Encode()
	startPaymentd(t, env(u.String()))
	named("billing-eu")

	conn, err := pool.Acquire(t.Context())
	must(t, err)
	defer conn.Release()
	_, err = conn.Exec(t.Context(), `SELECT pg_advisory_lock($1)`, migratorLock)
	must(t, err)
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migratorLock) }()
	startProcess(t, "payment-migrate", map[string]string{"PAYMENT_LEDGER_DSN": dsn}, "up")
	named("payment-migrate")
}
