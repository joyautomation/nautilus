// What `naut hmi style --json` answered, for styleFeed.ts. No vscode here, so
// node --test can load it.

export interface StyleFacts {
  style: string;
  plant: Record<string, string>;
  components: Record<string, unknown[]>;
  fonts: Record<string, string>;
  problems?: string[];
}

export const NEEDS_NEWER = "Style needs a newer naut: update the CLI to draw with style.yaml here.";

/** The command's answer, or why there is none. A naut from before the command
 * prints the `naut hmi` usage and exits 2. */
export function readFacts(code: number | undefined, stdout: string, stderr: string): { facts: StyleFacts } | { problem: string } {
  if (code === 0) {
    try {
      return { facts: JSON.parse(stdout) as StyleFacts };
    } catch {
      return { problem: "Style: naut printed something that isn't JSON." };
    }
  }
  if (code === 2 && stderr.includes("usage: naut hmi")) return { problem: NEEDS_NEWER };
  return { problem: "Style: " + (stderr.trim().split("\n")[0] || "naut did not run") };
}

/** Whether a webview's new style text may replace the file: only if the file
 *  still is the text the webview worked from. */
export function mayReplace(current: string, base: string): boolean {
  return current.replace(/\r\n/g, "\n") === base.replace(/\r\n/g, "\n");
}
