// @vitest-environment jsdom
// What is for sale and through which account. A write here changes what the next buyer is charged and granted, so each names a person
// and a reason, a price is sent as the integer the person can see, and a pasted secret never leaves the browser.
import { render, screen, within } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { AdminConsole } from "../src/index.js";
import { press, region, signIn, type } from "./page.js";
import { BASE, accountsWire, at, fakeFetch, plansWire, refusal, reply, standardRoutes, type Route } from "./wire.js";

const plan = plansWire.data[0]!;
const account = accountsWire.data[0]!;

async function open(routes: Record<string, Route> = {}) {
  const wire = fakeFetch({ ...standardRoutes, ...routes });
  render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} />);
  signIn();
  press("Catalogue");
  await screen.findByText("Old pack");
  return wire;
}

describe("the plans", () => {
  test("say what they cost, what they grant, what sells them and whether they are on sale", async () => {
    await open();
    const plans = await region("Plans");
    const pro = plans.getByRole("row", { name: /pro/ });
    expect(pro.textContent).toContain("25.00 USD");
    expect(pro.textContent).toContain("3800 JPY");
    expect(pro.textContent).toContain("50,000");
    expect(pro.textContent).toContain("price_123");
    expect(pro.textContent).toContain("On sale");
    expect(plans.getByRole("row", { name: /old/ }).textContent).toContain("Off sale");
    expect(plans.getByRole("row", { name: /old/ }).textContent).toContain("0.05 USD");
  });

  test("taking one off sale needs a reason and sends only that", async () => {
    const wire = await open({ [`PATCH ${at("/v1/admin/plans/pro")}`]: () => ({ ...plan, active: false }) });
    const plans = await region("Plans");
    press("Take pro off sale", plans);
    expect(plans.getByRole("alert").textContent).toMatch(/reason/i);
    expect(wire.writes()).toHaveLength(0);
    type("Reason for this change", "retiring", plans);
    press("Take pro off sale", plans);
    await plans.findByText("Saved.");
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "retiring", active: false });
    expect(wire.calls.filter((c) => c.method === "GET" && c.url.pathname === at("/v1/admin/plans"))).toHaveLength(2); // read back, not assumed
  });

  test("a new plan's price is sent in minor units, and the page showed which", async () => {
    const wire = await open({ [`POST ${at("/v1/admin/plans")}`]: () => reply(201, plan) });
    const form = await region("New plan");
    type("Code", "scale", form);
    type("Name", "Scale", form);
    type("Kind", "subscription", form);
    type("Credits", "200000", form);
    type("Billing interval", "year", form);
    type("Price", "199.99", form);
    expect(form.getByText(/19999 minor units/)).toBeTruthy();
    type("Reason", "new tier", form);
    press("Create plan", form);
    await form.findByText("Saved.");
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "new tier", code: "scale", name: "Scale", kind: "subscription", credit_allotment: 200_000, interval: "year", prices: { USD: 19_999 } });
  });

  test("a one-time purchase has no interval, whatever the form last held", async () => {
    const wire = await open({ [`POST ${at("/v1/admin/plans")}`]: () => reply(201, plan) });
    const form = await region("New plan");
    type("Code", "pack", form);
    type("Name", "Pack", form);
    type("Kind", "subscription", form);
    type("Billing interval", "year", form);
    type("Kind", "one_time", form);
    type("Price", "10", form);
    type("Reason", "new pack", form);
    press("Create plan", form);
    await form.findByText("Saved.");
    expect(wire.writes()[0]!.body).not.toHaveProperty("interval");
    expect(wire.writes()[0]!.body).not.toHaveProperty("credit_allotment");
  });

  test.each([
    ["more decimals than the currency has", "Price", "9.999"],
    ["a fraction of a credit", "Credits", "1.5"],
  ])("%s is refused and nothing is sent", async (_what, field, value) => {
    const wire = await open();
    const form = await region("New plan");
    type("Code", "x", form);
    type("Name", "X", form);
    type("Price", "10", form);
    type("Reason", "r", form);
    type(field, value, form);
    press("Create plan", form);
    expect(form.getByRole("alert")).toBeTruthy();
    expect(wire.writes()).toHaveLength(0);
  });

  test("a price is changed for one currency", async () => {
    const wire = await open({ [`PATCH ${at("/v1/admin/plans/pro")}`]: () => plan });
    const form = await region("Change a price");
    type("Plan", "pro", form);
    type("Currency", "eur", form);
    type("Price", "25.50", form);
    type("Reason", "launch in EUR", form);
    press("Save price", form);
    await form.findByText("Saved.");
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "launch in EUR", prices: { EUR: 2550 } });
  });

  test("a provider's price is mapped to a plan, an account and a currency", async () => {
    const path = at("/v1/admin/plans/pro/provider-prices/stripe-test/USD");
    const wire = await open({ [`PUT ${path}`]: () => reply(201, {}) });
    const form = await region("Map a provider price");
    type("Plan", "pro", form);
    type("Account", "stripe-test", form);
    type("Currency", "USD", form);
    type("Provider price id", "price_456", form);
    type("Reason", "r", form);
    press("Map price", form);
    await form.findByText("Saved.");
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "r", provider_price_id: "price_456" });
  });

  test("the server's refusal is shown in its own words", async () => {
    await open({ [`PUT ${at("/v1/admin/plans/pro/provider-prices/stripe-test/USD")}`]: () => refusal(409, "conflict", "a provider price is never replaced") });
    const form = await region("Map a provider price");
    type("Plan", "pro", form);
    type("Account", "stripe-test", form);
    type("Currency", "USD", form);
    type("Provider price id", "price_789", form);
    type("Reason", "r", form);
    press("Map price", form);
    expect((await form.findByRole("alert")).textContent).toContain("never replaced");
    expect(form.queryByText("Saved.")).toBeNull();
  });
});

describe("provider accounts", () => {
  test("editing one starts from what it is, because a save replaces the whole of it", async () => {
    const wire = await open({ [`PUT ${at("/v1/admin/provider-accounts/stripe-test")}`]: () => account });
    const accounts = await region("Provider accounts");
    press("Edit stripe-test", accounts);
    type("Reason", "rotating the key", accounts);
    type("Secret reference", "file:/run/secrets/stripe", accounts);
    press("Save account", accounts);
    await accounts.findByText("Saved.");
    expect(wire.writes()[0]!.body).toEqual({
      actor: "dana",
      reason: "rotating the key",
      provider: "stripe",
      realms: ["acme"],
      mode: "test",
      secret_ref: "file:/run/secrets/stripe",
      webhook_secret_ref: "env:STRIPE_WEBHOOK_SECRET",
      active: true,
    });
  });

  test.each(["Secret reference", "Webhook secret reference"])("a key pasted into %s is not sent and not repeated", async (field) => {
    const wire = await open();
    const accounts = await region("Provider accounts");
    press("Edit stripe-test", accounts);
    type("Reason", "r", accounts);
    const pasted = "sk_live_" + "51HpastedByMistake";
    type(field, pasted, accounts);
    press("Save account", accounts);
    const alert = accounts.getByRole("alert");
    expect(alert.textContent).toMatch(/env:NAME or file:/);
    expect(alert.textContent).not.toContain(pasted);
    expect(wire.writes()).toHaveLength(0);
    expect(wire.calls.every((c) => !c.url.href.includes(pasted))).toBe(true);
  });

  test("a list that cannot be read says so, and offers no save over what it cannot see", async () => {
    const wire = fakeFetch({ ...standardRoutes, [`GET ${at("/v1/admin/provider-accounts")}`]: () => refusal(403, "forbidden", "needs the admin privilege") });
    render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} />);
    signIn();
    press("Catalogue");
    const accounts = await region("Provider accounts");
    expect((await accounts.findByRole("alert")).textContent).toContain("needs the admin privilege");
    expect(within(await screen.findByRole("region", { name: "Provider accounts" })).queryByRole("button", { name: /Edit/ })).toBeNull();
  });
});
