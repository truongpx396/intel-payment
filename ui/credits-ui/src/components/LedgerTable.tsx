import type { ReactNode, RefObject } from "react";
import type { LedgerModel } from "../model.js";
import { resolveCopy, type Copy } from "../copy.js";
import type { LedgerColumn, UnitLabels } from "../ports.js";
import { defaultFormatTime } from "./LimitMeter.js";
import { Figure, Notice } from "./shared.js";

// What a row says when no registered column claimed it: every attribute, as text, in the order it came. The package reads no key — it
// lists them — so a product whose columns are not registered still sees what happened instead of a blank.
function Generic({ attributes }: { attributes: LedgerModel["attributes"] }) {
  const entries = Object.entries(attributes);
  if (entries.length === 0) return null;
  return (
    <dl className="cu-attributes" data-cu="generic">
      {entries.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt> <dd>{typeof v === "object" && v !== null ? JSON.stringify(v) : String(v)}</dd>
        </div>
      ))}
    </dl>
  );
}

/** The control for older rows, when the panel can back it. `announcement` is said to a screen reader when rows arrive. */
export interface LedgerMore {
  readonly state: "idle" | "busy" | "failed";
  readonly onMore: () => void;
  readonly announcement: string | null;
}

/**
 * The durable record, newest first as the server sends it. One signed column — "−42" for consumption, "+50,000" for a grant — so a
 * purchase, a refund and a chargeback land in the same place with no schema-shaped change. The product's own columns come from the
 * host; a replayed operation carries a `deduped` tag, which is how "charged at most once" becomes visible to the person it protects.
 */
export function LedgerTable({ rows, columns = [], labels, copy, formatTime = defaultFormatTime, more, announcement = null, sectionRef }: { rows: readonly LedgerModel[]; columns?: readonly LedgerColumn[] | undefined; labels: UnitLabels; copy?: Partial<Copy> | undefined; formatTime?: ((iso: string) => string) | undefined; more?: LedgerMore | undefined; announcement?: string | null; sectionRef?: RefObject<HTMLElement | null> | undefined }) {
  const c = resolveCopy(copy);
  if (rows.length === 0) {
    return (
      <section className="cu-ledger" aria-label={c.ledgerHeading}>
        <h2 className="cu-heading">{c.ledgerHeading}</h2>
        <p className="cu-muted">{c.noLedger}</p>
      </section>
    );
  }
  const view = rows.map((r) => {
    const original = { id: r.id, operationType: r.operationType, delta: r.delta, at: r.at, attributes: r.attributes, ...(r.actor === undefined ? {} : { actor: r.actor }), ...(r.idempotent ? { idempotent: true } : {}) };
    return { r, original, claimed: columns.some((col) => col.accepts(original)) };
  });
  // a column of the package's own that no row on the screen fills is not drawn; a host's columns are the host's to keep
  const showActor = rows.some((r) => r.actor !== undefined);
  const showDetails = view.some((v) => !v.claimed && Object.keys(v.r.attributes).length > 0);
  return (
    // tabIndex: the box scrolls sideways on a narrow screen, and a scroll box a keyboard cannot focus cannot be scrolled by one
    <section className="cu-ledger" aria-label={c.ledgerHeading} tabIndex={0} ref={sectionRef}>
      <h2 className="cu-heading">{c.ledgerHeading}</h2>
      <table>
        <thead>
          <tr>
            <th scope="col">{c.colOperation}</th>
            {/* second, so that a narrow screen shows it without scrolling */}
            <th scope="col" data-align="end">
              {c.colChange}
            </th>
            {showActor ? <th scope="col">{c.colActor}</th> : null}
            {columns.map((col) => (
              <th key={col.key} scope="col" data-align={col.align ?? "start"}>
                {col.header}
              </th>
            ))}
            {showDetails ? <th scope="col">{c.colDetails}</th> : null}
            <th scope="col">{c.colWhen}</th>
          </tr>
        </thead>
        <tbody>
          {view.map(({ r, original, claimed }) => (
            <tr key={r.id} data-row={r.id}>
              <td>
                <span data-cu="operation">{r.operationType}</span>
                {r.idempotent ? <span className="cu-tag" data-cu="deduped">{c.deduped}</span> : null}
              </td>
              <td data-align="end" data-direction={r.direction}>
                <Figure q={r.delta} labels={labels} signed />
              </td>
              {showActor ? <td>{r.actor?.label ?? ""}</td> : null}
              {columns.map((col) => (
                <td key={col.key} data-align={col.align ?? "start"}>
                  {col.accepts(original) ? (col.render(original) as ReactNode) : null}
                </td>
              ))}
              {showDetails ? <td>{claimed ? null : <Generic attributes={r.attributes} />}</td> : null}
              <td>
                <time dateTime={r.at}>{formatTime(r.at)}</time>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {more?.state === "failed" ? (
        <Notice role="alert" tone="blocked">
          {c.moreLedgerFailed}
        </Notice>
      ) : null}
      {more !== undefined ? (
        // never disabled for good: a failed page is asked for again with the same button; busy is the only time it is not pressable
        <button type="button" className="cu-more" onClick={more.onMore} disabled={more.state === "busy"} aria-busy={more.state === "busy"}>
          {c.moreLedger}
        </button>
      ) : null}
      {/* said when rows arrive, so a screen-reader user is told what a press did; the element is there before the news, or it is not announced */}
      {more !== undefined || announcement !== null ? (
        <p className="cu-sr-only" role="status">
          {announcement}
        </p>
      ) : null}
    </section>
  );
}
