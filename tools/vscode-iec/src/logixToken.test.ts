import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { redact, refusedAgent, restartServeWithToken, ServeDeps, TokenDeps, TOKEN_ENV, URL_ENV, withAgentToken } from "./logixTokenLogic";

const A = "http://192.0.2.10:8188";
const B = "http://192.0.2.20:8188";
const GOOD = "fake-token-good";
const refusal = (url: string, sent: boolean) =>
  sent ? `logixd: unauthorized: ${url} refused the token; check --token-file` : `logixd: unauthorized: ${url} wants a token and none was sent; set --token-file`;

function deps(o: { kept?: Record<string, string>; typed?: (string | undefined)[]; env?: Record<string, string>; trusted?: boolean } = {}) {
  const kept: Record<string, string> = { ...(o.kept ?? {}) };
  const asked: { url: string; replacing: boolean }[] = [];
  const typed = [...(o.typed ?? [])];
  const d: TokenDeps = {
    env: o.env ?? {},
    trusted: () => o.trusted ?? true,
    get: async (url) => kept[url],
    save: async (url, token) => void (kept[url] = token),
    ask: async (url, replacing) => (asked.push({ url, replacing }), typed.shift()),
  };
  return { d, kept, asked };
}

/** An agent at url (the one the manifest names, unless the env pins another)
 * that takes GOOD. */
function agent(url: string | undefined) {
  const sent: (Record<string, string> | undefined)[] = [];
  const run = async (env?: Record<string, string>) => {
    sent.push(env);
    if (url === undefined) return "ok";
    const at = env?.[URL_ENV] ?? url;
    return env?.[TOKEN_ENV] === GOOD ? "ok " + at : refusal(at, !!env?.[TOKEN_ENV]);
  };
  return { run, sent };
}

test("the refusal names the agent, in stderr, a pull report and a deploy error", () => {
  assert.equal(refusedAgent("naut logix upload: " + refusal(A, false)), A);
  assert.equal(refusedAgent(JSON.stringify({ error: "upload from X: " + refusal(B, true) })), B);
  assert.equal(refusedAgent("logixd: unreachable: " + A), undefined);
  assert.equal(refusedAgent("nautilus: unauthorized"), undefined);
});

test("no token needed: one run, no prompt, nothing added", async () => {
  const { d, asked } = deps({ kept: { [A]: "fake-token-unused" } });
  const a = agent(undefined);
  assert.equal(await withAgentToken(d, a.run, refusedAgent), "ok");
  assert.deepEqual(a.sent, [undefined]);
  assert.deepEqual(asked, []);
});

test("refused: asked once, kept by the agent's URL, reused without asking", async () => {
  const { d, kept, asked } = deps({ typed: [GOOD] });
  assert.equal(await withAgentToken(d, agent(A).run, refusedAgent), "ok " + A);
  assert.deepEqual(kept, { [A]: GOOD });
  const again = agent(A);
  assert.equal(await withAgentToken(d, again.run, refusedAgent), "ok " + A);
  assert.deepEqual(asked, [{ url: A, replacing: false }]);
  assert.deepEqual(again.sent[1], { [URL_ENV]: A, [TOKEN_ENV]: GOOD });
});

test("a kept token goes only with the URL it is kept for", async () => {
  const { d } = deps({ kept: { [A]: GOOD } });
  const b = agent(B);
  await withAgentToken(d, b.run, refusedAgent);
  assert.ok(b.sent.every((env) => env?.[TOKEN_ENV] !== GOOD));
  // And A's refusal gets A's token with A's URL, whatever the manifest says.
  const sent: (Record<string, string> | undefined)[] = [];
  await withAgentToken(d, async (env) => (sent.push(env), env ? "ok" : refusal(A, false)), refusedAgent);
  assert.deepEqual(sent[1], { [URL_ENV]: A, [TOKEN_ENV]: GOOD });
});

test("a kept token that is refused is asked for again and replaced", async () => {
  const { d, kept, asked } = deps({ kept: { [A]: "fake-token-old" }, typed: [`  ${GOOD}\n`] });
  assert.equal(await withAgentToken(d, agent(A).run, refusedAgent), "ok " + A);
  assert.deepEqual(asked, [{ url: A, replacing: true }]);
  assert.deepEqual(kept, { [A]: GOOD });
});

test("a typed token the agent refuses is not kept; cancel returns the refusal", async () => {
  const wrong = deps({ typed: ["fake-token-wrong"] });
  assert.equal(await withAgentToken(wrong.d, agent(A).run, refusedAgent), refusal(A, true));
  assert.deepEqual(wrong.kept, {});
  const cancelled = deps();
  assert.equal(await withAgentToken(cancelled.d, agent(A).run, refusedAgent), refusal(A, false));
  assert.deepEqual(cancelled.kept, {});
});

test("an env var that is set wins, and an untrusted workspace gets no token", async () => {
  for (const o of [{ env: { [TOKEN_ENV]: "fake-token-env" } }, { trusted: false }]) {
    const { d, asked } = deps({ ...o, kept: { [A]: GOOD }, typed: [GOOD] });
    const a = agent(A);
    await withAgentToken(d, a.run, refusedAgent);
    assert.deepEqual(a.sent, [undefined]);
    assert.deepEqual(asked, []);
  }
});

test("an echoed token is blanked", () => {
  assert.equal(redact(`got ${GOOD} and ${GOOD}`, GOOD), "got *** and ***");
  assert.equal(redact("x", undefined), "x");
});

function serveDeps(o: Parameters<typeof deps>[0] & { own?: string; stopFirst?: boolean; stillUp?: boolean; slow?: boolean; givenUp?: boolean } = {}) {
  const t = deps(o);
  const log: string[] = [];
  let up = true;
  let waits = 0;
  let own: { token: string } | undefined = o.own === undefined ? undefined : { token: o.own };
  const d: ServeDeps = {
    ...t.d,
    own: () => own,
    stop: () => ((own = undefined), (up = !!o.stillUp), void log.push("stop")),
    answers: async () => up,
    start: (env) => (log.push(`start ${env[URL_ENV]} ${env[TOKEN_ENV]}`), (own = { token: env[TOKEN_ENV] }), (up = !o.slow), true),
    askStopped: async () => (log.push("ask stopped"), (up = !o.stopFirst), true),
    cancelled: () => !!o.givenUp && waits >= 3,
    wait: async () => void (o.slow && ++waits === 300 && (up = true)),
    fail: (m) => void log.push("fail " + m),
  };
  return { ...t, d, log };
}

test("serve we started: restarted with the kept token, no prompt", async () => {
  const s = serveDeps({ own: "", kept: { [A]: GOOD } });
  assert.equal(await restartServeWithToken(s.d, A), true);
  assert.deepEqual(s.asked, []);
  assert.deepEqual(s.log, ["stop", `start ${A} ${GOOD}`]);
});

test("serve we started with the kept token: asked again and replaced", async () => {
  const s = serveDeps({ own: "fake-token-old", kept: { [A]: "fake-token-old" }, typed: [GOOD] });
  assert.equal(await restartServeWithToken(s.d, A), true);
  assert.deepEqual(s.asked, [{ url: A, replacing: true }]);
  assert.deepEqual(s.kept, { [A]: GOOD });
});

test("serve somebody else started: they stop it first", async () => {
  const s = serveDeps({ typed: [GOOD], stopFirst: true });
  assert.equal(await restartServeWithToken(s.d, A), true);
  assert.deepEqual(s.log, ["ask stopped", `start ${A} ${GOOD}`]);
  const running = serveDeps({ typed: [GOOD] });
  assert.equal(await restartServeWithToken(running.d, A), false);
  assert.ok(!running.log.some((l) => l.startsWith("start")));
});

test("serve is not started over one that will not stop, nor with an env var set", async () => {
  const stuck = serveDeps({ own: "", kept: { [A]: GOOD }, stillUp: true });
  assert.equal(await restartServeWithToken(stuck.d, A), false);
  assert.ok(!stuck.log.some((l) => l.startsWith("start")));
  const env = serveDeps({ own: "", kept: { [A]: GOOD }, env: { [TOKEN_ENV]: "fake-token-env" } });
  assert.equal(await restartServeWithToken(env.d, A), false);
  assert.deepEqual(env.log, []);
});

test("a serve that browses for minutes is waited for", async () => {
  const s = serveDeps({ own: "", kept: { [A]: GOOD }, slow: true });
  assert.equal(await restartServeWithToken(s.d, A), true);
});

test("waiting for serve can be given up, with no error of its own", async () => {
  const s = serveDeps({ own: "", kept: { [A]: GOOD }, slow: true, givenUp: true });
  assert.equal(await restartServeWithToken(s.d, A), false);
  assert.ok(!s.log.some((l) => l.startsWith("fail")), s.log.join());
});

// ── the commands, against a fake VS Code, naut and serve ────────────────────

const dir = fs.mkdtempSync(path.join(os.tmpdir(), "nautilus-token-test-"));
process.on("exit", () => fs.rmSync(dir, { recursive: true, force: true }));
// Run as `node logix …` in dir: takes GOOD at A, echoes what it was sent.
fs.writeFileSync(
  path.join(dir, "logix"),
  `const fs = require("fs");
const token = process.env.${TOKEN_ENV} || "";
fs.appendFileSync("runs.jsonl", JSON.stringify({ argv: process.argv.slice(2), token, url: process.env.${URL_ENV} || "" }) + "\\n");
const verb = process.argv[2];
if (verb !== "diff" && token !== "${GOOD}") {
  const msg = "logixd: unauthorized: ${A} " + (token ? "refused the token" : "wants a token and none was sent");
  if (verb === "pull") process.stdout.write(JSON.stringify({ schema: 1, ok: false, error: msg }));
  process.stderr.write(msg + "\\n");
  process.exit(1);
}
process.stderr.write("echo " + token + "\\n");
process.exit(1);
`
);

const secrets = new Map<string, string>();
const state = new Map<string, unknown>();
const shown: string[] = [];
const commands = new Map<string, () => Promise<void>>();
const prompts: { password?: boolean; title?: string }[] = [];
const terminals: { env?: Record<string, string>; line: string; dispose: () => void }[] = [];
let serveToken: string | undefined;
let echo = false;
let cancelRun: (() => void) | undefined;
let runSignal: AbortSignal | undefined;
const runAsked: string[] = [];
const posted: string[] = [];

const uri = (p: string) => ({ scheme: "file", path: p, fsPath: p });
const disposable = { dispose() {} };
const vscode = {
  Uri: { joinPath: (u: { fsPath: string }, ...p: string[]) => uri(path.join(u.fsPath, ...p)), file: uri },
  TabInputCustom: class {},
  ProgressLocation: { Notification: 1 },
  ViewColumn: { Beside: -2 },
  workspace: {
    isTrusted: true,
    textDocuments: [],
    openTextDocument: async () => ({}),
    fs: { readFile: async (u: { fsPath: string }) => new TextEncoder().encode("target:\n  logix: {}\n") },
    getConfiguration: () => ({ get: (_: string, d: unknown) => d }),
    createFileSystemWatcher: () => ({ ...disposable, onDidChange: () => disposable, onDidCreate: () => disposable, onDidDelete: () => disposable }),
  },
  window: {
    activeTextEditor: { document: { uri: uri(path.join(dir, "main.st")) } },
    tabGroups: { activeTabGroup: {}, onDidChangeTabs: () => disposable },
    onDidChangeActiveTextEditor: () => disposable,
    withProgress: async (o: { cancellable?: boolean }, task: (p: { report(): void }, cancel: unknown) => unknown) =>
      task({ report() {} }, { onCancellationRequested: (f: () => void) => void (o.cancellable && (cancelRun = f)) }),
    showTextDocument: async () => undefined,
    showInputBox: async (o: { password?: boolean; title?: string }) => (prompts.push(o), GOOD),
    showQuickPick: async (items: string[]) => items[0],
    get terminals() {
      return terminals;
    },
  },
  languages: { createDiagnosticCollection: () => ({ clear() {}, set() {}, dispose() {} }) },
  commands: { registerCommand: (id: string, fn: () => Promise<void>) => (commands.set(id, fn), disposable), executeCommand: async () => undefined },
};

// The Run confirmation is answered with its button.
const notify = async (m: string, ...rest: unknown[]) => (shown.push(m), rest.find((r) => r === "Put Controller in Run") as string | undefined);
const fakes: Record<string, unknown> = {
  vscode,
  "./cli": {
    cliCommand: () => process.execPath,
    cliExecOptions: (o: { cwd?: string }) => ({ encoding: "utf8", cwd: o.cwd }),
    runCliInTerminal: (o: { env?: Record<string, string>; args: string[] }) => {
      const t = { env: o.env, line: o.args.join(" "), dispose: () => void (terminals.splice(terminals.indexOf(t), 1), (serveToken = undefined)) };
      terminals.push(t);
      serveToken = o.env?.[TOKEN_ENV] ?? "";
      return t;
    },
  },
  "./errorPopup": { errorAwareChannel: () => ({ appendLine: (l: string) => shown.push(l), show() {}, dispose() {} }) },
  "./testHooks": { notifyError: notify, notifyInfo: notify, notifyWarning: notify },
  "./projectFiles": { projectDirFor: async () => uri(dir) },
  "./apiFetch": {
    apiLongFetch: async (url: string, init: { signal?: AbortSignal }) => (runAsked.push(url), (runSignal = init.signal), { status: 200, statusText: "OK", body: JSON.stringify({ mode: "Run" }) }),
    apiFetch: async (url: string, init?: { body?: unknown }) => {
      // Past 300 s without an answer's headers, fetch() gives up.
      if (url.endsWith("/api/logix/run")) throw new TypeError("fetch failed");
      if (serveToken === undefined) throw new Error("ECONNREFUSED");
      if (!url.endsWith("/api/logix/deploy")) return new Response(JSON.stringify({ target: "logix", controller: "DemoLine", canDownload: true, canPlan: true }));
      const line =
        serveToken === GOOD
          ? { event: "done", plan: { controller: "DemoLine", token: "t" }, lines: ["planned"] }
          : { event: "error", status: 502, error: "logixd: unauthorized: " + A + " wants a token and none was sent" };
      posted.push((JSON.parse(String(init?.body)) as { mode: string }).mode);
      if (echo && serveToken) return new Response(JSON.stringify({ event: "error", status: 502, error: "bad reply: Bearer " + serveToken, detail: serveToken }) + "\n");
      return new Response(JSON.stringify(line) + "\n");
    },
  },
};
// eslint-disable-next-line @typescript-eslint/no-require-imports
const Module = require("module");
const load = Module._load;
Module._load = function (request: string, ...rest: unknown[]) {
  return request in fakes ? fakes[request] : load.call(this, request, ...rest);
};

/* eslint-disable @typescript-eslint/no-require-imports */
const { initLogixToken } = require("./logixToken") as typeof import("./logixToken");
const { LogixCompare } = require("./logixCompare") as typeof import("./logixCompare");
const { LogixRead } = require("./logixRead") as typeof import("./logixRead");
const { LogixDeploy } = require("./logixDeploy") as typeof import("./logixDeploy");
const { runNaut } = require("./logixRun") as typeof import("./logixRun");

initLogixToken({
  subscriptions: [],
  secrets: { get: async (k: string) => secrets.get(k), store: async (k: string, v: string) => void secrets.set(k, v), delete: async (k: string) => void secrets.delete(k) },
  globalState: { get: (k: string) => state.get(k), update: async (k: string, v: unknown) => void state.set(k, v) },
} as never);

const runs = () => {
  const file = path.join(dir, "runs.jsonl");
  const out = fs.readFileSync(file, "utf8").trim().split("\n").map((l) => JSON.parse(l) as { argv: string[]; token: string; url: string });
  fs.rmSync(file);
  return out;
};

for (const [verb, command] of [
  ["upload", () => new LogixCompare().compare()],
  ["pull", () => new LogixRead().read()],
] as const) {
  test(`${verb}: the token is asked for, sent in the environment and shown nowhere`, async () => {
    delete process.env[TOKEN_ENV];
    delete process.env[URL_ENV];
    secrets.clear();
    state.clear();
    prompts.length = shown.length = 0;
    await command();
    const got = runs().filter((r) => r.argv[0] === verb);
    assert.deepEqual(got.map((r) => [r.token, r.url]), [["", ""], [GOOD, A]]);
    assert.ok(got.every((r) => !r.argv.join(" ").includes(GOOD)));
    assert.equal(prompts.length, 1);
    assert.equal(prompts[0].password, true);
    assert.match(prompts[0].title ?? "", new RegExp(A));
    assert.ok(shown.some((s) => s.includes("echo ***")), shown.join("\n"));
    assert.ok(!shown.join("\n").includes(GOOD));

    await commands.get("nautilus.logix.forgetToken")!();
    assert.equal(secrets.size, 0);
    assert.deepEqual(state.get("nautilus.logixToken.agents"), []);
  });
}

test("plan: a refused serve is restarted with the token in its environment, and the plan runs", async () => {
  secrets.clear();
  state.clear();
  prompts.length = shown.length = 0;
  // A serve this window starts, without a token.
  serveToken = undefined;
  const online = { programForLogix: async () => ({ programFile: "main.st", programBody: "", pou: "Main", dir: uri(dir) }) };
  const deploy = new LogixDeploy(online as never, { get: () => undefined, update: async () => undefined } as never);
  (deploy as unknown as { startServe(cwd: string): boolean }).startServe(dir);

  const result = await deploy.plan("download");
  assert.equal(result.ok, true, JSON.stringify(result));
  assert.equal(prompts.length, 1);
  assert.equal(terminals.length, 1);
  assert.deepEqual(terminals[0].env, { [URL_ENV]: A, [TOKEN_ENV]: GOOD });
  assert.ok(!terminals[0].line.includes(GOOD));
  assert.ok(!shown.join("\n").includes(GOOD));
  deploy.dispose();
});

test("a mistyped token that is a word of the refusal is still seen as refused", async () => {
  const r = await runNaut(["logix", "upload"], dir, 10_000, { [TOKEN_ENV]: A });
  assert.equal(r.refused, A);
  assert.ok(!r.stderr.includes(A));
  runs();
});

type Private = {
  startServe(cwd: string): boolean;
  deploy(mode: string, info: object, prog: object, extra: object): Promise<void>;
  logixInfo(dir: object, action: string): Promise<unknown>;
};
const newDeploy = () => {
  terminals.length = posted.length = shown.length = prompts.length = 0;
  secrets.clear();
  serveToken = undefined;
  const deploy = new LogixDeploy({} as never, { get: () => undefined, update: async () => undefined } as never);
  return { deploy, inside: deploy as unknown as Private };
};
const prog = { programFile: "main.st", programBody: "", dir: uri(dir) };

test("a refused push restarts serve and is not sent again", async () => {
  const { deploy, inside } = newDeploy();
  inside.startServe(dir);
  await inside.deploy("online", { controller: "DemoLine" }, prog, {});
  assert.deepEqual(posted, ["online"]);
  assert.equal(serveToken, GOOD);
  assert.ok(shown.some((s) => s.includes("Run the command again")), shown.join("\n"));
  deploy.dispose();
});

test("a token the server echoes is not shown, and no second serve starts during a restart", async () => {
  const { deploy, inside } = newDeploy();
  inside.startServe(dir);
  await inside.deploy("online", { controller: "DemoLine" }, prog, {});
  echo = true;
  await inside.deploy("online", { controller: "DemoLine" }, prog, {});
  echo = false;
  assert.ok(shown.some((s) => s.includes("***")), shown.join("\n"));
  assert.ok(!shown.join("\n").includes(GOOD));

  (deploy as unknown as { restarting: Promise<boolean> }).restarting = new Promise(() => undefined);
  serveToken = undefined;
  assert.equal(await inside.logixInfo(uri(dir), "a download"), undefined);
  assert.ok(shown.at(-1)!.includes("being restarted"), shown.at(-1));
  deploy.dispose();
});

test("Put Controller in Run does not wait with fetch, which gives up on a slow Run", async () => {
  shown.length = runAsked.length = 0;
  const deploy = new LogixDeploy({} as never, { get: () => undefined, update: async () => undefined } as never) as unknown as { runAfter(info: unknown): Promise<void> };
  await deploy.runAfter({ target: "logix", controller: "DemoLine" });
  assert.equal(runAsked.length, 1);
  assert.equal(shown.at(-1), "nautilus: DemoLine is in Run");
  // The notification's Cancel reaches the request.
  assert.equal(runSignal?.aborted, false);
  cancelRun?.();
  assert.equal(runSignal?.aborted, true);
});
