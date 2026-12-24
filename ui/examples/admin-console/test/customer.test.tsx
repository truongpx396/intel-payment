// @vitest-environment jsdom
// A support agent's screen: what a customer has, and the three things an operator may do to it. Each of the three moves money or lets
// money move, so what is held here is that nothing is sent unnamed or unreviewed, that one intention is booked at most once, and that
// "recorded" is never shown as "done".
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { AdminConsole } from "../src/index.js";
import { press, region, signIn, type } from "./page.js";
import { BASE, accepted, at, creditsWire, fakeFetch, operation, refusal, standardRoutes, type Route } from "./wire.js";

const ADJUST = `POST ${at("/v1/admin/adjustments")}`;
const OPERATION = `GET ${at("/v1/admin/operations/op-1")}`;

async function lookUp(routes: Record<string, Route> = {}, realm?: string) {
  const wire = fakeFetch({ ...standardRoutes, [ADJUST]: () => accepted(), ...routes });
  render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} pollMs={5} />);
  signIn("dana", realm);
  type("Scope id", "w1");
  press("Look up");
  await screen.findByRole("region", { name: "Balance" });
  return wire;
}

async function review(amount: string, reason = "ticket 4412") {
  const form = await region("Adjust the balance");
  type("Amount", amount, form);
  type("Reason for the adjustment", reason, form);
  press("Review adjustment", form);
  return form;
}

describe("looking a customer up", () => {
  test("shows their balance and ledger, read from the scope asked for", async () => {
    const wire = await lookUp({}, "acme");
    expect((await region("Balance")).getByText(/12,480/)).toBeTruthy();
    const read = wire.calls.find((c) => c.url.pathname === at("/v1/credits"))!;
    expect(Object.fromEntries(read.url.searchParams)).toMatchObject({ scope_kind: "workspace", scope_id: "w1", scope_realm: "acme" });
    expect(screen.queryByRole("region", { name: "Plans" })).toBeNull(); // an operator does not buy on a customer's behalf
  });

  test("nothing is offered to change until someone has been looked up", () => {
    render(<AdminConsole baseUrl={BASE} fetch={fakeFetch(standardRoutes).fetch} />);
    expect(screen.queryByRole("region", { name: "Adjust the balance" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Unblock" })).toBeNull();
  });
});

describe("an adjustment is named, reviewed, then sent", () => {
  test("nothing is sent by reviewing, and the confirmation says who gets how much and why", async () => {
    const wire = await lookUp();
    const form = await review("500");
    const confirm = form.getByRole("group", { name: "Confirm the adjustment" });
    expect(confirm.textContent).toContain("Add 500 credits to workspace w1");
    expect(confirm.textContent).toContain("ticket 4412");
    expect(wire.writes()).toHaveLength(0);
  });

  test("a clawback says that it removes", async () => {
    await lookUp();
    const form = await review("-1200");
    expect(form.getByRole("group", { name: "Confirm the adjustment" }).textContent).toContain("Remove 1,200 credits from workspace w1");
  });

  test("confirming sends the person, the reason, the scope and an integer, under a key and with no credential", async () => {
    const wire = await lookUp();
    const form = await review("-500");
    press("Confirm adjustment", form);
    await screen.findByText(/Done/);
    const [sent] = wire.writes();
    expect(sent!.body).toEqual({ actor: "dana", reason: "ticket 4412", scope: { kind: "workspace", id: "w1" }, amount: -500 });
    expect(sent!.headers.get("idempotency-key")).toMatch(/^[0-9a-f-]{36}$/);
    expect(sent!.headers.has("authorization")).toBe(false);
  });

  test("a pool and a realm go where the server reads them", async () => {
    const wire = await lookUp({}, "acme");
    const form = await region("Adjust the balance");
    type("Pool (optional)", "promo", form);
    await review("5");
    press("Confirm adjustment", form);
    await screen.findByText(/Done/);
    const [sent] = wire.writes();
    expect(sent!.body).toMatchObject({ pool: "promo", amount: 5 });
    expect(sent!.url.searchParams.get("realm")).toBe("acme");
  });

  test.each([
    ["no name", "", "500", "ticket 1", /name/i],
    ["no reason", "dana", "500", "  ", /reason/i],
    ["a fraction", "dana", "1.5", "ticket 1", /whole number/i],
    ["nothing", "dana", "0", "ticket 1", /not zero/i],
    ["an exponent", "dana", "1e3", "ticket 1", /whole number/i],
  ])("%s is refused on the page", async (_what, who, amount, reason, says) => {
    const wire = await lookUp();
    type("Your name", who);
    const form = await review(amount, reason);
    expect(form.getByRole("alert").textContent).toMatch(says);
    expect(form.queryByRole("group", { name: "Confirm the adjustment" })).toBeNull();
    expect(wire.writes()).toHaveLength(0);
  });

  test("a host that knows who is signed in names them, and the page does not ask", async () => {
    const wire = fakeFetch({ ...standardRoutes, [ADJUST]: () => accepted() });
    render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} pollMs={5} operator="sam@host" />);
    expect(screen.queryByLabelText("Your name")).toBeNull();
    type("Scope id", "w1");
    press("Look up");
    await screen.findByRole("region", { name: "Balance" });
    const form = await review("1");
    press("Confirm adjustment", form);
    await screen.findByText(/Done/);
    expect(wire.writes()[0]!.body).toMatchObject({ actor: "sam@host" });
  });
});

describe("recorded is not done", () => {
  test("a 202 waits for the worker, and the balance is read again once it has done it", async () => {
    let status = "pending";
    const wire = await lookUp({ [OPERATION]: () => operation(status) });
    const reads = () => wire.calls.filter((c) => c.url.pathname === at("/v1/credits")).length;
    press("Confirm adjustment", await review("500"));
    await screen.findByText(/Waiting for the worker/);
    expect(screen.queryByText(/Done/)).toBeNull();
    const before = reads();
    status = "succeeded";
    await screen.findByText(/Done/);
    await waitFor(() => expect(reads()).toBeGreaterThan(before));
  });

  test("a failure says what the worker said", async () => {
    await lookUp({ [OPERATION]: () => operation("failed", { error: "no such pool" }) });
    press("Confirm adjustment", await review("500"));
    expect((await screen.findByText(/could not do it/)).textContent).toContain("no such pool");
  });

  test("a status that cannot be read is asked for again, not reported as a failure", async () => {
    let asked = 0;
    await lookUp({
      [OPERATION]: () => {
        asked += 1;
        if (asked < 3) throw new TypeError("offline");
        return operation("succeeded");
      },
    });
    press("Confirm adjustment", await review("500"));
    await screen.findByText(/Done/);
  });
});

describe("one intention is booked at most once", () => {
  const keys = (wire: ReturnType<typeof fakeFetch>) => wire.writes().map((c) => c.headers.get("idempotency-key"));

  test.each([
    ["the network lost the answer", () => { throw new TypeError("connection reset"); }],
    ["the server failed", () => refusal(503, "unavailable", "try later")],
  ])("when %s, sending again is the same request under the same key", async (_why, lost) => {
    let first = true;
    const wire = await lookUp({
      [ADJUST]: () => {
        if (!first) return accepted(false);
        first = false;
        return lost();
      },
    });
    const form = await review("500");
    press("Confirm adjustment", form);
    expect((await form.findByRole("alert")).textContent).toMatch(/may or may not have been recorded/);
    press("Send again", form);
    await screen.findByText(/Done/);
    const [one, two] = wire.writes();
    expect(two!.body).toEqual(one!.body);
    expect(new Set(keys(wire)).size).toBe(1);
  });

  test("cancelling after a lost answer does not mint a new key: an edited reason cannot book it twice", async () => {
    let n = 0;
    const wire = await lookUp({
      [ADJUST]: () => {
        n += 1;
        if (n === 1) throw new TypeError("connection reset");
        return refusal(409, "idempotency_conflict", "the key was used for another request");
      },
    });
    let form = await review("500", "first words");
    press("Confirm adjustment", form);
    await form.findByRole("alert");
    press("Cancel", form);
    form = await review("500", "second words");
    press("Confirm adjustment", form);
    expect((await form.findByRole("alert")).textContent).toMatch(/already recorded/);
    expect(new Set(keys(wire)).size).toBe(1);
    // the server has now said that the first one exists, so a further one is a further decision
    form = await review("500", "a second, deliberate one");
    press("Confirm adjustment", form);
    await waitFor(() => expect(wire.writes()).toHaveLength(3));
    expect(keys(wire)[2]).not.toBe(keys(wire)[0]);
  });

  test("after a success the same amount again is a new adjustment", async () => {
    const wire = await lookUp();
    press("Confirm adjustment", await review("500"));
    await screen.findByText(/Done/);
    press("Confirm adjustment", await review("500"));
    await waitFor(() => expect(wire.writes()).toHaveLength(2));
    expect(keys(wire)[1]).not.toBe(keys(wire)[0]);
  });

  test("a second press while the first is in flight sends nothing", async () => {
    const wire = await lookUp();
    const form = await review("500");
    press("Confirm adjustment", form);
    const again = form.queryByRole("button", { name: /Confirm adjustment|Sending/ });
    if (again !== null) again.click();
    await screen.findByText(/Done/);
    expect(wire.writes()).toHaveLength(1);
  });

  test("while one is in flight it can be neither replaced nor dismissed", async () => {
    await lookUp();
    const form = await review("500");
    press("Confirm adjustment", form);
    for (const name of ["Review adjustment", "Cancel"]) expect(form.getByRole("button", { name })).toHaveProperty("disabled", true);
    await screen.findByText(/Done/);
    expect(form.getByRole("button", { name: "Review adjustment" })).toHaveProperty("disabled", false);
  });

  test("a refusal is the server's own words, and nothing suggests it may have happened", async () => {
    await lookUp({ [ADJUST]: () => refusal(400, "invalid_request", "amount is past one operation's maximum") });
    const form = await review("500");
    press("Confirm adjustment", form);
    const alert = await form.findByRole("alert");
    expect(alert.textContent).toContain("past one operation's maximum");
    expect(alert.textContent).not.toMatch(/may or may not/);
  });
});

describe("unblocking and rebuilding", () => {
  test.each([
    ["Unblock", "Reason to unblock", "Unblock", "/v1/admin/unblock"],
    ["Rebuild the hot account", "Reason to rebuild", "Rebuild", "/v1/admin/rehydrate"],
  ])("%s sends the scope, the person and the reason", async (card, field, button, path) => {
    const wire = await lookUp({ [`POST ${at(path)}`]: () => accepted() });
    const form = await region(card);
    press(button, form);
    expect(form.getByRole("alert").textContent).toMatch(/reason/i);
    expect(wire.writes()).toHaveLength(0);
    type(field, "ticket 9", form);
    press(button, form);
    await screen.findByText(/Done/);
    const [sent] = wire.writes();
    expect(sent!.url.pathname).toBe(at(path));
    expect(sent!.body).toEqual({ actor: "dana", reason: "ticket 9", scope: { kind: "workspace", id: "w1" } });
    expect(sent!.headers.get("idempotency-key")).toBeTruthy();
  });
});

describe("a figure the books cannot hold is not shown", () => {
  test("a fraction in a balance is refused, not rounded", async () => {
    const wire = fakeFetch({ ...standardRoutes, "GET /api/ops/v1/credits": () => ({ ...creditsWire, balance: { ...creditsWire.balance, remaining: 1.5 } }) });
    render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} />);
    type("Scope id", "w1");
    press("Look up");
    await screen.findByRole("alert");
    expect(document.body.textContent).not.toMatch(/1\.5|\b2 credits/);
  });
});
