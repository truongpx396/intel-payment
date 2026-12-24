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

// A Redis that stops answering without hanging up is the outage the admit fail policy exists for. The call
// must give up at its own budget (AdmitTimeout), not at the client library's socket timeout: a stall that
// held every Admit for seconds would pile up goroutines and connections until the service fell over.
func TestAStalledRedisCostsAdmitItsTimeoutAndNoMore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	proxy, err := chaos.NewProxy(servers[redistest.Standalone].Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	// Through Connect: it is what builds the client production uses.
	rdb, err := hotredis.Connect("redis://" + proxy.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := metering.Config{}.WithDefaults()
	cfg.AdmitTimeout = 200 * time.Millisecond
	store := newStore(t, rdb, contracts.NewFakeClock(epoch), cfg, contracts.LedgerOptions{})
	sc := domain.Scope{Realm: "stall", Kind: "workspace", ID: "w1"}
	if _, err := (healing{Store: store, cfg: cfg}).Admit(ctx, sc, domain.AdmitRequest{}); err != nil {
		t.Fatal(err)
	}

	proxy.Stall()
	start := time.Now()
	_, err = store.Admit(ctx, sc, domain.AdmitRequest{})
	took := time.Since(start)
	if !errors.Is(err, domain.ErrHotStoreUnavailable) {
		t.Fatalf("a stalled store is ErrHotStoreUnavailable, got %v", err)
	}
	if limit := cfg.AdmitTimeout + time.Second; took > limit {
		t.Fatalf("Admit took %v against a stalled store: AdmitTimeout is %v and must bind the socket (limit %v)", took, cfg.AdmitTimeout, limit)
	}
}
