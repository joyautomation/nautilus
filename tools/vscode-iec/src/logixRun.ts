// Runs one naut Logix verb that reaches the agent, for compare and pull.

import { execFile } from "node:child_process";
import { cliCommand, cliExecOptions } from "./cli";
import { redact, refusedAgent, TOKEN_ENV } from "./logixTokenLogic";

/** refused: the agent that would not take the token, read before anything
 * was blanked (a mistyped token may be a word of the refusal itself). */
export type Ran = { code: number | undefined; stdout: string; stderr: string; refused: string | undefined };

/** env is added to this process's environment (the agent token goes this
 * way, never in args), and its token is blanked from what comes back. */
export function runNaut(args: string[], cwd: string, timeoutMs: number, env?: Record<string, string>): Promise<Ran> {
  return new Promise((resolve) => {
    const options = { ...cliExecOptions({ cwd, timeoutMs }), ...(env ? { env: { ...process.env, ...env } } : {}) };
    execFile(cliCommand(), args, options, (err, stdout, stderr) => {
      const code = err ? (typeof (err as { code?: unknown }).code === "number" ? (err as { code: number }).code : undefined) : 0;
      const token = env?.[TOKEN_ENV];
      const out = String(stdout ?? "");
      const errText = String(stderr ?? err?.message ?? "");
      resolve({ code, stdout: redact(out, token), stderr: redact(errText, token), refused: code === 0 ? undefined : refusedAgent(out + errText) });
    });
  });
}
