import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import Module from "node:module";
import { test } from "node:test";

const endpoint = "192.0.2.10:9600";
const snapshot = {
  cpu: { model: "CJ1M_CPU21", version: "03.00", raw: "AA==" },
  status: { mode: 4, status: 5, fatal: 0, nonFatal: 0, raw: "BA==" },
};
const targetJSON = JSON.stringify(snapshot);
const calls: string[][] = [];
const information: string[] = [];
const workspace = { isTrusted: true };
let targetFile: string | undefined;

const moduleLoader = Module as unknown as { _load: (...args: unknown[]) => unknown };
const load = moduleLoader._load;
const testModules: Record<string, unknown> = {
  vscode: {
    workspace, ProgressLocation: { Notification: 15 },
    window: {
      withProgress: (_options: unknown, run: () => Promise<void>) => run(),
      showInformationMessage: (message: string) => information.push(message),
    },
  },
  "./cli": { cliCommand: () => "naut", cliExecOptions: () => ({}) },
  "node:child_process": {
    execFile: (_cli: string, args: string[], _options: unknown, done: (err: null, value: { stdout: string }) => void) => {
      calls.push(args);
      if (args[1] === "status") {
        done(null, { stdout: targetJSON });
        return;
      }
      targetFile = args[args.indexOf("-target") + 1];
      assert.equal(fs.readFileSync(targetFile, "utf8"), targetJSON);
      const after = { ...snapshot, status: { ...snapshot.status, mode: 2 } };
      done(null, { stdout: JSON.stringify({ before: snapshot, after, changed: true }) });
    },
  },
};
moduleLoader._load = function (this: unknown, ...args: unknown[]) {
  return testModules[String(args[0])] ?? load.apply(this, args);
};
const { setCJ1Mode } = require("./omronBuild") as typeof import("./omronBuild");
moduleLoader._load = load;

test("CJ1 mode is sent to the CLI only after confirming the connected target", async () => {
  const output: Parameters<typeof setCJ1Mode>[0] = {
    name: "Nautilus CJ1", show() {}, hide() {}, append() {}, appendLine() {}, replace() {}, clear() {}, dispose() {},
  };
  const statusArgs = ["omron", "status", "-transport", "tcp", "-endpoint", endpoint];
  let confirm = false;
  const prompts: NonNullable<Parameters<typeof setCJ1Mode>[2]> = {
    showInputBox: async options => {
      assert.equal(options.value, endpoint);
      return endpoint;
    },
    showQuickPick: async (choices, options) => {
      assert.deepEqual(choices, ["PROGRAM", "MONITOR"]);
      assert.match(options.title ?? "", /RUN/);
      return "MONITOR";
    },
    showWarningMessage: async (_message, options, button) => {
      assert.equal(options.modal, true);
      assert.match(options.detail ?? "", /CJ1M_CPU21 at 192\.0\.2\.10:9600: RUN → MONITOR/);
      return confirm ? button : undefined;
    },
  };
  workspace.isTrusted = false;
  await assert.rejects(setCJ1Mode(output, endpoint, prompts), /trusted workspace/);
  assert.deepEqual(calls, []);

  workspace.isTrusted = true;
  await setCJ1Mode(output, endpoint, prompts);
  assert.deepEqual(calls.splice(0), [statusArgs]);
  assert.deepEqual(information, []);

  confirm = true;
  await setCJ1Mode(output, endpoint, prompts);
  assert.deepEqual(calls, [
    statusArgs,
    ["omron", "set-mode", "-endpoint", endpoint, "-target", targetFile, "-execute", "MONITOR"],
  ]);
  assert.ok(targetFile && !fs.existsSync(targetFile));
  assert.deepEqual(information, ["Omron CJ1 at 192.0.2.10:9600 is in MONITOR."]);
});
