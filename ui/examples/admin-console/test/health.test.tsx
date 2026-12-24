// @vitest-environment jsdom
// Whether the books and the hot tier agree, and the repairs an operator may ask for. The repairs are requests to a worker: each names a
// person and a reason under a key, and the one that stops a shard's spending says so before it is sent.
import { render, screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";
import { AdminConsole } from "../src/index.js";
import { press, region, signIn, type } from "./page.js";
import { BASE, accepted, at, driftWire, fakeFetch, standardRoutes, type Route } from "./wire.js";

async function open(routes: Record<string, Route> = {}, realm?: string) {
  const wire = fakeFetch({ ...standardRoutes, ...routes });
  render(<AdminConsole baseUrl={BASE} fetch={wire.fetch} pollMs={5} />);
  signIn("dana", realm);
  press("Health");
  const reason = screen.getByLabelText("Reason for the operation");
  return { wire, reason };
}

describe("drift", () => {
  test("shows each run and the realm's findings", async () => {
    const { wire } = await open({}, "acme");
    const drift = await region("Drift");
    const found = await drift.findByRole("row", { name: /w9/ });
    for (const figure of ["75", "100", "-25"]) expect(found.textContent).toContain(figure);
    expect(found.textContent).toContain("healed");
    expect(drift.getByText(/Nothing drifted/)).toBeTruthy(); // the run of shard 0
    const read = wire.calls.find((c) => c.url.pathname === at("/v1/admin/drift"))!;
    expect(read.url.searchParams.get("realm")).toBe("acme");
  });

  test("no run yet is said, not drawn as an empty table", async () => {
    await open({ [`GET ${at("/v1/admin/drift")}`]: () => ({ runs: [] }) });
    const drift = await region("Drift");
    await drift.findByText(/No reconcile run/);
    expect(drift.queryByRole("table")).toBeNull();
  });

  test("a fraction in a finding is refused, not rounded", async () => {
    const bad = structuredClone(driftWire);
    bad.runs[0]!.findings[0]!.drift = -25.5;
    await open({ [`GET ${at("/v1/admin/drift")}`]: () => bad });
    const drift = await region("Drift");
    await drift.findByRole("alert");
    expect(drift.queryByText(/-25|-26/)).toBeNull();
  });
});

describe("repairs", () => {
  test("a reconcile names its shard and kind, and shard zero is a shard", async () => {
    const { wire } = await open({ [`POST ${at("/v1/admin/reconcile")}`]: () => accepted() });
    const form = await region("Reconcile and recover");
    type("Reason for the operation", "after the failover");
    type("Shard", "0", form);
    type("Kind", "full", form);
    press("Reconcile", form);
    await screen.findByText(/Done/);
    const [sent] = wire.writes();
    expect(sent!.body).toEqual({ actor: "dana", reason: "after the failover", shard: 0, kind: "full" });
    expect(sent!.headers.get("idempotency-key")).toBeTruthy();
  });

  test.each(["", "1.5", "-1", "two"])("shard %j is refused", async (shard) => {
    const { wire } = await open();
    const form = await region("Reconcile and recover");
    type("Reason for the operation", "r");
    type("Shard", shard, form);
    press("Reconcile", form);
    expect(form.getByRole("alert").textContent).toMatch(/shard/i);
    expect(wire.writes()).toHaveLength(0);
  });

  test("recovering a shard says that it freezes it, and waits to be confirmed", async () => {
    const { wire } = await open({ [`POST ${at("/v1/admin/shards/2/recover")}`]: () => accepted() });
    const form = await region("Reconcile and recover");
    type("Reason for the operation", "hot tier lost");
    type("Shard", "2", form);
    press("Recover", form);
    expect(form.getByRole("group", { name: "Confirm the recovery" }).textContent).toMatch(/refused/);
    expect(wire.writes()).toHaveLength(0);
    press("Confirm recovery", form);
    await screen.findByText(/Done/);
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "hot tier lost" });
  });

  test("a dead letter is replayed by its id, whatever is in it", async () => {
    const path = at("/v1/admin/dead-letters/a%2Fb/replay");
    const { wire } = await open({ [`POST ${path}`]: () => accepted() });
    const form = await region("Replay a dead letter");
    type("Reason for the operation", "bus was down");
    type("Dead letter id", "a/b", form);
    press("Replay", form);
    await screen.findByText(/Done/);
    expect(wire.writes()[0]!.url.pathname).toBe(path);
  });

  test("a subscription sweep names its account", async () => {
    const { wire } = await open({ [`POST ${at("/v1/admin/subdrift")}`]: () => accepted() });
    const form = await region("Subscription sweep");
    type("Reason for the operation", "webhooks were off");
    type("Provider account", "stripe-test", form);
    press("Run the sweep", form);
    await screen.findByText(/Done/);
    expect(wire.writes()[0]!.body).toEqual({ actor: "dana", reason: "webhooks were off", account: "stripe-test" });
  });

  test("without a reason no repair is sent", async () => {
    const { wire } = await open();
    const form = await region("Subscription sweep");
    type("Provider account", "stripe-test", form);
    press("Run the sweep", form);
    expect(form.getByRole("alert").textContent).toMatch(/reason/i);
    expect(wire.writes()).toHaveLength(0);
  });
});
