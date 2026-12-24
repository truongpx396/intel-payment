# Roadmap

Written to be honest about what this is and is not, because a billing system that overstates its
scope gets adopted for jobs it cannot do.

## What this is

**A metering, credits and payment-collection engine**, tuned for one shape: an **internal credit
unit** with **sub-millisecond admission enforcement** on a request hot path. That is the shape of AI
products, API products, and anything where you must refuse work *before* performing it because
performing it costs real money.

## What this is not

It is not a general-purpose billing platform today. If you need **post-paid usage invoicing**
("meter us, invoice us monthly, we pay net-30"), that is Phase 2 below — designed, not built. If you
need **revenue recognition or a general ledger**, that is Phase 3 and is not designed.

**If you do not need credits-as-internal-unit plus hot-path enforcement, you probably want something
else**, and saying so is more useful than pretending otherwise:

| Instead | When |
|---|---|
| **Stripe Billing** | Subscriptions and simple metered usage, no infrastructure, no hot-path enforcement needed. The right default for most teams |
| **Lago** (open source) | Post-paid usage billing with invoices, today, with real code |
| **Orb / Metronome** | Usage billing at scale, managed |
| **OpenMeter** | Usage metering only, no billing |
| **Kill Bill** | Mature, complex subscription billing; JVM |
| **this** | You need an internal credit unit, sub-ms refuse-before-spend on every request, and you want to own the engine |

---

## Phase 1 — Metering, credits & payment collection

**Status: in progress — the foundation, the metering core, the transports and the payment pipeline (webhook door, processor, Stripe/Polar/PayPal adapters, auto top-up) are built and verified; the payment `/v1` routes, the admin API and a first sandbox rehearsal are done too, and so are the entitlements (REST, gRPC, the cache and the plan-sized ceilings); outbound events (signed webhooks and the feed) and the parking of messages the bus gave up on are built too; all fourteen scheduled ticks (the subscription drift sweep that backs up a missed webhook among them) and the `usage_daily` rollup are built, and so are the operator's reconcile, shard recovery, rehydrate, dead-letter replay, drift-sweep, unblock and adjustment requests and the drift read; the credits UI package and its reference binding are built and tested (tested in jsdom, and in Chromium over a live `paymentd` with an axe-core audit; not published), and `GET /v1/credits` serves the burn rate, the spend series and the breakdown from the rollup to the scope's own snapshot (a member's snapshot carries none until the rollup is keyed by member).** → [specs/001-metering-billing-core](specs/001-metering-billing-core/)

Tasks: 214 of 220 done (specs/001-metering-billing-core/tasks.md) — counted by `scripts/check-spec-drift.sh`, which fails CI when this line and the task list disagree.

Prepaid credits in pools, exact rational pricing, the admission gate with subject- and plan-sized
ceilings, the single durable writer with a per-scope sequence watermark, cluster-safe hot-path
functions, reconcile and recovery, idempotency with fingerprints, payment-provider adapters behind a
webhook inbox (refunds, disputes, auto top-up), entitlements, outbound events, an admin API, and the
credits UI package.

**Built and verified today** (Phases 0–1, about 13,700 lines of Go and 9,000 of tests): the schema
(applied and behaviourally asserted on PostgreSQL 16); the reference hot-path functions (Redis 7,
cluster mode); the metering domain, ports and `app` (admit, record, grant, transfer, the writer,
reconcile, recover, expiry, journal); the Redis, Postgres, Redis Streams, NATS JetStream and
OpenTelemetry adapters; the pricers; and the conformance suites that every one of them must pass
(`PricerContract`, `LedgerContract`, `LedgerWriterContract`, `ConsistencyContract`, `BusContract`) —
all in CI.

**A service for the metering core.** `cmd/paymentd` serves it over gRPC and REST behind a service credential
(mTLS or bearer), with an OpenAPI document and clients generated from it, and `cmd/payment-worker` is the sole
durable writer; `make up` runs both beside Postgres and Redis, and the Playwright suite passes against the built
image. It serves metering, payments and entitlements.

**Payments, served.** `paymentd` mounts `POST /webhooks/{provider}/{account}` (signature only: no JWT, no CORS) and
`payment-worker` fulfils what it accepts. A verified delivery is persisted to a Postgres inbox before it is acknowledged
and processed afterwards with leases and retries; a purchase mints credits through `Meter.Grant` exactly once; refunds
are cumulative and take back exactly the credits owed; a chargeback and a won dispute are exact inverses; a failed payment
opens a grace window; and a standing auto top-up instruction charges the saved method when a pool falls under its
threshold, at most `max_per_day` times a day. PayPal verifies each delivery with an API call and parks it when PayPal
cannot answer. A host sells through `/v1/plans`, `/v1/checkout`, `/v1/subscription*`, `/v1/portal`, `/v1/auto-recharge`,
`/v1/payments` and `/v1/fulfilment` (a change is accepted, never reported as made; a checkout names a plan, never a price), and
an operator configures provider accounts, plans, the provider's prices and customers through `/v1/admin`, every change audited.
The adapters have met their sandboxes once ([docs/sandbox.md](docs/sandbox.md)): Stripe and Polar's and PayPal's own, and PayPal's
webhook simulator. That found two defects (an auto top-up that charged the card and granted nothing; a first checkout on a new
Stripe account that failed), both fixed, and 25 real deliveries are now what the adapters are tested against. What is **not**
there: a saved payment method captured automatically from a `setup` checkout, and the parts of the rehearsal a sandbox cannot reach
(see the gap table).

**How it is being built:** test-first, with the evidence checked — a failing tests-only commit ahead
of every production change, fuzz targets for arithmetic, encodings and time, and mutation testing of
the tests themselves ([docs/testing.md](docs/testing.md)). Phases 0–1 were written before that rule
existed; the [hardening record](specs/001-metering-billing-core/tasks.md#hardening-record) says what
was done about it afterwards and what it found.

**Required infrastructure: Redis + Postgres.** The bus defaults to Redis Streams, so there is no
broker to stand up; NATS JetStream is an option for downstream replication.

## Phase 2 — Post-paid usage invoicing

**Status: designed, not started. Depends on Phase 1.** → [specs/002-postpaid-invoicing](specs/002-postpaid-invoicing/)

Tasks: 1 of 47 done (specs/002-postpaid-invoicing/tasks.md) — the one done is the finalize-immutability triggers, in the draft schema and asserted in CI; no Go exists for this phase.

The settlement model most B2B contracts actually use. Adds a `Rater` (pure over the period's event
*set* rather than over one event — which is precisely why it cannot be a smarter `Pricer`),
graduated/volume/package schedules, minimum and prepaid commitments, immutable invoices with
traceable lines, credit notes, discounts with a specified application order, trials, and
quantity-bearing subscriptions.

This is the phase that turns "credit engine" into "billing system", and it is the largest gap between
what a B2B buyer expects and what Phase 1 delivers.

## Phase 3 — Finance-grade

**Status: not designed.** Listed so its absence is a decision rather than an oversight.

- **Double-entry GL export** — an invoice is not a journal entry, and a credit ledger is not a general ledger.
- **Revenue recognition / deferred revenue** — an annual subscription paid up front is recognized monthly. Any company past seed stage needs this, and it is not a small addition.
- **Multi-currency FX** — today prices are set per currency and no rate is applied. Correct, but it limits reach.
- **Tax computation** — still deliberately out of scope; the `TaxStrategy` seam names who does it.

**Recommendation: do not build Phase 3 here.** Export to an accounting system that already does it.
The temptation to grow a billing engine into an ERP is how billing engines become unmaintainable.

---

## Known gaps

Tracked openly rather than discovered later.

| Gap | Phase | Note |
|---|---|---|
| **A member's own spend** | 1 | `paymentd` and `payment-worker` serve the metering engine, the payment pipeline behind the webhook route, the host's payment `/v1` routes, the admin API, the entitlements and the outbound events (`GET /v1/events`, and signed webhooks that `payment-worker` records, sends and purges), and `payment-worker` parks messages the bus gave up on; `payment-worker` serves all fourteen scheduled ticks (`payment-worker tick <name>` publishes one; each is an idempotent claim) and keeps the `usage_daily` rollup current, and `GET /v1/credits` reads it for the scope's own snapshot (a burn rate, a series and a breakdown) but not for a member's, because the rollup is keyed by an actor an ordinary event does not carry, and the operator's requests are served for reconcile, shard recovery, rehydrate, a dead-letter replay, a subscription drift sweep, an unblock and an adjustment (`POST /v1/admin/…`, recorded by `paymentd` and done by `payment-worker`), with the drift read (`GET /v1/admin/drift`) beside them. An unblock and a recovery need the worker that takes the request to own the shard, so with several workers a request can fail and be asked again (not exercised end to end); an adjustment the hot tier did not confirm is run again by the next claim under the same key (up to five attempts) and, if they are spent, fails saying it may have been applied; `admin_adjustment` is reserved by convention only (`/v1/grant` does not refuse it as a `reason`). `payment-worker` drains the Redis outbox only — the JetStream intent path exists in the engine and is refused by the binary — and holds one Postgres connection per shard it owns. The Go Redis adapter loads `hot_path.lua` unchanged, so the cluster-mode verification of the reference functions stays meaningful |
| Credits UI: not published, one browser | 1 | `ui/credits-ui` and `ui/examples/llm-credits` are built: 247 jsdom tests (180 in the package, 67 in the binding), the boundary guards shown to reject what they guard, the package shown to pack, install into an unrelated app and build, and 22 Playwright tests in Chromium over a live `paymentd`, worker and Postgres (the real balance, ceilings, ledger and spend, a ledger paged to its end, a member's view, three widths, and an axe-core audit of ten states that finds nothing) ([specs tasks](specs/001-metering-billing-core/tasks.md), Phases 6 and 6b). **Not done:** nothing is on a registry; only Chromium has run it, against a stand-in host rather than a product's own session, and no screen reader has; a member's view carries no spend until the rollup is keyed by member; the chart has no per-feature toggle (it needs spend per day and per feature, which the server does not serve); `ledger[].idempotent` is not served — a replay writes no row — so the `deduped` tag renders only when a host's source sets it; the spend figures trail the ledger by the rollup's five minutes. A reference operator console over `/v1/admin` (`ui/examples/admin-console`: 118 jsdom and 6 Playwright tests) has **no screen for rate cards, limits or pools**, has never run behind a real host sign-in, and keeps its retry keys only for the life of the page |
| No admin API for event endpoints | 1 | An endpoint is an `event_endpoints` row (its signing secret named by `secret_ref`), audited by the database; `/v1/admin/event-endpoints`, its test event and `/v1/admin/event-deliveries/{id}/redeliver` ([rest-api.md](specs/001-metering-billing-core/contracts/rest-api.md)) are designed, not built. Only the types in [outbound-events.md § What is built](specs/001-metering-billing-core/contracts/outbound-events.md#what-is-built) are emitted |
| No admin API for entitlements | 1 | Keys, plans' entitlements, the free tier and overrides are SQL rows today. Each write is audited by the database and an override is refused without a reason and an actor, however it is written; `Overrides.Put` exists as a use case and nothing serves it. `/v1/admin/entitlement-keys` and `/v1/admin/entitlements/override` ([rest-api.md](specs/001-metering-billing-core/contracts/rest-api.md)) are designed, not built |
| An abandoned cache group stops the bus trimming | 1 | Each `paymentd` replica subscribes to the announcements that evict its entitlement cache under a group of its own (`entitlement-cache-<PAYMENT_INSTANCE_ID>`, the hostname if unset). A bus stream is only trimmed up to what every group has acknowledged, so a group left by a replica retired for good holds it open until it is deleted ([docs/operations.md](docs/operations.md)). Nothing deletes one automatically |
| Provider adapters partly rehearsed | 1 | Rehearsed once against the Stripe and Polar sandboxes and PayPal's sandbox and webhook simulator ([docs/sandbox.md](docs/sandbox.md)). **Still owed before a real order:** PayPal with a buyer approving an order — the v2 capture, refund and reversal shapes, whether `total_refunded_amount` is on every refund, whether a wallet order auto-captures with `ORDER_COMPLETE_ON_PAYMENT_APPROVAL`; a paid Polar order, refund and renewal; PayPal subscriptions; Stripe test clocks (dunning and grace over real time); and a live-mode account's own settings. Polar and PayPal cannot charge a saved method, so auto top-up works on Stripe only; PayPal's `PAYMENT.SALE.REFUNDED` is ignored |
| Saved payment method not captured automatically | 1 | A `setup` checkout saves a method at the provider, but nothing reads it back into the auto top-up instruction: the host passes `payment_method_ref` to `PUT /v1/auto-recharge` itself. Also: a provider's 4xx reaches a host as `500 internal` rather than a `502 provider_error`, and a webhook about a customer not yet linked (`PUT /v1/admin/customers`) is ignored |
| Post-paid invoicing | 2 | Designed, not built |
| Coupons, discounts, trials, quantity subscriptions | 2 | Designed in 002; absent from 001 |
| Invoice generation | 2 | Phase 1 collects payments; it issues no invoices |
| Revenue recognition, GL export | 3 | Not designed. Export instead |
| Client libraries | 1 | Built: a wrapped Go client (`grpcclient`), and TypeScript and Python clients generated from `api/openapi/v1.yaml` — each checked to compile and round-trip an `Admit` by `make verify-clients`. Not published to any registry |
| Active-active multi-region | — | **Out of scope by decision** ([D45](specs/001-metering-billing-core/design-decisions.md)): one home region, Postgres replicated to a DR region, Redis rebuilt from the books |
| GDPR erasure story | 1 | Holds `billing_email` and `actor_id`. Ledger rows must survive an erasure request for audit, so the answer is pseudonymization rather than deletion — designed nowhere yet |
| Retention is the operator's | 1 | Nothing detaches or archives a ledger partition, and `PAYMENT_LEDGER_ONLINE_RETENTION` and `PAYMENT_USAGE_ARCHIVE_RETENTION` are documented as **not read**: the ledger (569 bytes a row measured) and the per-event usage archive grow until an operator removes them. The shard-0 audit reports which ledger partitions are covered by checkpoints and so may be detached ([docs/operations.md](docs/operations.md#backups-and-retention)); the job that does it is not built. What *is* bounded: the usage idempotency guard rotates its daily partitions, and `payment-worker` purges processed webhook events and outbound events past their retention |
| Load tested once, on a laptop | 1 | T130 ([docs/hardening.md](docs/hardening.md)): one Redis primary executes `Admit` at ~2.7× the 50 000/s target and mutations at 34–40k/s against 20 000, its own p99 is tens of microseconds, the writer books ~7 000 events/s steady against 5 000, and no operation was charged twice across ~1.1 million records. **Not shown:** SC-001's p99 at the target load (the machine's Docker path saturates before the design does), Redis Cluster, a production network. Ledger storage measured at 569 bytes a row, not the plan's 400 |
| Security reviewed, partly | 1 | T132 ([docs/hardening.md](docs/hardening.md#t132--security-review)): what a repository can execute was executed against the real binaries and a real Redis (the ACL from outside as six identities, a record-only caller, a cross-realm scope, eight webhook attacks, a direct SQL config change) and every attack was refused. Found and fixed: the compose stack published Postgres, Redis and NATS on every interface, and `paymentd` served `/metrics` with no credential on the API listener (it now serves it on that listener only while the listener is private, and otherwise on `PAYMENT_METRICS_ADDR`, without which it refuses to start on a reachable address; the metrics listener is plain HTTP and keeping it off a public network is still the operator's). **Open:** every checklist item a deployment owns (secret manager, Postgres TLS, a backup restored for real, network policy) is the operator's and is not claimed |
| Runbook exercised, partly | 1 | [docs/operations.md](docs/operations.md) was exercised by T131 and T133 ([docs/hardening.md](docs/hardening.md)): Redis killed, a truncated AOF, drift, a poisoned intent, webhooks at volume with the processor killed, an operator's shard recovery and an empty hot tier rebuilt from the books. That found a page that never cleared (fixed) and a runbook line that described a generation bump that does not happen (corrected). **Not exercised:** the Postgres half of a region failover. **Open finding:** the spend journal's claim query costs the whole backlog, so a large backlog drains slowly |

Migrations are **forward-only by policy**, not by omission — see [migrations/README.md](migrations/README.md).

## Sequencing advice

Build **Phase 1, phases 0–3** before writing another line of specification. The spec-to-code ratio
here is inverted, and designs elaborated this far ahead of implementation get invalidated on contact
with code. The evidence is in this repository twice over:
[D21](specs/001-metering-billing-core/design-decisions.md) — a constraint that turned out not to be
constructible in PostgreSQL — and the second design review ([D29–D46](specs/001-metering-billing-core/design-decisions.md#decisions-from-the-second-design-review)),
whose most serious finding — a hot-path script Redis Cluster refuses outright — was confirmed in
seconds by *running* it. Both were found by executing the design, not by reading it; the remaining
mechanism can only be validated the same way, in code, under load and chaos (T130–T131).
