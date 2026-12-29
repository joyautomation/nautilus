// Runs inside the extension host that run.ts launches; NAUTILUS_E2E_EXPECT
// says which world it's in. No test framework: VS Code only needs run() to
// resolve or reject.

import * as assert from "node:assert/strict";
import { spawn } from "node:child_process";
import * as http from "node:http";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { cliVersion, managedCliPath, resolveCliNow } from "../cli";
import { nautCompose } from "../compose";
import { fbdGraph } from "../fbdPreview";
import { apiFetch } from "../apiFetch";
import { feedStyle, StyleMessage } from "../styleFeed";

const FBD = "PROGRAM Main\nVAR\n  a : BOOL;\n  b : BOOL;\nEND_VAR\nb := a;\nEND_PROGRAM\n";

async function waitFor<T>(what: string, ms: number, probe: () => T | undefined): Promise<T> {
  const until = Date.now() + ms;
  for (;;) {
    const v = probe();
    if (v !== undefined) return v;
    if (Date.now() > until) throw new Error(`timed out after ${ms} ms waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 250));
  }
}

const t0 = Date.now();

/** Run one step under a deadline, logging it, so a hang fails CI with the
 * step's name instead of sitting until the job timeout. */
async function step<T>(name: string, ms: number, work: () => Thenable<T> | Promise<T>): Promise<T> {
  console.log(`[e2e +${Date.now() - t0}ms] ${name}`);
  let timer: NodeJS.Timeout | undefined;
  try {
    return await Promise.race([
      Promise.resolve(work()),
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error(`step "${name}" hung for ${ms} ms`)), ms);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

/** Windows paths compare case-insensitively (VS Code hands out "c:\\"
 * for global storage where the environment says "C:\\"). */
function norm(p: string | undefined): string | undefined {
  return p && process.platform === "win32" ? p.toLowerCase() : p;
}

/** Online edit with a ladder library: `naut compose` puts the library's
 * block in the prelude, transpiled, and "Download Program to Controller"
 * sends that (with the unsaved buffer) to a real controller, which accepts
 * it. Before `naut compose`, the prelude held .st libraries only and the
 * controller refused the program ("unknown type PumpSeq"). */
async function downloadWithLadderLibrary(cli: string, folder: vscode.Uri): Promise<void> {
  const proj = vscode.Uri.joinPath(folder, "compose");
  const main = vscode.Uri.joinPath(proj, "main.ld");
  const composed = await step("naut compose main.ld", 30_000, () => nautCompose(main));
  assert.ok("ok" in composed, `naut compose answered: ${JSON.stringify(composed)}`);
  assert.deepEqual(composed.ok.libraries, ["lib/rungs.ld"]);
  assert.match(composed.ok.prelude, /FUNCTION_BLOCK PumpSeq/);
  assert.doesNotMatch(composed.ok.prelude, /RUNG/, "the ladder library arrives transpiled");
  assert.deepEqual(composed.ok.programs.map((p) => [p.file, p.pou, p.language]), [["main.ld", "Main", "ld"]]);

  const url = `http://127.0.0.1:${process.env.NAUTILUS_E2E_PORT}`;
  const controller = spawn(cli, ["run", proj.fsPath], { stdio: "ignore" });
  try {
    const cfg = vscode.workspace.getConfiguration("nautilus");
    await cfg.update("runtimeUrl", url, vscode.ConfigurationTarget.Global);
    await cfg.update("confirmControllerWrites", false, vscode.ConfigurationTarget.Global);
    const boot = await step("controller up", 60_000, async () => {
      for (;;) {
        try {
          const res = await apiFetch(url + "/api/program");
          if (res.ok) return (await res.json()) as { hash: string; dirty: boolean };
        } catch {
          /* not listening yet */
        }
        await new Promise((r) => setTimeout(r, 250));
      }
    });
    assert.equal(boot.dirty, false);

    // An unsaved edit: the download must carry the buffer, not the disk.
    const doc = await vscode.workspace.openTextDocument(main);
    const editor = await vscode.window.showTextDocument(doc);
    await editor.edit((e) => e.insert(new vscode.Position(1, 0), "  (* edited online *)\n"));
    await step("download", 30_000, () => vscode.commands.executeCommand("nautilus.program.download"));
    const after = (await (await apiFetch(url + "/api/program")).json()) as { source: string; dirty: boolean; language: string };
    assert.equal(after.dirty, true, "the controller took the download");
    assert.equal(after.language, "ld");
    assert.equal(after.source, composed.ok.prelude + doc.getText(), "it runs the composed prelude + the edited buffer");
  } finally {
    controller.kill();
    await vscode.commands.executeCommand("workbench.action.revertAndCloseActiveEditor");
  }
}

/** "nautilus: Add or Update AGENTS.md" on the fixture project, which has
 * neither file (#645): the extension asks the CLI, the CLI writes, and the
 * files land stamped with the nautilus markers and the Claude import. */
async function addAgentsMd(folder: vscode.Uri): Promise<void> {
  const proj = vscode.Uri.joinPath(folder, "compose");
  await step("nautilus.agentsMd.update", 60_000, () => vscode.commands.executeCommand("nautilus.agentsMd.update"));
  const read = async (name: string) => Buffer.from(await vscode.workspace.fs.readFile(vscode.Uri.joinPath(proj, name))).toString("utf8");
  // The command resolves after naut agents has written: no polling.
  const agents = await read("AGENTS.md");
  assert.match(agents, /^<!-- nautilus:begin /, "AGENTS.md carries the nautilus block");
  assert.match(agents, /<!-- nautilus:end -->\s*$/);
  assert.match(await read("CLAUDE.md"), /^@AGENTS\.md$/m, "CLAUDE.md imports AGENTS.md");
}

/** "Export Diagram…" on this OS: the ladder library (a FUNCTION_BLOCK in
 * ladder) to a PDF and an SVG, through the command's non-interactive form
 * — the bundled exporter loads in the extension host, the CLI draws the
 * model, and the files land where asked. */
async function exportLadderDiagram(folder: vscode.Uri): Promise<void> {
  const src = vscode.Uri.joinPath(folder, "compose", "lib", "rungs.ld");
  const dir = path.join(os.tmpdir(), `nautilus-e2e-export-${process.pid}`);
  for (const format of ["pdf", "svg"] as const) {
    const to = path.join(dir, `rungs.${format}`);
    await vscode.workspace.fs.createDirectory(vscode.Uri.file(dir));
    const out = await step(`export rungs.ld as ${format}`, 30_000, () =>
      vscode.commands.executeCommand<vscode.Uri | undefined>("nautilus.diagram.export", src, { format, to })
    );
    assert.ok(out, `the ${format} export wrote a file`);
    const bytes = Buffer.from(await vscode.workspace.fs.readFile(vscode.Uri.file(to)));
    if (format === "pdf") {
      assert.equal(bytes.subarray(0, 8).toString("latin1"), "%PDF-1.4");
      const pdf = bytes.toString("latin1");
      for (const text of ["(PumpSeq) Tj", "(Page 1 of 1) Tj", "(rungs.ld) Tj"]) assert.ok(pdf.includes(text), text);
      assert.ok(pdf.endsWith("%%EOF\n"));
    } else {
      const svg = bytes.toString("utf8");
      assert.match(svg, /^<\?xml[^>]*>\n<svg xmlns="http:\/\/www.w3.org\/2000\/svg"/);
      for (const label of ["FUNCTION_BLOCK", "PumpSeq", "Start", "Stop", "Run"]) assert.ok(svg.includes(`>${label}<`), label);
    }
  }
}

/** The Logix view on a real L5X: a ladder routine of a program and one
 * inside an Add-On Instruction, and an FBD routine, open in their own
 * panels, drawn by the CLI; an ST routine says it is not drawn yet rather
 * than opening empty. */
async function openLogixRoutines(folder: vscode.Uri): Promise<void> {
  const l5x = vscode.Uri.joinPath(folder, "logixview.L5X");
  const doc = await step("open logixview.L5X", 30_000, () => vscode.workspace.openTextDocument(l5x));
  await step("show logixview.L5X as text", 30_000, () => vscode.window.showTextDocument(doc));
  type Opened = { rungs?: number; elements?: number; lines?: number; revealed?: boolean; error?: string; instance?: string } | undefined;
  for (const [ref, drew, title] of [
    ["Program:MainProgram/MainRoutine", { rungs: 1 }, "MainProgram/MainRoutine"],
    ["AOI:Scaler/Logic", { rungs: 2 }, "AOI:Scaler/Logic"],
    ["Program:MainProgram/FlowLogic", { elements: 15 }, "MainProgram/FlowLogic"],
  ] as const) {
    await step("show logixview.L5X again", 30_000, () => vscode.window.showTextDocument(doc));
    const got = await step(`open ${ref}`, 30_000, () =>
      vscode.commands.executeCommand<Opened>("nautilus.logix.openRoutine", ref)
    );
    assert.deepEqual(got, drew, `${ref} drew what it holds`);
    // The tab model catches up with a new panel asynchronously.
    const tab = await waitFor(`a panel titled ${title}`, 10_000, () =>
      vscode.window.tabGroups.all.flatMap((g) => g.tabs).find((t) => t.label === title)
    );
    assert.ok(tab.input instanceof vscode.TabInputWebview, `${title} is a webview panel`);
  }
  // An AOI's routine reads one instance: two exist here, so none until
  // one is picked; then its panel is redrawn in that instance's context.
  type Picked = { rungs?: number; instance?: string; error?: string } | undefined;
  await step("show logixview.L5X for the AOI", 30_000, () => vscode.window.showTextDocument(doc));
  await step("reopen the AOI routine", 30_000, () => vscode.commands.executeCommand("nautilus.logix.openRoutine", "AOI:Scaler/Logic"));
  const picked = await step("pick an AOI instance", 30_000, () =>
    vscode.commands.executeCommand<Picked>("nautilus.logix.pickInstance", "MainProgram.TankScale")
  );
  assert.deepEqual(picked, { rungs: 2, instance: "MainProgram.TankScale" }, "the AOI routine is redrawn in the instance's context");
  await step("show logixview.L5X once more", 30_000, () => vscode.window.showTextDocument(doc));
  // An ST routine opens as read-only text in the logix-st language, its
  // names read in the program's scope; an AOI's ST reads the instance
  // picked for that AOI (logixDocs is the extension's own module: this
  // suite runs in its host).
  const docs = require("../logixDocs") as typeof import("../logixDocs");
  await step("show logixview.L5X for ST", 30_000, () => vscode.window.showTextDocument(doc));
  const st = await step("open the ST routine", 30_000, () =>
    vscode.commands.executeCommand<Opened>("nautilus.logix.openRoutine", "Program:MainProgram/Totals")
  );
  assert.equal(st?.lines, 6, `the ST routine's text: ${JSON.stringify(st)}`);
  const stDoc = vscode.window.activeTextEditor?.document;
  assert.equal(stDoc?.languageId, "logix-st");
  assert.equal(stDoc?.uri.scheme, "nautilus-logix");
  assert.match(stDoc?.getText() ?? "", /\n    Count := Count \+ 1;\n/, "indentation kept");
  assert.equal(docs.logixDocScope(stDoc!.uri.toString()), "Program:MainProgram");
  await step("show logixview.L5X for the AOI ST", 30_000, () => vscode.window.showTextDocument(doc));
  const pre = await step("open the AOI ST routine", 30_000, () =>
    vscode.commands.executeCommand<Opened>("nautilus.logix.openRoutine", "AOI:Scaler/Prescan")
  );
  assert.equal(pre?.instance, "MainProgram.TankScale", "the instance picked for Scaler already");
  const preDoc = vscode.window.activeTextEditor!.document;
  assert.equal(docs.logixDocScope(preDoc.uri.toString()), "AOI:Scaler@MainProgram_TankScale");
  await step("pick another instance from the ST editor", 30_000, () =>
    vscode.commands.executeCommand("nautilus.logix.pickInstance", "FlowScale")
  );
  assert.equal(docs.logixDocScope(preDoc.uri.toString()), "AOI:Scaler@FlowScale", "re-scoped by the pick");
}

function nautilusDiagnostics(uri: vscode.Uri): vscode.Diagnostic[] {
  return vscode.languages.getDiagnostics(uri).filter((d) => d.source?.startsWith("nautilus"));
}

/** A diff's old side (a ladder under a read-only scheme, its URI ending in
 * a query) is not sent to the language server; a file on a filesystem the
 * extension has never heard of is. */
async function diffOldSide(): Promise<void> {
  const ld = "PROGRAM P\nVAR a, b : BOOL; END_VAR\nLD\n  RUNG r XIC(a) OTE(b) END_RUNG\nEND_LD\nEND_PROGRAM\n";
  const broken = "PROGRAM Q\nnonsense\nEND_PROGRAM\n";
  // "pr" is the GitHub extension's, not installed here; git: is taken.
  const regs = [
    vscode.workspace.registerTextDocumentContentProvider("pr", { provideTextDocumentContent: () => ld }),
    vscode.workspace.registerTextDocumentContentProvider("e2e-fs", { provideTextDocumentContent: () => broken }),
  ];
  try {
    const old = vscode.Uri.from({ scheme: "pr", path: "/old.ld", query: '{"ref":"~"}' });
    const doc = await step("open a diff's old side", 30_000, () => vscode.workspace.openTextDocument(old));
    assert.equal(doc.languageId, "iec-ld");
    await step("show it", 30_000, () => vscode.window.showTextDocument(doc));
    // Opened after it: once its error is in, the server has answered
    // everything sent before it.
    const after = vscode.Uri.from({ scheme: "e2e-fs", path: "/broken.st" });
    const later = await step("open a file on another filesystem", 30_000, () => vscode.workspace.openTextDocument(after));
    await step("show it", 30_000, () => vscode.window.showTextDocument(later));
    await waitFor("a diagnostic on e2e-fs:/broken.st", 30_000, () => nautilusDiagnostics(after).length || undefined);
    assert.deepEqual(nautilusDiagnostics(old), [], "no diagnostics on a diff's old side");
  } finally {
    regs.forEach((r) => r.dispose());
  }
}

/** A Logix serve that binds new tags after a download ends the live stream.
 * The extension connects again by itself, reads the tags' types again, and
 * asks nothing of the user. */
async function liveStreamComesBack(uri: vscode.Uri): Promise<void> {
  let streams = 0;
  let metaAfter = 0;
  const server = http.createServer((req, res) => {
    if (req.url === "/api/stream") {
      const nth = ++streams;
      res.writeHead(200, { "content-type": "text/event-stream" });
      const tags = nth === 1 ? {} : { Pump: true };
      const frame = () => res.write(`data: ${JSON.stringify({ ts: Date.now(), tags })}\n\n`);
      frame();
      const timer = setInterval(frame, 200);
      if (nth === 1) setTimeout(() => res.end(), 1000);
      res.on("close", () => clearInterval(timer));
      return;
    }
    if (req.url === "/api/meta" && streams > 1) metaAfter++;
    res.writeHead(200, { "content-type": "application/json" });
    res.end("{}");
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const hooks = require("../testHooks") as { notifyWarning: (m: string) => unknown };
  const real = hooks.notifyWarning;
  const told: string[] = [];
  hooks.notifyWarning = (m) => void told.push(m);
  try {
    await vscode.window.showTextDocument(await vscode.workspace.openTextDocument(uri));
    const url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", url, vscode.ConfigurationTarget.Global);
    await waitFor("the live stream again, and the types", 30_000, () => (streams > 1 && metaAfter > 0) || undefined);
    assert.deepEqual(told, [], "nothing to tell the user");
  } finally {
    hooks.notifyWarning = real;
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", undefined, vscode.ConfigurationTarget.Global);
    server.closeAllConnections();
    server.close();
  }
}

/** `naut logix serve` reports a change made in Studio 5000: one question, no
 * pull without the click, and never the same change again, over a reload
 * too. Pull runs naut logix pull on the project of that controller. */
async function codeChangedOnTheController(folder: vscode.Uri, uri: vscode.Uri): Promise<void> {
  let id = "a1";
  let frames = 0;
  let agent = 0; // requests a pull makes to the project's logixd
  const drivers = () => [{ kind: "logix", name: "Line9", state: "connected", extra: { codeChange: { id, atMs: 1, controller: "Line9" } } }];
  const server = http.createServer((req, res) => {
    if (req.url === "/api/stream") {
      res.writeHead(200, { "content-type": "text/event-stream" });
      const timer = setInterval(() => (frames++, res.write(`data: ${JSON.stringify({ ts: Date.now(), tags: {}, drivers: drivers() })}\n\n`)), 100);
      res.on("close", () => clearInterval(timer));
      return;
    }
    if (req.url?.startsWith("/v1/")) agent++;
    res.writeHead(req.url?.startsWith("/v1/") ? 500 : 404, { "content-type": "application/json" });
    res.end("{}");
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  const dir = vscode.Uri.joinPath(folder, "line9");
  const manifest = `name: line9\ntasks:\n  - program: a.st\ntarget:\n  logix:\n    controller: Line9\n    comm-path: Line9\n    agent: ${url}\n`;
  await vscode.workspace.fs.writeFile(vscode.Uri.joinPath(dir, "nautilus.yaml"), Buffer.from(manifest));
  const hooks = require("../testHooks") as Record<"notifyInfo" | "notifyError", (...a: string[]) => unknown>;
  const real = { ...hooks };
  const asked: string[][] = [];
  const failed: string[] = [];
  let answer: (a?: string) => void = () => undefined;
  // It outranks the manifest: a developer's own must not be asked.
  const logixd = process.env.NAUTILUS_LOGIXD_URL;
  process.env.NAUTILUS_LOGIXD_URL = url;
  hooks.notifyInfo = (...a) => (asked.push(a), new Promise((r) => (answer = r as typeof answer)));
  hooks.notifyError = (m) => void failed.push(m);
  const settle = async () => {
    const n = frames;
    await waitFor("ten more frames", 30_000, () => frames > n + 10 || undefined);
  };
  try {
    await vscode.window.showTextDocument(await vscode.workspace.openTextDocument(uri));
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", url, vscode.ConfigurationTarget.Global);
    await waitFor("the question", 30_000, () => asked.length || undefined);
    await settle();
    assert.deepEqual(asked, [
      ["The controller's logic changed outside this project (for example in Studio 5000). Pull it into the project?", "Pull", "Not now"],
    ]);
    answer("Not now");
    await settle();
    assert.deepEqual([asked.length, agent], [1, 0], "dismissed: not asked again, nothing pulled");

    id = "a2";
    await waitFor("the question about the next change", 30_000, () => asked.length === 2 || undefined);
    answer("Pull");
    await waitFor("the pull's end", 60_000, () => failed.length || undefined);
    assert.ok(agent > 0, "the pull went to the project's logixd");
    await settle();
    assert.equal(asked.length, 2, "a change pulled is not asked about again");

    // A reload is a new notice over the workspace's saved state.
    const { codeChangeNotice } = require("../codeChange") as typeof import("../codeChange");
    const kept = new Map<string, unknown>();
    const state = { get: (k: string) => kept.get(k), update: async (k: string, v: unknown) => void kept.set(k, v), keys: () => [...kept.keys()] };
    const window = () => codeChangeNotice(state as unknown as vscode.Memento, { read: async () => undefined } as never);
    const change = { id: "b", controller: "Line9" };
    const first = window().seen(change);
    await waitFor("a first window's question", 30_000, () => asked.length === 3 || undefined);
    answer(undefined);
    await first;
    await window().seen(change);
    assert.equal(asked.length, 3, "not asked again after a reload");
  } finally {
    Object.assign(hooks, real);
    if (logixd === undefined) delete process.env.NAUTILUS_LOGIXD_URL;
    else process.env.NAUTILUS_LOGIXD_URL = logixd;
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", undefined, vscode.ConfigurationTarget.Global);
    await vscode.workspace.fs.delete(dir, { recursive: true });
    server.closeAllConnections();
    server.close();
  }
}

/** `naut logix serve` reports presets changed on the controller: an item in
 * the status bar and no question until it is clicked; Not now hides it until
 * the values change; Update runs naut logix pull on the project of that
 * controller. */
async function presetsChangedOnTheController(folder: vscode.Uri, uri: vscode.Uri): Promise<void> {
  let id: string | undefined = "p1";
  let frames = 0;
  let agent = 0;
  const drivers = () => [
    { kind: "logix", name: "Line8", state: "connected", extra: id ? { presetChange: { id, atMs: 1, controller: "Line8", presets: [{ name: "Fill.d.PRE", controller: "7000", project: "2000" }] } } : {} },
  ];
  const server = http.createServer((req, res) => {
    if (req.url === "/api/stream") {
      res.writeHead(200, { "content-type": "text/event-stream" });
      const timer = setInterval(() => (frames++, res.write(`data: ${JSON.stringify({ ts: Date.now(), tags: {}, drivers: drivers() })}\n\n`)), 100);
      res.on("close", () => clearInterval(timer));
      return;
    }
    if (req.url?.startsWith("/v1/")) agent++;
    res.writeHead(req.url?.startsWith("/v1/") ? 500 : 404, { "content-type": "application/json" });
    res.end("{}");
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  const dir = vscode.Uri.joinPath(folder, "line8");
  const manifest = `name: line8\ntasks:\n  - program: a.st\ntarget:\n  logix:\n    controller: Line8\n    comm-path: Line8\n    agent: ${url}\n`;
  await vscode.workspace.fs.writeFile(vscode.Uri.joinPath(dir, "nautilus.yaml"), Buffer.from(manifest));
  const hooks = require("../testHooks") as Record<"notifyInfo" | "notifyError", (...a: string[]) => unknown>;
  const { presetItemText, PRESET_CHANGE_COMMAND } = require("../presetChange") as typeof import("../presetChange");
  const real = { ...hooks };
  const asked: string[][] = [];
  const failed: string[] = [];
  let answer: (a?: string) => void = () => undefined;
  const logixd = process.env.NAUTILUS_LOGIXD_URL;
  process.env.NAUTILUS_LOGIXD_URL = url;
  hooks.notifyInfo = (...a) => (asked.push(a), new Promise((r) => (answer = r as typeof answer)));
  hooks.notifyError = (m) => void failed.push(m);
  const settle = async () => {
    const n = frames;
    await waitFor("ten more frames", 30_000, () => frames > n + 10 || undefined);
  };
  try {
    await vscode.window.showTextDocument(await vscode.workspace.openTextDocument(uri));
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", url, vscode.ConfigurationTarget.Global);
    await waitFor("the item", 30_000, () => presetItemText() || undefined);
    await settle();
    assert.equal(presetItemText(), "$(watch) A preset differs");
    assert.deepEqual(asked, [], "never a question by itself");

    void vscode.commands.executeCommand(PRESET_CHANGE_COMMAND);
    await waitFor("the question", 30_000, () => asked.length || undefined);
    assert.deepEqual(asked, [["Presets on the controller differ from the project: update the project?", "Update the project", "Not now"]]);
    answer("Not now");
    await settle();
    assert.deepEqual([presetItemText(), asked.length, agent], [undefined, 1, 0], "put off: hidden, nothing pulled");

    id = "p2";
    await waitFor("the item for other values", 30_000, () => presetItemText() || undefined);
    void vscode.commands.executeCommand(PRESET_CHANGE_COMMAND);
    await waitFor("the second question", 30_000, () => asked.length === 2 || undefined);
    answer("Update the project");
    await waitFor("the pull's end", 60_000, () => failed.length || undefined);
    assert.ok(agent > 0, "the pull went to the project's logixd");

    id = undefined;
    await waitFor("the item gone", 30_000, () => (presetItemText() === undefined ? true : undefined));
  } finally {
    Object.assign(hooks, real);
    if (logixd === undefined) delete process.env.NAUTILUS_LOGIXD_URL;
    else process.env.NAUTILUS_LOGIXD_URL = logixd;
    await vscode.workspace.getConfiguration("nautilus").update("runtimeUrl", undefined, vscode.ConfigurationTarget.Global);
    await vscode.workspace.fs.delete(dir, { recursive: true });
    server.closeAllConnections();
    server.close();
  }
}

/** One Style row click is one edit of style.yaml: saved, and one undo there
 * takes it back (the mimic's own Ctrl+Z doesn't reach that file). */
async function undoStyleEdit(folder: vscode.Uri): Promise<void> {
  const dir = vscode.Uri.joinPath(folder, "styled");
  // Made here and deleted after: a second project in the workspace would make
  // the steps before this one ask which project they mean.
  const files = {
    "main.st": "PROGRAM Main\nVAR\n  x : BOOL;\nEND_VAR\nx := TRUE;\nEND_PROGRAM\n",
    "nautilus.yaml": "name: styled-e2e\nstyle: style.yaml\ntasks:\n  - program: main.st\n    scan: 100ms\n",
    "style.yaml": "# the project's style\n",
  };
  await vscode.workspace.fs.createDirectory(dir);
  for (const [name, content] of Object.entries(files)) {
    await vscode.workspace.fs.writeFile(vscode.Uri.joinPath(dir, name), Buffer.from(content));
  }
  let last: StyleMessage | undefined;
  const feed = feedStyle(vscode.Uri.joinPath(dir, "plant.mimic.json"), (m) => (last = m));
  try {
    const before = await step("style facts", 60_000, () => waitFor("the style text", 60_000, () => last?.text || undefined));
    const next = before + "# edited\n";
    feed.edit(before, next);
    const doc = await vscode.workspace.openTextDocument(vscode.Uri.joinPath(dir, "style.yaml"));
    await waitFor("the edit, saved", 30_000, () => (doc.getText() === next && !doc.isDirty ? true : undefined));
    await vscode.window.showTextDocument(doc);
    await vscode.commands.executeCommand("undo");
    await waitFor("one undo to take it back", 30_000, () => (doc.getText() === before ? true : undefined));
    await vscode.commands.executeCommand("workbench.action.files.revert");
    await vscode.commands.executeCommand("workbench.action.closeActiveEditor");

    await step("open the style page", 30_000, () => vscode.commands.executeCommand("nautilus.style.open", vscode.Uri.joinPath(dir, "style.yaml")));
    const page = await waitFor("the style page's tab", 30_000, () =>
      vscode.window.tabGroups.all.flatMap((g) => g.tabs).find((t) => t.label === "Style: styled")
    );
    await vscode.window.tabGroups.close(page);
  } finally {
    feed.dispose();
    await vscode.workspace.fs.delete(dir, { recursive: true });
  }
}

export async function run(): Promise<void> {
  const expect = process.env.NAUTILUS_E2E_EXPECT;
  console.log(`[e2e] suite started: expect=${expect} home=${os.homedir()} platform=${process.platform}`);
  const folder = vscode.workspace.workspaceFolders?.[0];
  assert.ok(folder, "the fixture workspace is open");
  const uri = vscode.Uri.joinPath(folder.uri, "broken.st");
  const doc = await step("open broken.st", 30_000, () => vscode.workspace.openTextDocument(uri));
  await step("show broken.st", 30_000, () => vscode.window.showTextDocument(doc));

  const ext = vscode.extensions.getExtension("joyauto.vscode-iec");
  assert.ok(ext, "the extension under test is loaded");
  await step("activate the extension", 60_000, () => ext.activate());

  const cli = resolveCliNow();
  console.log(`[e2e] resolved ${JSON.stringify(cli)}`);
  const commands = await step("list commands", 30_000, () => vscode.commands.getCommands(true));
  assert.ok(commands.includes("nautilus.restartLanguageServer"), "commands register with or without the CLI");
  assert.ok(commands.includes("nautilus.installCli"), "the one-click install is there with or without the CLI");
  const exe = process.platform === "win32" ? "naut.exe" : "naut";
  assert.equal(norm(managedCliPath()), norm(path.join(process.env.NAUTILUS_E2E_MANAGED_BIN ?? "", exe)), "the managed install lives in global storage");

  if (expect === "found" || expect === "managed") {
    const want =
      expect === "found" ? path.join(os.homedir(), "go", "bin", exe) : path.join(process.env.NAUTILUS_E2E_MANAGED_BIN ?? "", exe);
    assert.deepEqual([norm(cli.command), cli.found], [norm(want), true], `resolved the ${expect} CLI at ${want}`);
    const version = await step("naut version", 30_000, () => cliVersion(cli.command));
    assert.ok(version, "naut version answered");

    console.log(`[e2e +${Date.now() - t0}ms] wait for diagnostics`);
    const diags = await waitFor("a nautilus-st diagnostic on broken.st", 30_000, () => {
      const d = nautilusDiagnostics(uri);
      return d.length ? d : undefined;
    });
    assert.equal(diags[0].source, "nautilus-st");
    assert.equal(diags[0].range.start.line, 4);

    const g = await step("fbd graph via the CLI", 30_000, () => fbdGraph(FBD));
    assert.ok(!("error" in g) || !/nautilus\.cliPath/.test(g.error), `the diagram path reached the CLI: ${JSON.stringify(g)}`);
    if (expect === "found") {
      await exportLadderDiagram(folder.uri);
      await downloadWithLadderLibrary(cli.command, folder.uri);
      await addAgentsMd(folder.uri);
      await openLogixRoutines(folder.uri);
      await diffOldSide();
      await liveStreamComesBack(uri);
      await codeChangedOnTheController(folder.uri, uri);
      await presetsChangedOnTheController(folder.uri, uri);
      await undoStyleEdit(folder.uri);
    }
  } else if (expect === "missing") {
    assert.equal(cli.found, false, `nothing to find, but resolved ${cli.command}`);
    assert.ok(cli.searched.includes(path.join(os.homedir(), "go", "bin")), "searched ~/go/bin");

    // Give a language server that shouldn't exist time to prove it doesn't.
    await new Promise((r) => setTimeout(r, 3_000));
    assert.deepEqual(nautilusDiagnostics(uri), []);

    const g = await step("fbd graph without a CLI", 30_000, () => fbdGraph(FBD));
    assert.ok("error" in g && /nautilus\.cliPath/.test(g.error), `the diagram editor says how to fix it: ${JSON.stringify(g)}`);
    const c = await step("naut compose without a CLI", 30_000, () =>
      nautCompose(vscode.Uri.joinPath(folder.uri, "compose", "main.ld"))
    );
    assert.ok("error" in c && /nautilus\.cliPath/.test(c.error), `online edits say how to fix it: ${JSON.stringify(c)}`);
  } else {
    throw new Error(`NAUTILUS_E2E_EXPECT must be found, missing or managed, got ${expect}`);
  }
  console.log(`[e2e +${Date.now() - t0}ms] ${expect}: all checks passed`);
}
