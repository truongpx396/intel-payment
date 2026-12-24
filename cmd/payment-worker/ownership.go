package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// A shard given up is offered for takeBackAfter rounds, long enough for a peer to have tried it. One that nobody took
// comes back, and nothing is given up again for keepFor rounds: a peer that is counted but takes nothing must not leave
// shards with no writer.
const (
	takeBackAfter = 2
	keepFor       = 30
)

// shardBooks is what ownership needs of the books.
type shardBooks interface {
	Acquire(context.Context, domain.Shard) (ports.Lease, bool, error)
	ports.Fleet
}

// ownership keeps this worker to its share of the shards, ceil(shards / running workers). A shard is owned through its
// lock; one goroutine per owned shard works it, so a slow shard holds up no other. That only one worker works a shard is
// for order and throughput, never for correctness, so a handover may overlap and a count that fails is not fatal.
type ownership struct {
	books    shardBooks
	shards   int
	log      *slog.Logger
	setOwned func(domain.Shard, bool)
	// work drains one shard until its context ends, then releases the lease.
	work func(context.Context, domain.Shard, ports.Lease)
	wg   *sync.WaitGroup

	member  ports.Membership
	owned   map[domain.Shard]*held
	offered map[domain.Shard]int // given up and released: rounds since
	keep    int                  // rounds left in which nothing is given up
}

type held struct {
	lease   ports.Lease
	cancel  context.CancelFunc
	done    chan struct{}
	leaving bool // told to stop; its lock is not yet released
}

func (o *ownership) run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		o.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// round lets go of what is lost, gives up what is over the share, and takes what is under it.
func (o *ownership) round(ctx context.Context) {
	if o.owned == nil {
		o.owned, o.offered = map[domain.Shard]*held{}, map[domain.Shard]int{}
	}
	o.reap(ctx)
	share := o.share(ctx)
	o.takeBack(ctx)
	o.giveUp(share)
	o.acquire(ctx, share)
}

// stop leaves the fleet first, so that the others raise their share at once, then tells every shard to stop.
func (o *ownership) stop(ctx context.Context) {
	o.leave(ctx)
	for _, h := range o.owned {
		h.cancel()
	}
}

func (o *ownership) leave(ctx context.Context) {
	if o.member != nil {
		_ = o.member.Leave(ctx)
		o.member = nil
	}
}

// share is this worker's part. When the others cannot be counted it is everything, as for a worker alone: two writers on
// a shard is slow and harmless, and a shard with none is neither.
func (o *ownership) share(ctx context.Context) int {
	if o.member == nil {
		m, err := o.books.Join(ctx)
		if err != nil {
			o.log.Warn("could not join the writers; taking every shard that is free", "error", err.Error())
			return o.shards
		}
		o.member = m
	}
	n, err := o.member.Count(ctx)
	if err != nil || n < 1 {
		if err != nil {
			o.log.Warn("could not count the writers", "error", err.Error())
		}
		o.leave(ctx) // joined again next round
		return o.shards
	}
	return (o.shards + n - 1) / n
}

// reap forgets shards whose loop has ended, and lets go of shards whose session is gone: the lock went with it, so
// another worker may already be writing and this one must stop.
func (o *ownership) reap(ctx context.Context) {
	for sh, h := range o.owned {
		select {
		case <-h.done:
			if h.leaving {
				o.offered[sh] = 0
			}
		default:
			if h.leaving || h.lease.Alive(ctx) {
				continue
			}
			o.log.Warn("shard lock lost", "shard", int(sh))
			h.cancel()
			<-h.done
		}
		delete(o.owned, sh)
		o.setOwned(sh, false)
	}
}

// keeping is how many shards are being worked and are to go on being.
func (o *ownership) keeping() (n int) {
	for _, h := range o.owned {
		if !h.leaving {
			n++
		}
	}
	return n
}

// giveUp tells the shards over the share to stop, highest first. Each finishes the batch in hand and releases its lock.
func (o *ownership) giveUp(share int) {
	if o.keep > 0 {
		o.keep--
		return
	}
	excess := o.keeping() - share
	if excess <= 0 {
		return
	}
	o.log.Info("giving up shards to the other writers", "shards", excess, "share", share)
	for i := o.shards - 1; i >= 0 && excess > 0; i-- {
		sh := domain.Shard(i)
		if h := o.owned[sh]; h != nil && !h.leaving {
			h.leaving = true
			o.setOwned(sh, false)
			h.cancel()
			excess--
		}
	}
}

// takeBack takes the shards that were given up and that nobody took.
func (o *ownership) takeBack(ctx context.Context) {
	back := 0
	for sh, rounds := range o.offered {
		if rounds < takeBackAfter {
			o.offered[sh] = rounds + 1
			continue
		}
		delete(o.offered, sh)
		if ok, err := o.take(ctx, sh); ok {
			back++
		} else if err != nil {
			o.log.Warn("could not take a shard back", "shard", int(sh), "error", err.Error())
		}
	}
	if back > 0 {
		o.keep = keepFor
		o.log.Warn("took back shards that no other writer took", "shards", back)
	}
}

func (o *ownership) acquire(ctx context.Context, share int) {
	for i := 0; i < o.shards && o.keeping() < share; i++ {
		sh := domain.Shard(i)
		if ctx.Err() != nil {
			return
		}
		if _, mine := o.owned[sh]; mine {
			continue
		}
		if _, waiting := o.offered[sh]; waiting {
			continue
		}
		if _, err := o.take(ctx, sh); err != nil {
			// The pool or the server is the problem; the rest would fail the same way.
			o.log.Error("could not take shards", "owned", o.keeping(), "of", o.shards, "error", err.Error())
			return
		}
	}
}

// take tries one shard and, if it is free, starts working it.
func (o *ownership) take(ctx context.Context, sh domain.Shard) (bool, error) {
	lease, ok, err := o.books.Acquire(ctx, sh)
	if err != nil || !ok {
		return false, err
	}
	sctx, cancel := context.WithCancel(ctx)
	h := &held{lease: lease, cancel: cancel, done: make(chan struct{})}
	o.owned[sh] = h
	o.setOwned(sh, true)
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		defer close(h.done)
		o.work(sctx, sh, lease)
	}()
	return true, nil
}
