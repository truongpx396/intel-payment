// The console: who is acting, which realm, and four views. It holds no credential; the host's backend does, behind the host's own sign-in.
import type { Scope } from "@intel-payment/credits-ui";
import "@intel-payment/credits-ui/theme.css";
import "@intel-payment/example-llm-credits/tokens.css";
import { useMemo, useState } from "react";
import "./tokens.css";
import "./console.css";
import { ActivityView } from "./Activity.js";
import { AdminApi } from "./api.js";
import { CatalogueView } from "./Catalogue.js";
import { CustomerView } from "./Customer.js";
import { HealthView } from "./Health.js";
import { Intent } from "./intent.js";
import { Field } from "./parts.js";
import { ConsoleContext, finished, useTracking } from "./requests.js";

export interface AdminConsoleProps {
  /** Where the host's proxy is mounted; it forwards /v1/… to the service behind the host's own sign-in. */
  readonly baseUrl: string;
  readonly fetch?: typeof fetch;
  /** How often a recorded operation is asked about. */
  readonly pollMs?: number;
  /** Who is signed in, when the host knows: it is then the actor of every write, and the page does not ask. */
  readonly operator?: string;
}

const SECTIONS = ["Customer", "Catalogue", "Health", "Activity"] as const;
type Section = (typeof SECTIONS)[number];

export function AdminConsole({ baseUrl, fetch: f, pollMs = 1_500, operator }: AdminConsoleProps) {
  const api = useMemo(() => new AdminApi(baseUrl, f), [baseUrl, f]);
  const [intent] = useState(() => new Intent());
  const { requests, track } = useTracking(api, pollMs);
  const [name, setName] = useState("");
  const actor = (operator ?? name).trim();
  const [realmText, setRealmText] = useState("");
  const typed = realmText.trim() === "" ? undefined : realmText.trim();
  const [section, setSection] = useState<Section>("Customer");
  // the realm a view shows is the one named when it was opened: what is on screen is what a write on it reaches
  const [realm, setRealm] = useState<string | undefined>(undefined);
  const [found, setFound] = useState<{ scope: Scope; press: number } | null>(null);
  const go = (next: Section) => {
    setRealm(typed);
    setSection(next);
  };
  const find = (scope: Scope) => setFound((was) => ({ scope, press: (was?.press ?? 0) + 1 }));
  const open = (scope: Scope) => {
    find(scope);
    setSection("Customer");
  };
  const waiting = requests.filter((r) => !finished(r.status)).length;
  const value = useMemo(() => ({ api, intent, actor, requests, track }), [api, intent, actor, requests, track]);

  return (
    <ConsoleContext.Provider value={value}>
      <div className="op-app">
        <header className="op-top">
          <h1>Operator console</h1>
          <div className="op-who">
            {operator === undefined ? (
              <Field label="Your name" value={name} onChange={setName} autoComplete="name" hint={actor === "" ? "Needed before anything can be changed." : "Recorded with every change."} />
            ) : (
              <p>
                Signed in as <strong>{operator}</strong>
              </p>
            )}
            <Field label="Realm (optional)" value={realmText} onChange={setRealmText} hint="Only when your access covers several." />
          </div>
        </header>
        <div className="op-body">
          <nav className="op-nav" aria-label="Sections">
            {SECTIONS.map((s) => (
              <button key={s} type="button" aria-current={s === section ? "page" : undefined} onClick={() => go(s)}>
                {s}
                {s === "Activity" && waiting > 0 ? <span className="op-count">{waiting} waiting</span> : null}
              </button>
            ))}
          </nav>
          <main className="op-main">
            {section !== "Customer" && typed !== realm ? (
              <p className="op-hint" role="status">
                Still showing {realm === undefined ? "your own realm" : `realm ${realm}`}. Choose the section again to switch.
              </p>
            ) : null}
            {section === "Customer" ? <CustomerView baseUrl={baseUrl} fetch={f} realm={typed} found={found} onFind={find} /> : null}
            {section === "Catalogue" ? <CatalogueView key={realm ?? ""} realm={realm} /> : null}
            {section === "Health" ? <HealthView key={realm ?? ""} realm={realm} onOpen={open} /> : null}
            {section === "Activity" ? <ActivityView realm={realm} /> : null}
          </main>
        </div>
      </div>
    </ConsoleContext.Provider>
  );
}
