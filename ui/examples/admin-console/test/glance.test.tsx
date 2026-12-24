// @vitest-environment jsdom
// What makes it a tool and not a set of forms: the operator sees what a change will do before confirming it, what has become of
// everything they asked for, and what needs them — and can get from a finding to the customer it is about without retyping.
import { render, screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { AdminConsole } from "../src/index.js";
import { press, region, signIn, type } from "./page.js";
import { BASE, accepted, at, driftWire, fakeFetch, operation, refusal, standardRoutes, type Route } from "./wire.js";

const ADJUST = `POST ${at("/v1/admin/adjustments")}`;

function start(routes: Record<string, Route> = {}) {
  const wire = fakeFetch({ ...standardRoutes, [ADJUST]: () => accepted(), ...routes });
  render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} pollMs={5} />);
  signIn();
  return wire;
}

async function review(amount: string) {
  type("Scope id", "w1");
  press("Look up");
  await screen.findByRole("region", { name: "Balance" });
  const form = await region("Adjust the balance");
  type("Amount", amount, form);
  type("Reason for the adjustment", "ticket 4412", form);
  press("Review adjustment", form);
  return form;
}

describe("before confirming", () => {
  test("the balance now and the balance it would leave are both said", async () => {
    start();
    const confirm = (await review("500")).getByRole("group", { name: "Confirm the adjustment" });
    expect(confirm.textContent).toContain("12,480");
    expect(confirm.textContent).toContain("12,980");
  });

  test("taking more than there is says that the policy decides what happens, and promises no figure", async () => {
    start();
    const confirm = (await review("-20000")).getByRole("group", { name: "Confirm the adjustment" });
    expect(confirm.textContent).toMatch(/more than the balance/);
    expect(confirm.textContent).not.toContain("-7,520");
  });
});

describe("what became of what was asked", () => {
  test("every request is listed with its reason and its status, and is followed wherever the operator goes", async () => {
    let status = "pending";
    start({ [`GET ${at("/v1/admin/operations/op-1")}`]: () => operation(status) });
    press("Confirm adjustment", await review("500"));
    await screen.findByText(/Waiting for the worker/);
    press(/^Activity/);
    const row = (await region("Requests from this page")).getByRole("row", { name: /Adjustment/ });
    for (const part of ["workspace w1", "+500", "ticket 4412", "pending"]) expect(row.textContent).toContain(part);
    status = "succeeded";
    await (await region("Requests from this page")).findByText("succeeded");
  });

  test("any operation can be checked by its id, so a reload loses nothing", async () => {
    const wire = start({ [`GET ${at("/v1/admin/operations/op-77")}`]: () => operation("failed", { id: "op-77", kind: "rehydrate", actor: "lee", reason: "cold account", error: "no such scope" }) });
    press(/^Activity/);
    const find = await region("Find an operation");
    type("Operation id", " op-77 ", find);
    press("Check", find);
    for (const part of ["rehydrate", "failed", "lee", "cold account", "no such scope"]) await find.findByText(new RegExp(part));
    expect(wire.writes()).toHaveLength(0);
  });

  test("an id nobody knows says so", async () => {
    start({ [`GET ${at("/v1/admin/operations/nope")}`]: () => refusal(404, "not_found", "no such operation") });
    press(/^Activity/);
    const find = await region("Find an operation");
    type("Operation id", "nope", find);
    press("Check", find);
    expect((await find.findByRole("alert")).textContent).toContain("no such operation");
  });
});

describe("health at a glance", () => {
  const unhealed = () => {
    const d = structuredClone(driftWire);
    d.runs[0]!.findings[0]!.healed = false;
    return d;
  };

  test("says when the books were last checked and how much needs a person", async () => {
    start({ [`GET ${at("/v1/admin/drift")}`]: unhealed });
    press("Health");
    const glance = await region("At a glance");
    expect((await glance.findByRole("group", { name: "Needs attention" })).textContent).toContain("1");
    expect(glance.getByRole("group", { name: "Last reconcile" }).textContent).toContain("shard 3");
    expect(glance.getByRole("group", { name: "Findings" }).textContent).toContain("1");
  });

  test("a finding opens the customer it is about", async () => {
    const wire = start();
    press("Health");
    const drift = await region("Drift");
    await drift.findByRole("row", { name: /w9/ });
    press("Open workspace w9", drift);
    await screen.findByRole("region", { name: "Adjust the balance" });
    const read = wire.calls.find((c) => c.url.pathname === at("/v1/credits"))!;
    expect(read.url.searchParams.get("scope_id")).toBe("w9");
  });
});
