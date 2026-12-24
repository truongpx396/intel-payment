/**
 * One thing the operator means to do has one Idempotency-Key until the server is known to hold it. The key follows WHAT is done (the
 * action, its target, its amount), not the words given for it: an edited reason after a lost answer then meets the server's conflict
 * check, where a fresh key would have booked the same thing twice. Kept for the life of the page.
 */
export class Intent {
  readonly #open = new Map<string, string>();
  keyFor(what: string): string {
    let key = this.#open.get(what);
    if (key === undefined) {
      key = globalThis.crypto.randomUUID();
      this.#open.set(what, key);
    }
    return key;
  }
  settle(what: string): void {
    this.#open.delete(what);
  }
}
