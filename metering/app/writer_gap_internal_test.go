package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// shardGauges keeps the last value of every gauge PER SHARD label, which is how the alert reads them
// (max by (shard)).
type shardGauges struct {
	metricRecorder
	mu sync.Mutex
	at map[string]int64 // name + "/" + shard
}

func (g *shardGauges) Gauge(name string, v int64, l ports.Labels) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at == nil {
		g.at = map[string]int64{}
	}
	g.at[name+"/"+l["shard"]] = v
}

func (g *shardGauges) get(name, shard string) (int64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v, ok := g.at[name+"/"+shard]
	return v, ok
}

// gapBooks is books whose scope is at sequence 0, so an intent at sequence 2 is a gap.
type gapBooks struct{ ports.BookStore }

func (gapBooks) InTx(ctx context.Context, _ domain.Scope, fn func(context.Context, ports.BookTx) error) error {
	return fn(ctx, gapTx{})
}

type gapTx struct{ ports.BookTx }

func (gapTx) Watermark(context.Context) (ports.Watermark, error) {
	return ports.Watermark{Exists: true}, nil
}

type movingClock struct{ at time.Time }

func (c *movingClock) Now() time.Time { return c.at }

// writerWithAGap has seen, on shard 1, a scope whose sequence 1 is missing, ten minutes ago.
func writerWithAGap(t *testing.T) (*Writer, *shardGauges) {
	t.Helper()
	met := &shardGauges{}
	clock := &movingClock{at: time.Unix(1_700_000_000, 0)}
	stream := statsStream{stats: ports.StreamStats{Pending: 5, OldestPendingAge: 9 * time.Minute}}
	w, err := NewWriter(metering.Config{BalanceRedisURL: "redis://x", LedgerDSN: "postgres://x"}, Deps{
		Balance: struct{ ports.BalanceStore }{}, Books: gapBooks{}, Bus: struct{ ports.Bus }{},
		Stream: stream, Clock: clock, Metrics: met,
	})
	if err != nil {
		t.Fatal(err)
	}
	ahead := ports.Delivery{ID: "1-1", Intent: domain.Intent{
		Scope: domain.Scope{Realm: "t1", Kind: "workspace", ID: "w1"}, Op: domain.OpUsage, Seq: 2,
	}}
	if _, err := w.bookRun(context.Background(), 1, []ports.Delivery{ahead}); err != nil {
		t.Fatal(err)
	}
	clock.at = clock.at.Add(10 * time.Minute)
	return w, met
}

// A gap belongs to the shard it was seen on. Exported under every shard's label, the page names the wrong
// shard and every shard reports the same number.
func TestASequenceGapIsExportedForItsOwnShardOnly(t *testing.T) {
	t.Parallel()
	w, met := writerWithAGap(t)
	w.observe(context.Background(), 2)
	if got, _ := met.get(ports.MetricWriterSeqGap, "2"); got != 0 {
		t.Fatalf("shard 2 has no gap, exported %d s", got)
	}
	w.observe(context.Background(), 1)
	if got, _ := met.get(ports.MetricWriterSeqGap, "1"); got != 600 {
		t.Fatalf("shard 1's gap is 600 s old, exported %d", got)
	}
}

// A worker that lets a shard go hears nothing more about it, so what it exported for the shard must not
// stay standing: the new owner reports it, and the alert takes the maximum over every process.
func TestAReleasedShardExportsNothingStanding(t *testing.T) {
	t.Parallel()
	w, met := writerWithAGap(t)
	w.observe(context.Background(), 1)
	released, ok := any(w).(interface{ ReleaseShard(domain.Shard) })
	if !ok {
		t.Fatal("the writer cannot let go of a shard: its gap stays exported until the process restarts")
	}
	released.ReleaseShard(1)
	for _, name := range []string{ports.MetricWriterSeqGap, ports.MetricOutboxAge, ports.MetricOutboxDepth} {
		if got, ok := met.get(name, "1"); !ok || got != 0 {
			t.Fatalf("%s for a released shard is 0, got %d", name, got)
		}
	}
	w.observe(context.Background(), 1) // taken back later: it starts clean
	if got, _ := met.get(ports.MetricWriterSeqGap, "1"); got != 0 {
		t.Fatalf("the released gap came back: %d s", got)
	}
}
