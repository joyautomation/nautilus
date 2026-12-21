// The pure half of the Logix deploy commands (logixDeploy.ts): the
// confirmation wording, the NDJSON stream `naut logix serve --project`
// answers POST /api/logix/deploy with, the result summaries, the
// `naut logix serve` command line, and whether a nautilus.yaml declares a
// Logix target. No vscode import, so node:test runs it as is.

/** What GET /api/program says about a Logix target (logix/facade). */
export type LogixInfo = {
  target?: string; // "logix" on `naut logix serve --project`
  controller?: string;
  commPath?: string;
  canDownload?: boolean;
  /** Downloads go plan first, with the controller's name typed (Logix part 4). */
  canPlan?: boolean;
  hash: string;
  /** The project records several routines: an online edit goes plan first,
   * and the fields below are the routine's (logix/facade recorded.go). */
  planEdits?: boolean;
  routine?: string;
  file?: string;
  lastEdit?: LastEdit;
  /** "a deploy is in progress", while one runs. */
  error?: string;
};

/** How a routine's last online edit ended, with the token of its plan. */
export type LastEdit = {
  routine: string;
  plan: string;
  at: number;
  /** "failed": the controller was not changed; "unknown": it may have been. */
  result: "ok" | "failed" | "unknown";
  error?: string;
  status?: number;
  mode?: string;
  warnings?: string[];
};

/** A push of a recorded routine whose answer has not been seen, kept across
 * a window that closes: the server finishes it and knows how it ended. */
export type PendingEdit = { url: string; pou: string; plan: string; routine: string; controller: string };

/** What POST /api/logix/deploy's plan step says a download will do
 * (logix/deploy DownloadPlan). */
export type DownloadPlan = {
  token: string;
  controller?: string;
  projectController?: string;
  mode?: string;
  empty?: boolean;
  refused?: string;
  modules?: string[];
  modulesRemoved?: string[];
  /** An online edit's plan: the routine it sends. */
  routine?: string;
};

/** One line of POST /api/logix/deploy's answer. */
export type DeployEvent =
  | { event: "progress"; message: string }
  | {
      event: "done";
      hash?: string;
      applied?: string; // "online edit" | "download" | "build"
      same?: boolean;
      replaced?: number;
      verified?: boolean;
      modeBefore?: string;
      mode?: string;
      /** The whole wait, from the request to this report. */
      elapsedMs?: number;
      /** The deploy's own part of it (no session opening, no queueing). */
      deployMs?: number;
      /** A download: how many tags kept the controller's value (-1: none were kept). */
      valuesKept?: number;
      /** A download: the tags reset to the project's value, each with its reason. */
      resets?: string[];
      /** The plan step: what a download will do, in words and as data, and
       * the name the person must type. */
      plan?: DownloadPlan;
      lines?: string[];
      confirm?: string;
      /** What the edit could not carry, or the server could not record. */
      warnings?: string[];
    }
  | {
      event: "error";
      status?: number;
      error: string;
      /** A download refused for the controller's mode: a Program-mode download would go. */
      needsProgramMode?: boolean;
      /** The SDK's own error behind a reworded one, status lines and all. */
      detail?: string;
      /** The plan no longer holds: make a new one. */
      planAgain?: boolean;
    };

export type DeployMode = "online" | "download" | "plan" | "online-plan";

/** Does this nautilus.yaml declare `target: logix`? A line scan, not a YAML
 * parse: a top-level `target:` whose indented block (or flow mapping) names
 * `logix:`. Comments and other top-level keys end the block. */
export function declaresLogixTarget(yaml: string): boolean {
  const lines = yaml.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const m = /^target\s*:\s*(.*)$/.exec(lines[i]);
    if (!m) continue;
    const rest = m[1].replace(/\s+#.*$/, "").trim();
    if (rest) return /^\{.*\blogix\s*:/.test(rest);
    for (let j = i + 1; j < lines.length; j++) {
      const l = lines[j];
      if (/^\s*(#.*)?$/.test(l)) continue; // blank or comment
      if (!/^\s/.test(l)) break; // the next top-level key
      if (/^\s+logix\s*:/.test(l)) return true;
    }
  }
  return false;
}

function where(info: LogixInfo): string {
  const name = info.controller || "the Logix controller";
  return info.commPath ? `${name} at ${info.commPath}` : name;
}

/** The modal before an online edit. */
export function onlineEditConfirmMessage(info: LogixInfo, programFile: string): string {
  return (
    `Push ${programFile} to ${where(info)} as an ONLINE EDIT? ` +
    "The routine's rungs are replaced and finalized in the running controller, which stays in its mode " +
    `(it runs ${info.hash} now).`
  );
}

/** An online edit's plan as a read-only document: the one routine that
 * goes, and everything else that differs and does not. */
export function editPlanDocument(info: LogixInfo, routine: string, lines: string[], refused?: string): string {
  return [
    `nautilus: an online edit of ${routine} on ${where(info)} (nothing has been sent)`,
    "",
    ...lines,
    "",
    refused
      ? `It would not go: ${refused}`
      : "To push it, choose so in the box nautilus shows. Esc cancels; nothing is sent.",
  ].join("\n");
}

/** Asks for the push of a plan: the title, and the two choices, the one
 * that sends nothing first (Enter picks it). */
export function editPlanChoice(info: LogixInfo, routine: string): { title: string; no: string; yes: string } {
  return {
    title: `Push ${routine} to ${where(info)} as an online edit? It takes a few minutes, and the controller stays in its mode.`,
    no: "Don't push",
    yes: `Push ${routine}`,
  };
}

/** What an online edit asks of the editor, for runOnlineEdit. */
export type EditSteps = {
  /** The push of a project of one routine, with its own question. */
  oneStep(): Promise<void>;
  /** Plans the edit; undefined when the person was told why there is no
   * plan, or chose not to make one. */
  plan(): Promise<Extract<DeployEvent, { event: "done" }> | undefined>;
  show(routine: string, lines: string[], refused?: string): Promise<void>;
  /** Nothing goes: refused says why, undefined when nothing differs. */
  nothingSent(routine: string, refused?: string): void;
  ask(choice: { title: string; no: string; yes: string }): Promise<string | undefined>;
  push(token: string, routine: string): Promise<void>;
};

/** An online edit, from the command to the push: what follows what, and
 * when nothing is sent. A project that records several routines goes plan
 * first, whatever the server would take; a refused plan, or one with nothing
 * to send, ends it; and the plan goes only on the person's own yes. */
export async function runOnlineEdit(info: LogixInfo, programFile: string, steps: EditSteps): Promise<void> {
  if (!info.planEdits) return steps.oneStep();
  const planned = await steps.plan();
  if (!planned?.plan) return;
  const { token, refused } = planned.plan;
  const routine = planned.plan.routine ?? programFile;
  await steps.show(routine, planned.lines ?? [], refused);
  if (refused || planned.same || !token) return steps.nothingSent(routine, refused);
  const choice = editPlanChoice(info, routine);
  if ((await steps.ask(choice)) !== choice.yes) return;
  await steps.push(token, routine);
}

/** The unsaved files a recorded project's plan would not see: it reads the
 * routines, libraries and manifest from disk. */
export function unsavedInProject(dir: string, docs: { path: string; dirty: boolean }[]): string[] {
  const root = dir.replace(/\/+$/, "") + "/";
  return docs
    .filter((d) => d.dirty && d.path.startsWith(root) && /\.(st|ld|fbd|sfc|ya?ml|json|l5x)$/i.test(d.path))
    .map((d) => d.path.slice(root.length))
    .sort();
}

/** What GET /api/program says of a push whose answer was never seen:
 * how it ended, that it still runs, or nothing (it never arrived, or the
 * server was started again since). */
export function lostEdit(info: LogixInfo, plan: string): LastEdit | "running" | "nothing" {
  // First: while one runs, the last edit is one before it.
  if (info.error) return "running";
  return info.lastEdit?.plan === plan ? info.lastEdit : "nothing";
}

/** The message for a push whose answer arrives late. */
export function lostEditMessage(p: PendingEdit, end: LastEdit | "nothing"): { ok: boolean; message: string } {
  const what = `the online edit of ${p.routine} on ${p.controller}`;
  if (end === "nothing") {
    return {
      ok: false,
      message:
        `nautilus: nobody can say how ${what} ended: the server at ${p.url} does not know it. ` +
        "Push it again to see: the plan says whether the controller holds it, and sends nothing",
    };
  }
  if (end.result === "ok") {
    return {
      ok: true,
      message: `nautilus: ${what} went through and is verified${end.mode ? `, controller still in ${end.mode}` : ""} — commit the file and logix-base.json to keep it`,
    };
  }
  return { ok: false, message: `nautilus: ${what} ${end.result === "unknown" ? "is in doubt" : "did not go"} — ${end.error ?? "no reason given"}` };
}

/** The modal before a download's plan is worked out — always shown,
 * whatever nautilus.confirmControllerWrites says: a download stops a PLC.
 * It says what happens to the tag values: kept (the default) or reset
 * (nautilus.logix.resetValuesOnDownload), and that the plan and a typed
 * confirmation come next. */
export function downloadConfirmMessage(info: LogixInfo, programFile: string, resetValues = false): string {
  const values = resetValues
    ? "its tags are reset to the project's values (nautilus.logix.resetValuesOnDownload is on)"
    : "tag values are kept — each tag whose name and type are unchanged starts with the value it has on the controller now, " +
      "new and changed tags start at the project's values, and timer and counter presets come from the project";
  return (
    `Download ${programFile} to ${where(info)}? ` +
    `A DOWNLOAD STOPS THE CONTROLLER: it must be in Program mode, ${values}, ` +
    "and it stays in Program mode afterwards — nautilus never switches it back to Run unless you ask once the download is verified. " +
    "Next, nautilus builds the project and shows the plan (nothing is sent), and you type the controller's name to go ahead."
  );
}

/** The plan as a read-only document: what the person reads before typing
 * the name. */
export function planDocument(programFile: string, lines: string[]): string {
  return [
    `nautilus: what downloading ${programFile} will do (nothing has been sent)`,
    "",
    ...lines,
    "",
    "To go ahead, type the controller's name in the box nautilus shows. Esc cancels; nothing is sent.",
  ].join("\n");
}

/** Does the download need Program mode asked for: the controller is in Run,
 * or its mode could not be read? */
export function planNeedsProgramMode(plan: DownloadPlan): boolean {
  return !plan.empty && (inRunMode(plan.mode) || !plan.mode);
}

/** The typed confirmation's prompt, and its check: exactly the name. */
export function typedConfirmPrompt(name: string, plan: DownloadPlan): string {
  const stop = inRunMode(plan.mode) ? `${name} is in ${plan.mode}: the download STOPS it. ` : "";
  return `${stop}Type ${name} to download to it (Esc cancels; nothing is sent).`;
}

export function typedConfirmError(value: string, name: string): string | undefined {
  return value === name ? undefined : `Type ${name} exactly, or press Esc to cancel`;
}

/** Offer to put the controller back in Run after this download: it was in
 * Run before, the download is verified, and it is not in Run now. */
export function offerRunAfter(ev: Extract<DeployEvent, { event: "done" }>): boolean {
  return ev.applied === "download" && ev.verified === true && inRunMode(ev.modeBefore) && !inRunMode(ev.mode);
}

export function runAfterMessage(info: LogixInfo): string {
  return (
    `The download to ${where(info)} is verified, and the controller was in Run before it. Put it back in Run now? ` +
    "The logic starts scanning and outputs follow it: only when the process is ready."
  );
}

function inRunMode(mode?: string): boolean {
  const m = (mode ?? "").trim().toLowerCase();
  return m === "run" || m === "remote run";
}

export const DOWNLOAD = "Download";
export const SHOW_PLAN = "Show the Plan…";
export const PUT_IN_RUN = "Put Controller in Run";
export const PLAN_AGAIN = "Show a New Plan…";
export const PLAN_EDIT_AGAIN = "Plan Again…";
export const SAVE_AND_PLAN = "Save and Plan";
export const PUSH = "Push Online Edit";
export const PUSH_ANYWAY = "Push Anyway";
export const DOWNLOAD_PROJECT = "Download Project…";
export const SHOW_OUTPUT = "Show Output";

/** Splits a byte stream into NDJSON events; a line that is not JSON is
 * passed on as progress so nothing the server says is lost. */
export class NdjsonSplitter {
  private buf = "";
  feed(chunk: string): DeployEvent[] {
    this.buf += chunk;
    const out: DeployEvent[] = [];
    let nl: number;
    while ((nl = this.buf.indexOf("\n")) >= 0) {
      const line = this.buf.slice(0, nl).trim();
      this.buf = this.buf.slice(nl + 1);
      if (line) out.push(parseEvent(line));
    }
    return out;
  }
  /** Whatever is left when the stream ends without a final newline. */
  flush(): DeployEvent[] {
    const line = this.buf.trim();
    this.buf = "";
    return line ? [parseEvent(line)] : [];
  }
}

function parseEvent(line: string): DeployEvent {
  try {
    const v = JSON.parse(line) as Record<string, unknown>;
    if (v.event === "progress" || v.event === "done" || v.event === "error") return v as DeployEvent;
    // A plain error body ({"error": "..."}) — the answers before the stream.
    if (typeof v.error === "string") {
      return v.planAgain === true ? { event: "error", error: v.error, planAgain: true } : { event: "error", error: v.error };
    }
  } catch {
    /* not JSON: shown as it is */
  }
  return { event: "progress", message: line };
}

/** Reads POST /api/logix/deploy's answer: each progress line as it comes,
 * and the result (done or error) the moment it arrives. A download's
 * stream goes on after its result — the server opens the online session
 * for the next edit — so `result` does not wait for the end: what follows
 * goes to onProgress with `after` set, and `rest` settles when the stream
 * ends. `read` gives the next chunk, undefined at the end. */
export async function readDeployStream(
  read: () => Promise<string | undefined>,
  onProgress: (message: string, after: boolean) => void
): Promise<{ result?: DeployEvent; rest: Promise<void> }> {
  const split = new NdjsonSplitter();
  let result: DeployEvent | undefined;
  const take = (evs: DeployEvent[]) => {
    for (const ev of evs) {
      if (ev.event === "progress") onProgress(ev.message, result !== undefined);
      else if (!result) result = ev;
    }
  };
  let ended = false;
  while (!result) {
    const chunk = await read();
    if (chunk === undefined) {
      ended = true;
      break;
    }
    take(split.feed(chunk));
  }
  if (ended) {
    take(split.flush());
    return { result, rest: Promise.resolve() };
  }
  const rest = (async () => {
    for (;;) {
      const chunk = await read();
      if (chunk === undefined) break;
      take(split.feed(chunk));
    }
    take(split.flush());
  })().catch(() => {
    /* the stream broke after the result: nothing is lost that matters */
  });
  return { result, rest };
}

function seconds(ms?: number): string {
  if (ms === undefined) return "";
  return ms < 10_000 ? ` in ${(ms / 1000).toFixed(1)} s` : ` in ${Math.round(ms / 1000)} s`;
}

/** The notification after a deploy that went through. */
export function doneSummary(mode: DeployMode, info: LogixInfo, ev: Extract<DeployEvent, { event: "done" }>): string {
  const name = info.controller || "the controller";
  if (ev.same) return `nautilus: ${name} already runs this logic — nothing sent`;
  const verified = ev.verified ? " and verified" : " (NOT verified)";
  if (mode === "download") {
    return (
      `nautilus: downloaded to ${name}${verified}${seconds(ev.elapsedMs)}${valuesNote(ev)} — the controller is in ` +
      `${ev.mode || "Program"} mode; put it in Run when the process is ready`
    );
  }
  const rungs = ev.replaced ? `, ${ev.replaced} rung${ev.replaced === 1 ? "" : "s"} replaced` : "";
  const mode_ = ev.mode ? `, controller still in ${ev.mode}` : "";
  const files = info.planEdits ? "the file and logix-base.json" : "the file";
  return `nautilus: online edit live on ${name}${verified}${rungs}${mode_}${seconds(ev.elapsedMs)} — commit ${files} to keep it`;
}

/** What a download did with the tag values, for its summary. */
function valuesNote(ev: Extract<DeployEvent, { event: "done" }>): string {
  if (ev.valuesKept === undefined) return "";
  if (ev.valuesKept < 0) return ", tags at the project's values";
  const n = ev.valuesKept;
  let s = `, ${n} tag value${n === 1 ? "" : "s"} kept`;
  if (ev.resets?.length) s += `, reset to the project's: ${ev.resets.join("; ")}`;
  return s;
}

/** Is a download's refusal one a Program-mode download answers — the
 * controller is in Run? An older server sends the SDK's text bare. */
export function needsProgramMode(ev: Extract<DeployEvent, { event: "error" }>): boolean {
  return ev.needsProgramMode === true || /RxE_INVALID_START_STATE/.test(ev.error);
}

/** Does a refusal say the change needs a download (new tags, no routine)? */
export function needsDownload(ev: Extract<DeployEvent, { event: "error" }>): boolean {
  return ev.status === 422 && /download/i.test(ev.error) && !/outside the Logix v1 subset/.test(ev.error);
}

/** The buttons on a refused or failed deploy, the way out first:
 * a stale base offers Push Anyway, a change an online edit cannot carry
 * offers Download Project…, and a plain download refused because the
 * controller is in Run offers the Program-mode download (programMode: the
 * refused request already asked for it, so offering it again is no way
 * out). Show Output always. */
/** A download refused because the controller changed since its plan. */
function planMoved(err: Extract<DeployEvent, { event: "error" }>): boolean {
  return err.status === 409 && /changed since the plan you confirmed|mode for the plan and is in/.test(err.error);
}

export function refusalButtons(
  mode: DeployMode,
  err: Extract<DeployEvent, { event: "error" }>,
  programMode = false
): string[] {
  const buttons = [SHOW_OUTPUT];
  // A download refused because the controller is not as its plan said
  // (in Run after all, its mode or logic changed since): a new plan,
  // reviewed and confirmed again; never the old one resent.
  if (mode === "download" && ((needsProgramMode(err) && !programMode) || planMoved(err))) buttons.unshift(PLAN_AGAIN);
  if (mode === "online" && err.status === 409 && /changed since your base/.test(err.error)) buttons.unshift(PUSH_ANYWAY);
  if (mode === "online" && err.planAgain) buttons.unshift(PLAN_EDIT_AGAIN);
  if (mode === "online" && needsDownload(err)) buttons.unshift(DOWNLOAD_PROJECT);
  return buttons;
}

/** `naut logix serve` for the project in the terminal's working
 * directory, listening where nautilus.runtimeUrl points (its port; ":8080"
 * when it names none). The folder is the terminal's cwd and never a word of
 * the command line, so no folder name is ever read by a shell. */
export function serveCliArgs(runtimeUrl: string): string[] {
  let port = "8080";
  try {
    const u = new URL(runtimeUrl);
    port = u.port || (u.protocol === "https:" ? "443" : "80");
  } catch {
    /* the default */
  }
  return ["logix", "serve", "--project", ".", "--listen", `127.0.0.1:${port}`];
}

/** The kinds of shell a terminal line can be written for. */
export type ShellKind = "posix" | "powershell" | "cmd" | "fishlike" | "unknown";

/** Which kind of shell the integrated terminal runs (vscode.env.shell). An
 * empty or unrecognised one is "posix" off Windows and "unknown" on it. */
export function shellKind(shellPath: string, windows: boolean): ShellKind {
  const base = shellPath.split(/[\\/]/).pop()!.toLowerCase().replace(/\.exe$/, "");
  if (base === "pwsh" || base === "powershell") return "powershell";
  if (base === "cmd") return "cmd";
  if (["bash", "zsh", "sh", "dash", "ksh", "ash"].includes(base)) return "posix";
  // Single quotes hold a plain word with spaces there, as in a POSIX shell;
  // their other rules differ, so nothing but that is written for them.
  if (base === "fish" || base === "tcsh" || base === "csh") return "fishlike";
  return windows || base !== "" ? "unknown" : "posix";
}

/** A command line for a terminal, each word quoted for the shell in use so
 * the shell reads it as plain text: single quotes in POSIX shells and
 * PowerShell (neither expands anything inside them), double quotes in cmd.
 * undefined when a word cannot be written safely for that shell (a quote or
 * % in cmd, any control character, any non-plain word for a shell not
 * known): the caller says so and starts nothing. */
export function shellLine(cmd: string, args: string[], kind: ShellKind): string | undefined {
  const plain = kind === "cmd" || kind === "powershell" ? /^[\w.:\\-]+$/ : /^[\w@+=:,./-]+$/;
  const q = (a: string): string | undefined => {
    if (a === "") return kind === "cmd" ? '""' : kind === "unknown" || kind === "fishlike" ? undefined : "''";
    if (plain.test(a)) return a;
    if (/[\x00-\x1f\x7f\u2028\u2029\u0085]/.test(a)) return undefined;
    switch (kind) {
      case "posix":
        return `'${a.replace(/'/g, "'\\''")}'`;
      case "powershell":
        // ' and its typographic twins all open or close a PowerShell string
        // and are doubled to stay text.
        return `'${a.replace(/(['\u2018\u2019\u201a\u201b])/g, "$1$1")}'`;
      case "fishlike":
        return /^[\w@+=:,./ -]+$/.test(a) ? `'${a}'` : undefined;
      case "cmd":
        return /["%!]/.test(a) ? undefined : `"${a}"`;
      default:
        return undefined;
    }
  };
  const words = [cmd, ...args].map(q);
  if (words.some((w) => w === undefined)) return undefined;
  const w = words as string[];
  // PowerShell runs a quoted command only behind the call operator.
  return (kind === "powershell" && w[0].startsWith("'") ? "& " : "") + w.join(" ");
}

/** The two plan modes the plan-only command may request. Nothing else goes
 * to POST /api/logix/deploy from it: no "online", no "download", no token. */
export type PlanMode = "online-plan" | "plan";

/** What "Plan Online Edit / Download" asks of the editor. */
export type PlanOnlySteps = {
  /** One plan request; undefined when the person was told why there is none. */
  plan(mode: PlanMode): Promise<Extract<DeployEvent, { event: "done" }> | undefined>;
  show(doc: string, lines: string[]): Promise<void>;
  error(message: string): void;
};

/** The plan alone: what an online edit or a download would do, shown, and
 * never sent. There is no confirm and no token sent back; the only requests
 * are plan modes. The result is what an agent calling the command gets: the
 * plan's words and refusal, never its token or the name to confirm. */
export type PlanHookResult = { ok: true; kind: string; routine?: string; refused?: string; lines: string[] } | { ok: false; error: string };

/** A plan's lines as an agent may see them: the token and the name to confirm
 * are what authorizes a send, so "(plan TOKEN)", "--plan TOKEN" and
 * "--confirm NAME" are blanked. The document shown to the person keeps them. */
export function redactPlanLines(lines: string[]): string[] {
  return lines.map((l) => l.replace(/\(plan [^)\s]*\)/g, "(plan …)").replace(/--(plan|confirm) \S+/g, "--$1 …"));
}

export async function runPlanOnly(kind: "online edit" | "download", info: LogixInfo, programFile: string, runtimeUrl: string, steps: PlanOnlySteps): Promise<PlanHookResult> {
  let failed = "";
  const quiet: PlanOnlySteps = { ...steps, error: (m) => { failed = m; steps.error(m); } };
  const r = await planOnly(kind, info, programFile, runtimeUrl, quiet);
  return r ?? { ok: false, error: failed || "no plan" };
}

async function planOnly(kind: "online edit" | "download", info: LogixInfo, programFile: string, runtimeUrl: string, steps: PlanOnlySteps): Promise<PlanHookResult | undefined> {
  if (kind === "online edit") {
    if (!info.planEdits) {
      steps.error(
        "nautilus: this project pushes in one step, so there is no separate plan to show — Push Online Edit asks before it sends anything"
    );
    return;
    }
    const planned = await steps.plan("online-plan");
    if (!planned?.plan) return;
    const routine = planned.plan.routine ?? programFile;
    const lines = planned.lines ?? [];
    await steps.show(editPlanDocument(info, routine, lines, planned.plan.refused), lines);
    if (planned.plan.refused) steps.error(`nautilus: this online edit would be refused — ${planned.plan.refused}`);
    return { ok: true, kind, routine, refused: planned.plan.refused, lines: redactPlanLines(lines) };
  }
  if (info.planEdits) {
    steps.error(
      "nautilus: this project records several routines, and naut does not download such a project yet. Plan an online edit of one routine instead"
    );
    return;
  }
  if (!info.canDownload || !info.canPlan) {
    steps.error(
      "nautilus: the server at " + runtimeUrl + " does not plan downloads from the editor: it has no download, or its `naut logix serve` is older than this extension"
    );
    return;
  }
  const planned = await steps.plan("plan");
  if (!planned?.plan) return;
  const lines = planned.lines ?? [];
  await steps.show(planDocument(programFile, lines), lines);
  if (planned.plan.refused) steps.error(`nautilus: this download would be refused — ${planned.plan.refused}`);
  return { ok: true, kind, refused: planned.plan.refused, lines: redactPlanLines(lines) };
}
