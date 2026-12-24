package app_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/events"
	"github.com/truongpx396/intel-payment/events/app"
)

// A claim is a lease, and it runs from the claim. A delivery leased before anyone is free to send it can
// have its lease lapse while it waits, and then another worker sends it too.
func TestADeliveryIsNotLeasedBeforeAWorkerCanSendIt(t *testing.T) {
	t.Parallel()
	r := newDispRig(t, secrets{"env:ONE": "secret-one"})
	r.endpoint(t, "one", "acme", "env:ONE", events.CreditsLow)
	for i := range 30 {
		r.record(t, "acme", events.CreditsLow, fmt.Sprintf("s%d", i))
	}
	started := make(chan struct{}, 64)
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	defer open()
	r.send.status = func(string) (int, error) {
		started <- struct{}{}
		<-release
		return 200, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := r.d.Tick(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	for range 8 { // the eight sends that can be in flight at once
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the sends never started")
		}
	}
	free, err := r.store.Claim(context.Background(), r.clock.Now(), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(free) != 22 {
		t.Fatalf("%d of 30 deliveries are free for another worker while 8 are being sent, want 22", len(free))
	}
	open()
	<-done
}

// A worker that stalled past its lease, and then saw its send fail, knows nothing about what happened since.
// Its failure must not put back a delivery another worker has made.
func TestAStaleClaimantsFailureNeverUndoesADelivery(t *testing.T) {
	t.Parallel()
	r := newDispRig(t, secrets{"env:ONE": "secret-one"})
	r.endpoint(t, "one", "acme", "env:ONE", events.CreditsLow)
	r.record(t, "acme", events.CreditsLow, "s1")
	stalled, err := app.NewDispatcher(app.DispatcherDeps{
		Store: r.store, Sender: r.send, Secrets: secrets{"env:ONE": "secret-one"}, Clock: r.clock, Metrics: r.met, Batch: 1,
		Jitter: func() float64 { return 0.5 },
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	r.send.status = func(string) (int, error) {
		if calls.Add(1) > 1 {
			return 200, nil
		}
		// The first claimant stalls here past its lease; another worker takes the delivery over and makes it.
		r.clock.Advance(app.DefaultLease + time.Second)
		if res, err := r.d.Tick(context.Background()); err != nil || res.Delivered != 1 {
			t.Errorf("the takeover: %+v, %v", res, err)
		}
		return 0, errors.New("timeout")
	}
	if _, err := stalled.Tick(context.Background()); err != nil {
		t.Fatalf("a lost lease is not an error of the tick: %v", err)
	}
	r.clock.Advance(7 * time.Hour) // past every retry step
	if res := r.tick(t); res.Delivered+res.Retried != 0 || calls.Load() != 2 {
		t.Fatalf("a delivered event was owed again: %d sends, then %+v", calls.Load(), res)
	}
}
