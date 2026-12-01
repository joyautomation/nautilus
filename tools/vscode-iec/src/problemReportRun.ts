// Runs `naut report` with the remembered error lines on its stdin (#1600
// R3). No vscode import, so node --test runs it against a real child.

import { spawn } from "node:child_process";

export type RunResult = { code: number | null; stdout: string; stderr: string; missing: boolean; timedOut: boolean };

/** naut report runs naut check on the whole project: give it longer than
 * the 15 s a short CLI call gets. */
export const REPORT_TIMEOUT_MS = 120_000;

/** Runs `cmd args` in `cwd`, writes `input` to its stdin and closes it (a
 * stdin left open would leave naut report waiting for more lines). A child
 * that exits before reading it all must not take the extension host down
 * with an EPIPE, so stdin errors are ignored: the exit code says what
 * happened. */
export function runWithStdin(cmd: string, args: string[], input: string, o: { cwd: string; timeoutMs?: number }): Promise<RunResult> {
  return new Promise((resolve) => {
    let stdout = "";
    let stderr = "";
    let timedOut = false;
    let settled = false;
    const done = (r: Omit<RunResult, "stdout" | "stderr" | "timedOut">) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve({ ...r, stdout, stderr, timedOut });
    };
    const child = spawn(cmd, args, { cwd: o.cwd, windowsHide: true, stdio: ["pipe", "pipe", "pipe"] });
    const timer = setTimeout(() => {
      timedOut = true;
      child.kill();
    }, o.timeoutMs ?? REPORT_TIMEOUT_MS);
    child.stdout.setEncoding("utf8").on("data", (d: string) => (stdout += d));
    child.stderr.setEncoding("utf8").on("data", (d: string) => (stderr += d));
    child.stdin.on("error", () => {});
    child.on("error", (err: NodeJS.ErrnoException) => done({ code: null, missing: err.code === "ENOENT" }));
    child.on("close", (code) => done({ code, missing: false }));
    child.stdin.end(input);
  });
}
