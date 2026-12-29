// Runs one naut Logix verb that reaches the agent, for compare and pull.

import { execFile } from "node:child_process";
import { cliCommand, cliExecOptions } from "./cli";
import { redact, TOKEN_ENV } from "./logixTokenLogic";

export type Ran = { code: number | undefined; stdout: string; stderr: string };

/** env is added to this process's environment (the agent token goes this
 * way, never in args), and its token is blanked from what comes back. */
export function runNaut(args: string[], cwd: string, timeoutMs: number, env?: Record<string, string>): Promise<Ran> {
  return new Promise((resolve) => {
    const options = { ...cliExecOptions({ cwd, timeoutMs }), ...(env ? { env: { ...process.env, ...env } } : {}) };
    execFile(cliCommand(), args, options, (err, stdout, stderr) => {
      const code = err ? (typeof (err as { code?: unknown }).code === "number" ? (err as { code: number }).code : undefined) : 0;
      const token = env?.[TOKEN_ENV];
      resolve({ code, stdout: redact(String(stdout ?? ""), token), stderr: redact(String(stderr ?? err?.message ?? ""), token) });
    });
  });
}
