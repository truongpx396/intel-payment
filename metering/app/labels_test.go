package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// labelValues keeps the values one label of one metric took.
type labelValues struct {
	ports.Metrics
	metric, label string

	mu   sync.Mutex
	seen []string
}

func (l *labelValues) Count(name string, n int64, labels ports.Labels) {
	if name == l.metric {
		l.mu.Lock()
		l.seen = append(l.seen, labels[l.label])
		l.mu.Unlock()
	}
	l.Metrics.Count(name, n, labels)
}

// A rate key is whatever the caller sends. It names a metric series only when the realm's card prices it, so a host that
// passes an end user's text through cannot make a new series with every request.
func TestAPriceErrorNamesOnlyARateKeyOnTheCard(t *testing.T) {
	t.Parallel()
	r := newRig(t, rigOpt{})
	got := &labelValues{Metrics: r.met, metric: ports.MetricPriceError, label: "rate_key"}
	r.deps.Metrics = got
	m, err := newMeter(t, r)
	if err != nil {
		t.Fatal(err)
	}

	typed, more, unit := event("k1"), event("k2"), event("k3")
	typed.RateKey, more.RateKey = "what an end user typed", "and something else"
	unit.Quantities = []domain.Quantity{{Unit: "no-such-unit", Amount: 1}} // a priced key, asked for a unit the card lacks
	for _, e := range []domain.Event{typed, more, unit} {
		if _, err := m.Record(context.Background(), e); !errors.Is(err, domain.ErrUnpriceable) {
			t.Fatalf("Record(%q) = %v, want ErrUnpriceable", e.RateKey, err)
		}
	}

	if want := []string{"(unknown)", "(unknown)", "gpt"}; !slices.Equal(got.seen, want) {
		t.Fatalf("rate_key labels = %q, want %q", got.seen, want)
	}
}
