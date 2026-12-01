import { test } from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import {
  ErrorRing,
  ISSUE_BASE,
  isErrorLine,
  isReportPick,
  isUnexpected,
  LineSplitter,
  mailtoLink,
  MAX_ERRORS,
  noReportCommand,
  oneLine,
  parseReportOutput,
  REPORT_ITEM,
  reportArgs,
  withReportItem,
} from "./problemReportLogic";
import { runWithStdin } from "./problemReportRun";

// ── which popups get the Report button ─────────────────────────────────────

test("only unexpected errors get the Report button", () => {
  const table: [string, boolean][] = [
    // unexpected: naut panicking or killed, the language server crashing, our own bugs
    ["nautilus: naut new failed — panic: runtime error: index out of range [3] with length 3", true],
    ["nautilus: export failed: fatal error: concurrent map writes", true],
    ["nautilus: naut agents failed — goroutine 1 [running]:", true],
    ["nautilus: cannot draw this diagram: signal SIGSEGV: segmentation violation", true],
    ["nautilus: naut exited: killed by signal 9", true],
    ["The nautilus Structured Text server crashed 5 times in the last 3 minutes. The server will not be restarted.", true],
    ["nautilus: internal error: no lowering for node", true],
    ["nautilus: export failed: TypeError: Cannot read properties of undefined (reading 'rungs')", true],
    ["nautilus: cannot draw this diagram: x.map is not a function", true],
    ["nautilus: cannot draw this diagram: Unexpected token '<', \"<html>\" is not valid JSON", true],
    ["nautilus: cannot draw this diagram: Unexpected end of JSON input", true],
    ["nautilus: export failed: stdout maxBuffer length exceeded", true],
    // ordinary: the person's to fix
    ["nautilus: open a .ld or .L5X file first", false],
    ["Not applied, the previous program is still running: main.st:4:3: undeclared variable Pump1", false],
    ["The project did not start: main.st:12: type mismatch", false],
    ["nautilus: no controller at http://localhost:8080", false],
    ["nautilus: write refused: role operator may not write Tank.Level", false],
    ["nautilus: couldn't find the nautilus CLI. Diagnostics and the diagram editors need it.", false],
    ["nautilus: this naut has no `naut agents` command — update naut (nautilus: Install or Update the naut CLI).", false],
    ["nautilus: couldn't install naut: getaddrinfo ENOTFOUND github.com.", false],
    ["nautilus: main.st has no committed version (not in git HEAD)", false],
    ["nautilus: the HMI dev server in hmi did not come up on port 5173", false],
    ["nautilus: an unexpected item in the bagging area is fine", false],
  ];
  for (const [msg, want] of table) assert.equal(isUnexpected(msg), want, msg);
});

// ── the ring ───────────────────────────────────────────────────────────────

test("an error-looking channel line is remembered, progress is not", () => {
  const table: [string, boolean][] = [
    ["[install] couldn't put naut on PATH: EACCES", true],
    ["[Error - 10:02:11] Server initialization failed.", true],
    ["naut lsp: connection refused", true],
    ["the language server (naut lsp) crashed", true],
    ["[install] downloading naut 0.23.1", false],
    ["compiled main.st: 0 errors", false],
    ["no errors", false],
    ["Started", false],
  ];
  for (const [line, want] of table) assert.equal(isErrorLine(line), want, line);
});

test("a popup is one line however many lines its message has", () => {
  assert.equal(oneLine("first\n  second\r\n\nthird  "), "first | second | third");
  assert.equal(oneLine("x".repeat(5000)).length, 4096);
});

test("the ring keeps the last 20, oldest first, with each repeat moved to the end", () => {
  const r = new ErrorRing();
  for (let i = 0; i < 25; i++) r.popup(`error ${i}`);
  r.popup("error 10");
  const l = r.lines();
  assert.equal(l.length, MAX_ERRORS);
  assert.equal(l[0], "error 5");
  assert.equal(l.at(-1), "error 10");
  assert.equal(l.filter((x) => x === "error 10").length, 1);
});

test("a burst of channel lines cannot push out the popups", () => {
  const r = new ErrorRing(4);
  r.popup("popup A");
  r.channelLine("nautilus", "step 1 failed");
  r.popup("popup B");
  for (let i = 0; i < 10; i++) r.channelLine("nautilus ladder", `render ${i} failed`);
  r.channelLine("nautilus", "downloading"); // not an error: never remembered
  assert.deepEqual(r.lines(), ["popup A", "popup B", "[nautilus ladder] render 8 failed", "[nautilus ladder] render 9 failed"]);
});

test("stdin holds the ring's lines, newline-ended, or nothing", () => {
  const r = new ErrorRing();
  assert.equal(r.stdin(), "");
  r.popup("a\nb");
  r.popup("c");
  assert.equal(r.stdin(), "a | b\nc\n");
});

test("channel pieces are joined into lines, and an endless line is cut", () => {
  const got: string[] = [];
  const s = new LineSplitter((l) => got.push(l));
  s.push("[Error] part", false);
  s.push(" one\nnext", false);
  s.push(" line", true);
  assert.deepEqual(got, ["[Error] part one", "next line"]);
  s.push("y".repeat(5000), false);
  assert.equal(got.length, 3);
  assert.equal(got[2].length, 4096);
});

// ── the button ─────────────────────────────────────────────────────────────

test("Report goes after the caller's buttons, in their kind, after any options", () => {
  assert.deepEqual(withReportItem(["msg"]), ["msg", REPORT_ITEM]);
  assert.deepEqual(withReportItem(["msg", "Show Output"]), ["msg", "Show Output", REPORT_ITEM]);
  assert.deepEqual(withReportItem(["msg", { modal: true }, "Retry"]), ["msg", { modal: true }, "Retry", REPORT_ITEM]);
  assert.deepEqual(withReportItem(["msg", { title: "Retry" }]), ["msg", { title: "Retry" }, { title: REPORT_ITEM }]);
  assert.deepEqual(withReportItem(["msg", { modal: true }]), ["msg", { modal: true }, REPORT_ITEM]);
});

test("only the Report button counts as a Report pick", () => {
  assert.ok(isReportPick(REPORT_ITEM));
  assert.ok(isReportPick({ title: REPORT_ITEM }));
  assert.ok(!isReportPick("Show Output"));
  assert.ok(!isReportPick(undefined));
});

// ── naut report's arguments and output ─────────────────────────────────────

test("naut report gets flags only, each value after =", () => {
  assert.deepEqual(reportArgs({ project: "/w/-odd", extensionVersion: "0.22.0", vscodeVersion: "1.96.0" }), [
    "report",
    "--stdin-errors",
    "--project=/w/-odd",
    "--extension-version=0.22.0",
    "--vscode-version=1.96.0",
  ]);
  assert.deepEqual(reportArgs({ extensionVersion: "0.22.0", vscodeVersion: "1.96.0" }), [
    "report",
    "--stdin-errors",
    "--extension-version=0.22.0",
    "--vscode-version=1.96.0",
  ]);
});

const issue = ISSUE_BASE + "?body=a+b%0Ac&template=report.yml&title=naut+report";
const printed = [
  "## nautilus problem report",
  "Errors:",
  // An error line can carry a link: it must not be taken for the issue link.
  `    ${ISSUE_BASE}?title=from+an+error+line`,
  // …and so can a line that reads like naut report's own "Wrote" line.
  "Wrote elsewhere.md. Send it one of two ways:",
  `    ${ISSUE_BASE}?title=after+a+forged+wrote+line`,
  "",
  'Every <…> and "…" above replaced a name. Read the report before you send it.',
  "",
  "Wrote nautilus-report-2026-12-01.md. Send it one of two ways:",
  "  GitHub issue (PUBLIC: anyone can read it; attach nautilus-report-2026-12-01.md for the rest):",
  `    ${issue}`,
  "  E-mail (private): contact@joyautomation.com, with nautilus-report-2026-12-01.md attached.",
  "naut report --open opens the issue form; --mailto starts the e-mail.",
  "",
].join("\n");

test("the file, issue link and address are read from after the Wrote line", () => {
  assert.deepEqual(parseReportOutput(printed), {
    file: "nautilus-report-2026-12-01.md",
    issueUrl: issue,
    email: "contact@joyautomation.com",
  });
});

test("no Wrote line, no report (a refused --out prints the preview first)", () => {
  assert.deepEqual(parseReportOutput(printed.split("Wrote")[0]), {});
});

test("a link that is not the issue form is never offered", () => {
  const other = printed.replace(issue, "https://example.invalid/issues/new?x=1");
  assert.equal(parseReportOutput(other).issueUrl, undefined);
});

test("an older naut is told apart", () => {
  assert.ok(noReportCommand('nautilus: unknown command "report"\n\nusage…'));
  assert.ok(!noReportCommand("naut report: --open and --mailto each pick one way to send it"));
});

test("the e-mail link carries the address and a subject, nothing else", () => {
  assert.equal(mailtoLink("contact@joyautomation.com"), "mailto:contact@joyautomation.com?subject=nautilus%20problem%20report");
});

// ── running it ─────────────────────────────────────────────────────────────

// A stand-in naut that reads stdin to its end, as naut report does.
function fakeNaut(body: string): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "naut-report-"));
  const f = path.join(dir, "fake.js");
  fs.writeFileSync(f, body);
  return f;
}

test("the error lines reach naut report's stdin, and stdin is closed", async () => {
  const f = fakeNaut(`let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{process.stdout.write(JSON.stringify({args:process.argv.slice(2),cwd:process.cwd(),stdin:s}))})`);
  const r = await runWithStdin(process.execPath, [f, "report", "--stdin-errors"], "one\ntwo\n", { cwd: path.dirname(f), timeoutMs: 10_000 });
  assert.equal(r.timedOut, false, "stdin left open: the child waited for more");
  assert.equal(r.code, 0);
  const got = JSON.parse(r.stdout) as { args: string[]; cwd: string; stdin: string };
  assert.deepEqual(got.args, ["report", "--stdin-errors"]);
  assert.equal(fs.realpathSync(got.cwd), fs.realpathSync(path.dirname(f)));
  assert.equal(got.stdin, "one\ntwo\n");
});

test("a naut that exits without reading stdin is a result, not a crash", async () => {
  const f = fakeNaut(`process.stderr.write('nautilus: unknown command "report"\\n');process.exit(2)`);
  const r = await runWithStdin(process.execPath, [f], "x".repeat(4 << 20), { cwd: path.dirname(f), timeoutMs: 10_000 });
  assert.equal(r.code, 2);
  assert.ok(noReportCommand(r.stderr));
});

test("no naut at all is told apart", async () => {
  const r = await runWithStdin(path.join(os.tmpdir(), "no-such-naut-here"), [], "", { cwd: os.tmpdir(), timeoutMs: 10_000 });
  assert.ok(r.missing);
});

// ── every error popup goes through the wrapper ─────────────────────────────

test("no error popup or output channel bypasses errorPopup.ts", () => {
  // out/problemReport.test.js -> src/
  const src = path.join(__dirname, "..", "src");
  const bad: string[] = [];
  const walk = (dir: string) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      const p = path.join(dir, e.name);
      const rel = path.relative(src, p);
      if (e.isDirectory()) {
        // The web build has no naut report; e2e drives a real window.
        if (rel !== "web" && rel !== "e2e") walk(p);
        continue;
      }
      if (!e.name.endsWith(".ts") || e.name.endsWith(".test.ts") || rel === "errorPopup.ts") continue;
      const text = fs.readFileSync(p, "utf8");
      text.split("\n").forEach((line, i) => {
        if (/\.showErrorMessage\b|\bcreateOutputChannel\s*\(/.test(line.replace(/typeof vscode\.window\.showErrorMessage/g, ""))) {
          bad.push(`${rel}:${i + 1}: ${line.trim()}`);
        }
      });
    }
  };
  walk(src);
  assert.deepEqual(bad, [], "use showError / errorAwareChannel from ./errorPopup");
});
