// Plain-Node tests for the Logix deploy commands' pure half (no vscode
// dependency). Run via `npm test`.

import { spawnSync } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { test } from "node:test";
import * as assert from "node:assert/strict";
import {
  declaresLogixTarget,
  doneSummary,
  downloadConfirmMessage,
  editPlanChoice,
  editPlanDocument,
  lostEdit,
  lostEditMessage,
  NdjsonSplitter,
  needsDownload,
  needsProgramMode,
  offerRunAfter,
  onlineEditConfirmMessage,
  planDocument,
  planNeedsProgramMode,
  runAfterMessage,
  typedConfirmError,
  typedConfirmPrompt,
  readDeployStream,
  refusalButtons,
  serveCliArgs,
  shellKind,
  shellLine,
  unsavedInProject,
  runOnlineEdit,
  runPlanOnly,
  type PlanHookResult,
  redactPlanLines,
  type DeployEvent,
  type LogixInfo,
} from "./logixDeployLogic";

const INFO = { target: "logix", controller: "DemoLine", commPath: "AB_ETH-1\\10.0.0.5\\Backplane\\0", hash: "a1b2c3d4e5f6" };

test("declaresLogixTarget finds target: logix in block and flow form", () => {
  const block = "name: demoline\ntasks:\n  - program: MainProgram.ld\ntarget:\n  # the bench controller\n\n  logix:\n    controller: DemoLine\n";
  assert.equal(declaresLogixTarget(block), true);
  assert.equal(declaresLogixTarget("name: x\ntarget: { logix: { controller: L } }\n"), true);
  assert.equal(declaresLogixTarget("target:\r\n  logix:\r\n    controller: L\r\n"), true);
});

test("declaresLogixTarget ignores logix: outside the target block", () => {
  assert.equal(declaresLogixTarget("name: x\ntasks:\n  - program: a.st\n"), false);
  assert.equal(declaresLogixTarget("target:\n  other: {}\nlogix:\n  x: 1\n"), false);
  assert.equal(declaresLogixTarget("drivers:\n  logix:\n    host: 1.2.3.4\n"), false);
  assert.equal(declaresLogixTarget("# target:\n#   logix:\n"), false);
});

test("the online edit modal names the file, the controller, its path and what it runs", () => {
  const msg = onlineEditConfirmMessage(INFO, "MainProgram.ld");
  assert.match(msg, /MainProgram\.ld/);
  assert.match(msg, /DemoLine at AB_ETH-1\\10\.0\.0\.5/);
  assert.match(msg, /ONLINE EDIT/);
  assert.match(msg, /stays in its mode/);
  assert.match(msg, /a1b2c3d4e5f6/);
});

test("the download modal says the controller stops, what happens to the values, and that it stays in Program", () => {
  const msg = downloadConfirmMessage(INFO, "MainProgram.ld");
  assert.match(msg, /^Download MainProgram\.ld to DemoLine at AB_ETH-1/);
  assert.match(msg, /STOPS THE CONTROLLER/);
  assert.match(msg, /tag values are kept/);
  assert.match(msg, /presets come from the project/);
  assert.doesNotMatch(msg, /tags are reset/);
  assert.match(msg, /never switches it back to Run/);
  const reset = downloadConfirmMessage(INFO, "MainProgram.ld", true);
  assert.match(reset, /tags are reset to the project's values \(nautilus\.logix\.resetValuesOnDownload is on\)/);
  assert.doesNotMatch(reset, /kept/);
  assert.match(downloadConfirmMessage({ hash: "x" }, "p.ld"), /to the Logix controller\?/);
  assert.match(msg, /shows the plan \(nothing is sent\), and you type the controller's name/);
});

test("the plan document carries the server's lines and says nothing was sent", () => {
  const doc = planDocument("MainProgram.fbd", ["DOWNLOAD to Skid at X (plan 0123)", "  THE CONTROLLER STOPS"]);
  assert.match(doc, /^nautilus: what downloading MainProgram\.fbd will do \(nothing has been sent\)/);
  assert.match(doc, /\n {2}THE CONTROLLER STOPS\n/);
  assert.match(doc, /type the controller's name/);
});

test("the typed confirmation is the name exactly, and says when the controller stops", () => {
  const plan = { token: "t", controller: "Skid", mode: "Run" };
  assert.equal(typedConfirmError("Skid", "Skid"), undefined);
  for (const wrong of ["skid", "Skid ", "", "yes"]) assert.match(typedConfirmError(wrong, "Skid") ?? "", /Type Skid exactly/);
  assert.match(typedConfirmPrompt("Skid", plan), /^Skid is in Run: the download STOPS it\. Type Skid/);
  assert.doesNotMatch(typedConfirmPrompt("Skid", { token: "t", mode: "Program" }), /STOPS/);
});

test("Program mode is asked for when the plan finds Run, or no mode at all", () => {
  assert.equal(planNeedsProgramMode({ token: "t", mode: "Run" }), true);
  assert.equal(planNeedsProgramMode({ token: "t", mode: "Remote Run" }), true);
  assert.equal(planNeedsProgramMode({ token: "t", mode: "" }), true);
  assert.equal(planNeedsProgramMode({ token: "t", mode: "Program" }), false);
  assert.equal(planNeedsProgramMode({ token: "t", empty: true }), false);
});

test("back to Run is offered only after a verified download that found the controller running", () => {
  const ok = { event: "done" as const, applied: "download", verified: true, modeBefore: "Run", mode: "Program" };
  assert.equal(offerRunAfter(ok), true);
  assert.equal(offerRunAfter({ ...ok, verified: false }), false);
  assert.equal(offerRunAfter({ ...ok, modeBefore: "Program" }), false);
  assert.equal(offerRunAfter({ ...ok, mode: "Run" }), false);
  assert.equal(offerRunAfter({ ...ok, applied: "online edit" }), false);
  assert.match(runAfterMessage(INFO), /DemoLine at AB_ETH-1.*verified.*only when the process is ready/);
});

test("NdjsonSplitter reassembles lines split across chunks", () => {
  const s = new NdjsonSplitter();
  assert.deepEqual(s.feed('{"event":"progress","mess'), []);
  assert.deepEqual(s.feed('age":"imported and built"}\n{"event":"done","applied":"download","verified":true}\n'), [
    { event: "progress", message: "imported and built" },
    { event: "done", applied: "download", verified: true },
  ]);
  assert.deepEqual(s.feed('{"event":"error","status":422,"error":"needs a download"}'), []);
  assert.deepEqual(s.flush(), [{ event: "error", status: 422, error: "needs a download" }]);
});

test("NdjsonSplitter turns a plain error body into an error event and keeps stray text", () => {
  const s = new NdjsonSplitter();
  assert.deepEqual(s.feed('{"error":"a deploy is already in progress"}\nnot json\n'), [
    { event: "error", error: "a deploy is already in progress" },
    { event: "progress", message: "not json" },
  ]);
});

test("doneSummary says what happened, verified or not", () => {
  const online = doneSummary("online", INFO, { event: "done", applied: "online edit", verified: true, replaced: 2, mode: "Run", elapsedMs: 2100 });
  assert.equal(online, "nautilus: online edit live on DemoLine and verified, 2 rungs replaced, controller still in Run in 2.1 s — commit the file to keep it");
  // An online edit's done has no valuesKept/resets; an older naut sent -1 and [].
  assert.equal(doneSummary("online", INFO, { event: "done", applied: "online edit", verified: true, replaced: 2, mode: "Run", elapsedMs: 2100, valuesKept: -1, resets: [] }), online);
  const dl = doneSummary("download", INFO, { event: "done", applied: "download", verified: true, mode: "Program", elapsedMs: 97_000 });
  assert.match(dl, /downloaded to DemoLine and verified in 97 s/);
  assert.match(dl, /in Program mode; put it in Run/);
  assert.doesNotMatch(dl, /kept/); // an older naut says nothing about values
  const kept = doneSummary("download", INFO, {
    event: "done", applied: "download", verified: true, mode: "Program", elapsedMs: 120_000,
    valuesKept: 11, resets: ["SpareSP: DINT → REAL"],
  });
  assert.equal(
    kept,
    "nautilus: downloaded to DemoLine and verified in 120 s, 11 tag values kept, reset to the project's: SpareSP: DINT → REAL — the controller is in Program mode; put it in Run when the process is ready"
  );
  assert.match(doneSummary("download", INFO, { event: "done", verified: true, valuesKept: -1 }), /, tags at the project's values — /);
  assert.match(doneSummary("online", INFO, { event: "done", verified: false, replaced: 1 }), /\(NOT verified\), 1 rung replaced/);
  assert.match(doneSummary("online", INFO, { event: "done", same: true }), /already runs this logic/);
});

test("needsDownload recognises the refusal that a download answers", () => {
  assert.equal(needsDownload({ event: "error", status: 422, error: "the tag set changed (1 difference(s)); ... a download is needed. Download the project" }), true);
  assert.equal(needsDownload({ event: "error", status: 422, error: "outside the Logix v1 subset:\nx (download)" }), false);
  assert.equal(needsDownload({ event: "error", status: 502, error: "logixd: unreachable" }), false);
});

test("serveCliArgs serves the project in the terminal's folder where nautilus.runtimeUrl points", () => {
  assert.deepEqual(serveCliArgs("http://localhost:18080/"), ["logix", "serve", "--project", ".", "--listen", "127.0.0.1:18080"]);
  assert.deepEqual(serveCliArgs("not a url").slice(-1), ["127.0.0.1:8080"]);
});

test("shellKind names the shell a terminal runs", () => {
  assert.equal(shellKind("C:\\Program Files\\PowerShell\\7\\pwsh.exe", true), "powershell");
  assert.equal(shellKind("C:\\WINDOWS\\System32\\cmd.exe", true), "cmd");
  assert.equal(shellKind("C:\\Program Files\\Git\\bin\\bash.exe", true), "posix");
  assert.equal(shellKind("/usr/bin/zsh", false), "posix");
  assert.equal(shellKind("", false), "posix");
  assert.equal(shellKind("", true), "unknown");
  assert.equal(shellKind("/usr/bin/fish", false), "fishlike");
  assert.equal(shellKind("/usr/bin/tcsh", false), "fishlike");
  assert.equal(shellKind("/usr/bin/nu", false), "unknown");
});

test("shellLine quotes for the shell in use", () => {
  assert.equal(shellLine("naut", ["logix", "serve", "--project", "."], "posix"), "naut logix serve --project .");
  assert.equal(shellLine("/o/my naut", ["a b"], "posix"), "'/o/my naut' 'a b'");
  assert.equal(shellLine("C:\\Program Files\\naut.exe", ["logix"], "powershell"), "& 'C:\\Program Files\\naut.exe' logix");
  assert.equal(shellLine("C:\\naut.exe", ["run"], "powershell"), "C:\\naut.exe run");
  assert.equal(shellLine("C:\\Program Files\\naut.exe", ["run", "."], "cmd"), '"C:\\Program Files\\naut.exe" run .');
  assert.equal(shellLine("C:\\naut.exe", ["run"], "unknown"), undefined, "a backslash is not plain for a shell not known");
  assert.equal(shellLine("naut", ["run"], "unknown"), "naut run");
  // cmd and PowerShell leave bare only letters, digits and . : \\ -
  assert.equal(shellLine("C:\\dev,tools\\naut.exe", ["--listen", "127.0.0.1:8080"], "cmd"), '"C:\\dev,tools\\naut.exe" --listen 127.0.0.1:8080');
  assert.equal(shellLine("C:/tools/naut.exe", ["a=b"], "powershell"), "& 'C:/tools/naut.exe' 'a=b'");
  assert.equal(shellLine("naut", ["a\u2018b\u2019c\u201ad\u201be'f"], "powershell"), "naut 'a\u2018\u2018b\u2019\u2019c\u201a\u201ad\u201b\u201be''f'");
  // fish and tcsh: a plain word with spaces goes in single quotes, nothing else
  assert.equal(shellLine("/Users/a/Library/Application Support/naut", ["run"], "fishlike"), "'/Users/a/Library/Application Support/naut' run");
  assert.equal(shellLine("/o/it's", [], "fishlike"), undefined);
  assert.equal(shellLine("/o/a b", [], "unknown"), undefined);
  assert.equal(shellLine("naut", [""], "unknown"), undefined);
  assert.equal(shellLine("naut", [""], "fishlike"), undefined);
  assert.equal(shellLine("naut", [""], "posix"), "naut ''");
});

// What a folder or path may hold: every one of these must reach the program
// as text, in every shell the line is written for.
const AWKWARD = [
  "plain",
  "with space",
  "it's",
  'say "hi"',
  "$HOME",
  "$(echo x)",
  "a`b",
  "a;b",
  "a&b",
  "a|b",
  "100%",
  "(paren)",
  "a\\b",
  "\u2018curly\u2019 \u201alow\u201b",
  "",
];

test("shellLine: no shell reads a word as anything but text (real shells)", () => {
  const probe = ["-e", "process.stdout.write(JSON.stringify(process.argv.slice(1)))", "--"];
  const shells: { name: string; kind: "posix" | "powershell"; argv: (l: string) => string[] }[] = [
    { name: "sh", kind: "posix", argv: (l) => ["-c", l] },
    { name: "pwsh", kind: "powershell", argv: (l) => ["-NoProfile", "-NonInteractive", "-Command", l] },
  ];
  let ran = 0;
  for (const sh of shells) {
    if (sh.name !== "pwsh" && spawnSync(sh.name, ["-c", "exit 0"], { stdio: "ignore" }).error) continue;
    if (sh.name === "pwsh" && spawnSync("pwsh", ["-NoProfile", "-Command", "exit 0"], { stdio: "ignore" }).error) {
      // CI's runners have pwsh: there a missing one fails, never skips.
      assert.ok(!process.env.CI, "pwsh is missing on this CI runner");
      continue;
    }
    // a word that would run something, if read as code
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "quote-"));
    const mark = path.join(dir, "ran");
    const words = [...AWKWARD.filter((w) => w !== "" || sh.kind === "posix"), `$(New-Item ${mark})`, `$(touch ${mark})`, `\`touch ${mark}\``];
    const line = shellLine(process.execPath, [...probe, ...words], sh.kind);
    assert.ok(line, "a line");
    const r = spawnSync(sh.name, sh.argv(line!), { encoding: "utf8" });
    assert.equal(r.status, 0, `${sh.name}: ${r.stderr}`);
    assert.deepEqual(JSON.parse(r.stdout), words, sh.name);
    assert.equal(fs.existsSync(mark), false, `${sh.name} ran a word`);
    fs.rmSync(dir, { recursive: true });
    ran++;
    console.log(`# ${sh.name} ran ${words.length} awkward words`);
  }
  assert.ok(ran >= 1, "sh ran");
});

test("shellLine: cmd takes a plain quoted path and refuses what it would expand", () => {
  assert.equal(shellLine("C:\\a b\\naut.exe", ["x&y", "(p)"], "cmd"), '"C:\\a b\\naut.exe" "x&y" "(p)"');
  for (const bad of ['a"b', "100%", "%PATH%", "a!b", "a\nb"]) assert.equal(shellLine(bad, [], "cmd"), undefined, bad);
});

test("shellLine: a control character is refused for every shell", () => {
  for (const kind of ["posix", "powershell", "cmd", "fishlike", "unknown"] as const) {
    for (const c of ["\n", "\r", "\t", "\x00", "\x1f", "\x7f", "\u2028", "\u2029", "\u0085"]) assert.equal(shellLine("naut", ["a" + c + "b"], kind), undefined, `${kind} ${JSON.stringify(c)}`);
  }
});

/** A stream the test feeds by hand: read() waits for the next push. */
function handStream() {
  const queue: (string | undefined)[] = [];
  let wake: (() => void) | undefined;
  return {
    push(chunk: string | undefined) {
      queue.push(chunk);
      wake?.();
    },
    async read(): Promise<string | undefined> {
      while (queue.length === 0) await new Promise<void>((r) => (wake = r));
      wake = undefined;
      return queue.shift();
    },
  };
}

test("readDeployStream answers with a download's result before its stream ends", async () => {
  const s = handStream();
  const seen: [string, boolean][] = [];
  s.push('{"event":"progress","message":"downloaded"}\n{"event":"progress","message":"verified"}\n');
  s.push('{"event":"done","applied":"download","verified":true,"elapsedMs":120000}\n{"event":"progress","message":"opening the online session for the next edit"}\n');
  // Nothing more yet: the session is still opening. The result must not
  // wait for it (#379: the summary came ~50 s late).
  const { result, rest } = await readDeployStream(s.read, (m, after) => seen.push([m, after]));
  assert.equal(result?.event, "done");
  assert.deepEqual(seen, [
    ["downloaded", false],
    ["verified", false],
    ["opening the online session for the next edit", true],
  ]);
  let ended = false;
  void rest.then(() => (ended = true));
  s.push('{"event":"progress","message":"session open and online"}');
  s.push(undefined);
  await rest;
  assert.equal(ended, true);
  assert.deepEqual(seen[3], ["session open and online", true]);
});

test("readDeployStream: an error is the result; a stream with none ends with none", async () => {
  const s = handStream();
  s.push('{"event":"progress","message":"starting a download"}\n{"event":"error","status":409,"error":"in Run","needsProgramMode":true}\n');
  s.push(undefined);
  const { result } = await readDeployStream(s.read, () => {});
  assert.deepEqual(result, { event: "error", status: 409, error: "in Run", needsProgramMode: true });

  const t = handStream();
  const seen: string[] = [];
  t.push('{"event":"progress","message":"a"}\n{"event":"progress","mess');
  t.push('age":"b"}');
  t.push(undefined);
  const { result: none, rest } = await readDeployStream(t.read, (m) => seen.push(m));
  await rest;
  assert.equal(none, undefined);
  assert.deepEqual(seen, ["a", "b"]);
});

test("needsProgramMode: the server's flag, or an older server's bare SDK text", () => {
  assert.equal(needsProgramMode({ event: "error", status: 409, error: "the controller is in Run mode…", needsProgramMode: true }), true);
  assert.equal(
    needsProgramMode({
      event: "error",
      status: 502,
      error: "download: logixd: operation_failed (OperationFailedException): RxE_INVALID_START_STATE - Invalid start state.  Internal error.",
    }),
    true
  );
  assert.equal(needsProgramMode({ event: "error", status: 422, error: "the tag set changed; a download is needed" }), false);
  assert.equal(needsProgramMode({ event: "error", error: "fetch failed" }), false);
});

test("a summary's time is the whole wait the server reports", () => {
  // The first edit of a session: 47 s opening it, 3 s editing.
  const msg = doneSummary("online", INFO, { event: "done", applied: "online edit", verified: true, replaced: 2, mode: "Run", elapsedMs: 50_200, deployMs: 3_000 });
  assert.match(msg, / in 50 s /);
  assert.doesNotMatch(msg, /3\.0 s/);
});

test("a download refused because the controller is not as its plan said offers a new plan; nothing else does", () => {
  const inRun = { event: "error" as const, status: 409, error: "the controller is in Run mode…", needsProgramMode: true };
  assert.deepEqual(refusalButtons("download", inRun), ["Show a New Plan…", "Show Output"]);
  for (const error of [
    "the controller changed since the plan you confirmed (plan a, now b): …",
    "the controller was in Program mode for the plan and is in Run now: nothing sent; plan again and confirm what it says",
  ]) {
    assert.deepEqual(refusalButtons("download", { event: "error", status: 409, error }, true), ["Show a New Plan…", "Show Output"]);
  }
  // Already asked for Program mode: offering it again is no way out.
  assert.deepEqual(refusalButtons("download", inRun, true), ["Show Output"]);
  assert.deepEqual(refusalButtons("download", { event: "error", status: 502, error: "verification failed" }), ["Show Output"]);
  // The online edit's ways out are as they were.
  assert.deepEqual(refusalButtons("online", { event: "error", status: 422, error: "the tag set changed; a download is needed" }), [
    "Download Project…",
    "Show Output",
  ]);
  assert.deepEqual(refusalButtons("online", { event: "error", status: 409, error: "controller program changed since your base" }), [
    "Push Anyway",
    "Show Output",
  ]);
});

// A project that records several routines: the plan first, then the push.

const RECORDED = { ...INFO, planEdits: true, routine: "Line/Calc", file: "Line_Calc.st" };

test("the online edit's plan shows the server's lines, and why it would not go", () => {
  const lines = ["routines to replace:", "  Line/Calc", "NOT sent, the controller's stays:", "  routine Line/Ladder"];
  const doc = editPlanDocument(RECORDED, "Line/Calc", lines);
  assert.match(doc, /^nautilus: an online edit of Line\/Calc on DemoLine at AB_ETH-1.*\(nothing has been sent\)/);
  assert.ok(doc.includes("\n" + lines.join("\n") + "\n"));
  assert.match(doc, /Esc cancels; nothing is sent/);
  const no = editPlanDocument(RECORDED, "Line/Calc", lines, "it needs a download");
  assert.match(no, /It would not go: it needs a download/);
  assert.doesNotMatch(no, /To push it/);
});

test("the push names the routine and the controller, and Enter alone sends nothing", () => {
  const ask = editPlanChoice(RECORDED, "Line/Calc");
  assert.match(ask.title, /Line\/Calc to DemoLine at AB_ETH-1.*a few minutes/);
  assert.equal(ask.yes, "Push Line/Calc");
  assert.equal(ask.no, "Don't push");
});

/** What runOnlineEdit did, with the plan and the answer given. */
async function editSteps(info: LogixInfo, planned: Extract<DeployEvent, { event: "done" }> | undefined, answer?: string): Promise<string[]> {
  const did: string[] = [];
  await runOnlineEdit(info, "Line_Calc.st", {
    oneStep: async () => void did.push("one step"),
    plan: async () => (did.push("plan"), planned),
    show: async (routine, lines, refused) => void did.push(`show ${routine} ${lines.length} ${refused ?? ""}`.trim()),
    nothingSent: (routine, refused) => void did.push(`nothing: ${refused ?? routine}`),
    ask: async () => (did.push("ask"), answer),
    push: async (token, routine) => void did.push(`push ${token} ${routine}`),
  });
  return did;
}

test("an online edit sends only a plan that would go, and only on the person's yes", async () => {
  const done = { event: "done" as const, lines: ["a", "b"], plan: { token: "p1", routine: "Line/Calc" } };
  assert.deepEqual(await editSteps(RECORDED, done, "Push Line/Calc"), ["plan", "show Line/Calc 2", "ask", "push p1 Line/Calc"]);
  for (const answer of ["Don't push", undefined]) {
    assert.deepEqual(await editSteps(RECORDED, done, answer), ["plan", "show Line/Calc 2", "ask"]);
  }
  // Refused, nothing to send, no token, no plan: no question, nothing sent.
  const refused = { ...done, plan: { ...done.plan, refused: "it needs a download" } };
  assert.deepEqual(await editSteps(RECORDED, refused, "Push Line/Calc"), ["plan", "show Line/Calc 2 it needs a download", "nothing: it needs a download"]);
  assert.deepEqual(await editSteps(RECORDED, { ...done, same: true }, "Push Line/Calc"), ["plan", "show Line/Calc 2", "nothing: Line/Calc"]);
  assert.deepEqual(await editSteps(RECORDED, { event: "done", plan: { token: "" } }, "Push Line_Calc.st"), ["plan", "show Line_Calc.st 0", "nothing: Line_Calc.st"]);
  assert.deepEqual(await editSteps(RECORDED, undefined, "Push Line/Calc"), ["plan"]);
  // A project of one routine has no plan step, and a recorded one no other.
  assert.deepEqual(await editSteps(INFO, done, "Push Line/Calc"), ["one step"]);
});

test("every unsaved file the plan reads is named, and no other", () => {
  const doc = (path: string, dirty = true) => ({ path, dirty });
  assert.deepEqual(
    unsavedInProject("/w/line", [
      doc("/w/line/tags/logix.yaml"),
      doc("/w/line/Line_Calc.st"),
      doc("/w/line/lib/motor.ld"),
      doc("/w/line/nautilus.yaml", false),
      doc("/w/line/README.md"),
      doc("/w/line2/Other.st"),
      doc("/w/Other.st"),
    ]),
    ["Line_Calc.st", "lib/motor.ld", "tags/logix.yaml"]
  );
  assert.deepEqual(unsavedInProject("/w/line/", [doc("/w/line/a.fbd")]), ["a.fbd"]);
});

test("a push whose answer was lost is known by its plan's token", () => {
  const end = { routine: "Line/Calc", plan: "p1", at: 1, result: "ok" as const, mode: "Run" };
  assert.equal(lostEdit({ ...RECORDED, lastEdit: end }, "p1"), end);
  // The last edit's end is not this one's.
  assert.equal(lostEdit({ ...RECORDED, lastEdit: end }, "p2"), "nothing");
  assert.equal(lostEdit({ ...RECORDED, lastEdit: end, error: "a deploy is in progress" }, "p2"), "running");
  // While one runs, no earlier end answers for it.
  assert.equal(lostEdit({ ...RECORDED, lastEdit: end, error: "a deploy is in progress" }, "p1"), "running");
  assert.equal(lostEdit(RECORDED, "p1"), "nothing");

  const p = { url: "http://localhost:8080", pou: "Line_Calc", plan: "p1", routine: "Line/Calc", controller: "DemoLine" };
  const ok = lostEditMessage(p, end);
  assert.equal(ok.ok, true);
  assert.match(ok.message, /Line\/Calc on DemoLine went through and is verified, controller still in Run/);
  const doubt = lostEditMessage(p, { ...end, result: "unknown", error: "verify: OUTCOME UNKNOWN" });
  assert.equal(doubt.ok, false);
  assert.match(doubt.message, /is in doubt — verify: OUTCOME UNKNOWN/);
  const refused = lostEditMessage(p, { ...end, result: "failed", error: "line 3 does not verify" });
  assert.equal(refused.ok, false);
  assert.match(refused.message, /did not go — line 3/);
  const nothing = lostEditMessage(p, "nothing");
  assert.equal(nothing.ok, false);
  assert.match(nothing.message, /nobody can say.*Push it again to see.*sends nothing/);
});

test("a plan that no longer holds offers a new one, before the stream and in it", () => {
  const plain = new NdjsonSplitter().feed('{"error":"nothing sent: the plan is old. Plan the edit again","planAgain":true}\n')[0];
  assert.deepEqual(plain, { event: "error", error: "nothing sent: the plan is old. Plan the edit again", planAgain: true });
  for (const ev of [plain, { event: "error" as const, status: 409, error: "x", planAgain: true }]) {
    assert.ok(ev.event === "error");
    assert.deepEqual(refusalButtons("online", ev), ["Plan Again…", "Show Output"]);
  }
  assert.deepEqual(refusalButtons("online", { event: "error", status: 409, error: "x" }), ["Show Output"]);
});

// The answer to a push without a plan, logix/facade/recorded.go's planFirst:
// the extensions released before this one must offer nothing that sends.
test("a push without a plan is refused in words that offer no way to send", () => {
  const go = fs.readFileSync(path.join(__dirname, "../../../logix/facade/recorded.go"), "utf8");
  const text = [.../const planFirst = ([\s\S]*?)\n\n/.exec(go)![1].matchAll(/"([^"]*)"/g)].map((m) => m[1]).join("");
  assert.match(text, /Update the Nautilus extension/);
  assert.deepEqual(refusalButtons("online", { event: "error", status: 409, error: text }), ["Show Output"]);
});

test("the summary of a recorded routine's edit names the base to commit", () => {
  const msg = doneSummary("online", RECORDED, { event: "done", applied: "online edit", verified: true, mode: "Run", elapsedMs: 130_000 });
  assert.match(msg, /commit the file and logix-base\.json to keep it/);
});

// Plan only: plan modes are the only requests, whatever the answer.

async function planOnlyRun(kind: "online edit" | "download", info: LogixInfo, planned: Extract<DeployEvent, { event: "done" }> | undefined): Promise<{ modes: string[]; docs: string[]; errors: string[]; result: PlanHookResult }> {
  const r = { modes: [] as string[], docs: [] as string[], errors: [] as string[] };
  const result = await runPlanOnly(kind, info, "Line_Calc.st", "http://x", {
    plan: async (mode) => (r.modes.push(mode), planned),
    show: async (doc) => void r.docs.push(doc),
    error: (m) => void r.errors.push(m),
  });
  return { ...r, result };
}

test("plan only asks for the online-plan or plan mode, shows the plan, and never sends", async () => {
  const done = { event: "done" as const, lines: ["routines to replace:", "  Line/Calc"], plan: { token: "p1", routine: "Line/Calc" } };
  const edit = await planOnlyRun("online edit", RECORDED, done);
  assert.deepEqual(edit.modes, ["online-plan"]);
  assert.match(edit.docs[0], /an online edit of Line\/Calc.*nothing has been sent/);
  assert.deepEqual(edit.errors, []);
  const dl = await planOnlyRun("download", { ...INFO, canDownload: true, canPlan: true }, { event: "done", lines: ["DOWNLOAD"], plan: { token: "d1", controller: "Skid" } });
  assert.deepEqual(dl.modes, ["plan"]);
  assert.match(dl.docs[0], /what downloading Line_Calc.st will do/);
});

test("plan only: a refused plan is shown and said, no other request follows; no plan means no request at all", async () => {
  const refused = { event: "done" as const, lines: ["x"], plan: { token: "p1", routine: "Line/Calc", refused: "tags changed" } };
  const r = await planOnlyRun("online edit", RECORDED, refused);
  assert.deepEqual(r.modes, ["online-plan"]);
  assert.match(r.errors[0], /would be refused — tags changed/);
  assert.deepEqual((await planOnlyRun("online edit", INFO, undefined)).modes, []);
  assert.deepEqual((await planOnlyRun("download", RECORDED, undefined)).modes, []);
  assert.deepEqual((await planOnlyRun("download", INFO, undefined)).modes, []);
});

test("plan only returns the plan as data for an agent, and never a token or the name to confirm", async () => {
  const done = { event: "done" as const, lines: ["routines to replace:", "  Line/Calc"], plan: { token: "SECRET-TOKEN", routine: "Line/Calc", refused: "tags changed", confirm: "TYPE-THIS" } };
  const r = await planOnlyRun("online edit", RECORDED, done);
  assert.deepEqual(r.result, { ok: true, kind: "online edit", routine: "Line/Calc", refused: "tags changed", lines: ["routines to replace:", "  Line/Calc"] });
  assert.doesNotMatch(JSON.stringify(r.result), /SECRET-TOKEN|TYPE-THIS/);
  const none = await planOnlyRun("download", INFO, undefined);
  assert.equal(none.result.ok, false);
  assert.match((none.result as { error: string }).error, /nautilus:/);
});

test("plan only: a download plan's real-shaped first line gives an agent no token", async () => {
  const lines = ["DOWNLOAD to DemoLine at AB_ETH-1\\10.0.0.5 (plan 9f8e7d6c5b4a)", "  then: naut logix deploy --download --yes --confirm DemoLine --plan 9f8e7d6c5b4a"];
  const r = await planOnlyRun("download", { ...INFO, canDownload: true, canPlan: true }, { event: "done", lines, plan: { token: "9f8e7d6c5b4a", controller: "DemoLine" } });
  assert.doesNotMatch(JSON.stringify(r.result), /9f8e7d6c5b4a/);
  assert.match(r.docs[0], /9f8e7d6c5b4a/, "the person's document keeps the plan");
  assert.deepEqual(redactPlanLines(["x"]), ["x"]);
});
