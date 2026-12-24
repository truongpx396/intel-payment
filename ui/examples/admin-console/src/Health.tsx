// Whether the books and the hot tier agree, what needs a person, and the repairs that can be asked for.
import type { Scope } from "@intel-payment/credits-ui";
import { formatInstant } from "@intel-payment/example-llm-credits/dates";
import { useCallback, useState, type FormEvent, type ReactNode } from "react";
import { toRuns, type Run } from "./api.js";
import { parseCount } from "./input.js";
import { Badge, Card, Choice, Field, Note, Table, figure, signed, useRead } from "./parts.js";
import { Outcome, useConsole, useSubmission, type Ask } from "./requests.js";

export function HealthView({ realm, onOpen }: { readonly realm: string | undefined; readonly onOpen: (scope: Scope) => void }) {
  const { api } = useConsole();
  const read = useCallback(() => api.call({ method: "GET", path: "/v1/admin/drift", realm, params: { limit: "10" } }).then(toRuns), [api, realm]);
  const [runs, reload] = useRead(read);
  const [reason, setReason] = useState("");
  const open = (kind: string, id: string) => onOpen({ kind, id, ...(realm === undefined ? {} : { realm }) });
  return (
    <>
      <Card title="At a glance">{runs.data === undefined ? <p className="op-empty">{runs.error === undefined ? "Reading…" : "Not available."}</p> : <Glance runs={runs.data} />}</Card>
      <Card
        title="Drift"
        about="The last reconcile runs, newest first. Counters cover every realm in the shard; findings are this realm's only."
        actions={
          <button type="button" onClick={reload}>
            Refresh
          </button>
        }
      >
        {runs.error !== undefined ? (
          <Note tone="blocked" alert>
            The drift report cannot be shown: {runs.error}
          </Note>
        ) : runs.data === undefined ? (
          <p className="op-empty">Reading…</p>
        ) : runs.data.length === 0 ? (
          <p className="op-empty">No reconcile run is recorded yet.</p>
        ) : (
          <>
            <Runs runs={runs.data} />
            {runs.data
              .filter((run) => run.findings.length > 0)
              .map((run) => (
                <Findings key={run.id} run={run} open={open} />
              ))}
          </>
        )}
      </Card>
      <div className="op-card">
        <Field label="Reason for the operation" value={reason} onChange={setReason} hint="Asked for every repair below, and kept with it." />
      </div>
      <div className="op-grid">
        <Shards realm={realm} reason={reason.trim()} />
        <Replay realm={realm} reason={reason.trim()} />
        <Sweep realm={realm} reason={reason.trim()} />
      </div>
    </>
  );
}

const needsAttention = (run: Run) => run.findings.filter((f) => !f.healed || f.alarmed).length;

function Tile({ name, value, note, tone = "muted" }: { readonly name: string; readonly value: string; readonly note?: string; readonly tone?: "ok" | "warn" | "blocked" | "muted" }) {
  return (
    <div className="op-tile" role="group" aria-label={name} data-tone={tone}>
      <p className="op-tile-name">{name}</p>
      <p className="op-tile-value">{value}</p>
      {note === undefined ? null : <p className="op-hint">{note}</p>}
    </div>
  );
}

function Glance({ runs }: { readonly runs: readonly Run[] }) {
  const last = runs[0];
  const findings = runs.reduce((n, r) => n + r.findingsTotal, 0);
  const attention = runs.reduce((n, r) => n + needsAttention(r), 0);
  const regressions = runs.reduce((n, r) => n + r.regressions, 0);
  return (
    <div className="op-tiles">
      <Tile name="Last reconcile" value={last === undefined ? "never" : `shard ${last.shard}`} {...(last === undefined ? {} : { note: formatInstant(last.startedAt) })} />
      <Tile name="Findings" value={figure(findings)} note="in the runs shown" />
      <Tile name="Needs attention" value={figure(attention)} note="unhealed or alarmed" tone={attention > 0 ? "warn" : "ok"} />
      <Tile name="Regressions" value={figure(regressions)} note="a regression freezes its shard" tone={regressions > 0 ? "blocked" : "ok"} />
    </div>
  );
}

function Runs({ runs }: { readonly runs: readonly Run[] }) {
  return (
    <Table name="Reconcile runs" head={["Started", "Shard", "Kind", "Checked", "Drifted", "Regressions", "This realm"]}>
      {runs.map((run) => (
        <tr key={run.id}>
          <td>{formatInstant(run.startedAt)}</td>
          <td data-align="end">{run.shard}</td>
          <td>{run.kind}</td>
          <td data-align="end">{figure(run.scopesChecked)}</td>
          <td data-align="end">{figure(run.drifted)}</td>
          <td data-align="end">{figure(run.regressions)}</td>
          <td>{run.findingsTotal === 0 ? "Nothing drifted" : <Badge tone="warn">{figure(run.findingsTotal)} found, below</Badge>}</td>
        </tr>
      ))}
    </Table>
  );
}

function Findings({ run, open }: { readonly run: Run; readonly open: (kind: string, id: string) => void }) {
  return (
    <div className="op-run">
      <h3>
        Findings: shard {run.shard}, {formatInstant(run.startedAt)}
      </h3>
      <Table name={`Findings of shard ${run.shard}`} head={["Scope", "Pool", "Outcome", "Hot", "Books", "Drift", "State"]}>
        {run.findings.map((f) => (
          <tr key={`${f.scope.kind}/${f.scope.id}/${f.pool}`}>
            <td>
              <button type="button" data-variant="link" onClick={() => open(f.scope.kind, f.scope.id)}>
                Open {f.scope.kind} {f.scope.id}
              </button>
            </td>
            <td>{f.pool}</td>
            <td>{f.outcome}</td>
            <td data-align="end">{figure(f.hot)}</td>
            <td data-align="end">{figure(f.expected)}</td>
            <td data-align="end">{signed(f.drift)}</td>
            <td>
              <Badge tone={f.healed ? "ok" : "warn"}>{f.healed ? "healed" : "not healed"}</Badge>
              {f.alarmed ? <Badge tone="blocked">alarmed</Badge> : null}
            </td>
          </tr>
        ))}
      </Table>
      {run.findingsTotal > run.findings.length ? <p className="op-hint">And {figure(run.findingsTotal - run.findings.length)} more findings not listed.</p> : null}
    </div>
  );
}

// every repair is the same act: a named person, a reason, a key, and then a wait for the worker
function useRepair(reason: string) {
  const { actor } = useConsole();
  const [problem, setProblem] = useState<string | null>(null);
  const [submission, submit, reset] = useSubmission();
  const check = (missing: string | null): boolean => {
    reset();
    const why = actor === "" ? "Your name is needed: every repair is recorded against a person." : reason === "" ? "A reason is needed: it is kept with the repair." : missing;
    setProblem(why);
    return why === null;
  };
  return { problem, submission, submit, check };
}

function Repair({ title, about, problem, submission, children }: { readonly title: string; readonly about: string; readonly problem: string | null; readonly submission: ReturnType<typeof useSubmission>[0]; readonly children: ReactNode }) {
  return (
    <Card title={title} about={about}>
      {children}
      {problem === null ? null : (
        <Note tone="blocked" alert>
          {problem}
        </Note>
      )}
      <Outcome submission={submission} />
    </Card>
  );
}

interface RepairProps {
  readonly realm: string | undefined;
  readonly reason: string;
}

function Shards({ realm, reason }: RepairProps) {
  const [shard, setShard] = useState("");
  const [kind, setKind] = useState("incremental");
  const [freezing, setFreezing] = useState<number | null>(null);
  const { problem, submission, submit, check } = useRepair(reason);
  const read = (): number | null => {
    const n = parseCount(shard);
    setFreezing(null);
    return check(n === null ? "The shard is a whole number from zero." : null) ? n : null;
  };
  const reconcile = (e: FormEvent) => {
    e.preventDefault();
    const n = read();
    if (n !== null) void submit({ what: [n, kind], path: "/v1/admin/reconcile", realm, body: { reason, shard: n, kind }, title: "Reconcile", target: `shard ${n}`, detail: kind });
  };
  const recover = async () => {
    if (freezing === null) return;
    const ask: Ask = { what: [freezing], path: `/v1/admin/shards/${freezing}/recover`, realm, body: { reason }, title: "Recover", target: `shard ${freezing}` };
    if ((await submit(ask)).state !== "unanswered") setFreezing(null);
  };
  return (
    <Repair title="Reconcile and recover" about="Reconcile compares the hot tier with the books. Recover freezes a shard, drains it and rebuilds it." problem={problem} submission={submission}>
      <form className="op-stack" onSubmit={reconcile}>
        <Field label="Shard" value={shard} onChange={setShard} inputMode="numeric" />
        <Choice label="Kind" value={kind} onChange={setKind} options={[["incremental", "incremental"], ["full", "full"]]} />
        <div className="op-row">
          <button type="submit">Reconcile</button>
          <button type="button" data-variant="danger" onClick={() => setFreezing(read())}>
            Recover
          </button>
        </div>
      </form>
      {freezing === null ? null : (
        <div className="op-confirm" role="group" aria-label="Confirm the recovery">
          <p>
            <strong>Recovering shard {freezing} freezes it:</strong> every spend on it is refused until it has been rebuilt from the books.
          </p>
          <div className="op-row">
            <button type="button" data-variant="danger" disabled={submission.state === "sending"} onClick={() => void recover()}>
              Confirm recovery
            </button>
            <button type="button" onClick={() => setFreezing(null)}>
              Cancel
            </button>
          </div>
        </div>
      )}
    </Repair>
  );
}

function Replay({ realm, reason }: RepairProps) {
  const [id, setId] = useState("");
  const { problem, submission, submit, check } = useRepair(reason);
  const send = (e: FormEvent) => {
    e.preventDefault();
    const letter = id.trim();
    if (check(letter === "" ? "Name the dead letter to replay." : null))
      void submit({ what: [letter], path: `/v1/admin/dead-letters/${encodeURIComponent(letter)}/replay`, realm, body: { reason }, title: "Replay", target: `dead letter ${letter}` });
  };
  return (
    <Repair title="Replay a dead letter" about="Publishes a parked message once more." problem={problem} submission={submission}>
      <form className="op-stack" onSubmit={send}>
        <Field label="Dead letter id" value={id} onChange={setId} />
        <button type="submit" disabled={submission.state === "sending"}>
          Replay
        </button>
      </form>
    </Repair>
  );
}

function Sweep({ realm, reason }: RepairProps) {
  const [account, setAccount] = useState("");
  const { problem, submission, submit, check } = useRepair(reason);
  const send = (e: FormEvent) => {
    e.preventDefault();
    const name = account.trim();
    if (check(name === "" ? "Name the provider account to sweep." : null)) void submit({ what: [name], path: "/v1/admin/subdrift", realm, body: { reason, account: name }, title: "Subscription sweep", target: `account ${name}` });
  };
  return (
    <Repair title="Subscription sweep" about="Asks the provider for the current state of every live subscription, and repairs a webhook that never arrived." problem={problem} submission={submission}>
      <form className="op-stack" onSubmit={send}>
        <Field label="Provider account" value={account} onChange={setAccount} placeholder="stripe-live" />
        <button type="submit" disabled={submission.state === "sending"}>
          Run the sweep
        </button>
      </form>
    </Repair>
  );
}
