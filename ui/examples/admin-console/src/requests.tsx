// What the operator has asked the worker to do. A 202 is a note that it was asked, not that it happened: every request is followed until
// the worker says how it went, wherever on the console the operator has gone since.
import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { Refused, toOperation, type AdminApi, type Operation, type OperationStatus } from "./api.js";
import type { Intent } from "./intent.js";
import { Note } from "./parts.js";

export interface Tracked {
  readonly id: string;
  readonly title: string;
  readonly target: string;
  readonly detail: string;
  readonly reason: string;
  readonly realm: string | undefined;
  readonly sentAt: string;
  readonly status: OperationStatus;
  readonly error?: string | undefined;
  readonly result: Operation["result"];
  readonly summary: Operation["summary"];
  /** The last attempt to read how it went got no answer. */
  readonly unread: boolean;
}

export const finished = (status: OperationStatus): boolean => status === "succeeded" || status === "failed";

export interface ConsoleValue {
  readonly api: AdminApi;
  readonly intent: Intent;
  /** The person every write is recorded against; empty until one is named. */
  readonly actor: string;
  readonly requests: readonly Tracked[];
  readonly track: (request: Tracked) => void;
}

export const ConsoleContext = createContext<ConsoleValue | null>(null);

export function useConsole(): ConsoleValue {
  const value = useContext(ConsoleContext);
  if (value === null) throw new Error("used outside the console");
  return value;
}

export const readOperation = async (api: AdminApi, id: string, realm: string | undefined): Promise<Operation> =>
  toOperation(await api.call({ method: "GET", path: `/v1/admin/operations/${encodeURIComponent(id)}`, realm }));

export function useTracking(api: AdminApi, pollMs: number) {
  const [requests, setRequests] = useState<readonly Tracked[]>([]);
  useEffect(() => {
    const waiting = requests.filter((r) => !finished(r.status));
    if (waiting.length === 0) return;
    const timer = setTimeout(async () => {
      const read = new Map(await Promise.all(waiting.map(async (r) => [r.id, await readOperation(api, r.id, r.realm).catch(() => null)] as const)));
      setRequests((all) =>
        all.map((r) => {
          const now = read.get(r.id);
          if (now === undefined) return r;
          return now === null ? { ...r, unread: true } : { ...r, status: now.status, error: now.error, result: now.result, summary: now.summary, unread: false };
        }),
      );
    }, pollMs);
    return () => clearTimeout(timer);
  }, [api, requests, pollMs]);
  const track = useCallback((request: Tracked) => setRequests((all) => [request, ...all.filter((r) => r.id !== request.id)]), []);
  return { requests, track };
}

// ── sending one ───────────────────────────────────────────────────────────────────────────────────────────────────────────────

export interface Ask {
  /** What is being done, to what, by how much: the idempotency key follows this and not the words given for it. */
  readonly what: readonly unknown[];
  readonly path: string;
  readonly realm: string | undefined;
  readonly body: { readonly reason: string } & Record<string, unknown>;
  readonly title: string;
  readonly target: string;
  readonly detail?: string;
}

export type Submission =
  | { readonly state: "idle" | "sending" | "conflict" | "unanswered" }
  | { readonly state: "refused"; readonly message: string }
  | { readonly state: "recorded"; readonly id: string; readonly replayed: boolean };

export function useSubmission() {
  const { api, intent, actor, track } = useConsole();
  const [submission, setSubmission] = useState<Submission>({ state: "idle" });
  const busy = useRef(false);
  const submit = useCallback(
    async (ask: Ask): Promise<Submission> => {
      if (busy.current) return { state: "sending" };
      busy.current = true;
      setSubmission({ state: "sending" });
      const what = JSON.stringify([ask.path, ask.realm ?? "", ...ask.what]);
      let next: Submission;
      try {
        const out = (await api.call({ method: "POST", path: ask.path, realm: ask.realm, body: { actor, ...ask.body }, idempotencyKey: intent.keyFor(what) })) as { created?: unknown; operation?: unknown };
        const operation = toOperation(out.operation);
        intent.settle(what);
        track({ id: operation.id, title: ask.title, target: ask.target, detail: ask.detail ?? "", reason: ask.body.reason, realm: ask.realm, sentAt: new Date().toISOString(), status: operation.status, result: [], summary: [], unread: false });
        next = { state: "recorded", id: operation.id, replayed: out.created === false };
      } catch (e) {
        if (e instanceof Refused && e.code === "idempotency_conflict") {
          intent.settle(what); // the server holds the first one, so another is a new decision
          next = { state: "conflict" };
        } else {
          // anything else that is not a plain refusal leaves it unknown whether the request was taken: the key is kept
          next = e instanceof Refused ? { state: "refused", message: e.message } : { state: "unanswered" };
        }
      } finally {
        busy.current = false;
      }
      setSubmission(next);
      return next;
    },
    [api, intent, actor, track],
  );
  const reset = useCallback(() => setSubmission({ state: "idle" }), []);
  return [submission, submit, reset] as const;
}

/** What happened in sentences, and the record's own fields folded away beneath them. */
export function Result({ result, summary }: Pick<Operation, "result" | "summary">) {
  return (
    <>
      {summary.map((said) => (
        <p key={said}>{said}</p>
      ))}
      {result.length === 0 ? null : (
        <details>
          <summary>Details</summary>
          <dl className="op-result">
            {result.map(([key, value]) => (
              <div key={key}>
                <dt>{key}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
        </details>
      )}
    </>
  );
}

/** How the last press went, under the control that made it. */
export function Outcome({ submission }: { readonly submission: Submission }) {
  const { requests } = useConsole();
  switch (submission.state) {
    case "idle":
      return null;
    case "sending":
      return <Note tone="muted">Sending…</Note>;
    case "refused":
      return (
        <Note tone="blocked" alert>
          {submission.message}
        </Note>
      );
    case "unanswered":
      return (
        <Note tone="warn" alert>
          No answer came back, so this may or may not have been recorded. Sending it again is safe: it carries the same key, so it cannot be done twice.
        </Note>
      );
    case "conflict":
      return (
        <Note tone="warn" alert>
          This request was already recorded, with a different name or reason, and the server kept that one. Nothing new was done. Check the ledger before asking again.
        </Note>
      );
    case "recorded": {
      const request = requests.find((r) => r.id === submission.id);
      if (request === undefined) return null;
      if (request.status === "failed")
        return (
          <Note tone="blocked" alert>
            The worker could not do it: {request.error}
          </Note>
        );
      if (request.status === "succeeded")
        return (
          <Note tone="ok">
            <p>Done.{submission.replayed ? " It had already been recorded." : ""}</p>
            <Result result={request.result} summary={request.summary} />
          </Note>
        );
      return (
        <Note tone="muted">
          Recorded. Waiting for the worker to do it…{request.unread ? " Its status could not be read just now; asking again." : ""}
        </Note>
      );
    }
  }
}
