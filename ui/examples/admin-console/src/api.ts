// The admin wire, mapped once. A browser holds no /v1 credential (rest-api.md): the host's backend proxies these routes behind its own
// sign-in, one to one, under `baseUrl`. Every number that arrives passes the package's quantity(), which refuses a fraction.
import { SnapshotError, quantity, type Int, type Quantity } from "@intel-payment/credits-ui";

/** The server answered and said no. Nothing was recorded. */
export class Refused extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "Refused";
  }
}

/** No answer that can be trusted: the request may or may not have taken effect. */
export class Unanswered extends Error {
  constructor(message: string) {
    super(message);
    this.name = "Unanswered";
  }
}

/** What to tell a person about a read or a write that did not work. */
export function explain(e: unknown): string {
  if (e instanceof Unanswered) return "The server did not answer.";
  // the figure itself is not repeated: a number that cannot be read is not one to act on
  if (e instanceof SnapshotError) return `A figure in the answer is not a whole number (${e.path}), so nothing of it is shown.`;
  return e instanceof Error ? e.message : String(e);
}

export interface Request {
  readonly method: "GET" | "POST" | "PUT" | "PATCH";
  readonly path: string;
  readonly realm?: string | undefined;
  readonly params?: Readonly<Record<string, string>>;
  readonly body?: unknown;
  readonly idempotencyKey?: string;
}

export class AdminApi {
  readonly #base: string;
  readonly #fetch: typeof fetch;
  constructor(baseUrl: string, f?: typeof fetch) {
    this.#base = baseUrl.replace(/\/+$/, "");
    this.#fetch = f ?? ((...a) => globalThis.fetch(...a));
  }

  async call({ method, path, realm, params, body, idempotencyKey }: Request): Promise<unknown> {
    const query = new URLSearchParams(params);
    if (realm !== undefined) query.set("realm", realm);
    const tail = query.toString();
    const headers: Record<string, string> = { accept: "application/json" };
    if (body !== undefined) headers["content-type"] = "application/json";
    if (idempotencyKey !== undefined) headers["idempotency-key"] = idempotencyKey;
    let res: Response;
    try {
      res = await this.#fetch(`${this.#base}${path}${tail === "" ? "" : `?${tail}`}`, { method, credentials: "include", headers, ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
    } catch (e) {
      throw new Unanswered(String(e));
    }
    // a gateway's or the server's own failure says nothing about whether the request was taken
    if (res.status >= 500 || res.status === 408) throw new Unanswered(`HTTP ${res.status}`);
    let out: unknown;
    try {
      out = await res.json();
    } catch {
      if (res.ok) throw new Unanswered("the answer could not be read");
    }
    if (!res.ok) {
      const error = (out as { error?: { code?: unknown; message?: unknown } } | undefined)?.error;
      throw new Refused(res.status, typeof error?.code === "string" ? error.code : "", typeof error?.message === "string" ? error.message : `HTTP ${res.status}`);
    }
    return out;
  }
}

// ── decoding ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────

type Rec = Record<string, unknown>;
const rec = (v: unknown, path: string): Rec => {
  if (typeof v !== "object" || v === null || Array.isArray(v)) throw new Error(`${path}: expected an object`);
  return v as Rec;
};
const list = <T>(v: unknown, path: string, each: (item: Rec, path: string) => T): T[] => {
  if (!Array.isArray(v)) throw new Error(`${path}: expected a list`);
  return v.map((item, i) => each(rec(item, `${path}[${i}]`), `${path}[${i}]`));
};
const str = (v: unknown, path: string): string => {
  if (typeof v !== "string") throw new Error(`${path}: expected a string`);
  return v;
};
const opt = (v: unknown, path: string): string | undefined => (v === undefined || v === null || v === "" ? undefined : str(v, path));
const bool = (v: unknown, path: string): boolean => {
  if (typeof v !== "boolean") throw new Error(`${path}: expected true or false`);
  return v;
};
const int = (v: unknown, path: string): Quantity => quantity(v as number, path);

export type OperationStatus = "pending" | "running" | "succeeded" | "failed";
const STATUSES: readonly string[] = ["pending", "running", "succeeded", "failed"];

export interface Operation {
  readonly id: string;
  readonly kind: string;
  readonly status: OperationStatus;
  readonly actor: string;
  readonly reason: string;
  readonly error?: string | undefined;
  /** The result's plain values, as they came: the record. */
  readonly result: ReadonlyArray<readonly [string, string]>;
  /** What the result means, in sentences, for the kinds that change an account. */
  readonly summary: readonly string[];
}

const grouped = new Intl.NumberFormat("en-US");

// cmd/payment-worker/adminops.go and metering/app/adjust.go say what each result carries
function summarise(kind: string, result: Rec): string[] {
  if (kind === "unblock") return [result.books === true || result.hot === true ? "The block is lifted." : "It was not blocked, so nothing changed."];
  if (kind !== "adjust") return [];
  if (result.replayed === true) return ["It had already been booked by an earlier attempt, so what it moved is not shown here."];
  const said: string[] = [];
  if (result.balance !== undefined) said.push(`The balance is now ${grouped.format(int(result.balance, "operation.result.balance"))}.`);
  const writeoff = result.writeoff === undefined ? 0 : int(result.writeoff, "operation.result.writeoff");
  if (writeoff > 0) said.push(`${grouped.format(writeoff)} could not be covered and was written off.`);
  return said;
}

export function toOperation(v: unknown): Operation {
  const o = rec(v, "operation");
  const status = str(o.status, "operation.status");
  if (!STATUSES.includes(status)) throw new Error(`operation.status: "${status}" is not a status this page knows`);
  const raw = o.result === undefined || o.result === null ? undefined : rec(o.result, "operation.result");
  const kind = str(o.kind, "operation.kind");
  return {
    id: str(o.id, "operation.id"),
    kind,
    summary: raw === undefined || status !== "succeeded" ? [] : summarise(kind, raw),
    status: status as OperationStatus,
    actor: str(o.actor, "operation.actor"),
    reason: str(o.reason, "operation.reason"),
    error: opt(o.error, "operation.error"),
    result: Object.entries(raw ?? {}).flatMap(([key, value]): [string, string][] => {
      const label = key.replace(/_/g, " ");
      if (typeof value === "boolean") return [[label, value ? "yes" : "no"]];
      if (typeof value === "string") return [[label, value]];
      if (typeof value === "number") return [[label, grouped.format(int(value, `operation.result.${key}`))]];
      return [];
    }),
  };
}

export interface Plan {
  readonly code: string;
  readonly name: string;
  readonly kind: string;
  readonly credits: Quantity | null;
  readonly interval?: string | undefined;
  readonly active: boolean;
  readonly prices: ReadonlyArray<readonly [currency: string, minor: Int]>;
  readonly providerPrices: ReadonlyArray<{ readonly account: string; readonly currency: string; readonly id: string }>;
}

export const toPlans = (v: unknown): Plan[] =>
  list(rec(v, "plans").data, "plans.data", (o, path) => ({
    code: str(o.code, `${path}.code`),
    name: str(o.name, `${path}.name`),
    kind: str(o.kind, `${path}.kind`),
    credits: o.credit_allotment === null || o.credit_allotment === undefined ? null : int(o.credit_allotment, `${path}.credit_allotment`),
    interval: opt(o.interval, `${path}.interval`),
    active: bool(o.active, `${path}.active`),
    prices: Object.entries(rec(o.prices ?? {}, `${path}.prices`)).map(([currency, minor]) => [currency, int(minor, `${path}.prices.${currency}`)] as const),
    providerPrices: list(o.provider_prices ?? [], `${path}.provider_prices`, (p, at) => ({ account: str(p.account, `${at}.account`), currency: str(p.currency, `${at}.currency`), id: str(p.provider_price_id, `${at}.provider_price_id`) })),
  }));

export interface Account {
  readonly id: string;
  readonly provider: string;
  readonly realms: readonly string[];
  readonly mode: string;
  readonly secretRef: string;
  readonly webhookSecretRef: string;
  readonly active: boolean;
}

export const toAccounts = (v: unknown): Account[] =>
  list(rec(v, "accounts").data, "accounts.data", (o, path) => ({
    id: str(o.id, `${path}.id`),
    provider: str(o.provider, `${path}.provider`),
    realms: Array.isArray(o.realms) ? o.realms.map((r, i) => str(r, `${path}.realms[${i}]`)) : [],
    mode: str(o.mode, `${path}.mode`),
    secretRef: str(o.secret_ref, `${path}.secret_ref`),
    webhookSecretRef: str(o.webhook_secret_ref, `${path}.webhook_secret_ref`),
    active: bool(o.active, `${path}.active`),
  }));

export interface Finding {
  readonly scope: { readonly kind: string; readonly id: string };
  readonly pool: string;
  readonly outcome: string;
  readonly hot: Quantity;
  readonly expected: Quantity;
  readonly drift: Quantity;
  readonly healed: boolean;
  readonly alarmed: boolean;
}

export interface Run {
  readonly id: string;
  readonly shard: Quantity;
  readonly kind: string;
  readonly startedAt: string;
  readonly scopesChecked: Quantity;
  readonly drifted: Quantity;
  readonly regressions: Quantity;
  readonly findings: readonly Finding[];
  readonly findingsTotal: Quantity;
}

export const toRuns = (v: unknown): Run[] =>
  list(rec(v, "drift").runs, "drift.runs", (o, path) => ({
    id: str(o.id, `${path}.id`),
    shard: int(o.shard, `${path}.shard`),
    kind: str(o.kind, `${path}.kind`),
    startedAt: str(o.started_at, `${path}.started_at`),
    scopesChecked: int(o.scopes_checked, `${path}.scopes_checked`),
    drifted: int(o.drifted, `${path}.drifted`),
    regressions: int(o.regressions, `${path}.regressions`),
    findings: list(o.findings ?? [], `${path}.findings`, (f, at) => {
      const scope = rec(f.scope, `${at}.scope`);
      return {
        scope: { kind: str(scope.kind, `${at}.scope.kind`), id: str(scope.id, `${at}.scope.id`) },
        pool: str(f.pool, `${at}.pool`),
        outcome: str(f.outcome, `${at}.outcome`),
        hot: int(f.hot_balance, `${at}.hot_balance`),
        expected: int(f.expected_balance, `${at}.expected_balance`),
        drift: int(f.drift, `${at}.drift`),
        healed: bool(f.healed, `${at}.healed`),
        alarmed: bool(f.alarmed, `${at}.alarmed`),
      };
    }),
    findingsTotal: int(o.findings_total, `${path}.findings_total`),
  }));
