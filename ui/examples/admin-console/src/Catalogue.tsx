// What is for sale and through which account. A write here changes what the next buyer is charged and granted.
import { useCallback, useState, type FormEvent } from "react";
import { Unanswered, explain, toAccounts, toPlans, type Account, type Plan } from "./api.js";
import { formatMinor, isSecretRef, minorDigits, parseCount, parsePrice } from "./input.js";
import { Badge, Card, Choice, Field, Note, Table, figure, useRead } from "./parts.js";
import { useConsole } from "./requests.js";

type Save = { readonly state: "idle" | "saving" | "saved" } | { readonly state: "failed"; readonly message: string };

/** One configuration write: a person and a reason, then the server, then the list read again — never assumed. */
function useSave(realm: string | undefined, after: () => void) {
  const { api, actor } = useConsole();
  const [save, setSave] = useState<Save>({ state: "idle" });
  const refuse = (message: string) => setSave({ state: "failed", message });
  const run = async (method: "POST" | "PUT" | "PATCH", path: string, reason: string, body: object) => {
    if (actor === "") return refuse("Your name is needed: every change is recorded against a person.");
    if (reason.trim() === "") return refuse("A reason is needed: it is kept with the change.");
    setSave({ state: "saving" });
    try {
      await api.call({ method, path, realm, body: { actor, reason: reason.trim(), ...body } });
      setSave({ state: "saved" });
    } catch (e) {
      refuse(e instanceof Unanswered ? "No answer came back, so this may or may not have been saved. The list has been read again." : explain(e));
    }
    after();
  };
  return { save, run, refuse };
}

function SaveNote({ save }: { readonly save: Save }) {
  if (save.state === "idle") return null;
  if (save.state === "failed")
    return (
      <Note tone="blocked" alert>
        {save.message}
      </Note>
    );
  return <Note tone={save.state === "saved" ? "ok" : "muted"}>{save.state === "saved" ? "Saved." : "Saving…"}</Note>;
}

const currencyOf = (text: string) => text.trim().toUpperCase();
const badPrice = (currency: string) => (/^[A-Z]{3}$/.test(currency) ? `The price is not a ${currency} amount: digits, with at most ${minorDigits(currency)} decimals.` : "A currency is three letters, such as USD.");

function priceHint(text: string, currency: string, empty: string): string {
  if (text.trim() === "") return empty;
  const minor = parsePrice(text, currency);
  return minor === null ? badPrice(currency) : `Sent as ${minor} minor units.`;
}

const planChoices = (plans: readonly Plan[]) => [["", "Choose a plan"] as const, ...plans.map((p) => [p.code, p.code] as const)];

export function CatalogueView({ realm }: { readonly realm: string | undefined }) {
  const { api } = useConsole();
  const readPlans = useCallback(() => api.call({ method: "GET", path: "/v1/admin/plans", realm }).then(toPlans), [api, realm]);
  const readAccounts = useCallback(() => api.call({ method: "GET", path: "/v1/admin/provider-accounts", realm }).then(toAccounts), [api, realm]);
  const [plans, reloadPlans] = useRead(readPlans);
  const [accounts, reloadAccounts] = useRead(readAccounts);
  return (
    <>
      <Plans realm={realm} plans={plans} reload={reloadPlans} />
      <div className="op-grid">
        <NewPlan realm={realm} reload={reloadPlans} />
        <ChangePrice realm={realm} plans={plans.data ?? []} reload={reloadPlans} />
        <MapPrice realm={realm} plans={plans.data ?? []} accounts={accounts.data ?? []} reload={reloadPlans} />
      </div>
      <Accounts realm={realm} accounts={accounts} reload={reloadAccounts} />
    </>
  );
}

function Plans({ realm, plans, reload }: { readonly realm: string | undefined; readonly plans: { readonly data?: Plan[]; readonly error?: string }; readonly reload: () => void }) {
  const [reason, setReason] = useState("");
  const { save, run } = useSave(realm, reload);
  return (
    <Card
      title="Plans"
      about="What a plan grants is fixed when it is created: to change it, sell a new plan and take the old one off sale."
      actions={
        <button type="button" onClick={reload}>
          Refresh
        </button>
      }
    >
      {plans.error !== undefined ? (
        <Note tone="blocked" alert>
          The plans cannot be shown: {plans.error}
        </Note>
      ) : plans.data === undefined ? (
        <p className="op-empty">Reading…</p>
      ) : (
        <>
          <Field label="Reason for this change" value={reason} onChange={setReason} hint="Asked for before a plan is put on or taken off sale." />
          {plans.data.length === 0 ? (
            <p className="op-empty">No plan yet. Create the first one below.</p>
          ) : (
            <Table name="All plans" head={["Code", "Name", "Kind", "Grants", "Price", "Provider price", "Status", "Change"]}>
              {plans.data.map((p) => (
                <tr key={p.code}>
                  <th scope="row">
                    <code>{p.code}</code>
                  </th>
                  <td>{p.name}</td>
                  <td>{p.kind === "one_time" ? "one-time" : p.kind}</td>
                  <td data-align="end">
                    {p.credits === null ? "custom" : figure(p.credits)}
                    {p.interval === undefined ? "" : ` a ${p.interval}`}
                  </td>
                  <td data-align="end">{p.prices.length === 0 ? "not self-serve" : p.prices.map(([currency, minor]) => formatMinor(minor, currency)).join(", ")}</td>
                  <td>
                    {p.providerPrices.length === 0
                      ? "not mapped"
                      : p.providerPrices.map((pp) => (
                          <div key={`${pp.account}/${pp.currency}`}>
                            {pp.account} {pp.currency} <code>{pp.id}</code>
                          </div>
                        ))}
                  </td>
                  <td>
                    <Badge tone={p.active ? "ok" : "muted"}>{p.active ? "On sale" : "Off sale"}</Badge>
                  </td>
                  <td>
                    <button type="button" disabled={save.state === "saving"} onClick={() => void run("PATCH", `/v1/admin/plans/${encodeURIComponent(p.code)}`, reason, { active: !p.active })}>
                      {p.active ? `Take ${p.code} off sale` : `Put ${p.code} on sale`}
                    </button>
                  </td>
                </tr>
              ))}
            </Table>
          )}
        </>
      )}
      <SaveNote save={save} />
    </Card>
  );
}

function NewPlan({ realm, reload }: { readonly realm: string | undefined; readonly reload: () => void }) {
  const [code, setCode] = useState("");
  const [name, setName] = useState("");
  const [kind, setKind] = useState("subscription");
  const [credits, setCredits] = useState("");
  const [interval, setInterval] = useState("month");
  const [price, setPrice] = useState("");
  const [currency, setCurrency] = useState("USD");
  const [pool, setPool] = useState("");
  const [reason, setReason] = useState("");
  const { save, run, refuse } = useSave(realm, reload);
  const create = (e: FormEvent) => {
    e.preventDefault();
    const allotment = credits.trim() === "" ? undefined : parseCount(credits);
    const cur = currencyOf(currency);
    const minor = price.trim() === "" ? undefined : parsePrice(price, cur);
    if (code.trim() === "" || name.trim() === "") return refuse("A plan has a code and a name.");
    if (allotment === null) return refuse("Credits are a whole number.");
    if (minor === null) return refuse(badPrice(cur));
    void run("POST", "/v1/admin/plans", reason, {
      code: code.trim(),
      name: name.trim(),
      kind,
      ...(allotment === undefined ? {} : { credit_allotment: allotment }),
      ...(kind === "subscription" ? { interval } : {}),
      ...(pool.trim() === "" ? {} : { pool: pool.trim() }),
      prices: minor === undefined ? {} : { [cur]: minor },
    });
  };
  return (
    <Card title="New plan">
      <form className="op-stack" onSubmit={create}>
        <Field label="Code" value={code} onChange={setCode} placeholder="pro" />
        <Field label="Name" value={name} onChange={setName} placeholder="Pro" />
        <Choice label="Kind" value={kind} onChange={setKind} options={[["subscription", "subscription"], ["one_time", "one-time purchase"]]} />
        <Field label="Credits" value={credits} onChange={setCredits} inputMode="numeric" hint="Granted on each payment. Empty for a negotiated amount." />
        {kind === "subscription" ? <Choice label="Billing interval" value={interval} onChange={setInterval} options={[["month", "monthly"], ["year", "yearly"]]} /> : null}
        <Field label="Price" value={price} onChange={setPrice} inputMode="decimal" hint={priceHint(price, currencyOf(currency), "Empty for a plan that is not sold self-serve.")} />
        <Field label="Currency" value={currency} onChange={setCurrency} maxLength={3} />
        <Field label="Pool (optional)" value={pool} onChange={setPool} />
        <Field label="Reason" value={reason} onChange={setReason} />
        <button type="submit" data-variant="primary" disabled={save.state === "saving"}>
          Create plan
        </button>
      </form>
      <SaveNote save={save} />
    </Card>
  );
}

function ChangePrice({ realm, plans, reload }: { readonly realm: string | undefined; readonly plans: readonly Plan[]; readonly reload: () => void }) {
  const [code, setCode] = useState("");
  const [currency, setCurrency] = useState("USD");
  const [price, setPrice] = useState("");
  const [reason, setReason] = useState("");
  const { save, run, refuse } = useSave(realm, reload);
  const cur = currencyOf(currency);
  const current = plans.find((p) => p.code === code)?.prices.find(([c]) => c === cur);
  const send = (e: FormEvent) => {
    e.preventDefault();
    const minor = parsePrice(price, cur);
    if (code === "") return refuse("Choose the plan whose price changes.");
    if (minor === null) return refuse(badPrice(cur));
    void run("PATCH", `/v1/admin/plans/${encodeURIComponent(code)}`, reason, { prices: { [cur]: minor } });
  };
  return (
    <Card title="Change a price" about="The catalogue's price for one currency. The provider's price is mapped separately, and an existing mapping is never replaced.">
      <form className="op-stack" onSubmit={send}>
        <Choice label="Plan" value={code} onChange={setCode} options={planChoices(plans)} />
        <Field label="Currency" value={currency} onChange={setCurrency} maxLength={3} />
        <Field label="Price" value={price} onChange={setPrice} inputMode="decimal" hint={priceHint(price, cur, current === undefined ? "No price in this currency yet." : `Now ${formatMinor(current[1], cur)}.`)} />
        <Field label="Reason" value={reason} onChange={setReason} />
        <button type="submit" disabled={save.state === "saving"}>
          Save price
        </button>
      </form>
      <SaveNote save={save} />
    </Card>
  );
}

function MapPrice({ realm, plans, accounts, reload }: { readonly realm: string | undefined; readonly plans: readonly Plan[]; readonly accounts: readonly Account[]; readonly reload: () => void }) {
  const [code, setCode] = useState("");
  const [account, setAccount] = useState("");
  const [currency, setCurrency] = useState("USD");
  const [priceId, setPriceId] = useState("");
  const [reason, setReason] = useState("");
  const { save, run, refuse } = useSave(realm, reload);
  const send = (e: FormEvent) => {
    e.preventDefault();
    const cur = currencyOf(currency);
    if (code === "" || account === "" || priceId.trim() === "") return refuse("Choose a plan and an account, and name the provider's price.");
    if (!/^[A-Z]{3}$/.test(cur)) return refuse("A currency is three letters, such as USD.");
    void run("PUT", `/v1/admin/plans/${encodeURIComponent(code)}/provider-prices/${encodeURIComponent(account)}/${cur}`, reason, { provider_price_id: priceId.trim() });
  };
  return (
    <Card title="Map a provider price" about="Which price at the provider sells a plan. A mapping is never replaced: subscribers renew at the one they bought.">
      <form className="op-stack" onSubmit={send}>
        <Choice label="Plan" value={code} onChange={setCode} options={planChoices(plans)} />
        <Choice label="Account" value={account} onChange={setAccount} options={[["", "Choose an account"], ...accounts.map((a) => [a.id, a.id] as const)]} />
        <Field label="Currency" value={currency} onChange={setCurrency} maxLength={3} />
        <Field label="Provider price id" value={priceId} onChange={setPriceId} placeholder="price_…" />
        <Field label="Reason" value={reason} onChange={setReason} />
        <button type="submit" disabled={save.state === "saving"}>
          Map price
        </button>
      </form>
      <SaveNote save={save} />
    </Card>
  );
}

const EMPTY = { id: "", provider: "", mode: "test", realms: "", secret: "", webhook: "", active: true };
const BY_REFERENCE = "A secret is named, never pasted: env:NAME or file:/absolute/path.";

function Accounts({ realm, accounts, reload }: { readonly realm: string | undefined; readonly accounts: { readonly data?: Account[]; readonly error?: string }; readonly reload: () => void }) {
  const [form, setForm] = useState(EMPTY);
  const [editing, setEditing] = useState<string | null>(null);
  const [reason, setReason] = useState("");
  const { save, run, refuse } = useSave(realm, reload);
  const set = <K extends keyof typeof EMPTY>(key: K) => (value: (typeof EMPTY)[K]) => setForm((was) => ({ ...was, [key]: value }));
  const edit = (a: Account) => {
    setEditing(a.id);
    setForm({ id: a.id, provider: a.provider, mode: a.mode, realms: a.realms.join(", "), secret: a.secretRef, webhook: a.webhookSecretRef, active: a.active });
  };
  const send = (e: FormEvent) => {
    e.preventDefault();
    const secret = form.secret.trim();
    const webhook = form.webhook.trim();
    if (!isSecretRef(secret) || !isSecretRef(webhook)) {
      // what was pasted by mistake does not stay on the screen
      setForm((was) => ({ ...was, secret: isSecretRef(secret) ? was.secret : "", webhook: isSecretRef(webhook) ? was.webhook : "" }));
      return refuse(BY_REFERENCE);
    }
    if (form.id.trim() === "" || form.provider.trim() === "") return refuse("An account has an id and a provider.");
    void run("PUT", `/v1/admin/provider-accounts/${encodeURIComponent(form.id.trim())}`, reason, {
      provider: form.provider.trim(),
      realms: form.realms.split(/[\s,]+/).filter((r) => r !== ""),
      mode: form.mode,
      secret_ref: secret,
      webhook_secret_ref: webhook,
      active: form.active,
    });
  };
  return (
    <Card title="Provider accounts" about="Secrets are held by reference; the service reads them where they are. A save replaces the whole account.">
      {accounts.error !== undefined ? (
        <Note tone="blocked" alert>
          The accounts cannot be shown: {accounts.error}
        </Note>
      ) : accounts.data === undefined ? (
        <p className="op-empty">Reading…</p>
      ) : (
        <>
          {accounts.data.length === 0 ? (
            <p className="op-empty">No provider account yet. Add the first one below.</p>
          ) : (
            <Table name="All provider accounts" head={["Account", "Provider", "Mode", "Realms", "Secrets", "Status", "Change"]}>
              {accounts.data.map((a) => (
                <tr key={a.id}>
                  <th scope="row">
                    <code>{a.id}</code>
                  </th>
                  <td>{a.provider}</td>
                  <td>
                    <Badge tone={a.mode === "live" ? "warn" : "muted"}>{a.mode}</Badge>
                  </td>
                  <td>{a.realms.join(", ")}</td>
                  <td>
                    <code>{a.secretRef}</code>
                    <br />
                    <code>{a.webhookSecretRef}</code>
                  </td>
                  <td>
                    <Badge tone={a.active ? "ok" : "muted"}>{a.active ? "Active" : "Inactive"}</Badge>
                  </td>
                  <td>
                    <button type="button" onClick={() => edit(a)}>
                      Edit {a.id}
                    </button>
                  </td>
                </tr>
              ))}
            </Table>
          )}
          <form className="op-form-grid" onSubmit={send}>
            <h3>{editing === null ? "Add an account" : `Editing ${editing}`}</h3>
            <Field label="Account id" value={form.id} onChange={set("id")} />
            <Field label="Provider" value={form.provider} onChange={set("provider")} placeholder="stripe" />
            <Choice label="Mode" value={form.mode} onChange={set("mode")} options={[["test", "test"], ["live", "live"]]} />
            <Field label="Realms" value={form.realms} onChange={set("realms")} hint="Comma-separated." />
            <Field label="Secret reference" value={form.secret} onChange={set("secret")} placeholder="env:STRIPE_SECRET_KEY" />
            <Field label="Webhook secret reference" value={form.webhook} onChange={set("webhook")} placeholder="env:STRIPE_WEBHOOK_SECRET" />
            <label className="op-check">
              <input type="checkbox" checked={form.active} onChange={(e) => set("active")(e.target.checked)} /> Active
            </label>
            <Field label="Reason" value={reason} onChange={setReason} />
            <div className="op-row">
              <button type="submit" data-variant="primary" disabled={save.state === "saving"}>
                Save account
              </button>
              {editing === null ? null : (
                <button
                  type="button"
                  onClick={() => {
                    setEditing(null);
                    setForm(EMPTY);
                  }}
                >
                  New account
                </button>
              )}
            </div>
          </form>
        </>
      )}
      <SaveNote save={save} />
    </Card>
  );
}
