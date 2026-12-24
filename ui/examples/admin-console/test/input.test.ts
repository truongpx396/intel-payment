// What a person types becomes what the server is sent, or nothing. Every number that reaches the books is made of digits: no float is
// read, rounded or multiplied on the way, and an amount that could be read two ways is read none.
import fc from "fast-check";
import { describe, expect, test } from "vitest";
import { Intent, isSecretRef, parseAmount, parsePrice } from "../src/index.js";

describe("an adjustment is a whole, non-zero number of credits", () => {
  test.each([
    ["500", 500],
    ["+500", 500],
    ["-500", -500],
    ["  12  ", 12],
    ["9007199254740991", Number.MAX_SAFE_INTEGER],
  ])("%j is %d", (text, want) => {
    expect(parseAmount(text)).toBe(want);
  });

  test.each(["", " ", "0", "-0", "1.5", "1.0", "1e3", "1,000", "0x10", "5 5", "--5", "five", "9007199254740992"])("%j is refused", (text) => {
    expect(parseAmount(text)).toBeNull();
  });

  test("every safe non-zero integer survives being typed", () => {
    fc.assert(
      fc.property(fc.integer({ min: -Number.MAX_SAFE_INTEGER, max: Number.MAX_SAFE_INTEGER }).filter((n) => n !== 0), (n) => {
        expect(parseAmount(String(n))).toBe(n);
      }),
    );
  });
});

describe("a price is typed in the currency's own units and sent in its minor units", () => {
  test.each([
    ["19.99", "USD", 1999], // 19.99 * 100 is 1998.9999999999998 in floating point
    ["0.29", "USD", 29],
    ["25", "USD", 2500],
    ["25.5", "EUR", 2550],
    ["0", "USD", 0],
    ["1500", "JPY", 1500],
    ["1.250", "KWD", 1250],
  ])("%j %s is %d minor units", (text, currency, want) => {
    expect(parsePrice(text, currency)).toBe(want);
  });

  test.each([
    ["19.999", "USD"],
    ["1.5", "JPY"],
    ["-5", "USD"],
    ["1e3", "USD"],
    ["1,00", "EUR"],
    [".5", "USD"],
    ["5.", "USD"],
    ["", "USD"],
    ["5", "us"],
    ["5", "DOLLARS"],
    ["90071992547409.92", "USD"],
  ])("%j %s is refused, not rounded", (text, currency) => {
    expect(parsePrice(text, currency)).toBeNull();
  });

  test("any amount of minor units, written out, reads back as itself", () => {
    fc.assert(
      fc.property(fc.integer({ min: 0, max: Number.MAX_SAFE_INTEGER }), (minor) => {
        const s = String(minor).padStart(3, "0");
        expect(parsePrice(`${s.slice(0, -2)}.${s.slice(-2)}`, "USD")).toBe(minor);
      }),
    );
  });
});

describe("a secret is named, never pasted", () => {
  test.each(["env:STRIPE_SECRET_KEY", "file:/run/secrets/stripe_key"])("%s is a reference", (ref) => {
    expect(isSecretRef(ref)).toBe(true);
  });

  test.each(["", "sk_live_51Habcdef", "whsec_abcdef", "env:", "env: KEY", "env:sk-live-abc", "file:relative/path", "file:", "vault:secret/x", "https://example.com/key"])("%j is not", (ref) => {
    expect(isSecretRef(ref)).toBe(false);
  });
});

describe("one intention has one idempotency key until it is known to be done", () => {
  test("asking again for the same thing gives the same key; another thing gives another", () => {
    const intent = new Intent();
    const first = intent.keyFor("adjust w1 500");
    expect(intent.keyFor("adjust w1 500")).toBe(first);
    expect(intent.keyFor("adjust w1 600")).not.toBe(first);
    expect(intent.keyFor("adjust w1 500")).toBe(first); // looking at something else does not forget what is unsettled
  });

  test("once settled, the same words are a new intention", () => {
    const intent = new Intent();
    const first = intent.keyFor("adjust w1 500");
    intent.settle("adjust w1 500");
    expect(intent.keyFor("adjust w1 500")).not.toBe(first);
  });
});
