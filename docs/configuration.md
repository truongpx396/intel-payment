# Configuration

Two layers, and the split is deliberate:

- **Deployment config** (env → `Config` structs) — infrastructure and policy. Changing it needs a restart.
- **Realm config** (Postgres rows, written through the admin API) — rate cards, ceilings, pools, plans, entitlements, provider accounts, event endpoints. Changing it needs **nothing**: the database audits the change and signals every cache in the same transaction.

Anything a host might want to change without waiting on this service's release cycle is in the
second layer. That is what "highly configurable" means here: not more env vars, but the
commercially volatile things living in tables.

---

## Deployment configuration

Every variable maps 1:1 to a `Config` field. The last column is what happens if you get it wrong.

### Identity

| Variable | Default | Failure mode if wrong |
|---|---|---|
| `PAYMENT_REALM` | `default` | The realm a library-mode host acts in. Two products sharing a realm share plans, limits **and an idempotency key space** |

### Stores

| Variable | Default | Failure mode if wrong |
|---|---|---|
| `PAYMENT_BALANCE_REDIS_URL` | — (required) | a single primary (`redis://user:pass@host:6379/0`) or a cluster (`redis+cluster://user:pass@host:6379?addr=host2:6379&addr=host3:6379`); the key layout is cluster-safe either way. The service role's credential — it cannot `FUNCTION LOAD` |
| `PAYMENT_BALANCE_REDIS_DEPLOY_URL` | — | the **deploy role's** credential, used only by `payment-migrate` to install the hot-path functions (`FUNCTION LOAD REPLACE`). Never given to `paymentd` or `payment-worker` |
| `PAYMENT_LEDGER_DSN` | — (required) | — |

> **The balance Redis MUST be `noeviction` with AOF on, MUST NOT be shared with a cache, and MUST
> NOT be reachable by hosts.** An LRU policy silently discards balances and outbox intents; host
> access to it is the ability to mint credits. Hosts receive events through
> [outbound webhooks](../specs/001-metering-billing-core/contracts/outbound-events.md).

### Sharding

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_SHARDS` | `256` | The Redis placement unit: every key of a scope carries its shard's hash tag `{s<n>}`. **Recorded in `hot_config` on first start**; a process configured differently refuses to start. Changing it is a planned reshard (freeze → drain → bump → unfreeze), see [operations.md](./operations.md#resharding) |

### Bus

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_BUS` | `redis_streams` | `redis_streams` \| `nats_jetstream`. `paymentd` only. Money intents live in the Redis outbox either way, and `paymentd` and `payment-worker` always talk to each other over Redis streams: with `nats_jetstream`, `paymentd` **also** publishes its announcements (`<prefix>.warn`, `<prefix>.blocked`, `<prefix>.webhook.received`) to JetStream. What `payment-worker` announces (`balance.low`, `payment.*`, `entitlement.*`) is on Redis only |
| `PAYMENT_BUS_URL` | — | Required for JetStream. A server that cannot be reached at start stops the service; one lost later is retried every 2 s for as long as the process runs, each change logged and counted (`metering_bus_connection_events_total`). If the server closes the connection for good (refused credentials), `/readyz` answers not ready |
| `PAYMENT_SUBJECT_PREFIX` | `billing` | Fit into a host's existing namespace |
| `PAYMENT_BUS_RETENTION` | `168h` | Acked entries kept this long, then trimmed. Streams only |
| `PAYMENT_BUS_MAX_LEN` | `1000000` | Per-stream cap. At the cap the hot function refuses with backpressure and `Record` defers to the journal — nothing is trimmed or dropped |
| `PAYMENT_BUS_MAX_ATTEMPTS` | `5` | Deliveries before a message goes to the DLQ, where `payment-worker` parks it in `dead_letters` and pages (an intent is parked into suspense instead) |
| `PAYMENT_BUS_ACK_WAIT` | `30s` | In-flight reclaim threshold (`XAUTOCLAIM` / ack-wait) |

### Settlement durability

| Variable | Values | Default | Decides |
|---|---|---|---|
| `PAYMENT_SETTLEMENT` | `outbox` · `journal` | `outbox` | Whether an intent's first durable home is Redis (sub-ms) or Postgres (+1 synchronous insert) |
| `PAYMENT_HOT_ACK_WAIT` | `none` · `aof_local` · `aof_replica` | `none` | Outbox only: wait for `WAITAOF` before acknowledging. **Latency depends on `appendfsync`**: under `always` it is one group-committed fsync; under `everysec` a call waits for the next fsync tick — **up to ~1 s, measured** — so `PAYMENT_RECORD_TIMEOUT` must exceed it or every acknowledgement is refused (and the charge journaled). Prefer `appendfsync always` with `aof_local`/`aof_replica`, or `Settlement=journal` |
| `PAYMENT_LEDGER_GRANULARITY` | `event` · `rollup` | `event` | One ledger row per event, or per batch with per-event detail archived — see the [scale envelope](../specs/001-metering-billing-core/plan.md#scale-envelope) |
| `PAYMENT_DRAIN_BATCH` | | `500` | Intents booked per writer transaction |

**What `outbox` can lose, stated exactly.** A Redis crash or asynchronous failover can lose the most
recent *acknowledged* intents **together with their balance change** — Redis persists a function's
effects as one unit — so no reconcile can see it. That is silent **under-billing**, never
double-billing, bounded by the AOF fsync interval (≤ 1 s with `everysec`) or the replication lag.
`aof_local` removes the crash case, `aof_replica` the failover case, `journal` all of it. The opposite
case — the books ahead of a rolled-back Redis — loses nothing: it is detected and the shard is rebuilt.

### Idempotency

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_HOT_IDEM_TTL` | `24h` | Hot guard lifetime. MUST NOT exceed the window below. A replay after it is still caught, by the writer, and reversed through suspense (`metering_late_replay_total`) |
| `PAYMENT_USAGE_IDEM_WINDOW` | `72h` | The durable usage dedup window. **MUST exceed every producer's retry horizon** — usage older than it is refused as `stale_event`, never charged twice |
| `PAYMENT_IDEM_SAFETY_MARGIN` | `1h` | `Record` refuses `occurred_at` older than window − margin |
| `PAYMENT_MAX_CLOCK_SKEW` | `5m` | `Record` refuses `occurred_at` this far in the future |

Grants, refunds, transfers and adjustments are guarded **permanently** — they are rare, and they mint
or move money.

### Reconciliation & recovery

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_RECONCILE_INTERVAL` | `5m` | Incremental: scopes booked since the last run. Cost follows activity, not history |
| `PAYMENT_RECONCILE_FULL_SWEEP_INTERVAL` | `24h` | Every scope |
| `PAYMENT_RECONCILE_TOLERANCE` | `0` | `\|drift\|` at **equal sequence numbers** above this pages. In-flight intents are never drift, so `0` is the right value, not a noisy one |
| `PAYMENT_GAP_TIMEOUT` | `2m` | A sequence gap older than this pages |
| `PAYMENT_TRANSFER_REDRIVE` | `30s` | A transfer in transit longer than this is re-driven (`payment-worker`) |

### Worker (`payment-worker`)

The worker reads every engine variable above, and these. It does not read the transport or auth variables.

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_DRAIN_INTERVAL` | `250ms` | How long a shard with nothing to book waits before it first looks again. A shard with work does not wait. Must be positive |
| `PAYMENT_DRAIN_IDLE_MAX_INTERVAL` | `2s` (or `PAYMENT_DRAIN_INTERVAL` if that is longer) | The wait doubles with each empty look, up to this, and starts over at work: the longest an entry written to an idle shard waits to be booked. Not below `PAYMENT_DRAIN_INTERVAL`. Idle load is roughly `PAYMENT_SHARDS` × a few Redis round trips per wait; a shard's record is re-read from Postgres every 5 s and its outbox measured every 15 s; the node's replication id is compared on every look |
| `PAYMENT_OWNERSHIP_RETRY` | `2s` | How often shards it does not own are tried, and the locks it holds are checked. A stopped or dead worker's shards are taken over within about this long. Must be positive |
| `PAYMENT_JOURNAL_REPLAY_INTERVAL` | `5s` | How often usage journalled during a hot-tier outage is replayed. Must be positive |
| `PAYMENT_SHUTDOWN_TIMEOUT` | `30s` | How long a stop waits for the batch in hand. Must be positive |
| `PAYMENT_WORKER_ADDR` | `:9091` | `/healthz` and `/metrics` for the worker process — the outbox, suspense and transfer gauges are exported here, not by `paymentd` |

`PAYMENT_BUS=nats_jetstream` is refused by the worker: it drains the Redis outbox. **A worker holds one PostgreSQL
connection for every shard it owns** (a session advisory lock lives on its connection), so `PAYMENT_SHARDS` bounds
its connection use — the pool is sized `PAYMENT_SHARDS` + 16 — and the server's `max_connections` must allow it (the
compose stack sets 400 for the default 256). Replicas divide the shards (at most `ceil(shards / running workers)` each),
but a worker left on its own takes them all, so size for that.
| `PAYMENT_TRANSFER_TRANSIT_ALARM` | `5m` | …and longer than this pages |

### Hot-path safety

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_ADMIT_TIMEOUT` | `250ms` | Generous. Co-located, set ~50 ms |
| `PAYMENT_RECORD_TIMEOUT` | `500ms` | Settlement is off the user's critical path |
| `PAYMENT_ADMIT_FAIL_POLICY` | `fail_closed` | `fail_open` serves work while the hot tier is unavailable; its usage is journaled and metered on recovery, and every occurrence is counted |
| `PAYMENT_REQUIRE_MAX_COST` | `false` | `true` rejects an `Admit` with no cost bound. Turn it on once `metering_admit_uncapped_total` is flat at zero |
| `PAYMENT_MAX_OPERATION_AMOUNT` | `1125899906842624` (2^50) | The largest single operation; keeps hot-tier arithmetic exact |

### Money policies

| Variable | Values | Default | What it decides |
|---|---|---|---|
| `PAYMENT_NEGATIVE_BALANCE_POLICY` | `allow_debt` · `clamp_to_zero` · `block_and_flag` | `clamp_to_zero` | What a refund past consumed credits does, per pool. A floor always books a `writeoff` row and never forgives debt that already existed |
| `PAYMENT_CREDIT_EXPIRY` | `off` · `lots_fefo` | `off` | Whether grants expire. With `lots_fefo` each grant is a lot and the one that lapses soonest is spent first (lots that never lapse last). `lots_fifo`, the name this mode had before it drew by expiry, is refused at start-up |
| `PAYMENT_PLAN_CHANGE_POLICY` | `at_period_end` · `immediate_prorate` · `immediate_no_prorate` | `at_period_end` | Mid-period upgrade/downgrade (`paymentd`). Proration is the provider's math |
| `PAYMENT_TAX_STRATEGY` | `provider_managed` · `none` | `provider_managed` | **Who computes tax** (`paymentd`). There is no compute-it-here mode. `external_hook` is a real strategy of the library, but needs the host's own tax service, which the binary has no way to be given: it is refused at start rather than run with nobody computing tax |

### Payments

Read by `paymentd` (the webhook door) and `payment-worker` (everything after it); both check the whole of it at start and name every variable that is wrong.

| Variable | Default | Failure mode if wrong |
|---|---|---|
| `PAYMENT_PAYPAL_VERIFY_PER_SECOND` | `10` | PayPal verifies a delivery by being asked, and the webhook route is anyone's to post to: this is how many of one account's deliveries are sent to PayPal each second, with five seconds' worth at once, **in each process**. Past it a delivery is answered `503` and PayPal sends it again. 1 to 1000; raise it if `billing_webhook_refused_total{reason="throttled"}` rises on your own traffic |
| `PAYMENT_WEBHOOK_MAX_PARKED` | `1000` | How many deliveries nobody could verify (PayPal unreachable) one account holds, waiting to be tried again. Past it a new one is answered `503` and the provider sends it again. At least 1 |
| `PAYMENT_WEBHOOK_TOLERANCE` | `5m` | How far a signature's timestamp may be from **when the delivery arrived**. Positive, at most `1h`: nothing rejects every delivery, and a wider window makes a captured delivery replayable for that long. A parked delivery is judged as of its arrival, so an outage longer than this does not turn it into a replay |
| `PAYMENT_WEBHOOK_TICK_INTERVAL` | `5s` | `payment-worker`: how often the webhook inbox is worked and parked deliveries are verified again. A customer who has paid waits at most this long for their credits. Positive, at most `1m` |

### Selling

Read by `paymentd`, which serves the host's `/v1` payment routes (plans, checkout, subscription, portal, auto-recharge, payments, fulfilment). Checked at start like the rest.

| Variable | Default | Failure mode if wrong |
|---|---|---|
| `PAYMENT_CHECKOUT_RETURN_HOSTS` | *(empty)* | Comma-separated hosts (`host` or `host:port`, no scheme or path) a checkout's `success_url`/`cancel_url` and a portal's `return_url` may name; compared case-insensitively. A return URL is where a buyer is sent after paying, so a deployment that knows its hosts should list them. **Empty accepts any `https` host**, and `paymentd` says so in a warning at every start until hosts are listed. An entry that is a URL, has a path, or is empty stops the service at start |

### Dunning

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_DUNNING_GRACE_DAYS` | `7` | `payment-worker`: entitlements hold this long after a failed payment. A whole number of days, 1–365; `0` would silently become the default, so it is refused |
| `PAYMENT_UNDERPAYMENT_POLICY` | `hold_zero` | `payment-worker`: `hold_zero` · `hold` · `grant`. What a verified payment that settled for **less than its plan costs** comes to. Credits come from the plan, never from the amount, so a coupon that takes a $10.00 pack to $5.00 still grants the pack. `hold_zero` holds only a payment of **nothing** (a trial invoice, a coupon of 100%) and grants a discount; `hold` holds everything below the price (for a deployment that never runs a coupon); `grant` holds nothing (for one that uses a provider trial as free credits). A held payment grants nothing, is retried and pages when its retries run out; each outcome is counted on `billing_payment_underpaid_total`. An unknown value stops the service at start |
| `PAYMENT_DUNNING_SUSPEND_AFTER_DAYS` | `14` | Suspension after grace. **Not read**: entitlements lapse when the grace window ends, and no suspension stage after it is built |

### Entitlements

What a plan unlocks — keys, the plans' entitlements, the free tier, overrides — is data behind the database, not configuration. Two settings remain:

| Variable | Default | Meaning |
|---|---|---|
| `PAYMENT_ENTITLEMENT_CACHE_TTL` | `30s` | `paymentd`: how long a resolution is kept. It is what a **lost announcement costs** — a change is normally visible at once, evicted by `<prefix>.entitlement.<tag>` and `<prefix>.config.<realm>` — so it is bounded: at most `10m`. An entry never outlives the grace window or the override expiry it was built from, whatever this is. `0s` turns the cache off and every check reads the database |
| `PAYMENT_INSTANCE_ID` | the hostname | `paymentd`: this replica's name, which names its bus subscription `entitlement-cache-<id>`. **Every replica needs its own, and it must be stable across restarts** — a shared name would hand each announcement to one replica, and a bus stream is only trimmed up to what every group has acknowledged. 1–63 letters, digits, `.`, `_` or `-`, starting with a letter or digit. A hostname that changes on every restart (a container id) leaves a group behind each time; set this ([operations](operations.md#retiring-a-paymentd-replica)) |

### Retention

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_EVENTS_TICK_INTERVAL` | `5s` | `payment-worker`: how often owed webhooks are sent and the retries past 72 h are ended — the longest a healthy endpoint waits to be told. Positive, at most `1m` |
| `PAYMENT_EVENTS_ALLOW_PRIVATE_ENDPOINTS` | `false` | **Development only.** Lets a webhook be sent to `localhost` (and `http://localhost`). In production the SSRF guard refuses a private, loopback, link-local or IPv4-mapped destination before any request is sent, and the worker logs a warning when this is on. A signing secret is named by `event_endpoints.secret_ref` (`env:NAME` or `file:/path`; several, comma-separated, during a rotation) |
| `PAYMENT_EVENT_RETENTION` | `30d` | Outbound events, kept for `GET /v1/events` to backfill from (the contract's `EventRetention`); `payment-worker` deletes the older ones hourly, and never one something is still owed for. Days (`30d`) or a Go duration (`720h`); **at least `3d`**, the time a failed webhook is retried for, so a host recovering from a full outage still finds its events |
| `PAYMENT_PAYMENT_EVENT_RETENTION` | `90d` | Processed webhook inbox rows, `payment-worker` deletes the older ones hourly. Days (`90d`) or a Go duration (`2160h`); **at least `7d`** — it MUST exceed the longest provider replay window, and past it the permanent grant guard still prevents a double grant. A row not yet processed, parked or dead is never deleted |
| `PAYMENT_LEDGER_ONLINE_RETENTION` | `unlimited` | **Not read.** No binary detaches or archives a ledger partition: the audit reports which are covered by checkpoints (the only ones that may go) and an operator detaches them — see [Backups and retention](operations.md#backups-and-retention). Until one does, the ledger grows without bound (569 bytes a row measured) |
| `PAYMENT_USAGE_ARCHIVE_RETENTION` | `400d` | **Not read.** No binary applies it: per-event detail under `rollup` granularity is kept until an operator removes it |

### Transports & auth

| Variable | Default | Notes |
|---|---|---|
| `PAYMENT_GRPC_ADDR` | `:9090` | Hot path |
| `PAYMENT_HTTP_ADDR` | `:8080` | REST + webhooks + `/healthz` + `/readyz`, and `/metrics` only while this listener is private (loopback or a unix socket) and `PAYMENT_METRICS_ADDR` is unset |
| `PAYMENT_METRICS_ADDR` | — | `host:port` or `unix:/path` of a listener that serves `/metrics` and nothing else. `/metrics` carries no credential (a scraper holds no service token) and names every realm and its traffic, so **it is required whenever `PAYMENT_HTTP_ADDR` can be reached by others — the default `:8080` is — and the service refuses to start without it**, naming the variable. With it set, the API listener does not serve `/metrics` at all. Plain HTTP: put it on a network only the scraper can reach and do not publish its port. Must differ from the REST and gRPC addresses |
| `PAYMENT_SERVICE_AUTH` | `bearer` | `none` \| `mtls` \| `bearer`. **`none` is permitted only on loopback or a Unix socket** |
| `PAYMENT_SERVICE_TOKENS` | — | bearer mode: `<caller-id>:<sha256-hex>:<realms>:<privileges>,…` — realms and privileges (`record`, `grant`, `admin`) each joined with `+`. The **digest** of the token, never the token: a plaintext token, a short or non-hex digest, a caller or a token listed twice, a wildcard realm or an unknown privilege stops the service at start-up. Empty accepts no caller |
| `PAYMENT_SERVICE_CERTS` | — | mTLS mode: `<caller-id>:<certificate common name>:<realms>:<privileges>,…` — same rules. The listener verifies the chain against the private CA; this maps the verified leaf's subject to a caller |
| `PAYMENT_TLS_CERT_FILE` / `PAYMENT_TLS_KEY_FILE` | — | PEM files. With both, REST and gRPC serve TLS; one without the other stops the service at start-up. Required by `mtls`. All three files are read again as connections arrive (at most once a second), so a rotated certificate or CA needs no restart; files that cannot be used leave the last good ones in service, with a warning |
| `PAYMENT_TLS_CLIENT_CA_FILE` | — | `mtls` only: the private CA a caller's certificate must chain to. A certificate is requested of every caller and verified when offered, so a probe with none can still reach `/healthz` and `/readyz`; `/v1/*` then refuses the call as `401` |
| `PAYMENT_LEGACY_429_FOR_LIMITS` | `false` | Restores `429` instead of `409` for spent windows, for a host mid-migration |
| `PAYMENT_SHUTDOWN_TIMEOUT` | `30s` | How long a stop waits for the calls in flight. On `SIGTERM` both listeners stop taking new calls at once, then what was taken is answered (a `Record` settles or is journalled); past this bound the rest is cut, the exit code is 1, and the log says calls were in flight — their callers retry with the same `Idempotency-Key`, which is booked once. A stop can take up to one second longer than this: the entitlement cache's subscription is given that long to stop, then abandoned with a warning. Must be positive. Set it above the longest deploy-time call (`PAYMENT_RECORD_TIMEOUT` is the usual bound) and below the orchestrator's kill grace period |
| `PAYMENT_SHUTDOWN_DELAY` | `0s` | How long `paymentd` goes on serving after `SIGTERM` before it closes its listeners, answering `503` on `/readyz` and `NOT_SERVING` on `grpc.health.v1` for the whole of it. A balancer or a Kubernetes Service learns of a stop seconds after the process does, and new calls in that window are refused without it; about `5s` suits those. `0s` closes at once. Not negative. The kill grace period must cover this **and** `PAYMENT_SHUTDOWN_TIMEOUT` |
| `PAYMENT_REQUEST_TIMEOUT` | `25s` | `paymentd`: the deadline every request's context is given, on every route (`/v1`, the webhook door, the platform). A route that waits on Postgres holds one of a few pooled connections until it is cancelled, and net/http's write timeout closes the connection without cancelling the query, so without it a stalled query outlives the caller and keeps its connection. A request that passes it is answered `504 deadline_exceeded`. Positive and **shorter than 30s**, the time the server allows itself to write a response in (a longer one is refused at start, naming the variable). The hot path has its own deadlines (`PAYMENT_ADMIT_TIMEOUT`, `PAYMENT_RECORD_TIMEOUT`) |
| `PAYMENT_LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error`. Logs are JSON on stderr; `listening` reports the address each transport bound |
| `PAYMENT_OTLP_ENDPOINT` | — | An OTLP/HTTP collector (`http://collector:4318`; `/v1/traces` is added when the URL has no path). Empty is no tracing. With it, `paymentd` gives each REST route, webhook and gRPC call a server span, joins the caller's trace (`traceparent`; a webhook starts its own), adds a span for each Redis command and Postgres statement made inside a call (never a key or a value), and puts `trace_id` and `span_id` on the lines it logs while handling one. Credentials go in `OTEL_EXPORTER_OTLP_HEADERS`, not the URL. `payment-worker` is not traced |
| `PAYMENT_TRACE_SAMPLE_RATIO` | `1` | The share of the traces that start at `paymentd` that are kept, above 0 and at most 1. A caller's own sampling decision is honoured |

An address is `host:port`, or `unix:/path` for a unix socket. `paymentd` reads all of this at start, checks the
whole of it before it dials anything, and stops with exit code 2 naming **every** variable that is wrong (never
echoing a credential). It then refuses to start against a schema that is not at head (`payment-migrate up` first)
or a `PAYMENT_SHARDS` that disagrees with the books. `paymentd healthcheck` exits 0 only while `/readyz` answers
200 — the container healthcheck, since the image has no `curl`.

### Provider secrets

Provider credentials are **realm configuration** (`provider_accounts`), and a row holds only
*references* — never the secret. Two schemes are resolved, at the moment of use and never cached, so a rotated secret takes
effect on the next delivery: `env:NAME` (the variable of that name, in the process that needs it — `paymentd` verifies,
`payment-worker` calls the provider) and `file:/absolute/path` (a mounted secret; it must be a regular file under 64 KiB, and
one trailing line ending is dropped). A reference that cannot be resolved — an unset variable, an unreadable file, any other
scheme — fails closed: the delivery is answered `500` and the provider retries. The referenced
variables live wherever your platform keeps secrets:

| Referenced variable (example) | Notes |
|---|---|
| `STRIPE_SECRET_KEY` / `STRIPE_WEBHOOK_SECRET` | Local HMAC verification |
| `POLAR_ACCESS_TOKEN` / `POLAR_WEBHOOK_SECRET` | Local HMAC verification |
| `PAYPAL_CREDENTIALS` / `PAYPAL_WEBHOOK_ID` | `PAYPAL_CREDENTIALS` is `<client id>:<client secret>` in one value (an account row references one value); `PAYPAL_WEBHOOK_ID` is the webhook's id. **Remote** verification — an API call per webhook; an outage parks deliveries |

---

## Realm configuration (data, no deploy)

Written through the admin API ([rest-api.md § Configuration](../specs/001-metering-billing-core/contracts/rest-api.md#configuration-admin-privilege)).
A direct SQL write also works and is still audited — attributed to the database role — but skips
validation.

| Table | What you change | How often |
|---|---|---|
| `rate_cards` / `rate_card_entries` | rational prices (`credits_per_block` per `block_size` units) and the card's pricer | on repricing — **publish a new version**; the database refuses edits |
| `limits` | the ceilings, **including how many there are**, their subject, window, time zone, and whether the plan sizes them (`max_entitlement`) | on policy change |
| `credit_pools` | pools beyond `general`, their priority and eligible resources | rarely |
| `plans` / `plan_prices` / `plan_provider_prices` | the catalogue, per currency, per provider account; the pool each plan grants into | on a launch |
| `entitlement_keys` / `plan_entitlements` / `realm_defaults` | declared capabilities; what plans and the free tier unlock — including ceiling sizes | on a packaging change |
| `entitlement_overrides` | per-scope exceptions, including a per-customer ceiling | per deal — `reason` and `actor` are `NOT NULL` and not blank, and every write is audited by the database |
| `provider_accounts` | which provider accounts serve which realms, by secret reference | per account |
| `event_endpoints` | where hosts receive signed events | per integration |
| `auto_recharge` / `balance_watches` | per-scope top-up and low-balance notices | per customer |

Three rules make this safe:

1. **Rate cards are insert-only**, by trigger. Editing a price would re-price history and break every dispute replay.
2. **Every change is audited and propagated by the database.** An audit row with before/after, and a `NOTIFY` that every cache listens to — no TTL wait, no deploy.
3. **The ceiling count is data on both sides.** The engine evaluates `[]Limit` and the UI renders `LimitView[]`.

---

## Common shapes

**Free internal metering (no money).** No provider accounts, one `Balance` limit, `TaxStrategy=none`. Enforcement and a ledger, no fiat.

**Prepaid credit packs.** `plans.kind=one_time`, `CreditExpiry=lots_fefo`, a `promo` pool for signup credits, auto top-up offered per customer.

**Seat-based SaaS.** A `seat_day` card for the `table` pricer, `PlanChangePolicy=immediate_prorate`, entitlements carrying the seat quota. Most gating is entitlements, not credits.

**Usage-based API product.** Subject `api_key` on `hourly` + `rolling` limits sized by the plan, `RequireMaxCost=true`, `Settlement=journal` if revenue-loss RPO must be zero.

**Multi-product platform.** One deployment, one realm per product, per-realm cards/limits/plans, provider accounts scoped to their realms, per-realm caller credentials. Nothing crosses.
