package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/billing/app"
	"github.com/truongpx396/intel-payment/billing/contracts"
	"github.com/truongpx396/intel-payment/billing/domain"
	"github.com/truongpx396/intel-payment/billing/ports"
	mports "github.com/truongpx396/intel-payment/metering/ports"
)

// stallingAccounts runs stall in place of the next account lookup: a call the processor is waiting on, holding no lock,
// when its lease lapses.
type stallingAccounts struct {
	ports.Accounts
	stall func() error
}

func (a *stallingAccounts) Account(ctx context.Context, id string) (domain.ProviderAccount, bool, error) {
	if stall := a.stall; stall != nil {
		a.stall = nil
		if err := stall(); err != nil {
			return domain.ProviderAccount{}, false, err
		}
	}
	return a.Accounts.Account(ctx, id)
}

// A lease is a claim on the event, not only a delay. A processor that stalled past it, and whose event another has since
// taken over, records nothing when its own call fails at last: not over the newer outcome, not over the newer claim, and
// it does not page for an event somebody else fulfilled.
func TestAProcessorThatLostItsLeaseRecordsNoFailure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		maxAttempts int
		takeOver    func(t testing.TB, h *contracts.Harness, b func())
		want        string
	}{
		{"the next processor finished the event", 5,
			func(_ testing.TB, _ *contracts.Harness, b func()) { b() }, contracts.RowProcessed},
		{"the next processor finished it on the last attempt allowed", 2,
			func(_ testing.TB, _ *contracts.Harness, b func()) { b() }, contracts.RowProcessed},
		{"the next processor is still working on it", 5,
			func(t testing.TB, h *contracts.Harness, _ func()) {
				if got, err := h.Inbox.Lease(contracts.Ctx(), 10, time.Hour); err != nil || len(got) != 1 {
					t.Fatalf("the lapsed event was not taken over: %d leased, %v", len(got), err)
				}
			}, contracts.RowProcessing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := contracts.NewHarness()
			h.Inbox.MaxAttempts = c.maxAttempts
			h.Persisted(h.PaymentSucceeded("evt_1", "pay-1"))
			accounts := &stallingAccounts{Accounts: h.Accounts}
			a, b := processorWithAccounts(t, h, accounts), processorUnderTest(t, h)
			accounts.stall = func() error {
				h.Clock.Advance(app.DefaultLeaseTTL + time.Second)
				c.takeOver(t, h, func() { h.Tick(t, b) })
				return errors.New("the call the first processor was waiting on failed")
			}

			h.Tick(t, a)

			row, ok := h.Inbox.Row("evt_1")
			if !ok || row.Status != c.want || row.Err != "" {
				t.Fatalf("the event is %q with error %q, want %q and no error: the stale processor wrote over its successor", row.Status, row.Err, c.want)
			}
			if n := h.Metrics.Counter("billing_webhook_dead_total", mports.Labels{"provider": string(contracts.ProviderName)}); n != 0 {
				t.Fatalf("billing_webhook_dead_total = %d: a page for an event this processor no longer held", n)
			}
			if n := h.Metrics.Counter("billing_webhook_lease_lost_total", mports.Labels{"provider": string(contracts.ProviderName)}); n != 1 {
				t.Fatalf("billing_webhook_lease_lost_total = %d, want 1: a lost lease is how a lease that is too short shows", n)
			}
		})
	}
}

func processorWithAccounts(t testing.TB, h *contracts.Harness, accounts ports.Accounts) ports.WebhookProcessor {
	t.Helper()
	p, err := app.NewProcessor(app.ProcessorDeps{
		Inbox: h.Inbox, Accounts: accounts, Providers: h.Providers(), Customers: h.Customers, Catalog: h.Catalog,
		Payments: h.Payments, Subs: h.Subs, Meter: h.Meter, Lots: h.Lots, Clock: h.Clock, Metrics: h.Metrics, Bus: h.Bus, Recharges: h.Recharges,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Grace: contracts.GraceWindow,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
