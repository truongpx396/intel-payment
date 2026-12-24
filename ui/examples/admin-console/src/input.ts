// What a person types becomes what the server is sent, or nothing. Digits only: no float is read, multiplied or rounded on the way.
import { quantity, type Int, type Quantity } from "@intel-payment/credits-ui";

// Number() rounds a long run of digits to something past the safe range, so the range test also catches what it rounded.
const safe = (digits: string): number | null => (Number.isSafeInteger(Number(digits)) ? Number(digits) : null);

/** A signed, whole, non-zero number of credits: "500", "+500", "-500". No separators, no fraction, no exponent. */
export function parseAmount(text: string): Quantity | null {
  const m = /^\s*([+-]?)(\d+)\s*$/.exec(text);
  const n = m === null ? null : safe(m[2]!);
  if (m === null || n === null || n === 0) return null;
  return quantity(m[1] === "-" ? -n : n);
}

/** A whole number from zero: a plan's credits, a shard. */
export function parseCount(text: string): Quantity | null {
  const m = /^\s*(\d+)\s*$/.exec(text);
  const n = m === null ? null : safe(m[1]!);
  return n === null ? null : quantity(n);
}

/** How many decimals a currency's amounts are written with; the console shows the minor units it will send beside every price. */
export function minorDigits(currency: string): number {
  return new Intl.NumberFormat("en-US", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
}

/** "19.99" in USD is 1999. More decimals than the currency has is refused, never rounded. */
export function parsePrice(text: string, currency: string): Int | null {
  if (!/^[A-Z]{3}$/.test(currency)) return null;
  const m = /^\s*(\d+)(?:\.(\d+))?\s*$/.exec(text);
  if (m === null) return null;
  const digits = minorDigits(currency);
  const fraction = m[2] ?? "";
  if (fraction.length > digits) return null;
  const n = safe(m[1]! + fraction.padEnd(digits, "0"));
  return n === null ? null : quantity(n);
}

/** Minor units back in the currency's own units, by moving the point through the digits. */
export function formatMinor(minor: Int, currency: string): string {
  const digits = minorDigits(currency);
  const s = String(minor).padStart(digits + 1, "0");
  return `${digits === 0 ? s : `${s.slice(0, -digits)}.${s.slice(-digits)}`} ${currency}`;
}

/** A secret is named (env:NAME, file:/absolute/path), never pasted: a raw key does not leave the browser. */
export function isSecretRef(text: string): boolean {
  return /^(env:[A-Za-z_]\w*|file:\/\S+)$/.test(text);
}
