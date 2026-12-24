//go:build integration

package integration

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// held is how many shards a worker says it holds: those it took less those it let go.
func held(d *daemon) int {
	out := d.logs.String()
	return strings.Count(out, `"msg":"shard acquired"`) - strings.Count(out, `"msg":"shard released"`)
}

// Replicas share the work. A worker started beside another is given its part of the shards, and is left with all of
// them when the other goes.
func TestReplicasDivideTheShardsBetweenThem(t *testing.T) {
	t.Parallel()
	realm, dsn := seededRealm(t)
	pool := ledgerPool(t, dsn)
	env := workerEnv(realm, dsn, "PAYMENT_BALANCE_REDIS_URL", "redis://"+dedicatedRedis(t)+"/0")
	a := startWorker(t, env)
	awaitOwning(t, pool, a, 8)
	b := startWorker(t, env)

	eventually(t, 30*time.Second, "each of two workers to hold four of the eight shards", func() bool {
		locks, _ := shardsOwned(t, pool)
		return held(a) == 4 && held(b) == 4 && locks == 8
	})
	// The share is steady, not traded back and forth.
	released := strings.Count(a.logs.String(), `"msg":"shard released"`)
	time.Sleep(3 * time.Second) // ten rounds of the ownership loop
	if got := strings.Count(a.logs.String(), `"msg":"shard released"`); got != released || held(a) != 4 || held(b) != 4 {
		t.Fatalf("the share did not stay put: a holds %d (released %d, then %d), b holds %d", held(a), released, got, held(b))
	}

	must(t, a.cmd.Process.Signal(syscall.SIGTERM))
	if code := a.waitExit(t, 20*time.Second); code != 0 {
		t.Errorf("the worker exited %d on SIGTERM; logs:\n%s", code, a.logs.String())
	}
	eventually(t, 10*time.Second, "the one left to hold all eight", func() bool {
		locks, _ := shardsOwned(t, pool)
		return held(b) == 8 && locks == 8
	})
}
