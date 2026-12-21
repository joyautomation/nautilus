// The pure half of "Read Controller into Project" (logixRead.ts): the one
// naut call it makes, and what its answer says. No vscode import, so
// node:test runs it as is.
//
//   naut logix pull --project <project> --json
//
// pull only reads the controller. It never overwrites a routine the project
// changed: a file only the project changed is KEPT (exit 0); a file both sides
// changed, a file the controller dropped, or a manifest edit it would need
// STOPS the pull (exit 5, nothing written). This extension passes no flag that
// loosens that, and shows the verdicts as they come.

export type PullItem = { kind: string; name: string; verdict: string; details: string[] };

export type PullReport = {
  schema: number;
  ok: boolean;
  stopped: boolean;
  controller: string;
  summary: Record<string, number>;
  items: PullItem[];
  written: string[];
  warnings: string[];
  error?: string;
  diff_error?: string;
  notes: string[];
};

/** The whole argument list: pull and nothing else. In particular no
 * --comm-path (the project's manifest names the controller) and nothing that
 * sends to it. */
export function pullArgs(projectDir: string): string[] {
  return ["logix", "pull", "--project", projectDir, "--json"];
}

/** Exit 0 pulled, 5 stopped with nothing written; both print a report. 1 and
 * 2 print one too, but with an error and no verdicts: shown as a failure. */
export type Outcome = "pulled" | "stopped" | "failed";
export function outcome(code: number | undefined): Outcome {
  return code === 0 ? "pulled" : code === 5 ? "stopped" : "failed";
}

/** The report from the stdout of `naut logix pull --json`, or why not. */
export function parsePull(stdout: string): PullReport | string {
  let r: unknown;
  try {
    r = JSON.parse(stdout);
  } catch {
    return "naut logix pull printed something that is not JSON";
  }
  const o = r as Partial<PullReport> | null;
  if (!o || o.schema !== 1 || !Array.isArray(o.items)) return "naut logix pull printed a report this extension does not know (schema " + String((o as { schema?: unknown })?.schema) + ")";
  return o as PullReport;
}

const ORDER: Record<string, number> = { STOPPED: 0, GONE: 1, MANIFEST: 2, KEPT: 3, TAKEN: 4, ADDED: 5, SAME: 6 };
const BLOCKING = new Set(["STOPPED", "GONE", "MANIFEST"]);

/** The items worth a line, worst first: everything but SAME. */
export function shown(r: PullReport): PullItem[] {
  return r.items
    .filter((i) => i.verdict !== "SAME")
    .sort((a, b) => (ORDER[a.verdict] ?? 9) - (ORDER[b.verdict] ?? 9) || a.name.localeCompare(b.name));
}

/** One line for a notification. */
export function headline(code: number | undefined, r: PullReport): string {
  const who = r.controller || "the controller";
  const o = outcome(code);
  if (o === "failed") return `Could not read ${who} into the project: ${r.error || "naut logix pull failed"}`;
  const n = (v: string) => r.items.filter((i) => i.verdict === v).length;
  if (o === "stopped") {
    const blocked = r.items.filter((i) => BLOCKING.has(i.verdict)).length;
    return `Pull stopped, nothing was written: ${blocked} item${blocked === 1 ? "" : "s"} changed on both sides or need your edit.`;
  }
  const taken = n("TAKEN") + n("ADDED");
  const kept = n("KEPT");
  const parts = [`${taken} file${taken === 1 ? "" : "s"} taken from ${who}`];
  if (kept) parts.push(`${kept} of yours kept`);
  return `Pull done: ${parts.join(", ")}.`;
}

/** The text of the document shown beside the editor. */
export function pullDocument(code: number | undefined, r: PullReport): string {
  const lines = [headline(code, r), "", "Read from the controller's own upload; nothing was sent to it. A file you changed is never overwritten.", ""];
  const rows = shown(r);
  if (rows.length === 0 && outcome(code) === "pulled") lines.push("The project already had everything.");
  for (const it of rows) {
    lines.push(`${it.verdict.padEnd(9)} ${it.kind} ${it.name}`);
    for (const d of it.details) lines.push("    " + d);
  }
  if (r.written.length) lines.push("", "Written:", ...r.written.map((w) => "  " + w));
  for (const w of r.warnings) lines.push("", "Warning: " + w);
  if (r.diff_error) lines.push("", "The comparison afterwards failed: " + r.diff_error);
  if (r.error) lines.push("", "Error: " + r.error);
  return lines.join("\n") + "\n";
}

export type Problem = { message: string; severity: "error" | "warning" | "info" };

/** What goes in the Problems panel: a stop is a warning per blocking item, a
 * kept file an info line. */
export function problems(r: PullReport): Problem[] {
  return shown(r)
    .filter((it) => BLOCKING.has(it.verdict) || it.verdict === "KEPT")
    .map((it) => ({
      message: `${it.kind} ${it.name}: ${it.verdict}${it.details.length ? " — " + it.details[0] : ""}`,
      severity: BLOCKING.has(it.verdict) ? "warning" : "info",
    }));
}
