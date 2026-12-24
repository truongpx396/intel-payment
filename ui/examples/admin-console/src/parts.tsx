// The console's few shapes: a card with a heading, a labelled field, a message, a badge and a table that can scroll.
import type { Quantity } from "@intel-payment/credits-ui";
import { useCallback, useEffect, useId, useRef, useState, type InputHTMLAttributes, type ReactNode } from "react";
import { explain } from "./api.js";

const grouped = new Intl.NumberFormat("en-US");
export const figure = (n: Quantity | number): string => grouped.format(n);
export const signed = (n: number): string => (n > 0 ? `+${grouped.format(n)}` : grouped.format(n));

export type Tone = "ok" | "warn" | "blocked" | "muted";

export function Card({ title, about, actions, children }: { readonly title: string; readonly about?: string; readonly actions?: ReactNode; readonly children: ReactNode }) {
  const id = useId();
  return (
    <section className="op-card" aria-labelledby={id}>
      <div className="op-card-head">
        <h2 id={id}>{title}</h2>
        {actions}
      </div>
      {about === undefined ? null : <p className="op-about">{about}</p>}
      {children}
    </section>
  );
}

type FieldProps = Omit<InputHTMLAttributes<HTMLInputElement>, "onChange" | "value" | "id"> & {
  readonly label: string;
  readonly value: string;
  readonly onChange: (value: string) => void;
  readonly hint?: string | undefined;
};

export function Field({ label, value, onChange, hint, ...rest }: FieldProps) {
  const id = useId();
  return (
    <div className="op-field">
      <label htmlFor={id}>{label}</label>
      <input id={id} value={value} onChange={(e) => onChange(e.target.value)} {...(hint === undefined ? {} : { "aria-describedby": `${id}-hint` })} autoComplete="off" spellCheck={false} {...rest} />
      {hint === undefined ? null : (
        <p id={`${id}-hint`} className="op-hint">
          {hint}
        </p>
      )}
    </div>
  );
}

export function Choice({ label, value, onChange, options }: { readonly label: string; readonly value: string; readonly onChange: (value: string) => void; readonly options: ReadonlyArray<readonly [value: string, words: string]> }) {
  const id = useId();
  return (
    <div className="op-field">
      <label htmlFor={id}>{label}</label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
        {options.map(([v, words]) => (
          <option key={v} value={v}>
            {words}
          </option>
        ))}
      </select>
    </div>
  );
}

export function Note({ tone, alert = false, children }: { readonly tone: Tone; readonly alert?: boolean; readonly children: ReactNode }) {
  return (
    <div className="op-note" data-tone={tone} role={alert ? "alert" : "status"}>
      {children}
    </div>
  );
}

export const Badge = ({ tone, children }: { readonly tone: Tone; readonly children: ReactNode }) => (
  <span className="op-badge" data-tone={tone}>
    {children}
  </span>
);

/** A table scrolls sideways on a narrow screen, so it takes focus: a keyboard can scroll what a pointer can. */
export function Table({ name, head, children }: { readonly name: string; readonly head: readonly string[]; readonly children: ReactNode }) {
  return (
    <div className="op-table" role="group" aria-label={name} tabIndex={0}>
      <table>
        <thead>
          <tr>
            {head.map((h) => (
              <th key={h} scope="col">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

/** A read that can be asked again. The last good answer stays up while the next one is on its way, and a late answer is dropped. */
export function useRead<T>(read: () => Promise<T>): readonly [{ readonly data?: T; readonly error?: string }, () => void] {
  const [value, setValue] = useState<{ readonly data?: T; readonly error?: string }>({});
  const latest = useRef(0);
  const reload = useCallback(() => {
    const mine = (latest.current += 1);
    read().then(
      (data) => mine === latest.current && setValue({ data }),
      (e: unknown) => mine === latest.current && setValue({ error: explain(e) }),
    );
  }, [read]);
  useEffect(reload, [reload]);
  return [value, reload];
}
