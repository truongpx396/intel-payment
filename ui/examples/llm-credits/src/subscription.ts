// The scope's subscription as the screen says it. The server holds it (GET /v1/subscription) and the provider is where it is
// changed, so what is said here ends at "Manage billing", the panel's way there.
import type { CreditsSnapshot } from "@intel-payment/credits-ui";
import { formatDay } from "./dates.js";

/** GET /v1/subscription: the live subscription, else the newest the scope ever had. */
export interface Subscription {
  readonly planCode: string;
  readonly status: string;
  /** Absent when the server has no period for it (it sends the zero time). */
  readonly periodEnd?: string;
  readonly cancelAtPeriodEnd: boolean;
  readonly graceUntil?: string;
}

// The statuses the server counts as a scope's one live subscription (billing/domain Sub.Live).
const LIVE: ReadonlySet<string> = new Set(["trialing", "active", "past_due", "paused"]);
export const isLive = (s: Subscription | null): s is Subscription => s !== null && LIVE.has(s.status);

// A subscription checkout makes a new subscription at the provider, so a scope that has one is not sold another: it is changed, not bought.
export const ALREADY_SUBSCRIBED = "You already have a subscription. Change or cancel it with Manage billing.";

/** What the current plan's card says about its own future. A failed or paused one is said by a notice instead. */
export function currentPlanLine(s: Subscription, timeZone?: string): string | undefined {
  if ((s.status !== "active" && s.status !== "trialing") || s.periodEnd === undefined) return undefined;
  return `${s.cancelAtPeriodEnd ? "Ends" : "Renews"} on ${formatDay(s.periodEnd, timeZone)}`;
}

type Notice = NonNullable<CreditsSnapshot["notices"]>[number];

/** What needs the person's attention. A healthy subscription, and one that is over, need none. */
export function subscriptionNotices(s: Subscription | null, timeZone?: string): Notice[] {
  if (!isLive(s)) return [];
  if (s.status === "past_due") {
    const until = s.graceUntil === undefined ? "" : ` before ${formatDay(s.graceUntil, timeZone)} to keep your plan`;
    return [{ kind: "payment_failed", title: "Your last payment failed.", body: `Update your payment method with Manage billing${until}.` }];
  }
  if (s.status === "paused") return [{ kind: "plan_paused", title: "Your subscription is paused.", body: "Resume it with Manage billing." }];
  if (!s.cancelAtPeriodEnd) return [];
  if (s.periodEnd === undefined) return [{ kind: "plan_ending", title: "Your plan will not renew." }];
  return [{ kind: "plan_ending", title: `Your plan ends on ${formatDay(s.periodEnd, timeZone)}.`, body: "It will not renew." }];
}
