// What a customer has, and the three things an operator may do about it: correct the balance, lift a block, rebuild the hot account.
import { CreditsPanel, type CreditsSnapshot, type CreditsSource, type LedgerColumn, type Quantity, type Scope } from "@intel-payment/credits-ui";
import { modelColumn, tokensColumn } from "@intel-payment/example-llm-credits/columns";
import { formatDay, formatInstant } from "@intel-payment/example-llm-credits/dates";
import { llmLabels } from "@intel-payment/example-llm-credits/labels";
import { RestCreditsSource } from "@intel-payment/example-llm-credits/wire";
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { parseAmount } from "./input.js";
import { Card, Field, Note, figure, signed } from "./parts.js";
import { Outcome, useConsole, useSubmission } from "./requests.js";

// a correction carries who made it and under which operation; a row that carries more keeps the panel's own listing of all of it
const madeByColumn: LedgerColumn = {
  key: "made-by",
  header: "Correction",
  accepts: (r) => "operation" in r.attributes && Object.keys(r.attributes).every((k) => k === "operation" || k === "actor"),
  render: (r) => (
    <>
      by {String(r.attributes.actor ?? "an operator")}
      <br />
      <code title="Operation id">{String(r.attributes.operation)}</code>
    </>
  ),
};
const columns = [modelColumn, tokensColumn, madeByColumn];
// the panel's words are a customer's; here the reader is the one who can act
const copy = { noRemedy: "Correct or unblock the account from this page." };
const seriesDay = (iso: string) => formatDay(iso, "UTC"); // the series is one point a day of UTC
const NO_NAME = "Your name is needed: every change is recorded against a person.";
const NO_REASON = "A reason is needed: it is kept with the change.";

export interface CustomerViewProps {
  readonly baseUrl: string;
  readonly fetch?: typeof fetch | undefined;
  readonly realm: string | undefined;
  readonly found: { readonly scope: Scope; readonly press: number } | null;
  readonly onFind: (scope: Scope) => void;
}

export function CustomerView({ baseUrl, fetch: f, realm, found, onFind }: CustomerViewProps) {
  const [kind, setKind] = useState(found?.scope.kind ?? "workspace");
  const [id, setId] = useState(found?.scope.id ?? "");
  const [problem, setProblem] = useState<string | null>(null);
  const look = (e: FormEvent) => {
    e.preventDefault();
    if (kind.trim() === "" || id.trim() === "") return setProblem("A kind and an id name a customer.");
    setProblem(null);
    onFind({ kind: kind.trim(), id: id.trim(), ...(realm === undefined ? {} : { realm }) });
  };
  return (
    <>
      <form className="op-card op-search" onSubmit={look}>
        <Field label="Scope kind" value={kind} onChange={setKind} list="op-kinds" />
        <datalist id="op-kinds">
          <option value="workspace" />
          <option value="org" />
          <option value="user" />
        </datalist>
        <Field label="Scope id" value={id} onChange={setId} placeholder="w1" />
        <button type="submit" data-variant="primary">
          Look up
        </button>
        {problem === null ? null : (
          <Note tone="blocked" alert>
            {problem}
          </Note>
        )}
      </form>
      {found === null ? (
        <p className="op-empty">Look up a customer to see their balance and ledger, and to correct, unblock or rebuild their account.</p>
      ) : (
        <Customer key={`${found.press}`} baseUrl={baseUrl} fetch={f} scope={found.scope} />
      )}
    </>
  );
}

function Customer({ baseUrl, fetch: f, scope }: { readonly baseUrl: string; readonly fetch: typeof fetch | undefined; readonly scope: Scope }) {
  const { requests } = useConsole();
  const [balance, setBalance] = useState<Quantity | null>(null);
  const listener = useRef<((s: CreditsSnapshot) => void) | null>(null);
  const source = useMemo<CreditsSource>(() => {
    const rest = new RestCreditsSource({ baseUrl, ...(f === undefined ? {} : { fetch: f }), subscriptionNotices: true });
    const load = async (s: Scope) => {
      const snapshot = await rest.load(s);
      setBalance(snapshot.balance.remaining);
      return snapshot;
    };
    return {
      load,
      moreLedger: (s, cursor) => rest.moreLedger(s, cursor),
      subscribe: (_, onSnapshot) => {
        listener.current = onSnapshot;
        return () => {
          listener.current = null;
        };
      },
    };
  }, [baseUrl, f]);
  // the figures are read again in place: the operator keeps their place on the screen
  const refresh = useCallback(() => {
    source.load(scope).then(
      (s) => listener.current?.(s),
      () => undefined,
    );
  }, [source, scope]);

  const target = `${scope.kind} ${scope.id}`;
  const done = requests.filter((r) => r.target === target && r.realm === scope.realm && r.status === "succeeded").length;
  const seen = useRef(done);
  useEffect(() => {
    if (done === seen.current) return;
    seen.current = done;
    refresh();
  }, [done, refresh]);

  return (
    <div className="op-customer">
      <div className="op-customer-head">
        <h2>
          {scope.kind} <code>{scope.id}</code>
        </h2>
        {scope.realm === undefined ? null : <span className="op-badge">realm {scope.realm}</span>}
        <button type="button" onClick={refresh}>
          Refresh
        </button>
      </div>
      <div className="op-split">
        <div className="op-figures">
          <CreditsPanel source={source} scope={scope} labels={llmLabels} copy={copy} columns={columns} formatTime={formatInstant} formatDay={seriesDay} />
        </div>
        <div className="op-actions">
          <Adjust scope={scope} target={target} balance={balance} />
          <ScopeRepair scope={scope} target={target} title="Unblock" path="/v1/admin/unblock" field="Reason to unblock" button="Unblock" about="Lifts a block-and-flag block, set when a clawback was larger than the balance. An account that is not blocked is left as it is." />
          <ScopeRepair scope={scope} target={target} title="Rebuild the hot account" path="/v1/admin/rehydrate" field="Reason to rebuild" button="Rebuild" about="Rebuilds the figure the gate reads from the books, when it is missing or stale. It moves no credits." />
        </div>
      </div>
    </div>
  );
}

interface Draft {
  readonly amount: Quantity;
  readonly pool: string;
  readonly reason: string;
}

function Adjust({ scope, target, balance }: { readonly scope: Scope; readonly target: string; readonly balance: Quantity | null }) {
  const { actor } = useConsole();
  const [amount, setAmount] = useState("");
  const [pool, setPool] = useState("");
  const [reason, setReason] = useState("");
  const [draft, setDraft] = useState<Draft | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [submission, submit, reset] = useSubmission();
  const sending = submission.state === "sending";

  const review = (e: FormEvent) => {
    e.preventDefault();
    reset();
    setDraft(null);
    const n = parseAmount(amount);
    if (actor === "") return setProblem(NO_NAME);
    if (reason.trim() === "") return setProblem(NO_REASON);
    if (n === null) return setProblem("The amount is a whole number of credits, not zero: 500 adds, -500 removes.");
    setProblem(null);
    setDraft({ amount: n, pool: pool.trim(), reason: reason.trim() });
  };

  const confirm = async () => {
    if (draft === null) return;
    const next = await submit({
      what: [scope.kind, scope.id, draft.pool, draft.amount],
      path: "/v1/admin/adjustments",
      realm: scope.realm,
      body: { reason: draft.reason, scope: { kind: scope.kind, id: scope.id }, ...(draft.pool === "" ? {} : { pool: draft.pool }), amount: draft.amount },
      title: "Adjustment",
      target,
      detail: signed(draft.amount),
    });
    if (next.state === "recorded") {
      setAmount("");
      setPool("");
      setReason("");
    }
    // only a lost answer leaves the reviewed request up, to be sent again exactly as it was
    if (next.state !== "unanswered") setDraft(null);
  };

  return (
    <Card title="Adjust the balance" about="An investigated correction, booked as a grant with the reason admin_adjustment. It cannot be edited or deleted afterwards, only corrected by another.">
      <form className="op-stack" onSubmit={review}>
        <Field label="Amount" value={amount} onChange={setAmount} inputMode="numeric" placeholder="500 or -500" />
        <Field label="Pool (optional)" value={pool} onChange={setPool} />
        <Field label="Reason for the adjustment" value={reason} onChange={setReason} placeholder="Ticket 4412: charged twice" />
        <button type="submit" disabled={sending}>
          Review adjustment
        </button>
      </form>
      {problem === null ? null : (
        <Note tone="blocked" alert>
          {problem}
        </Note>
      )}
      {draft === null ? null : (
        <div className="op-confirm" role="group" aria-label="Confirm the adjustment">
          <p>
            <strong>
              {draft.amount > 0 ? "Add" : "Remove"} {figure(Math.abs(draft.amount))} {Math.abs(draft.amount) === 1 ? "credit" : "credits"} {draft.amount > 0 ? "to" : "from"} {target}
              {draft.pool === "" ? "" : ` (pool ${draft.pool})`}
            </strong>
          </p>
          <Preview balance={balance} amount={draft.amount} />
          <p className="op-hint">
            Reason: {draft.reason}. Recorded as {actor}.
          </p>
          <div className="op-row">
            <button type="button" data-variant="primary" disabled={sending || actor === ""} onClick={() => void confirm()}>
              {submission.state === "unanswered" ? "Send again" : sending ? "Sending…" : "Confirm adjustment"}
            </button>
            <button
              type="button"
              disabled={sending}
              onClick={() => {
                setDraft(null);
                reset();
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      )}
      <Outcome submission={submission} />
    </Card>
  );
}

// what the correction would leave, as far as this page can know: the worker books it, and others may spend meanwhile
function Preview({ balance, amount }: { readonly balance: Quantity | null; readonly amount: Quantity }) {
  if (balance === null) return <p className="op-hint">The balance has not been read, so what this would leave is not shown.</p>;
  if (amount < 0 && -amount > balance)
    return <p className="op-warn">This is more than the balance of {figure(balance)}: the negative-balance policy decides whether the account goes below zero, is written off or is blocked.</p>;
  if (!Number.isSafeInteger(balance + amount)) return null;
  return (
    <p>
      Balance now {figure(balance)}; about {figure(balance + amount)} after this, if nothing else is spent or granted meanwhile.
    </p>
  );
}

function ScopeRepair({ scope, target, title, about, path, field, button }: { readonly scope: Scope; readonly target: string; readonly title: string; readonly about: string; readonly path: string; readonly field: string; readonly button: string }) {
  const { actor } = useConsole();
  const [reason, setReason] = useState("");
  const [problem, setProblem] = useState<string | null>(null);
  const [submission, submit, reset] = useSubmission();
  const send = async (e: FormEvent) => {
    e.preventDefault();
    reset();
    if (actor === "") return setProblem(NO_NAME);
    if (reason.trim() === "") return setProblem(NO_REASON);
    setProblem(null);
    const next = await submit({ what: [scope.kind, scope.id], path, realm: scope.realm, body: { reason: reason.trim(), scope: { kind: scope.kind, id: scope.id } }, title, target });
    if (next.state === "recorded") setReason("");
  };
  return (
    <Card title={title} about={about}>
      <form className="op-stack" onSubmit={(e) => void send(e)}>
        <Field label={field} value={reason} onChange={setReason} />
        <button type="submit" disabled={submission.state === "sending"}>
          {button}
        </button>
      </form>
      {problem === null ? null : (
        <Note tone="blocked" alert>
          {problem}
        </Note>
      )}
      <Outcome submission={submission} />
    </Card>
  );
}
