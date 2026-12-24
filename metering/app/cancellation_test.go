package app_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// asOutage is what a hot tier adapter returns for any call that did not reach a serving node.
func asOutage(cause error) error {
	return fmt.Errorf("%w: hot: %w", domain.ErrHotStoreUnavailable, cause)
}

// A client that hung up is not Redis being down. Counted as an outage it would page fail-open and hot
// availability on ordinary client churn.
func TestACallersCancellationIsNotAnAdmitOutage(t *testing.T) {
	t.Parallel()
	for _, policy := range []metering.AdmitFailPolicy{metering.FailOpen, metering.FailClosed} {
		t.Run(string(policy), func(t *testing.T) {
			t.Parallel()
			r := newRig(t, rigOpt{cfg: metering.Config{AdmitFail: policy}})
			ctx, cancel := context.WithCancel(context.Background())
			r.bal.admit = func(domain.Scope, domain.AdmitRequest) (domain.Admission, error) {
				cancel()
				return domain.Admission{}, asOutage(context.Canceled)
			}
			adm, err := r.m.Admit(ctx, ws, domain.AdmitRequest{MaxCost: 1})
			if !errors.Is(err, context.Canceled) || errors.Is(err, domain.ErrHotStoreUnavailable) {
				t.Fatalf("a cancelled Admit answers context.Canceled, not an outage: %+v, %v", adm, err)
			}
			if adm.Allowed {
				t.Fatal("a caller that is gone is not admitted")
			}
			if got := r.met.count(ports.MetricAdmitFailOpen); got != 0 {
				t.Fatalf("a cancellation is not a fail-open event, counted %d", got)
			}
			for _, outcome := range r.met.obs {
				if outcome == "failopen" || outcome == "unavailable" {
					t.Fatalf("the latency outcome of a cancelled call is not %q", outcome)
				}
			}
		})
	}
}

// The adapter's own deadline, with the caller still waiting, is the hot tier being too slow: AdmitFail
// decides, as for any outage.
func TestTheHotTiersOwnDeadlineIsStillAnOutage(t *testing.T) {
	t.Parallel()
	r := newRig(t, rigOpt{cfg: metering.Config{AdmitFail: metering.FailOpen}})
	r.bal.admit = func(domain.Scope, domain.AdmitRequest) (domain.Admission, error) {
		return domain.Admission{}, asOutage(context.DeadlineExceeded)
	}
	adm, err := r.m.Admit(context.Background(), ws, domain.AdmitRequest{MaxCost: 1})
	if err != nil || !adm.Allowed || r.met.count(ports.MetricAdmitFailOpen) != 1 {
		t.Fatalf("fail_open admits and counts: %+v, %v, counted %d", adm, err, r.met.count(ports.MetricAdmitFailOpen))
	}
}

// A Record whose caller gave up journals nothing and counts no deferral: the caller retries with the same
// key, and if the charge had already applied that retry is a replay.
func TestACallersCancellationIsNotARecordOutage(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{"cancelled": context.Canceled, "deadline": context.DeadlineExceeded} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, rigOpt{})
			ctx, cancel := context.WithCancel(context.Background())
			if errors.Is(cause, context.DeadlineExceeded) {
				ctx, cancel = context.WithDeadline(context.Background(), epoch) // long past
			}
			defer cancel()
			r.bal.debit = func(domain.Charge) (domain.Receipt, error) {
				cancel()
				return domain.Receipt{}, asOutage(cause)
			}
			_, err := r.m.Record(ctx, event("k-"+name))
			if !errors.Is(err, cause) || errors.Is(err, domain.ErrHotStoreUnavailable) {
				t.Fatalf("want the caller's own %v, got %v", cause, err)
			}
			if got := r.met.count(ports.MetricRecordDeferred); got != 0 {
				t.Fatalf("nothing was deferred, counted %d", got)
			}
			if n := len(r.journal.entries); n != 0 {
				t.Fatalf("nothing is journalled for a caller that is gone, wrote %d", n)
			}
		})
	}
}

// cancellingQuota is a quota lookup the caller gave up on while it was in flight.
type cancellingQuota struct{ cancel context.CancelFunc }

func (q cancellingQuota) Quota(context.Context, domain.Scope, string) (int64, error) {
	q.cancel()
	return 0, context.Canceled
}

// The same for a limit sized by an entitlement: an abandoned lookup is not the quota store failing.
func TestACancelledQuotaLookupIsNotAFailOpen(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	sized := domain.Limit{Name: "daily", Unit: domain.CreditUnit, Window: domain.Daily, Max: 10, MaxEntitlement: "daily.cap"}
	r := newRig(t, rigOpt{cfg: metering.Config{AdmitFail: metering.FailOpen}, limits: []domain.Limit{sized}, quotas: cancellingQuota{cancel}})
	_, err := r.m.Admit(ctx, ws, domain.AdmitRequest{MaxCost: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if got := r.met.count(ports.MetricAdmitFailOpen); got != 0 {
		t.Fatalf("a cancellation is not a fail-open event, counted %d", got)
	}
}
