package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/truongpx396/intel-payment/metering"
	"github.com/truongpx396/intel-payment/metering/domain"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// Writer is the ONLY component that writes the account of record (invariant 1, FR-007). It books the
// hot tier's intents in per-scope sequence order, batched, idempotently — and it is where the two
// stores, which never share a transaction, are made to agree (hot-path-consistency.md §3).
//
// One worker owns a shard at a time (Books.Acquire), for ordering and throughput. Correctness does
// NOT rest on that: every booking takes the scope's transaction lock and every effect is guarded by
// a durable idempotency row, so two owners overlapping during a takeover still book each intent once.
type Writer struct {
	cfg metering.Config
	d   Deps
	met ports.Metrics
	reh *rehydrator

	mu   sync.Mutex
	gaps map[domain.Shard]map[string]time.Time // scope tag → when a sequence gap was first seen, by the shard it was seen on
	seen map[domain.Shard]shardSeen            // what was last asked about each shard, and when
}

// A worker looks at every shard it owns several times a second, and there are hundreds. What rarely changes is asked
// again after a while, not on every drain.
const (
	recordFor  = 5 * time.Second  // how long a shard's record is taken as read
	statsEvery = 15 * time.Second // how often an outbox is measured for its gauges
)

type shardSeen struct {
	rec            ports.ShardRecord
	recAt, statsAt time.Time // zero: never
}

// due reports whether something last asked at `at` is to be asked again. A clock that went back makes it due.
func due(now, at time.Time, every time.Duration) bool {
	since := now.Sub(at)
	return at.IsZero() || since >= every || since < 0
}

func (w *Writer) look(shard domain.Shard) shardSeen {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seen[shard]
}

func (w *Writer) note(shard domain.Shard, f func(*shardSeen)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[domain.Shard]shardSeen{}
	}
	s := w.seen[shard]
	f(&s)
	w.seen[shard] = s
}

// forget drops what is remembered of a shard, so that the next drain asks again.
func (w *Writer) forget(shard domain.Shard) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.seen, shard)
}

// record reads the shard's record from the books, and remembers it.
func (w *Writer) record(ctx context.Context, shard domain.Shard) (ports.ShardRecord, error) {
	rec, err := w.d.Books.EnsureShard(ctx, shard)
	if err == nil {
		w.note(shard, func(s *shardSeen) { s.rec, s.recAt = rec, w.d.Clock.Now() })
	}
	return rec, err
}

var _ ports.LedgerWriter = (*Writer)(nil)

// NewWriter validates its dependencies and returns the LedgerWriter.
func NewWriter(cfg metering.Config, d Deps) (*Writer, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("metering config: %w", err)
	}
	cfg = cfg.WithDefaults()
	var errs []error
	if d.Balance == nil || d.Books == nil || d.Stream == nil {
		errs = append(errs, errors.New("the Balance, Books and Stream ports are required"))
	}
	if d.Clock == nil {
		errs = append(errs, errors.New("a Clock is required"))
	}
	if d.Bus == nil {
		errs = append(errs, errors.New("a Bus is required (balance.low events)"))
	}
	if cfg.LedgerGranularity == metering.GranularityRollup && d.Archive == nil {
		errs = append(errs, errors.New("rollup granularity needs a UsageArchive, or per-event detail is lost"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("metering writer: %w", err)
	}
	met := d.Metrics
	if met == nil {
		met = nopMetrics{}
	}
	return &Writer{cfg: cfg, d: d, met: met, reh: newRehydrator(cfg, d, met), gaps: map[domain.Shard]map[string]time.Time{}}, nil
}

// Rehydrate rebuilds a stale or brand-new account from booked + open suspense at applied_seq.
func (w *Writer) Rehydrate(ctx context.Context, s domain.Scope) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return w.reh.Rehydrate(ctx, s)
}

// Drain books a shard's intents in per-scope sequence order, batched, then acknowledges them. A
// redelivery, a gap and a sequence regression are told apart by the watermark plus the idempotency
// row — never by timing. A regression (or a changed replication id) freezes the shard and runs
// Recover before Drain returns.
func (w *Writer) Drain(ctx context.Context, shard domain.Shard) (int, error) {
	return w.drain(ctx, shard, true, w.cfg.AckWait)
}

func (w *Writer) drain(ctx context.Context, shard domain.Shard, mayRecover bool, minIdle time.Duration) (int, error) {
	rec, err := w.syncShard(ctx, shard)
	if err != nil {
		return 0, err
	}
	if mayRecover {
		if reason := w.failedOver(ctx, shard, rec); reason != "" {
			return 0, w.Recover(ctx, shard, reason)
		}
	}
	ds, err := w.d.Stream.Read(ctx, shard, w.cfg.DrainBatch, minIdle)
	if err != nil {
		return 0, err
	}
	var (
		ack       []string
		booked    int
		regressed bool
		errs      []error
	)
	// Malformed entries are parked whole, never dropped (FR-043).
	var byScope = map[string][]ports.Delivery{}
	var order []string
	for _, d := range ds {
		if d.ParseErr != nil {
			if err := w.parkMalformed(ctx, d); err != nil {
				errs = append(errs, err)
				continue
			}
			ack = append(ack, d.ID)
			continue
		}
		tag := d.Intent.Scope.Tag()
		if _, seen := byScope[tag]; !seen {
			order = append(order, tag)
		}
		byScope[tag] = append(byScope[tag], d)
	}
	for _, tag := range order {
		res, err := w.processScope(ctx, shard, byScope[tag])
		ack = append(ack, res.ack...)
		booked += res.booked
		regressed = regressed || res.regressed
		if err != nil {
			errs = append(errs, err)
		}
	}
	if err := w.d.Stream.Ack(ctx, shard, ack...); err != nil {
		errs = append(errs, err)
	}
	w.observe(ctx, shard)
	if regressed && mayRecover {
		errs = append(errs, w.Recover(ctx, shard, "regression"))
	}
	return booked, errors.Join(errs...)
}

// syncShard converges the hot mirror of a shard on hot_shards, which is authoritative: a shard that
// has never been opened (first boot, or a Redis that lost everything) is opened at its recorded
// generation; one left behind by a half-finished bump is caught up. A hot generation AHEAD of
// Postgres means the books were restored from an older backup — the one thing that must not be
// papered over. The record is read from the books when it is stale or the hot tier disagrees with it.
func (w *Writer) syncShard(ctx context.Context, shard domain.Shard) (ports.ShardRecord, error) {
	st, err := w.d.Balance.ShardState(ctx, shard)
	if err != nil {
		return ports.ShardRecord{}, err
	}
	seen := w.look(shard)
	rec := seen.rec
	if due(w.d.Clock.Now(), seen.recAt, recordFor) || !st.Open || st.Gen != rec.Gen {
		if rec, err = w.record(ctx, shard); err != nil {
			return ports.ShardRecord{}, err
		}
	}
	switch {
	case !st.Open:
		if err := w.d.Balance.OpenShard(ctx, shard, rec.Gen); err != nil {
			return rec, err
		}
		if rec.Frozen {
			return rec, w.d.Balance.FreezeShard(ctx, shard, rec.Reason)
		}
	case st.Gen < rec.Gen:
		return rec, w.d.Balance.BumpShard(ctx, shard, rec.Gen)
	case st.Gen > rec.Gen:
		return rec, fmt.Errorf("shard %d: the hot tier is at generation %d but the books at %d — the books were restored from an older backup; refusing to serve", shard, st.Gen, rec.Gen)
	}
	return rec, nil
}

// failedOver reports why the shard must be recovered even though no intent has yet shown a
// regression: the replication id of the node serving it changed, so it may have lost a suffix of
// its history (a restart from a truncated AOF, a failover to a lagging replica).
func (w *Writer) failedOver(ctx context.Context, shard domain.Shard, rec ports.ShardRecord) string {
	id, err := w.d.Balance.NodeID(ctx, shard)
	if err != nil {
		return "" // cannot tell; the sequence check remains
	}
	if id == rec.NodeReplID {
		return ""
	}
	// The remembered record may be behind the books: ask them before calling it a failover.
	if rec, err = w.record(ctx, shard); err != nil {
		return ""
	}
	if rec.NodeReplID == "" {
		if err := w.d.Books.SetNodeReplID(ctx, shard, id); err == nil {
			w.note(shard, func(s *shardSeen) { s.rec.NodeReplID = id })
		}
		return ""
	}
	if id != rec.NodeReplID {
		return "failover: replication id changed"
	}
	return ""
}

// observe exports the shard's outbox depth and the age of its oldest entry, every statsEvery, and the age of the
// oldest sequence gap seen on it, which costs nothing to know.
func (w *Writer) observe(ctx context.Context, shard domain.Shard) {
	l := ports.Labels{"shard": fmt.Sprint(int(shard))}
	if now := w.d.Clock.Now(); due(now, w.look(shard).statsAt, statsEvery) {
		if st, err := w.d.Stream.Stats(ctx, shard); err == nil {
			w.note(shard, func(s *shardSeen) { s.statsAt = now })
			w.met.Gauge(ports.MetricOutboxDepth, st.Pending+st.Undelivered, l)
			age := max(st.OldestPendingAge, st.OldestUndelivered)
			w.met.Gauge(ports.MetricOutboxAge, int64(age.Seconds()), l)
		}
	}

	w.mu.Lock()
	var oldest time.Duration
	now := w.d.Clock.Now()
	for _, since := range w.gaps[shard] {
		oldest = max(oldest, now.Sub(since))
	}
	w.mu.Unlock()
	w.met.Gauge(ports.MetricWriterSeqGap, int64(oldest.Seconds()), l)
}

// ReleaseShard forgets a shard this writer no longer owns: what it saw there is dropped, and the shard's
// gauges go to 0. Another worker books it now and reports it; a value left standing here would hold the
// alert (which takes the maximum over every process) until this one restarted.
func (w *Writer) ReleaseShard(shard domain.Shard) {
	w.mu.Lock()
	delete(w.gaps, shard)
	delete(w.seen, shard)
	w.mu.Unlock()
	l := ports.Labels{"shard": fmt.Sprint(int(shard))}
	for _, name := range []string{ports.MetricWriterSeqGap, ports.MetricOutboxDepth, ports.MetricOutboxAge} {
		w.met.Gauge(name, 0, l)
	}
}

func (w *Writer) noteGap(shard domain.Shard, tag string, gap bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !gap {
		delete(w.gaps[shard], tag)
		return
	}
	if w.gaps[shard] == nil {
		w.gaps[shard] = map[string]time.Time{}
	}
	if _, ok := w.gaps[shard][tag]; !ok {
		w.gaps[shard][tag] = w.d.Clock.Now()
	}
}

// scopeResult is what booking one scope's run of deliveries achieved.
type scopeResult struct {
	ack       []string
	booked    int
	regressed bool
}

// processScope books one scope's deliveries — in sequence order, in one transaction. If the
// transaction fails, each delivery is retried alone so one poison intent cannot hold the rest of its
// scope hostage; one that has used its retry budget is parked (never dropped) and the watermark
// advances past it through a poison suspense entry.
func (w *Writer) processScope(ctx context.Context, shard domain.Shard, ds []ports.Delivery) (scopeResult, error) {
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Intent.Seq < ds[j].Intent.Seq })
	res, err := w.bookRun(ctx, shard, ds)
	if err == nil || len(ds) == 1 {
		if err != nil {
			return w.settleFailure(ctx, shard, ds[0], err)
		}
		return res, nil
	}
	var total scopeResult
	var errs []error
	for _, d := range ds {
		r, err := w.bookRun(ctx, shard, []ports.Delivery{d})
		if err != nil {
			r, err = w.settleFailure(ctx, shard, d, err)
			if err != nil {
				errs = append(errs, err)
				break // later sequence numbers of this scope would only be gaps behind it
			}
		}
		total.ack = append(total.ack, r.ack...)
		total.booked += r.booked
		total.regressed = total.regressed || r.regressed
	}
	return total, errors.Join(errs...)
}

// settleFailure decides what a failed booking means: retry later, or — once the delivery budget is
// spent — park it. Busy books are only ever retried: parking takes no scope lock, so it would succeed
// against a good intent that did nothing but wait behind somebody else.
func (w *Writer) settleFailure(ctx context.Context, shard domain.Shard, d ports.Delivery, cause error) (scopeResult, error) {
	if d.Attempts < w.cfg.MaxAttempts || errors.Is(cause, ports.ErrBooksBusy) {
		return scopeResult{}, fmt.Errorf("book %s seq %d (attempt %d of %d): %w", d.Intent.Scope.Tag(), d.Intent.Seq, d.Attempts, w.cfg.MaxAttempts, cause)
	}
	if err := w.parkPoison(ctx, shard, d, cause); err != nil {
		return scopeResult{}, fmt.Errorf("park %s seq %d: %w (after: %w)", d.Intent.Scope.Tag(), d.Intent.Seq, err, cause)
	}
	return scopeResult{ack: []string{d.ID}, booked: 0}, nil
}

// parkMalformed records an entry that cannot even be parsed. It is kept whole for an operator.
func (w *Writer) parkMalformed(ctx context.Context, d ports.Delivery) error {
	dead := ports.DeadIntent{
		Scope: domain.Scope{Realm: domain.Realm(d.Fields["realm"]), Kind: "unknown", ID: "unknown"},
		Op:    domain.IntentOp("unknown"), IdemKey: d.Fields["idem"], Fields: d.Fields, Attempts: d.Attempts, LastErr: d.ParseErr.Error(),
	}
	if s := (domain.Scope{Realm: domain.Realm(d.Fields["realm"]), Kind: d.Fields["kind"], ID: d.Fields["id"]}); s.Validate() == nil {
		dead.Scope = s
	}
	return w.d.Books.ParkDead(ctx, dead)
}

// parkPoison parks an intent that cannot be booked and opens a poison suspense entry for the hot
// movement it carried, so hot == booked + open suspense still holds and the scope's watermark can
// move past it. Replaying the parked intent later books it and closes the entry.
func (w *Writer) parkPoison(ctx context.Context, shard domain.Shard, d ports.Delivery, cause error) error {
	in := d.Intent
	if err := w.d.Books.ParkDead(ctx, ports.DeadIntent{Scope: in.Scope, Op: in.Op, Gen: in.Gen, Seq: in.Seq, IdemKey: in.IdemKey, Fields: d.Fields, Attempts: d.Attempts, LastErr: cause.Error()}); err != nil {
		return err
	}
	return w.d.Books.InTx(ctx, in.Scope, func(ctx context.Context, tx ports.BookTx) error {
		wm, err := tx.Watermark(ctx)
		if err != nil {
			return err
		}
		if len(in.Draws) == 0 {
			in.Draws = []domain.PoolDelta{{Pool: domain.GeneralPool}}
		}
		for _, dr := range in.Draws {
			if _, err := tx.OpenSuspense(ctx, ports.Suspense{Pool: dr.Pool, Delta: dr.Delta, Reason: ports.SuspensePoison, Gen: in.Gen, Seq: in.Seq, IdemKey: in.IdemKey}); err != nil {
				return err
			}
		}
		if in.Seq == wm.AppliedSeq+1 {
			wm.AppliedSeq, wm.Exists = in.Seq, true
			wm.Gen = max(wm.Gen, in.Gen)
			return tx.SetWatermark(ctx, wm, shard)
		}
		return nil
	})
}
