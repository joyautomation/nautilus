// What `naut hmi style --json` answered, for styleFeed.ts. No vscode here, so
// node --test can load it.

import * as fs from "node:fs";
import * as path from "node:path";

export interface StyleFacts {
  style: string;
  plant: Record<string, string>;
  /** Each kind's base asset type. */
  bases?: Record<string, string>;
  components: Record<string, unknown[]>;
  fonts: Record<string, string>;
  check?: string[];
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

/** Whether the manifest's style: name stays in the project folder, links
 *  followed: the editor reads and writes that file. */
export function confined(root: string, style: string): boolean {
  // a backslash is part of a name except on Windows
  const parts = style.split(path.sep === "\\" ? /[\\/]+/ : /\/+/).filter((p) => p !== "" && p !== ".");
  if (path.isAbsolute(style) || !parts.length || parts.includes("..")) return false;
  try {
    const top = fs.realpathSync(root);
    let at = top;
    for (const part of parts) {
      at = path.join(at, part);
      // nothing there yet: the file will be made under what was checked
      if (!fs.lstatSync(at, { throwIfNoEntry: false })) return true;
      // a link to nothing throws, and is refused
      const rel = path.relative(top, fs.realpathSync(at));
      if (rel.split(path.sep)[0] === ".." || path.isAbsolute(rel)) return false;
    }
    return true;
  } catch {
    return false;
  }
}

/** What a style webview's message asks of the host: the style page's. */
export function onStyleMessage(
  msg: { type?: unknown; base?: unknown; text?: unknown; msg?: unknown } | undefined,
  feed: { send(): void; edit(base: string, next: string): void; open(): void },
  warn: (text: string) => void
): void {
  if (msg?.type === "styleReady") feed.send();
  else if (msg?.type === "styleEdit" && typeof msg.base === "string" && typeof msg.text === "string") feed.edit(msg.base, msg.text);
  else if (msg?.type === "openStyle") feed.open();
  // an edit the webview refused to make
  else if (msg?.type === "mimicError") warn("nautilus: " + String(msg.msg ?? ""));
}
