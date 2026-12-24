package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// locks is the shard locks and the fleet of several workers, in memory.
type locks struct {
	mu      sync.Mutex
	held    map[domain.Shard]*shardBooksFake
	members int
	noCount bool
}

type shardBooksFake struct{ l *locks }

func (f *shardBooksFake) Acquire(_ context.Context, sh domain.Shard) (ports.Lease, bool, error) {
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	if _, taken := f.l.held[sh]; taken {
		return nil, false, nil
	}
	f.l.held[sh] = f
	return fakeLease{f.l, sh}, true, nil
}

func (f *shardBooksFake) Join(context.Context) (ports.Membership, error) {
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	f.l.members++
	return fakeMember{f.l}, nil
}

type fakeLease struct {
	l  *locks
	sh domain.Shard
}

func (fakeLease) Alive(context.Context) bool { return true }
func (f fakeLease) Release(context.Context) error {
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	delete(f.l.held, f.sh)
	return nil
}

type fakeMember struct{ l *locks }

func (m fakeMember) Count(context.Context) (int, error) {
	m.l.mu.Lock()
	defer m.l.mu.Unlock()
	if m.l.noCount {
		return 0, errors.New("the database went away")
	}
	return m.l.members, nil
}

func (m fakeMember) Leave(context.Context) error {
	m.l.mu.Lock()
	defer m.l.mu.Unlock()
	m.l.members--
	return nil
}

func worker(t *testing.T, l *locks) *ownership {
	t.Helper()
	wg := &sync.WaitGroup{}
	o := &ownership{
		books: &shardBooksFake{l}, shards: 8, log: slog.New(slog.DiscardHandler), setOwned: func(domain.Shard, bool) {}, wg: wg,
		work: func(ctx context.Context, _ domain.Shard, lease ports.Lease) {
			<-ctx.Done()
			_ = lease.Release(context.WithoutCancel(ctx))
		},
	}
	t.Cleanup(func() { o.stop(context.Background()); wg.Wait() })
	return o
}

// settle runs a round of each worker, waiting for what was told to stop to have stopped.
func settle(rounds int, workers ...*ownership) {
	for range rounds {
		for _, o := range workers {
			o.round(context.Background())
			for _, h := range o.owned {
				if h.leaving {
					<-h.done
				}
			}
		}
	}
}

func TestThreeWorkersDivideEightShardsAndLeaveNoneOver(t *testing.T) {
	t.Parallel()
	l := &locks{held: map[domain.Shard]*shardBooksFake{}}
	a, b, c := worker(t, l), worker(t, l), worker(t, l)
	settle(1, a)
	if a.keeping() != 8 {
		t.Fatalf("alone, a keeps %d of 8", a.keeping())
	}
	settle(4, a, b, c)
	if len(l.held) != 8 || a.keeping() > 3 || b.keeping() > 3 || c.keeping() > 3 {
		t.Fatalf("held %d; a %d, b %d, c %d", len(l.held), a.keeping(), b.keeping(), c.keeping())
	}
}

// A peer that is counted and takes nothing (hung, or out of connections) must not leave shards with no writer.
func TestShardsThatNoPeerTakesComeBack(t *testing.T) {
	t.Parallel()
	l := &locks{held: map[domain.Shard]*shardBooksFake{}}
	a := worker(t, l)
	settle(1, a)
	l.members++ // somebody joined, and does nothing more
	settle(1, a)
	if a.keeping() != 4 || len(l.held) != 4 {
		t.Fatalf("a keeps %d, %d held: want its half", a.keeping(), len(l.held))
	}
	settle(takeBackAfter+2, a)
	if a.keeping() != 8 || len(l.held) != 8 {
		t.Fatalf("%d of 8 shards have a writer", len(l.held))
	}
	settle(keepFor-3, a) // and they are not offered again at once
	if a.keeping() != 8 {
		t.Fatalf("a gave up shards again after %d rounds", keepFor-3)
	}
}

func TestAWorkerThatCannotCountItsPeersTakesEveryFreeShard(t *testing.T) {
	t.Parallel()
	l := &locks{held: map[domain.Shard]*shardBooksFake{}, members: 3, noCount: true}
	a := worker(t, l)
	settle(1, a)
	if a.keeping() != 8 {
		t.Fatalf("a keeps %d of 8", a.keeping())
	}
}
