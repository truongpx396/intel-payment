# intel-payment

A reusable metering, credits and payments engine: Go 1.26+, Redis for the hot path, Postgres for the books.
**It moves money.** A bug here is a customer charged twice, charged for nothing, or revenue quietly lost.
The authority is the [constitution](.specify/memory/constitution.md) (13 principles) — read it before
changing anything on the money path. Principle XI applies to you: **never say work is done, fixed or
passing without running the check and showing its real output.**

Status is derived, not asserted: [ROADMAP.md](ROADMAP.md) states task counts that CI checks against
`specs/*/tasks.md`. Read it rather than trusting this file. As of writing, the metering core is built and
verified and served by `cmd/paymentd` (gRPC and REST) and `cmd/payment-worker` (the durable writer), and the
payment pipeline is built and served with them: `paymentd` mounts `POST /webhooks/{provider}/{account}`
(`billing/adapters/driving/webhookhttp`) and `payment-worker` runs the processor, the parked-delivery retry, retention
and the auto top-up subscription (`cmd/internal/payments`). The host's payment routes (`/v1/plans`, `/v1/checkout`,
`/v1/subscription*`, `/v1/portal`, `/v1/auto-recharge`, `/v1/payments`, `/v1/fulfilment`) and the admin API (`/v1/admin`: provider
accounts, plans, the provider's prices, customers) are served by `paymentd` (`billing/adapters/driving/paymenthttp`).
The entitlements are built and served too: `GET /v1/entitlements`, `POST /v1/entitlements/check` and gRPC `entitlement.v1`
(`entitlement/adapters/driving`, mounted by `cmd/internal/entitlements`), the same resolution sizing any limit that names a
`max_entitlement`, and `payment-worker` running the config relay that evicts every replica's cache. There is no admin API for
entitlements yet (keys, plans' entitlements, the free tier and overrides are SQL rows, audited by the database). The outbound
events are built and served too: `payment-worker` records what the engine announces (`events/app`), sends it as signed, retried
webhooks (`events/adapters/driven/httpsend`, behind an SSRF guard) and purges it, `paymentd` serves `GET /v1/events`
(`events/adapters/driving/eventshttp`, mounted by `cmd/internal/events`), and `payment-worker` parks every message the bus gave up on
in `dead_letters` and pages once. Event endpoints are SQL rows (no admin API), a replay of a dead letter and a re-drive of a dead
delivery are use cases nothing serves yet (a dead letter's replay is served: see below), and only the event types in `outbound-events.md § What is built` are emitted. `payment-worker` serves all fourteen
scheduled ticks (`app.Ticks`, claimed through `ports.Claimer`; `payment-worker tick <name>` publishes one), including `subdrift`, the sweep that asks each
provider for the current state of every live subscription and repairs a webhook that never arrived (it also runs every six hours), and `usage.rollup`, which keeps the `usage_daily` rollup (and a member-scoped `Breakdown`
read) current — `GET /v1/credits` reads it (the burn rate, a spend series and the breakdown) for the scope's own snapshot, and a member's snapshot carries none. An operator's reconcile, shard recovery, account rehydrate, dead-letter replay and subscription drift sweep, unblock and adjustment are served as `POST /v1/admin/…`: `paymentd` has no writer, so
it records the request (the person, the reason, an `Idempotency-Key`; `admin_operations`, audited by the database) and answers `202`, and `payment-worker` does it and
records how it went (`GET /v1/admin/operations/{id}`). The drift read is served too (`GET /v1/admin/drift`: the recent reconcile runs and the asking realm's findings only), and the credits UI (`ui/`: the `credits-ui` package and its reference binding) is built and tested in jsdom and, in Chromium over a live `paymentd`, by the `ui` Playwright project (with an axe-core audit), and is not published. A reference operator console over `/v1/admin` (`ui/examples/admin-console`, tested the same two ways) covers customers, the catalogue, provider accounts, drift and the repairs; rate cards, limits and pools have no screen. The provider adapters have met their sandboxes once
([docs/sandbox.md](docs/sandbox.md)), not a buyer approving a PayPal order, a paid Polar order or a live account. Do not write code,
docs or comments that imply more or less than that.

## Layout

| Path | What it is |
|---|---|
| `metering/` | The engine, standalone and portable. `domain` → `ports` → `app` → `adapters/{driven,driving}`; `contracts/` holds the conformance suites |
| `billing/` | The payment layer: `domain` → `ports` → `app` → `adapters/{driven (postgres, stripe, polar, paypal), driving (webhookhttp, paymenthttp)}`, and its `contracts/`. It depends on metering's *ports* only |
| `entitlement/` | What a plan unlocks: `domain` → `ports` → `app` → `adapters/{driven (postgres), driving (entitlementhttp, entitlementgrpc, entitlementwire)}`, and its `contracts/`. It depends on metering's *ports* only and never imports `billing` (the two share a schema, and a parity test holds the subscription rule equal). No `if plan == "pro"` anywhere: `scripts/check-no-plan-branches.sh` fails the build |
| `events/` `api/` | `events/` is outbound delivery to hosts: the pure root (envelope, signature, retry schedule, SSRF guard, ids), `app`, `adapters/{driven (postgres, httpsend), driving (eventshttp)}`, and its `contracts/`; `api/` is the wire contract (protobuf, generated Go, OpenAPI). `events/` depends on metering's *ports* only |
| `migrations/` `migrate/` `cmd/payment-migrate` | Forward-only schema and its migrator |
| `specs/001-metering-billing-core/` | `spec`, `plan`, `tasks`, `design-decisions`, and the normative `contracts/` |
| `specs/002-postpaid-invoicing/` | Phase 2 — designed, not built; its schema is a draft that never ships from `migrations/` |
| `ui/` | The browser-facing half: `credits-ui/` (a framework-free `ports.ts` and pure `model.ts`, React components over them, a stylesheet that reads tokens and defines none), `examples/llm-credits/` (the reference binding: every product-specific thing) and `examples/admin-console/` (the operator console over `/v1/admin`, which reuses the binding's wire mapping). An npm workspace on TypeScript 6.0. `.ts` in the package is framework-free by lint rule; `scripts/check-credits-ui.sh` keeps a unit and a colour out of it |
| `integration/` `internal/{pgtest,chaos}` `e2e/` | Testcontainers stack tests, fixtures and fault injection, Playwright |
| `scripts/` `deploy/` | Every verification gate; compose stack, Dockerfile, Redis ACL |

## Commands (`make help` lists them all)

| Run | When |
|---|---|
| `make test` | Always, while working: unit tests and every conformance suite, `-race -shuffle=on` |
| `make test-integration` | Anything touching an adapter, the writer, recovery, migrations (Docker) |
| `make lint` | `golangci-lint` (depguard boundary rules) + `go-arch-lint` |
| `make fuzz` `FUZZTIME=20s` | After touching arithmetic, an encoding, or time logic |
| `make mutation-diff` `REF=origin/main` | Before a PR that changes production Go in `metering/domain`, `metering/app` or the table pricer: do the tests fail when the lines you changed are wrong? For docs, specs, scripts, config, SQL, Lua or other Go it mutates nothing — skip it and say `N/A` ([when it applies](docs/testing.md#when-mutation-testing-applies)) |
| `make verify-red-green` | Before a PR: a failing tests-only commit precedes the change (run on a branch) |
| `make ci` | Before a PR: build, tests, fuzz, integration, lint, portability, boundary, vuln, hot path, deploy. Not `verify-schema`, `verify-clients` (node + python + network), e2e, or the two branch-history gates above |
| `make verify-schema` / `verify-hot-path` / `verify-deploy` | Changed a migration / the Redis Lua / the image or ACL |
| `scripts/check-spec-drift.sh` | Changed any document or contract |
| `make ui-ci` | Changed anything under `ui/`: lint and the boundary guards (and proof each rejects a plant), types, tests, and pack-install-build into an unrelated app (Node ≥ 22.12, network) |

## How work is done here

1. **Test-first, and the evidence is checked.** A production change arrives as a tests-only
   `test(red): <invariant>` commit that *fails on an assertion*, then `fix(green):`/`feat(green):`, then
   optionally `refactor:`. `scripts/verify-red-green.sh` (CI job `red-green`) enforces it. A change that
   cannot be test-driven (rename, dependency bump, formatting, doc comment) says
   `TDD-Exempt: <reason>` on its own line — "hard to test" is never a reason. Write the failing test
   first and commit it alone; a test added afterwards is `test(mutation): …`, never a red commit.
   Detail: [docs/testing.md](docs/testing.md); test rules load from `.claude/rules/go-tests.md`.
2. **Do not weaken a gate to go green.** Mutation thresholds only rise; an `.mutation-equivalents`
   entry is a claim that no test could tell the code from its mutant, not a way to skip writing one;
   no `//nolint` without a reason; never lower a lint or architecture rule. Edits to those files prompt.
3. **The boundary is machine-enforced** (`go-arch-lint`, `depguard`, `make verify-portability`).
   `os.Getenv` only in `cmd/`; no `time.Now` in the core; no float for money; no provider SDK outside
   its adapter; metering never imports billing, entitlement, events or cmd.
4. **Contract and code land in the same commit** (`specs/001-metering-billing-core/contracts/`), and
   `scripts/check-spec-drift.sh` must pass.
5. **Report honestly.** Failing output is pasted verbatim. Mutation numbers come only from a run you
   made; a `TIMED OUT` mutant is never "killed". If you skipped a check, say so.

## Git and PRs

- Work on a branch (`feat/…`, `fix/…`, `chore/…`); **never commit to or push `main`** — a hook refuses it.
  History is PR merges, and the red-green gate can only judge a branch.
- Commit subjects: `test(red): …`, `fix(green): …`, `feat(green): …`, `refactor: …`, `test(mutation): …`,
  `docs: …`, `chore: …`. Open PRs from `.github/pull_request_template.md`: red/green evidence plus the
  pasted output of `make ci` and, when the branch changes Go in a mutation target, `make mutation-diff`
  (otherwise `N/A: <what it changes>` and the check that proves it — never a vacuous "no changed lines" pass).
- **Ask first** before opening, merging or closing a PR, or force-pushing anything — settings prompt for
  these. For a stack of PRs, merge **bottom-up** (lowest into `main`, retarget the next) or squash;
  merging the top one first turns every PR page into the compounded diff.

## Gotchas

- `go.mod` floors Go at 1.26.0; CI runs the latest 1.26.x, local may be newer. Keep Go, actions and
  dependencies current (golangci-lint v2, Node 24 for e2e).
- **gremlins is pinned to v0.6.0**: `scripts/mutation.sh` parses its summary, and gremlins' own `--diff`
  matches nothing for a sub-package, so use the script's scoping rather than the flag.
- Docker is required for integration tests, `verify-hot-path`, `verify-deploy` and `make ci`. A
  Testcontainers Ryuk start-up race ("unexpected container status created") appears when many package
  binaries start at once — rerun before debugging.
- Migrations are forward-only. No release tag exists yet, so `0001`–`0005` are still a baseline corrected
  in place; after the first tag, only additive `NNNN+1`. [migrations/README.md](migrations/README.md).
- Real `.env` files are denied to you; `.env.example` is the configuration reference. Never put a secret
  in a file, a log line, a fixture or a commit.
- `.claude/worktrees/` is git-ignored scratch space for agent worktrees; don't commit it or edit in it
  from the main checkout.
- **Engineering review findings** are in
  [docs/reviews/2026-11-21-go-engineering-review.md](docs/reviews/2026-11-21-go-engineering-review.md): F01–F24 are
  fixed (#67), with what each fix left out; F25 (complexity hot spots) says to split one of those functions when a
  change already touches it.

## This directory's Claude configuration

`.claude/settings.json` holds permissions and four hooks (scripts in `.claude/hooks/`): gofmt on every
Go edit; a Bash guard that refuses commits/pushes on `main`; a Stop gate that runs `go build`, `go vet
-tags=integration` and `check-spec-drift.sh` when the relevant files changed, and blocks once if they
fail; and a SessionStart note on branch and toolchain. `.claude/rules/` holds path-scoped rules
(tests, money core, Redis hot path, migrations, specs and docs, config and secrets). `/pre-pr` runs the
pre-PR checklist; the `constitution-reviewer` agent audits a diff against the principles CI cannot
check. If a hook denies something, fix the cause; do not route around it.
