// Everything asked of the worker from this page, and a way to look up anything asked before.
import { formatInstant } from "@intel-payment/example-llm-credits/dates";
import { useState, type FormEvent } from "react";
import { explain, type Operation, type OperationStatus } from "./api.js";
import { Badge, Card, Field, Note, Table, type Tone } from "./parts.js";
import { Result, readOperation, useConsole } from "./requests.js";

const TONES: Record<OperationStatus, Tone> = { pending: "muted", running: "warn", succeeded: "ok", failed: "blocked" };

export function ActivityView({ realm }: { readonly realm: string | undefined }) {
  const { requests } = useConsole();
  return (
    <>
      <Card title="Requests from this page" about="Recorded by the server and done by the worker. This list is this page's own and empties when it is reloaded; the server keeps the record.">
        {requests.length === 0 ? (
          <p className="op-empty">Nothing has been asked of the worker from this page yet.</p>
        ) : (
          <Table name="All requests" head={["Sent", "What", "On", "Change", "Reason", "Status", "Operation id"]}>
            {requests.map((r) => (
              <tr key={r.id}>
                <td>{formatInstant(r.sentAt)}</td>
                <td>{r.title}</td>
                <td>{r.target}</td>
                <td data-align="end">{r.detail}</td>
                <td>{r.reason}</td>
                <td>
                  <Badge tone={TONES[r.status]}>{r.status}</Badge>
                  {r.unread ? <p className="op-hint">not read just now</p> : null}
                  {r.error === undefined ? null : <p className="op-hint">{r.error}</p>}
                </td>
                <td>
                  <code>{r.id}</code>
                </td>
              </tr>
            ))}
          </Table>
        )}
      </Card>
      <Find realm={realm} />
    </>
  );
}

function Find({ realm }: { readonly realm: string | undefined }) {
  const { api } = useConsole();
  const [id, setId] = useState("");
  const [found, setFound] = useState<Operation | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const check = async (e: FormEvent) => {
    e.preventDefault();
    setFound(null);
    setProblem(null);
    if (id.trim() === "") return setProblem("Name the operation to check.");
    try {
      setFound(await readOperation(api, id.trim(), realm));
    } catch (err) {
      setProblem(explain(err));
    }
  };
  return (
    <Card title="Find an operation" about="Any request by its id, whoever sent it and whenever.">
      <form className="op-search" onSubmit={(e) => void check(e)}>
        <Field label="Operation id" value={id} onChange={setId} />
        <button type="submit">Check</button>
      </form>
      {problem === null ? null : (
        <Note tone="blocked" alert>
          {problem}
        </Note>
      )}
      {found === null ? null : (
        <div role="status">
          <dl className="op-result">
            <div>
              <dt>kind</dt>
              <dd>{found.kind}</dd>
            </div>
            <div>
              <dt>status</dt>
              <dd>
                <Badge tone={TONES[found.status]}>{found.status}</Badge>
              </dd>
            </div>
            <div>
              <dt>by</dt>
              <dd>{found.actor}</dd>
            </div>
            <div>
              <dt>reason</dt>
              <dd>{found.reason}</dd>
            </div>
            {found.error === undefined ? null : (
              <div>
                <dt>error</dt>
                <dd>{found.error}</dd>
              </div>
            )}
          </dl>
          <Result result={found.result} summary={found.summary} />
        </div>
      )}
    </Card>
  );
}
