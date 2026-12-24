export class Intent {
  keyFor(_what: string): string {
    return globalThis.crypto.randomUUID();
  }
  settle(_what: string): void {}
}
