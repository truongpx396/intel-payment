//go:build integration

package redis_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/internal/chaos"
	"github.com/truongpx396/intel-payment/metering"
	hotredis "github.com/truongpx396/intel-payment/metering/adapters/driven/redis"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/redis/redistest"
	"github.com/truongpx396/intel-payment/metering/contracts"
	"github.com/truongpx396/intel-payment/metering/domain"
)

// The caller's own cancellation or deadline is reported as that. It is not ErrHotStoreUnavailable, which
// the Meter acts on as an outage.
func TestACallersContextErrorIsNotReportedAsAnOutage(t *testing.T) {
	t.Parallel()
	proxy, err := chaos.NewProxy(servers[redistest.Standalone].Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	rdb, err := hotredis.Connect("redis://" + proxy.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	cfg := metering.Config{}.WithDefaults()
	cfg.AdmitTimeout, cfg.RecordTimeout = 2*time.Second, 2*time.Second
	store := newStore(t, rdb, contracts.NewFakeClock(epoch), cfg, contracts.LedgerOptions{})
	sc := domain.Scope{Realm: "cancel", Kind: "workspace", ID: "w1"}
	if _, err := (healing{Store: store, cfg: cfg}).Admit(context.Background(), sc, domain.AdmitRequest{}); err != nil {
		t.Fatal(err)
	}
	admit := func(ctx context.Context) error {
		_, err := store.Admit(ctx, sc, domain.AdmitRequest{})
		return err
	}
	debit := func(ctx context.Context) error {
		_, err := store.Debit(ctx, domain.Charge{Scope: sc, Amount: 1, IdemKey: "c-1", OccurredAt: epoch})
		return err
	}
	check := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) || errors.Is(err, domain.ErrHotStoreUnavailable) {
			t.Fatalf("%s: want the caller's %v and no outage, got %v", what, want, err)
		}
	}

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	check("admit, cancelled", admit(gone), context.Canceled)
	check("debit, cancelled", debit(gone), context.Canceled)

	// The caller's deadline, shorter than the adapter's, passing while the store is silent.
	proxy.Stall()
	for what, call := range map[string]func(context.Context) error{"admit": admit, "debit": debit} {
		short, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
		check(what+", caller's deadline", call(short), context.DeadlineExceeded)
		stop()
	}
}
