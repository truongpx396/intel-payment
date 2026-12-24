# Operator console (reference)

A browser console over `/v1/admin`, for the people who run a deployment: support, billing and on-call. It is a reference
app, like the credits screen beside it ([`../llm-credits`](../llm-credits/)), and reuses that binding's wire mapping,
columns and labels. It is private, not published, and English only.

| View | What an operator does there |
|---|---|
| **Customer** | Look up a scope: balance, limits, spend and ledger. Correct the balance (reviewed, then confirmed), lift a block, rebuild the hot account |
| **Catalogue** | Plans (create, price, put on and off sale), provider-price mappings, provider accounts |
| **Health** | Reconcile runs and this realm's drift findings (each opens its customer). Reconcile, recover a shard, replay a dead letter, sweep subscriptions |
| **Activity** | Every request sent from this page, followed to succeeded or failed; any operation by its id |

## Mounting it

```tsx
<AdminConsole baseUrl="/api/ops" operator={session.user.email} />
```

The page holds no credential (`/v1` is never called from a browser — [rest-api.md](../../../specs/001-metering-billing-core/contracts/rest-api.md)).
**Your backend is the security boundary.** It must:

1. **Authenticate the person and authorise them as an operator** before forwarding anything. The service token has no
   idea who is at the keyboard.
2. Forward only these, one to one, adding a service token with the `record` and `admin` privileges, and the
   `content-type`, `accept` and `idempotency-key` headers:
   - `GET /v1/credits`, `GET /v1/subscription`
   - `GET`, `POST`, `PATCH`, `PUT` under `/v1/admin/plans` and `/v1/admin/provider-accounts`
   - `POST /v1/admin/{adjustments,unblock,rehydrate,reconcile,subdrift}`, `POST /v1/admin/shards/{shard}/recover`,
     `POST /v1/admin/dead-letters/{id}/replay`
   - `GET /v1/admin/operations/{id}`, `GET /v1/admin/drift`
3. **Set `actor` in every write body from its own session**, replacing what the page sent. The `operator` prop hides the
   name field, but a browser's word is not an identity, and the audit trail records `actor` as given.
4. Apply its usual CSRF protection: the requests are authenticated by your session cookie.

Without `operator` the console asks for a name. That is for a trusted, local use only.

It must be served over `https` or from `localhost`: idempotency keys come from `crypto.randomUUID()`.

## What it holds itself to

- Nothing is sent without a name and a reason. An adjustment is shown, with the balance before and after, and then
  confirmed. Recovering a shard says that it freezes it first.
- A `202` is shown as *waiting*, never as done. The worker's answer is what says done or failed.
- One intention keeps one `Idempotency-Key` until the server is known to hold it, so sending again after a lost answer
  books once. **The key lives in the page:** after a reload, check the ledger or the operation before repeating an
  adjustment whose answer you never saw.
- Amounts and prices are read as digits, never through a float. A price is shown as the minor units it will be sent as,
  using the decimals the browser knows for the currency; for a currency your provider treats differently, check that
  figure.
- A secret is named (`env:NAME`, `file:/absolute/path`), never pasted; anything else does not leave the browser.

## Not here

Rate cards, limits and pools (there is no list of limits or pools to show); entitlements and outbound event endpoints
(no admin API yet); linking a provider customer; removing a price; editing a plan's name or order; a list of past
operations or of dead letters (the server has neither, so both are looked up by id).

## Working on it

From `ui/`:

```bash
npm run build -w @intel-payment/credits-ui
npm test -w @intel-payment/example-admin-console
npm run build:host -w @intel-payment/example-admin-console    # the page the browser tests load
```

The browser tests are [`e2e/tests/admin.ui.spec.ts`](../../../e2e/tests/admin.ui.spec.ts), over a real stack
([e2e/README.md](../../../e2e/README.md)).
