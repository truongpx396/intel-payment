// @vitest-environment jsdom
// What the reference screen adds so that a person can read it: what a plan unlocks, times as dates, and a way out that exists.
import { render, screen, within } from "@testing-library/react";
import { SnapshotError } from "@intel-payment/credits-ui";
import { describe, expect, test } from "vitest";
import { LlmCreditsScreen, toOffers } from "../src/index.js";
import { BASE, creditsWire, fakeFetch, standardRoutes } from "./wire.js";

const scope = { realm: "acme", kind: "workspace", id: "w1" };

const plan = (entitlements: unknown) => ({ data: [{ code: "pro", name: "Pro", kind: "subscription", credit_allotment: 5, interval: "month", prices: { USD: 100 }, entitlements }] });

describe("a plan says what it unlocks", () => {
  test("entitlements become benefits: a flag that is on, a quota, an unlimited one and a choice; a flag that is off is not advertised", () => {
    const [offer] = toOffers(
      plan([
        { key: "priority_queue", kind: "flag", value: true },
        { key: "sso", kind: "flag", value: false },
        { key: "max_projects", kind: "quota", value: 2_000 },
        { key: "seats", kind: "quota", value: -1 },
        { key: "support_tier", kind: "enum", value: "gold" },
      ]),
      "USD",
      null,
    );
    expect(offer!.features).toEqual([
      { label: "Priority queue", value: "Included" },
      { label: "Max projects", value: "2,000" },
      { label: "Seats", value: "Unlimited" },
      { label: "Support tier", value: "gold" },
    ]);
  });

  test("a plan with none says nothing", () => {
    expect(toOffers(plan(undefined), "USD", null)[0]!.features).toBeUndefined();
  });

  test("a fraction in a quota is refused, not rounded", () => {
    expect(() => toOffers(plan([{ key: "seats", kind: "quota", value: 1.5 }]), "USD", null)).toThrow(SnapshotError);
  });
});

describe("times are written for a person", () => {
  test("a ceiling's reset and a ledger row read as dates, in the zone asked for", async () => {
    render(<LlmCreditsScreen baseUrl={BASE} scope={scope} currency="USD" fetch={fakeFetch(standardRoutes).fetch} timeZone="UTC" />);
    await screen.findByRole("region", { name: "Balance" });
    expect(document.querySelector('[data-limit="org_daily"] .cu-limit-window')!.textContent).toBe("Resets Sep 30, 2026, 12:00 AM UTC");
    const time = document.querySelector('[data-row="id-1"] time')!;
    expect(time.textContent).toBe("Sep 29, 2026, 11:59 AM UTC");
    expect(time.getAttribute("dateTime")).toBe("2026-09-29T11:59:59.5Z"); // the exact instant stays in the page
  });
});

describe("the way out of an empty balance is on this page", () => {
  test("Top up goes to the plans below it, and they are there", async () => {
    const spent = { ...creditsWire, balance: { ...creditsWire.balance, remaining: 0, pools: [{ key: "general", label: "general", remaining: 0 }] } };
    render(<LlmCreditsScreen baseUrl={BASE} scope={scope} currency="USD" fetch={fakeFetch({ ...standardRoutes, "GET /api/payments/v1/credits": () => spent }).fetch} />);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByRole("link", { name: "Top up" }).getAttribute("href")).toBe("#cu-billing");
    await screen.findByRole("region", { name: "Plans" });
    expect(document.getElementById("cu-billing")?.querySelector('[aria-label="Plans"]')).toBeTruthy();
  });
});
