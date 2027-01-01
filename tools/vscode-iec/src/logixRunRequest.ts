// POST /api/logix/run and what came of it, free of vscode so a test can run
// it against a local server. The answer only comes once the controller has
// changed mode, which can take longer than the 300 s fetch() waits for
// headers, so it is sent with a wait past the serve's own 15 minute bound.

import type { Answer, Send } from "./longRequest";

export const RUN_WAIT_MS = 16 * 60 * 1000;

export type RunOutcome =
  | { kind: "run"; mode: string }
  /** The serve answered no; mode is what it read of the controller, if anything. */
  | { kind: "failed"; reason: string; mode?: string }
  /** No answer, and the serve says it is still at it. */
  | { kind: "going"; reason: string }
  /** The person stopped waiting; serve is what it said when asked then. */
  | { kind: "stopped"; serve: "busy" | "idle" | "silent" }
  /** No answer, and nothing says how it ended. */
  | { kind: "unknown"; reason: string };

function json(text: string): { mode?: string; error?: string } {
  try {
    return (JSON.parse(text) ?? {}) as { mode?: string; error?: string };
  } catch {
    return {};
  }
}

/** Why a request got no answer: fetch() hides it in `cause`. */
function why(e: unknown): { code?: string; message: string } {
  const err = ((e as { cause?: unknown })?.cause ?? e) as { code?: string; message?: string };
  return { code: err?.code, message: err?.message || err?.code || String(e) };
}

/** Whether the serve at base is still at a deploy or a Run. */
async function asked(base: string, send: Send): Promise<"busy" | "idle" | "silent"> {
  try {
    const info = json((await send(base + "/api/program", { method: "GET" }, 10_000)).body);
    return info.error === "a deploy is in progress" ? "busy" : "idle";
  } catch {
    return "silent";
  }
}

/** Asks the serve at base to put the controller back in Run. */
export async function requestRun(base: string, send: Send, waitMs = RUN_WAIT_MS, signal?: AbortSignal): Promise<RunOutcome> {
  let answer: Answer;
  try {
    answer = await send(base + "/api/logix/run", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}", signal }, waitMs);
  } catch (e) {
    const { code, message } = why(e);
    if (signal?.aborted) return { kind: "stopped", serve: await asked(base, send) };
    // Nothing was listening: the request never got there.
    if (code === "ECONNREFUSED" || code === "ENOTFOUND") return { kind: "failed", reason: `nothing answers at ${base} (${message})` };
    return (await asked(base, send)) === "busy" ? { kind: "going", reason: message } : { kind: "unknown", reason: message };
  }
  const body = json(answer.body);
  if (answer.status >= 200 && answer.status < 300 && body.mode) return { kind: "run", mode: body.mode };
  return { kind: "failed", reason: body.error || answer.statusText || `HTTP ${answer.status}`, mode: body.mode || undefined };
}

/** What to tell the person. */
export function runOutcomeMessage(o: RunOutcome, name: string): { level: "info" | "warn" | "error"; text: string } {
  const check = "check with `naut logix mode` before acting on it";
  switch (o.kind) {
    case "run":
      return { level: "info", text: `nautilus: ${name} is in ${o.mode}` };
    case "failed":
      return { level: "error", text: `nautilus: putting ${name} in Run failed — ${o.reason}${o.mode ? ` (the controller is in ${o.mode})` : ""}` };
    case "going":
      return { level: "warn", text: `nautilus: no answer about putting ${name} in Run (${o.reason}). The serve was still busy when checked; closing the request may stop it; ${check}` };
    case "stopped": {
      const serve = { busy: "was still busy when checked", idle: "was no longer busy when checked", silent: "did not answer when checked" }[o.serve];
      return { level: "warn", text: `nautilus: stopped waiting for ${name} to go to Run. The serve ${serve}; closing the request may stop it; ${check}` };
    }
    case "unknown":
      return { level: "error", text: `nautilus: no answer about putting ${name} in Run (${o.reason}); it may still have happened, so ${check}` };
  }
}
