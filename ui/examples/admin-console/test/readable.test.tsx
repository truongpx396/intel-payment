// @vitest-environment jsdom
// What an operator reads: an outcome as a sentence, the runs that found nothing as lines, and a ledger and a limit worded for the person
// repairing the account, not for the customer who owns it.
import { render, screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { AdminConsole } from "../src/index.js";
import { press, region, signIn, type } from "./page.js";
import { BASE, accepted, at, creditsWire, fakeFetch, operation, standardRoutes, type Route } from "./wire.js";

async function lookUp(routes: Record<string, Route> = {}) {
  const wire = fakeFetch({ ...standardRoutes, ...routes });
  render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} pollMs={5} />);
  signIn();
  type("Scope id", "w1");
  press("Look up");
  await screen.findByRole("region", { name: "Balance" });
  return wire;
}

async function adjust(result: Record<string, unknown>) {
  await lookUp({
    [`POST ${at("/v1/admin/adjustments")}`]: () => accepted(),
    [`GET ${at("/v1/admin/operations/op-1")}`]: () => operation("succeeded", { result }),
  });
  const form = await region("Adjust the balance");
  type("Amount", "-500", form);
  type("Reason for the adjustment", "ticket", form);
  press("Review adjustment", form);
  press("Confirm adjustment", form);
  await form.findByText(/Done/);
  return form;
}

const written = { scope: { kind: "workspace", id: "w1" }, pool: "general", amount: -500, applied: true, replayed: false, delta: 0, writeoff: 500, balance: 0, idem_key: "admin-adjustment:op-1" };

describe("an outcome is a sentence", () => {
  test("an adjustment says the balance it left and what could not be taken", async () => {
    const form = await adjust(written);
    const said = form.getByText(/Done/).parentElement!.textContent!;
    expect(said).toContain("The balance is now 0.");
    expect(said).toContain("500 could not be covered and was written off.");
  });

  test("the record's own fields are there, folded away", async () => {
    const form = await adjust(written);
    const fold = form.getByText("admin-adjustment:op-1").closest("details");
    expect(fold).not.toBeNull();
    expect(fold!.open).toBe(false);
  });

  test("an adjustment an earlier run had booked says so, and claims no movement it did not see", async () => {
    const form = await adjust({ pool: "general", amount: -500, applied: true, replayed: true, idem_key: "admin-adjustment:op-1" });
    const said = form.getByText(/Done/).parentElement!.textContent!;
    expect(said).toMatch(/already been booked/);
    expect(said).not.toContain("The balance is now");
  });

  test.each([
    [{ books: false, hot: false }, "It was not blocked, so nothing changed."],
    [{ books: true, hot: true }, "The block is lifted."],
  ])("unblocking with %j says %s", async (result, words) => {
    await lookUp({
      [`POST ${at("/v1/admin/unblock")}`]: () => accepted(),
      [`GET ${at("/v1/admin/operations/op-1")}`]: () => operation("succeeded", { kind: "unblock", result }),
    });
    const card = await region("Unblock");
    type("Reason to unblock", "settled", card);
    press("Unblock", card);
    expect((await card.findByText(/Done/)).parentElement!.textContent).toContain(words);
  });
});

describe("the account is shown to the person repairing it", () => {
  const spent = {
    ...creditsWire,
    balance: { ...creditsWire.balance, remaining: 0 },
    ledger: [{ id: "a-1", operationType: "admin_adjustment", delta: -500, at: "2026-12-24T10:00:00Z", attributes: { actor: "lee", operation: "b400b7fd-2e0c" } }],
  };

  test("a correction's row says who made it and under which operation, without a column of loose fields", async () => {
    await lookUp({ [`GET ${at("/v1/credits")}`]: () => spent });
    const ledger = await region("Activity");
    const row = ledger.getByRole("row", { name: /admin_adjustment/ });
    expect(row.textContent).toContain("by lee");
    expect(row.textContent).toContain("b400b7fd-2e0c");
    expect(ledger.queryByRole("columnheader", { name: "Details" })).toBeNull();
  });

  test("a row carrying more than that still shows all of it", async () => {
    const more = { ...spent, ledger: [{ ...spent.ledger[0]!, attributes: { actor: "lee", operation: "b4", ticket: "4412" } }] };
    await lookUp({ [`GET ${at("/v1/credits")}`]: () => more });
    expect((await region("Activity")).getByRole("row", { name: /admin_adjustment/ }).textContent).toContain("4412");
  });

  test("a limit that is refusing does not send the operator to an administrator", async () => {
    await lookUp({ [`GET ${at("/v1/credits")}`]: () => spent });
    expect(document.body.textContent).not.toContain("Contact your administrator");
    expect(document.body.textContent).toContain("Correct or unblock the account from this page.");
  });
});

describe("runs that found nothing are lines, not sections", () => {
  test("every run is a row of one table, and only a run with findings gets a table of them", async () => {
    const wire = fakeFetch(standardRoutes);
    render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} />);
    press("Health");
    const drift = await region("Drift");
    const runs = await drift.findByRole("group", { name: "Reconcile runs" });
    expect(runs.querySelectorAll("tbody tr")).toHaveLength(2);
    expect(drift.getByRole("group", { name: "Findings of shard 3" })).toBeTruthy();
    expect(drift.queryByRole("group", { name: "Findings of shard 0" })).toBeNull();
    expect(drift.getAllByRole("heading", { level: 3 })).toHaveLength(1);
  });
});
