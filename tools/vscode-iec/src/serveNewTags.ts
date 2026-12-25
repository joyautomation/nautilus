// `naut logix serve` binds the controller's tags when it starts. After a
// deploy it browses again, and its gateway says the tags changed, but only
// in its terminal and on its web page. This tells the editor's user when
// there are new ones, which they see only after restarting serve.

/** How often a connected controller's gateway is asked. */
export const GATEWAY_EVERY_MS = 5000;

/** The new-tags part of the gateway's message ("… 2 new (A, B), …",
 * logix/facade/rebrowse.go), or undefined when it reports none. */
export function newTagsIn(gateway: unknown): { count: number; key: string } | undefined {
  const g = gateway as { kind?: unknown; message?: unknown } | null;
  if (g?.kind !== "logix-gateway" || typeof g.message !== "string") return undefined;
  const m = g.message.match(/tags changed since this serve started: (\d+) new \([^)]*\)/);
  return m ? { count: Number(m[1]), key: m[0] } : undefined;
}

export function newTagsNotice(count: number): string {
  return `The controller has ${count} new ${count === 1 ? "tag" : "tags"}. Restart \`naut logix serve\` to see ${count === 1 ? "it" : "them"}.`;
}

/** Asks the gateway now and then, and notifies once for each set of new
 * tags it reports: not again until it reports a different set, or none
 * and then this one. */
export class ServeNewTags {
  private askedAt = 0;
  private asking = false;
  private noGateway = false;
  private told: string | undefined;

  constructor(
    private readonly get: (url: string) => Promise<Pick<Response, "status" | "ok" | "json">>,
    private readonly notify: (message: string) => void,
  ) {}

  /** A new connection: the server there may be a different one. */
  reconnected(): void {
    this.noGateway = false;
    this.askedAt = 0;
  }

  async check(runtimeUrl: string, now = Date.now()): Promise<void> {
    if (this.noGateway || this.asking || now - this.askedAt < GATEWAY_EVERY_MS) return;
    this.askedAt = now;
    this.asking = true;
    try {
      const res = await this.get(runtimeUrl + "/api/logix/gateway");
      // A controller that is not a Logix serve has no gateway.
      if (res.status === 404) this.noGateway = true;
      if (!res.ok) return;
      const found = newTagsIn(await res.json());
      if (found && found.key !== this.told) this.notify(newTagsNotice(found.count));
      this.told = found?.key;
    } catch {
      // gone or restarting: ask again later
    } finally {
      this.asking = false;
    }
  }
}
