package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// busyBooks is books whose scope lock is never had: every booking gives up. Parking takes no scope lock, so it works.
type busyBooks struct {
	ports.BookStore
	parked int
}

func (*busyBooks) InTx(context.Context, domain.Scope, func(context.Context, ports.BookTx) error) error {
	return fmt.Errorf("scope lock: %w", ports.ErrBooksBusy)
}

func (b *busyBooks) ParkDead(context.Context, ports.DeadIntent) error {
	b.parked++
	return nil
}

// Somebody else holding the lock says nothing about the intent. However many times it has been delivered, it is left
// to come again: it is not poison, and no operator is paged to replay what was never wrong.
func TestABusyScopeNeverParksAnIntent(t *testing.T) {
	t.Parallel()
	books := &busyBooks{}
	w, err := NewWriter(metering.Config{BalanceRedisURL: "redis://x", LedgerDSN: "postgres://x"}, Deps{
		Balance: struct{ ports.BalanceStore }{}, Books: books, Bus: struct{ ports.Bus }{},
		Stream: struct{ ports.IntentStream }{}, Clock: &movingClock{at: time.Unix(1_700_000_000, 0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	spent := func(seq int64) ports.Delivery {
		return ports.Delivery{ID: fmt.Sprintf("%d-1", seq), Attempts: 99, Intent: domain.Intent{
			Scope: domain.Scope{Realm: "t1", Kind: "workspace", ID: "w1"}, Op: domain.OpUsage, Seq: seq, IdemKey: fmt.Sprint(seq),
		}}
	}
	for name, ds := range map[string][]ports.Delivery{"one intent": {spent(1)}, "a run of them": {spent(1), spent(2)}} {
		res, err := w.processScope(context.Background(), 1, ds)
		if !errors.Is(err, ports.ErrBooksBusy) {
			t.Fatalf("%s: %v, want the books said to be busy", name, err)
		}
		if books.parked != 0 || len(res.ack) != 0 {
			t.Fatalf("%s: parked %d intents and acknowledged %d for a lock somebody else holds", name, books.parked, len(res.ack))
		}
	}
}
