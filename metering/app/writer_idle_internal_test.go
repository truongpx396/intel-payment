package app

import (
	"context"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// idleWorld is a shard with nothing to book, counting what is asked of it.
type idleWorld struct {
	rec                     ports.ShardRecord
	hot                     ports.ShardState
	records, nodeIDs, stats int
}

// The ports' other methods are never called: each face embeds its interface and answers only what a drain asks.
type (
	idleBooks struct {
		ports.BookStore
		w *idleWorld
	}
	idleHot struct {
		ports.BalanceStore
		w *idleWorld
	}
	idleStream struct {
		ports.IntentStream
		w *idleWorld
	}
)

func (b idleBooks) EnsureShard(ctx context.Context, sh domain.Shard) (ports.ShardRecord, error) {
	return b.w.EnsureShard(ctx, sh)
}
func (h idleHot) ShardState(ctx context.Context, sh domain.Shard) (ports.ShardState, error) {
	return h.w.ShardState(ctx, sh)
}
func (h idleHot) BumpShard(ctx context.Context, sh domain.Shard, gen int64) error {
	return h.w.BumpShard(ctx, sh, gen)
}
func (h idleHot) NodeID(ctx context.Context, sh domain.Shard) (string, error) {
	return h.w.NodeID(ctx, sh)
}
func (s idleStream) Read(ctx context.Context, sh domain.Shard, n int, idle time.Duration) ([]ports.Delivery, error) {
	return s.w.Read(ctx, sh, n, idle)
}
func (s idleStream) Ack(ctx context.Context, sh domain.Shard, ids ...string) error {
	return s.w.Ack(ctx, sh, ids...)
}
func (s idleStream) Stats(ctx context.Context, sh domain.Shard) (ports.StreamStats, error) {
	return s.w.Stats(ctx, sh)
}

func (w *idleWorld) EnsureShard(context.Context, domain.Shard) (ports.ShardRecord, error) {
	w.records++
	return w.rec, nil
}
func (w *idleWorld) ShardState(context.Context, domain.Shard) (ports.ShardState, error) {
	return w.hot, nil
}
func (w *idleWorld) BumpShard(_ context.Context, _ domain.Shard, gen int64) error {
	w.hot.Gen = gen
	return nil
}
func (w *idleWorld) NodeID(context.Context, domain.Shard) (string, error) {
	w.nodeIDs++
	return "node-a", nil
}
func (w *idleWorld) Read(context.Context, domain.Shard, int, time.Duration) ([]ports.Delivery, error) {
	return nil, nil
}
func (w *idleWorld) Ack(context.Context, domain.Shard, ...string) error { return nil }
func (w *idleWorld) Stats(context.Context, domain.Shard) (ports.StreamStats, error) {
	w.stats++
	return ports.StreamStats{}, nil
}

// A worker looks at every shard it owns many times a second. An idle shard must not cost the books a round of questions
// each time, nor be measured each time: what rarely changes is asked again only when it may have, or after a while. The
// node's replication id is not one of those: a node that lost a suffix of its history is noticed by the next drain.
func TestAnIdleShardIsNotAskedEverythingOnEveryDrain(t *testing.T) {
	t.Parallel()
	world := &idleWorld{rec: ports.ShardRecord{Shard: 1, Gen: 3, NodeReplID: "node-a"}, hot: ports.ShardState{Open: true, Gen: 3}}
	clock := &movingClock{at: time.Unix(1_700_000_000, 0)}
	w, err := NewWriter(metering.Config{BalanceRedisURL: "redis://x", LedgerDSN: "postgres://x"}, Deps{
		Balance: idleHot{w: world}, Books: idleBooks{w: world}, Bus: struct{ ports.Bus }{}, Stream: idleStream{w: world}, Clock: clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	drain := func(times int) {
		for range times {
			if _, err := w.Drain(context.Background(), 1); err != nil {
				t.Fatal(err)
			}
			clock.at = clock.at.Add(100 * time.Millisecond)
		}
	}
	drain(20) // two seconds
	if world.records > 1 || world.stats > 1 {
		t.Fatalf("20 idle drains in 2 s read the shard record %d times and the stream's stats %d", world.records, world.stats)
	}
	if world.nodeIDs != 20 {
		t.Fatalf("the node's replication id was compared on %d of 20 drains", world.nodeIDs)
	}
	clock.at = clock.at.Add(time.Minute)
	drain(1)
	if world.records != 2 || world.stats != 2 {
		t.Fatalf("a minute later they are asked again: record %d, stats %d", world.records, world.stats)
	}
	// Somebody bumped the generation: the hot tier disagrees with what is remembered, so the books are asked at once.
	world.rec.Gen, world.hot.Gen = 4, 4
	drain(1)
	if world.records != 3 {
		t.Fatalf("a hot generation that disagrees with the remembered record: read %d times in all, want 3", world.records)
	}
}
