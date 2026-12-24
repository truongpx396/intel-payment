import type { Int, Quantity } from "@intel-payment/credits-ui";

export function parseAmount(_text: string): Quantity | null {
  return null;
}

export function parsePrice(_text: string, _currency: string): Int | null {
  return null;
}

export function isSecretRef(_text: string): boolean {
  return false;
}
