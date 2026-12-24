// @vitest-environment jsdom
// What a scope that already subscribes is offered. A subscription checkout makes a subscription at the provider, so offering one to a scope
// that has a live subscription sells it a second one, billed beside the first; the books allow one live subscription a scope.
import { render, screen } from "@testing-library/react";
import { deriveCatalog } from "@intel-payment/credits-ui";
import { describe, expect, test } from "vitest";
import { LlmCreditsScreen, RestCheckoutSource } from "../src/index.js";
import { BASE, fakeFetch, standardRoutes, subscriptionWire } from "./wire.js";

const scope = { realm: "acme", kind: "workspace", id: "w1" };
const withSubscription = (sub: unknown) => ({ ...standardRoutes, "GET /api/payments/v1/subscription": () => sub as never });
const subscription = (status: string, over: Record<string, unknown> = {}) => ({ ...subscriptionWire, status, ...over });

type Routes = Parameters<typeof fakeFetch>[0];

function source(routes: Routes) {
  const f = fakeFetch(routes);
  return { f, c: new RestCheckoutSource({ baseUrl: BASE, fetch: f.fetch, currency: "USD", successUrl: "https://app.example/b?checkout=done", cancelUrl: "https://app.example/b", returnUrl: "https://app.example/b" }) };
}

async function actions(routes: Routes) {
  const cat = deriveCatalog(await source(routes).c.catalog(scope));
  return Object.fromEntries([...cat.subscriptions, ...cat.oneTime].map((o) => [o.code, o.action.kind]));
}

describe("a live subscription is never sold a second one", () => {
  test.each(["trialing", "active", "past_due", "paused"])("%s: the other plan has no checkout, and a one-time pack is still for sale", async (status) => {
    expect(await actions(withSubscription(subscription(status)))).toEqual({ free: "current", pro: "blocked", enterprise: "contact", "topup-10": "checkout" });
  });

  test.each(["canceled", "incomplete"])("%s: nothing is the current plan, and it can be taken again", async (status) => {
    expect(await actions(withSubscription(subscription(status)))).toEqual({ free: "checkout", pro: "checkout", enterprise: "contact", "topup-10": "checkout" });
  });

  test("a scope that never subscribed is offered every priced plan", async () => {
    expect(await actions(withSubscription(null))).toEqual({ free: "checkout", pro: "checkout", enterprise: "contact", "topup-10": "checkout" });
  });

  test("the block says why, and where the change is made", async () => {
    const cat = deriveCatalog(await source(withSubscription(subscription("active"))).c.catalog(scope));
    const pro = cat.subscriptions.find((o) => o.code === "pro")!;
    expect(pro.action.kind === "blocked" ? pro.action.reason : "").toContain("Manage billing");
  });

  test("a blocked plan is not started even when asked for: nothing is posted", async () => {
    const { c, f } = source(withSubscription(subscription("active")));
    await c.catalog(scope);
    await expect(c.begin(scope, "pro")).rejects.toThrow(/pro/);
    expect(f.calls.some((x) => x.init.method === "POST")).toBe(false);
  });

  test("on the screen an active subscriber has no button for another subscription", async () => {
    render(<LlmCreditsScreen baseUrl={BASE} scope={scope} currency="USD" fetch={fakeFetch(withSubscription(subscription("active"))).fetch} />);
    await screen.findByRole("button", { name: "Choose 10k top-up" });
    expect(screen.queryByRole("button", { name: "Choose Pro" })).toBeNull();
    expect(document.querySelector('[data-offer="pro"]')!.getAttribute("data-state")).toBe("blocked");
    expect(screen.getByRole("button", { name: "Manage billing" })).toBeTruthy();
  });
});

describe("a subscription that needs attention is said at the top of the screen", () => {
  async function drawn(sub: unknown, props: Partial<Parameters<typeof LlmCreditsScreen>[0]> = {}) {
    render(<LlmCreditsScreen baseUrl={BASE} scope={scope} currency="USD" fetch={fakeFetch(withSubscription(sub)).fetch} timeZone="UTC" {...props} />);
    await screen.findByRole("button", { name: "Choose 10k top-up" });
  }
  const notices = () => [...document.querySelectorAll('[data-cu="notice"]')].map((n) => `${n.getAttribute("data-kind")}: ${n.textContent}`);
  const freeCard = () => document.querySelector('[data-offer="free"]')!.textContent;

  test("a failed payment says so, and until when the plan holds", async () => {
    await drawn(subscription("past_due", { grace_until: "2026-10-05T00:00:00Z" }));
    expect(notices()).toEqual(["payment_failed: Your last payment failed.Update your payment method with Manage billing before Oct 5, 2026 to keep your plan."]);
  });

  test("a plan that will not renew says when it ends", async () => {
    await drawn(subscription("active", { cancel_at_period_end: true }));
    expect(notices()).toEqual(["plan_ending: Your plan ends on Oct 28, 2026.It will not renew."]);
    expect(freeCard()).toContain("Ends on Oct 28, 2026");
  });

  test("a paused subscription says so", async () => {
    await drawn(subscription("paused"));
    expect(notices()).toEqual(["plan_paused: Your subscription is paused.Resume it with Manage billing."]);
  });

  test("a healthy plan raises nothing, and its card says when it renews", async () => {
    await drawn(subscription("active"));
    expect(notices()).toEqual([]);
    expect(freeCard()).toContain("Renews on Oct 28, 2026");
  });

  test("a period the server does not have is not printed as the year 1", async () => {
    await drawn(subscription("active", { current_period_end: "0001-01-01T00:00:00Z", cancel_at_period_end: true }));
    expect(notices()).toEqual(["plan_ending: Your plan will not renew."]);
    expect(document.body.textContent).not.toContain("0001");
  });

  test("a subscription that cannot be read costs the warning, never the balance", async () => {
    const routes = Object.fromEntries(Object.entries(standardRoutes).filter(([route]) => !route.endsWith("/subscription")));
    render(<LlmCreditsScreen baseUrl={BASE} scope={scope} currency="USD" fetch={fakeFetch(routes).fetch} />);
    expect((await screen.findByRole("region", { name: "Balance" })).textContent).toContain("12,480 credits");
    expect(notices()).toEqual([]);
  });

  test("a member's view is not told about the workspace's billing", async () => {
    await drawn(subscription("past_due"), { member: { kind: "user", id: "u1" } });
    expect(notices()).toEqual([]);
  });
});
