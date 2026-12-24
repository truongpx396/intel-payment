export interface AdminConsoleProps {
  readonly baseUrl: string;
  readonly fetch?: typeof fetch;
  /** Who is signed in, when the host knows: it is then the actor of every write, and the page does not ask. */
  readonly operator?: string;
  /** How often a recorded operation is asked about. */
  readonly pollMs?: number;
}

export function AdminConsole(_: AdminConsoleProps) {
  return <main />;
}
