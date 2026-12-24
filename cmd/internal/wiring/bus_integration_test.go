//go:build integration

package wiring_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/truongpx396/intel-payment/cmd/internal/envcfg"
	"github.com/truongpx396/intel-payment/cmd/internal/wiring"
	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/natsjetstream"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/natsjetstream/natstest"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/redis/redistest"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/redisstreams"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/system"
	"github.com/truongpx396/intel-payment/metering/ports"
)

var (
	natsSrv  *natstest.Server
	redisSrv *redistest.Redis
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	var err error
	if natsSrv, err = natstest.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if redisSrv, err = redistest.Run(ctx, redistest.Standalone); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = redisSrv.Terminate(ctx)
	_ = natsSrv.Terminate(ctx)
	if code == 0 {
		if err := goleak.Find(
			goleak.IgnoreAnyFunction("github.com/testcontainers/testcontainers-go.(*Reaper).connect.func1"),
			goleak.IgnoreAnyFunction("net/http.(*persistConn).readLoop"),
			goleak.IgnoreAnyFunction("net/http.(*persistConn).writeLoop"),
		); err != nil {
			fmt.Fprintln(os.Stderr, "goleak:", err)
			code = 1
		}
	}
	os.Exit(code)
}

// hearing collects what a subscription on bus delivers.
func hearing(ctx context.Context, t *testing.T, bus ports.Bus, pattern, group string) <-chan string {
	t.Helper()
	got := make(chan string, 16)
	sub, err := bus.Subscribe(ctx, pattern, group, func(_ context.Context, m ports.Message) error {
		got <- m.Subject
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return got
}

func expect(t *testing.T, got <-chan string, want, what string) {
	t.Helper()
	select {
	case s := <-got:
		if s != want {
			t.Fatalf("%s: got %q, want %q", what, s, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: nothing arrived", what)
	}
}

// PAYMENT_BUS chooses where the announcements a HOST consumes go. The service and the worker still have to
// hear each other, and the worker only speaks Redis streams: an entitlement eviction, a warning to record
// as an outbound webhook and the hint that a webhook was stored all cross between them.
func TestUnderJetStreamTheServiceAndTheWorkerStillHearEachOther(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	rdb := redisSrv.Client()
	t.Cleanup(func() { _ = rdb.Close() })
	cfg := metering.Config{SubjectPrefix: "bus1"}.WithDefaults()

	service, closeBus, err := wiring.NewBus(ctx, envcfg.Bus{Kind: envcfg.BusJetStream, URL: natsSrv.URL, Retention: time.Hour}, cfg, rdb, wiring.Watch{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeBus)
	worker, err := redisstreams.NewBus(rdb, redisstreams.BusOptions{Clock: system.Clock{}, Prefix: cfg.SubjectPrefix, Consumer: "worker"})
	if err != nil {
		t.Fatal(err)
	}

	evictions := hearing(ctx, t, service, "bus1.entitlement.>", "entitlement-cache-test")
	if err := worker.Publish(ctx, "bus1.entitlement.scope", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	expect(t, evictions, "bus1.entitlement.scope", "an eviction the worker announced, at the service")

	recorded := hearing(ctx, t, worker, "bus1.warn.>", "events-recorder")
	nc, err := natsSrv.Connect()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	hostBus, err := natsjetstream.NewBus(ctx, nc, natsjetstream.BusOptions{Clock: system.Clock{}, Prefix: cfg.SubjectPrefix})
	if err != nil {
		t.Fatal(err)
	}
	host := hearing(ctx, t, hostBus, "bus1.warn.>", "a-host")
	if err := service.Publish(ctx, "bus1.warn.scope", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	expect(t, recorded, "bus1.warn.scope", "a warning the service raised, at the worker's recorder")
	expect(t, host, "bus1.warn.scope", "the same warning, on the bus the host was promised")
}
