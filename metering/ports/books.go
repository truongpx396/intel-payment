package ports

import (
	"context"
	"errors"
	"time"

	"github.com/truongpx396/intel-payment/metering/domain"
)

// The durable side. Only the LedgerWriter writes through these (invariant 1); the request tier
// reads booked state for a rehydrate and writes nothing here but the spend journal.

// Watermark is the per-scope record of the highest CONTIGUOUSLY applied hot sequence number.
// Intents are booked in sequence order; a redelivery, a gap and a regression are told apart by this
// plus the idempotency row, never by timing (hot-path-consistency.md §3).
type Watermark struct {
	Exists     bool
	Gen        int64
	AppliedSeq int64
	Blocked    bool // block_and_flag, until an operator clears it
}

// IdemRecord is what a durable guard remembers about the operation that claimed a key.
type IdemRecord struct {
	Fingerprint string
	Gen, Seq    int64 // identifies a redelivery exactly: the same intent has the same (gen, seq)
}

// LedgerRow is one row of the account of record. Delta is signed (D1): negative is consumption.
type LedgerRow struct {
	Scope         domain.Scope
	Pool          domain.Pool
	Delta         domain.Credits
	OperationType string // open vocabulary; engine-reserved: writeoff, expiry, allocation_out, allocation_in, admin_adjustment
	Counterparty  *domain.Scope
	IdemKey       string
	Gen           int64
	SeqFrom       int64
	SeqTo         int64
	EventCount    int // >= 1; more than 1 only in a rollup row

	RateCardVersion string // which card priced it (D6); empty for non-priced rows
	CostMicros      int64
	Resource        string
	RateKey         string
	Quantities      []domain.Quantity
	Subjects        domain.Subjects
	ActorID         string
	Ref             map[string]string
	OccurredAt      time.Time
}

// Suspense reasons and statuses.
const (
	SuspenseDuplicate    = "duplicate"     // a replay that outlived its hot guard
	SuspenseIdemConflict = "idem_conflict" // …with a different fingerprint: also pages
	SuspensePoison       = "poison"        // an intent that cannot be booked
	SuspenseExpiryTrueup = "expiry_trueup" // the unused part of an expiry's upper bound

	SuspenseStatusOpen   = "open"
	SuspenseStatusClosed = "closed"
)

// Durable-guard operations (credit_idem.op) and the usage guard.
const (
	IdemOpGrant      = "grant"
	IdemOpTransfer   = "transfer"
	IdemOpTransferIn = "transfer_in"
	IdemOpExpiry     = "expiry"
	IdemOpCorrection = "correction"
	IdemOpAdjustment = "adjustment"
)

// Engine-reserved ledger operation types. The vocabulary is otherwise open: a host's Reason
// becomes the operation_type of its rows.
const (
	OperationWriteoff   = "writeoff"
	OperationExpiry     = "expiry"
	OperationAllocOut   = "allocation_out"
	OperationAllocIn    = "allocation_in"
	OperationAdjustment = "admin_adjustment"
)

// Suspense is a hot-tier movement the books did not accept (a replay that outlived its hot guard, a
// poison intent, the unused part of an expiry's upper bound). Delta is the HOT movement that was
// not booked, so hot == booked + Σ open suspense holds at every sequence number.
type Suspense struct {
	ID        string
	Scope     domain.Scope
	Pool      domain.Pool
	Delta     domain.Credits
	Reason    string
	Gen, Seq  int64 // the intent that opened it
	IdemKey   string
	Status    string
	CreatedAt time.Time
}

// Lot is a grant's remainder under CreditExpiry=lots_fefo. Lots are maintained by the writer as it
// books in sequence order, so Remaining is exact at the watermark.
//
// Granted = Remaining + Expired + what was consumed (spent, or clawed back). Expired is what expiry
// took out of the lot, kept apart from consumption so that a refund can tell credits the customer
// used from credits they have already lost.
type Lot struct {
	ID        string
	Scope     domain.Scope
	Pool      domain.Pool
	Granted   domain.Credits
	Remaining domain.Credits
	Expired   domain.Credits
	ExpiresAt *time.Time // when the lot lapses; nil = never
	ExpiredAt *time.Time // when it did lapse; nil = it has not
	SourceKey string     // the IdemKey of the grant (or transfer) that opened it
	CreatedAt time.Time
}

// LotReader is the read side of the lots: where a grant's credits stand. It exists for the caller that
// decides how much of a payment a refund can still take back — billing — which may depend on ports only.
type LotReader interface {
	// LotsOf returns the lots that the grant (or transfer) with this key opened in one pool of one scope,
	// lapsed ones included, oldest first. Normally there is exactly one; a grant and a transfer that
	// share a key string open one each, which is why the answer is a list. Remaining is exact at the
	// watermark: usage still in flight has not been booked yet, so it is an upper bound on what a
	// clawback can find. An unknown key is an empty answer, not an error.
	LotsOf(ctx context.Context, scope domain.Scope, pool domain.Pool, sourceKey string) ([]Lot, error)
}

// TransferRecord is a transfer in flight or settled (credit_transfers).
type TransferRecord struct {
	Realm            domain.Realm
	IdemKey          string
	From, To         domain.Scope
	FromPool, ToPool domain.Pool
	Amount           domain.Credits
	Status           string // domain.TransferInTransit | domain.TransferSettled
	CreatedAt        time.Time
	SettledAt        *time.Time
}

// DeadIntent is an intent that exhausted its retry budget. Parked, never dropped (FR-043).
type DeadIntent struct {
	Scope    domain.Scope
	Op       domain.IntentOp
	Gen, Seq int64
	IdemKey  string
	Fields   map[string]string // the raw stream entry, for replay
	Attempts int
	LastErr  string
}

// BookTx is one transaction over ONE scope's books, holding that scope's advisory lock, so two
// writers overlapping during a shard takeover still book each intent once. Everything a booking
// needs is here; nothing else writes these tables.
type BookTx interface {
	Watermark(ctx context.Context) (Watermark, error)
	// SetWatermark upserts the watermark. applied_seq never moves backwards, whatever w says: a
	// regression is booked but must not lower it.
	SetWatermark(ctx context.Context, w Watermark, shard domain.Shard) error

	// UsageIdem probes the dedup window for key: every daily partition from `since` on. It is
	// correct only under this transaction's scope lock, which is why it lives here.
	UsageIdem(ctx context.Context, key string, since time.Time) (IdemRecord, bool, error)
	PutUsageIdem(ctx context.Context, key, fingerprint string, gen, seq int64) error
	// CreditIdem reads the PERMANENT guard for a minting or moving operation.
	CreditIdem(ctx context.Context, op, key string) (IdemRecord, bool, error)
	PutCreditIdem(ctx context.Context, op, key, fingerprint string, gen, seq int64, ledgerID string) error

	// Book appends the rows AND applies each pool's delta to account_credits in the same statement
	// batch, so `balance == SUM(ledger)` is a property of this one call rather than of two that
	// must agree. It returns the ids of the rows, in order.
	Book(ctx context.Context, rows []LedgerRow) ([]string, error)

	// HasSuspenseAt reports whether an entry (open or closed) was opened by the intent (gen, seq):
	// how a redelivered DUPLICATE or POISON intent — which claimed no guard row of its own — is told
	// from a sequence regression.
	HasSuspenseAt(ctx context.Context, gen, seq int64) (bool, error)
	OpenSuspense(ctx context.Context, s Suspense) (string, error)
	CloseSuspense(ctx context.Context, id string) (bool, error)

	OpenLot(ctx context.Context, l Lot) error
	// ConsumeLots draws n credits from the pool's live lots and returns how many it found; a pool
	// with less in lots than n is not an error (grants before lots_fefo was on). The order is the
	// lot that lapses soonest first, lots that never lapse last, ties in grant order (FEFO): spending
	// a lot that will not lapse while one that will sits untouched destroys credits the customer could
	// have used. A non-empty sourceKey (a clawback naming the grant it reverses) puts THAT grant's lot
	// in the pool first; the shortfall past it follows the order above, and a key that matches no lot
	// (a grant from before lots were on) is not an error.
	ConsumeLots(ctx context.Context, pool domain.Pool, n domain.Credits, sourceKey string) (domain.Credits, error)
	// ExpireLot zeroes a lot and returns the EXACT remainder it held at this point in the sequence.
	ExpireLot(ctx context.Context, lotID string) (remaining domain.Credits, found bool, err error)

	OpenTransfer(ctx context.Context, t TransferRecord) error
	// SettleTransfer marks a transfer settled and returns it; found=false if there is none.
	SettleTransfer(ctx context.Context, realm domain.Realm, idemKey string) (TransferRecord, bool, error)

	// SettleJournal marks the spend-journal row for key settled: the intent it carried is booked.
	SettleJournal(ctx context.Context, key string) error
}

// Lease is exclusive ownership of one shard's writer role (a Postgres session advisory lock). It
// releases when Release is called or the session dies, so a crashed worker's shards are taken over.
type Lease interface {
	// Alive reports whether the session that holds the lock is still connected.
	Alive(ctx context.Context) bool
	Release(ctx context.Context) error
}

// Fleet is the writers that are running, which share the shards between them.
type Fleet interface {
	// Join makes this process one of them until it leaves or its session ends.
	Join(ctx context.Context) (Membership, error)
}

// Membership is one writer's place in the Fleet.
type Membership interface {
	// Count is how many writers there are now, this one included.
	Count(ctx context.Context) (int, error)
	Leave(ctx context.Context) error
}

// ShardRecord is the authoritative row of hot_shards; meta:{s<n>} in Redis mirrors it.
type ShardRecord struct {
	Shard      domain.Shard
	Gen        int64
	Frozen     bool
	Reason     string
	NodeReplID string
}

// BookedState is what the books say about one scope, read in one consistent snapshot.
type BookedState struct {
	Watermark Watermark
	Booked    map[domain.Pool]domain.Credits // account_credits
	Suspense  map[domain.Pool]domain.Credits // Σ open suspense deltas
}

// BookUnblock is what the books held when an unblock cleared them, and where they were.
type BookUnblock struct {
	// Cleared is whether the books held the block and no longer do. A scope that is not blocked, and one the books have no watermark for,
	// are false: nothing is written for either.
	Cleared bool
	// AppliedSeq is the scope's applied sequence at the moment of the clear, read under the same lock (0 for a scope with no watermark). It
	// is what the hot account must be at for its block to be cleared too: behind it, the writer has not booked what the hot tier issued.
	AppliedSeq int64
}

// BookUnblocker clears block_and_flag where the books hold it (account_watermarks.blocked): half of an operator's unblock (R112a), the
// other half being the hot account (HotUnblocker). The books go first, so a crash between the two is repaired by asking again.
type BookUnblocker interface {
	// ClearBlocked clears the scope's block under the scope's transaction lock — the lock a booking takes, so a booking in progress
	// finishes first and the clear lands on what it wrote, and the sequence it reports is the one that booking left. Only the block moves:
	// not the applied sequence, not the generation. A scope that is not a scope is domain.ErrInvalid.
	ClearBlocked(ctx context.Context, scope domain.Scope) (BookUnblock, error)
}

// ErrBooksBusy is a booking that could not take a lock in the books in time. It is retried. It says nothing about the
// intent being booked, so no intent is ever parked for it. It stays inside the writer: no caller of the service sees it.
var ErrBooksBusy = errors.New("the books are busy")

// BookStore is the writer's Postgres port.
type BookStore interface {
	BookUnblocker

	// InTx runs fn in one transaction holding scope's advisory lock. An error from fn rolls back. It does not wait
	// for a lock for ever: one not had in time is ErrBooksBusy, whatever the caller's context allows.
	InTx(ctx context.Context, scope domain.Scope, fn func(ctx context.Context, tx BookTx) error) error

	// Acquire tries to take ownership of a shard's writer role. ok=false means another worker has it.
	Acquire(ctx context.Context, shard domain.Shard) (lease Lease, ok bool, err error)

	// HotConfig reads the recorded shard count; ok=false before the first start.
	HotConfig(ctx context.Context) (shards int, ok bool, err error)
	// EnsureHotConfig records the shard count on first start and refuses a different one after: two
	// processes hashing scopes differently keep two sets of books (FR-042).
	EnsureHotConfig(ctx context.Context, shards int) error

	// Shard state (hot_shards). EnsureShard creates the row at generation 1 if absent.
	EnsureShard(ctx context.Context, sh domain.Shard) (ShardRecord, error)
	SetFrozen(ctx context.Context, sh domain.Shard, frozen bool, reason string) error
	// BumpGen raises the generation by one and returns the new one.
	BumpGen(ctx context.Context, sh domain.Shard) (int64, error)
	SetNodeReplID(ctx context.Context, sh domain.Shard, id string) error

	// Transfer reads a transfer by key; found=false if no writer has booked its first leg yet.
	Transfer(ctx context.Context, realm domain.Realm, idemKey string) (TransferRecord, bool, error)

	// Booked reads a scope's watermark, booked balances and open suspense as one snapshot — what a
	// rehydrate installs and what reconcile compares against.
	Booked(ctx context.Context, scope domain.Scope) (BookedState, error)

	// ParkDead records an intent that exhausted its retry budget. It never drops it.
	ParkDead(ctx context.Context, d DeadIntent) error

	WriterBooks
}

// ArchivedEvent is one usage event's full detail, kept per event when the ledger books a rollup.
type ArchivedEvent struct {
	Scope           domain.Scope
	Gen, Seq        int64
	IdemKey         string
	PoolDraws       []domain.PoolDelta
	Credits         domain.Credits
	Resource        string
	RateKey         string
	RateCardVersion string
	Quantities      []domain.Quantity
	Subjects        domain.Subjects
	CostMicros      int64
	OccurredAt      time.Time
}

// UsageArchive is per-event detail behind a rollup ledger (LedgerGranularity=rollup). The default
// adapter is Postgres (usage_events); a columnar store is the scale-out path behind the same port.
type UsageArchive interface {
	// Append stores events idempotently on (scope, gen, seq): a retried batch adds nothing.
	Append(ctx context.Context, events []ArchivedEvent) error
	// Events reads a scope's events in [from, to), oldest first, for re-pricing and breakdowns.
	Events(ctx context.Context, scope domain.Scope, from, to time.Time, limit int) ([]ArchivedEvent, error)
}

// -------------------------------------------------- the writer's wider reads --

// ScopeState is one scope's watermark with its last-booked time, for per-shard sweeps.
type ScopeState struct {
	Scope     domain.Scope
	Watermark Watermark
	UpdatedAt time.Time
}

// ReconcileRecord persists one reconcile run (reconcile_runs) and its findings (reconcile_findings).
type ReconcileRecord struct {
	Run       domain.ReconcileRun
	StartedAt time.Time
}

// AuditRow is one (scope, pool) of the deep audit: booked must equal the checkpoint plus every
// ledger row created after it.
type AuditRow struct {
	Pool              domain.Pool
	Booked            domain.Credits
	CheckpointBalance domain.Credits
	CheckpointThrough time.Time // zero if there is no checkpoint yet
	SumSince          domain.Credits
	LatestRow         time.Time // created_at of the newest ledger row, zero if none
	Advanced          bool      // the checkpoint was moved to LatestRow by this call
}

// SuspenseCount is a gauge value: open suspense entries by realm and reason.
type SuspenseCount struct {
	Realm  domain.Realm
	Reason string
	Count  int64
}

// WriterBooks is what the LedgerWriter's sweeps read beyond a booking transaction: which scopes
// belong to a shard, what reconcile and audit compare, and what is waiting to be finished. Kept
// separate from BookStore so the request tier's dependency stays as narrow as it can be.
type WriterBooks interface {
	// ScopesSince lists a shard's scopes whose watermark changed at or after `since` (the zero time
	// = every scope), in a stable order, resuming after `after`. It is a range scan on
	// (shard, updated_at): its cost follows that shard's activity, not history.
	ScopesSince(ctx context.Context, shard domain.Shard, since time.Time, after *domain.Scope, limit int) ([]ScopeState, error)

	// LastReconcile returns when the shard's last reconcile of this kind started (zero if never).
	LastReconcile(ctx context.Context, shard domain.Shard, kind domain.ReconcileKind) (time.Time, error)
	// SaveReconcile records a run and its findings — one row per scope and pool, never netted.
	SaveReconcile(ctx context.Context, r ReconcileRecord) error

	// InTransit lists transfers that have been in transit since before `olderThan`, oldest first.
	InTransit(ctx context.Context, olderThan time.Time, limit int) ([]TransferRecord, error)
	// OldestInTransit is the age reference for metering_transfer_in_transit_age_seconds; zero if none.
	OldestInTransit(ctx context.Context, realm domain.Realm) (time.Time, error)

	// OpenSuspenseOlderThan lists open entries created before t that still need a correction issued.
	OpenSuspenseOlderThan(ctx context.Context, before time.Time, limit int) ([]Suspense, error)
	SuspenseCounts(ctx context.Context) ([]SuspenseCount, error)

	// DueLots lists lots that have expired by `now` and still hold a remainder.
	DueLots(ctx context.Context, now time.Time, limit int) ([]Lot, error)

	// AuditScope reads, per pool, the figures a deep audit compares — booked balance, the opening
	// checkpoint, and Σ ledger rows after it — in ONE transaction under the scope's lock, so no
	// booking can land between the reads. With advance, it also moves each pool's checkpoint forward
	// to its newest row, but ONLY for a pool it has just verified (booked == checkpoint + Σ since):
	// a checkpoint is a statement that the history behind it has been proved.
	AuditScope(ctx context.Context, scope domain.Scope, advance bool) ([]AuditRow, error)
	// DetachableLedgerPartitions names the credit_ledger partitions every row of which is covered by
	// a checkpoint — the only ones that may be detached and archived (FR-050).
	DetachableLedgerPartitions(ctx context.Context) ([]string, error)
	// DefaultPartitionRows counts rows in a DEFAULT partition (metering_default_partition_rows).
	DefaultPartitionRows(ctx context.Context) (map[string]int64, error)
}

// --------------------------------------------------------- the intent stream --

// Delivery is one stream entry handed to the writer.
type Delivery struct {
	ID       string            // the adapter's entry id
	Fields   map[string]string // the raw entry, kept so a poison entry can be parked whole
	Intent   domain.Intent     // valid only when ParseErr is nil
	ParseErr error             // a malformed entry is parked, never dropped (FR-043)
	Attempts int               // deliveries so far, including this one
	Idle     time.Duration     // how long it sat un-acked before this delivery (0 for a first delivery)
}

// StreamStats describes one shard's outbox.
type StreamStats struct {
	Length            int64         // entries in the stream
	Pending           int64         // delivered and not acked
	OldestPendingAge  time.Duration // metering_outbox_age_seconds
	Undelivered       int64         // entries no consumer has been given yet
	OldestUndelivered time.Duration
}

// IntentStream is the writer's narrow view of the outbox: per-shard, in order, at-least-once. It is
// separate from Bus because the writer needs shard ownership and in-order batches, not a generic
// subscription (bus-subjects.md). Only the hot functions ever WRITE to it.
type IntentStream interface {
	// Read returns up to count deliveries: first the entries a dead consumer left un-acked past
	// minIdle (older entries first, so order survives a takeover), then new ones.
	Read(ctx context.Context, shard domain.Shard, count int, minIdle time.Duration) ([]Delivery, error)
	// Ack acknowledges entries the writer has booked (or parked).
	Ack(ctx context.Context, shard domain.Shard, ids ...string) error
	Stats(ctx context.Context, shard domain.Shard) (StreamStats, error)
	// Trim drops history below the retention floor (billing.trim.tick) and returns how many entries
	// it removed. It NEVER removes an entry that any consumer group has not acknowledged, or that has
	// not been delivered to it: that would delete a money intent.
	Trim(ctx context.Context, shard domain.Shard, keep RetentionPolicy) (removed int64, err error)
}
