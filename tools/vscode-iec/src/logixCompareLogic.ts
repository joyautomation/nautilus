// The pure half of "Compare with Logix Controller" (logixCompare.ts): the
// two naut calls it makes, and what their answer says. No vscode import, so
// node:test runs it as is.
//
//   naut logix upload -o <tmp.L5X> <project>      reads the controller only
//   naut logix diff --project <project> --json --ignore-values <tmp.L5X>
//
// `diff` exits 0 (nothing changed), 1 (something CHANGED) or 3 (something is
// REFUSED or NOT-CARRIED): all three print a report. Any other exit is not a
// comparison.

export type DiffItem = { kind: string; name: string; verdict: string; details: string[] };

export type DiffReport = {
  schema: number;
  ok: boolean;
  complete: boolean;
  summary: Record<string, number>;
  cause?: string;
  items: DiffItem[];
};

/** Arguments of the upload that reads the controller. */
export function uploadArgs(projectDir: string, out: string): string[] {
  // the flags first: naut stops reading them at the first other argument
  return ["logix", "upload", "-o", out, projectDir];
}

/** Arguments of the comparison; the values are left out, which a running
 * controller moves. */
export function diffArgs(projectDir: string, upload: string): string[] {
  return ["logix", "diff", "--project", projectDir, "--json", "--ignore-values", upload];
}

/** Exit codes of `naut logix diff` that come with a report. */
export function diffHasReport(code: number | undefined): boolean {
  return code === 0 || code === 1 || code === 3;
}

/** The report from the stdout of `naut logix diff --json`, or why not. */
export function parseDiff(stdout: string): DiffReport | string {
  let r: unknown;
  try {
    r = JSON.parse(stdout);
  } catch {
    return "naut logix diff printed something that is not JSON";
  }
  const o = r as Partial<DiffReport> | null;
  if (!o || o.schema !== 1 || !Array.isArray(o.items)) return "naut logix diff printed a report this extension does not know (schema " + String((o as { schema?: unknown })?.schema) + ")";
  return o as DiffReport;
}

const WORSE: Record<string, number> = { CHANGED: 0, REFUSED: 1, "NOT-CARRIED": 2, "EQUIVALENT-TEXT": 3, SAME: 4 };

/** The items worth a line, worst first: everything but SAME. */
export function differing(r: DiffReport): DiffItem[] {
  return r.items
    .filter((i) => i.verdict !== "SAME")
    .sort((a, b) => (WORSE[a.verdict] ?? 9) - (WORSE[b.verdict] ?? 9) || a.name.localeCompare(b.name));
}

/** One line for a notification. */
export function headline(controller: string, r: DiffReport): string {
  const bad = differing(r).filter((i) => i.verdict !== "EQUIVALENT-TEXT");
  if (bad.length === 0) return `${controller || "The controller"} matches the project${r.complete ? "" : " as far as it could be compared"}.`;
  const n = (v: string) => bad.filter((i) => i.verdict === v).length;
  const parts = ["CHANGED", "REFUSED", "NOT-CARRIED"].filter((v) => n(v) > 0).map((v) => `${n(v)} ${v.toLowerCase()}`);
  return `${controller || "The controller"} differs from the project: ${parts.join(", ")}.`;
}

/** The text of the document shown beside the editor. */
export function compareDocument(controller: string, r: DiffReport): string {
  const lines = [headline(controller, r), "", "Compared with the controller's own upload; tag values are left out. Nothing was sent to it.", ""];
  const rows = differing(r);
  if (rows.length === 0) lines.push("Nothing differs.");
  for (const it of rows) {
    lines.push(`${it.verdict.padEnd(16)} ${it.kind} ${it.name}`);
    for (const d of it.details) lines.push("    " + d);
  }
  if (r.cause) lines.push("", "Not everything could be compared: " + r.cause);
  return lines.join("\n") + "\n";
}

export type Problem = { message: string; severity: "error" | "warning" | "info" };

/** What goes in the Problems panel, one per item that is not the same. */
export function problems(r: DiffReport): Problem[] {
  return differing(r).map((it) => ({
    message: `${it.kind} ${it.name}: ${it.verdict}${it.details.length ? " — " + it.details[0] : ""}`,
    severity: it.verdict === "CHANGED" || it.verdict === "REFUSED" ? "warning" : "info",
  }));
}

/** What an agent calling `nautilus.logix.compare` / `.read` through
 * executeCommand gets back: the report the command already built, or why
 * there is none. Plain data; it holds no plan token (no hook has one). */
export type HookResult<R> = { ok: true; report: R } | { ok: false; error: string };
export const hookOk = <R>(report: R): HookResult<R> => ({ ok: true, report });
export const hookFail = (error: string): HookResult<never> => ({ ok: false, error });
