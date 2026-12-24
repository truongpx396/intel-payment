// What a host's admin proxy returns, in the server's own shapes (metering/adapters/driving/resthandler/adminops.go and
// billing/adapters/driving/paymenthttp/admin.go). Nothing here touches a network.

export interface Call {
  readonly method: string;
  readonly url: URL;
  readonly headers: Headers;
  readonly body: unknown;
}

/** A route answers with a body (200), with `reply(status, body)`, or by throwing — which is a network that lost the answer. */
export type Route = (call: Call) => unknown;

class Reply {
  constructor(
    readonly status: number,
    readonly body: unknown,
  ) {}
}
export const reply = (status: number, body: unknown) => new Reply(status, body);
export const refusal = (status: number, code: string, message: string) => reply(status, { error: { code, message } });

export function fakeFetch(routes: Record<string, Route>) {
  const calls: Call[] = [];
  const fn = async (input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input), "https://ops.example");
    const call: Call = { method: init.method ?? "GET", url, headers: new Headers(init.headers), body: typeof init.body === "string" ? JSON.parse(init.body) : undefined };
    calls.push(call);
    const route = routes[`${call.method} ${url.pathname}`];
    const out = route === undefined ? refusal(404, "not_found", "no such route") : route(call);
    const { status, body } = out instanceof Reply ? out : { status: 200, body: out };
    return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
  };
  return {
    fetch: fn as typeof fetch,
    calls,
    /** The requests that change something. */
    writes: () => calls.filter((c) => c.method !== "GET"),
  };
}

export const BASE = "/api/ops";
export const at = (path: string) => `${BASE}${path}`;

export const operation = (status: string, more: Record<string, unknown> = {}) => ({
  id: "op-1",
  kind: "adjust",
  status,
  realm: "acme",
  params: {},
  actor: "dana",
  reason: "ticket 4412",
  idempotency_key: "k",
  attempts: 1,
  created_at: "2026-12-25T09:00:00Z",
  ...more,
});
export const accepted = (created = true) => reply(202, { created, operation: operation("pending") });

export const creditsWire = {
  scope: { realm: "acme", kind: "workspace", id: "w1" },
  balance: { remaining: 12_480, granted: 15_000, primaryLimitKey: "scope_balance" },
  limits: [{ key: "scope_balance", label: "scope_balance", used: 0, cap: 0, window: "none", warnAtPct: 80, denyCode: "payment_required" }],
  breakdown: [],
  ledger: [{ id: "id-1", operationType: "query", delta: -660, at: "2026-12-24T11:59:59Z", attributes: {} }],
};

export const plansWire = {
  data: [
    {
      code: "pro",
      name: "Pro",
      kind: "subscription",
      credit_allotment: 50_000,
      pool: "general",
      interval: "month",
      active: true,
      sort_order: 1,
      prices: { USD: 2_500, JPY: 3_800 },
      provider_prices: [{ account: "stripe-test", currency: "USD", provider_price_id: "price_123" }],
    },
    { code: "old", name: "Old pack", kind: "one_time", credit_allotment: 10, pool: "general", active: false, sort_order: 2, prices: { USD: 5 }, provider_prices: [] },
  ],
};

export const accountsWire = {
  data: [{ id: "stripe-test", provider: "stripe", realms: ["acme"], mode: "test", secret_ref: "env:STRIPE_SECRET_KEY", webhook_secret_ref: "env:STRIPE_WEBHOOK_SECRET", active: true }],
};

export const driftWire = {
  runs: [
    {
      id: "run-2",
      shard: 3,
      kind: "full",
      started_at: "2026-12-25T06:00:00Z",
      finished_at: "2026-12-25T06:00:02Z",
      scopes_checked: 41,
      in_sync: 40,
      deferred: 0,
      cold: 0,
      regressions: 0,
      drifted: 1,
      abs_drift: 25,
      findings: [{ scope: { kind: "workspace", id: "w9" }, pool: "general", outcome: "drift", hot_seq: 10, applied_seq: 10, hot_balance: 75, expected_balance: 100, drift: -25, healed: true, alarmed: false }],
      findings_total: 1,
    },
    { id: "run-1", shard: 0, kind: "incremental", started_at: "2026-12-25T00:00:00Z", scopes_checked: 7, in_sync: 7, deferred: 0, cold: 0, regressions: 0, drifted: 0, abs_drift: 0, findings: [], findings_total: 0 },
  ],
};

export const standardRoutes: Record<string, Route> = {
  "GET /api/ops/v1/credits": () => creditsWire,
  "GET /api/ops/v1/subscription": () => null,
  "GET /api/ops/v1/admin/plans": () => plansWire,
  "GET /api/ops/v1/admin/provider-accounts": () => accountsWire,
  "GET /api/ops/v1/admin/drift": () => driftWire,
  "GET /api/ops/v1/admin/operations/op-1": () => operation("succeeded", { result: { applied: true, balance: 12_980 } }),
};
