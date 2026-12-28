// "nautilus: Read Controller into Project": runs `naut logix pull`, which
// uploads what the controller runs (read only) and brings the project's files
// up to it. A file only the project changed is kept; one both sides changed
// stops the pull with nothing written (naut's own rule: this command passes no
// flag that loosens it). The result opens beside the editor and in the
// Problems panel. The pure half is logixReadLogic.ts.

import { execFile } from "node:child_process";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions } from "./cli";
import { errorAwareChannel } from "./errorPopup";
import { declaresLogixTarget, SAVE_AND_PLAN, unsavedInProject } from "./logixDeployLogic";
import { hookFail, hookOk, HookResult } from "./logixCompareLogic";
import { headline, outcome, parsePull, problems, PullReport, pullArgs, pullDocument } from "./logixReadLogic";
import { projectDirFor } from "./projectFiles";
import { notifyError, notifyInfo, notifyWarning } from "./testHooks";

/** An upload takes about 40 s; a big project far longer. */
const PULL_TIMEOUT_MS = 30 * 60_000;

type Ran = { code: number | undefined; stdout: string; stderr: string };

function run(args: string[], cwd: string, timeoutMs: number): Promise<Ran> {
  return new Promise((resolve) => {
    execFile(cliCommand(), args, cliExecOptions({ cwd, timeoutMs }), (err, stdout, stderr) => {
      const code = err ? (typeof (err as { code?: unknown }).code === "number" ? (err as { code: number }).code : undefined) : 0;
      resolve({ code, stdout: String(stdout ?? ""), stderr: String(stderr ?? err?.message ?? "") });
    });
  });
}

function activeFileUri(): vscode.Uri | undefined {
  const doc = vscode.window.activeTextEditor?.document;
  if (doc && doc.uri.scheme === "file") return doc.uri;
  const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
  if (input instanceof vscode.TabInputCustom && input.uri.scheme === "file") return input.uri;
  return vscode.workspace.workspaceFolders?.[0]?.uri;
}

export class LogixRead implements vscode.Disposable {
  private out = errorAwareChannel("nautilus Logix");
  private problems = vscode.languages.createDiagnosticCollection("nautilus-logix-read");
  private running = false;

  /** Called right before a pull uploads. What it returns is told the
   * controller's name if the pull brings the project up to it. */
  onPull: () => (controller: string) => void = () => () => undefined;

  private done: Promise<unknown> = Promise.resolve();

  /** Resolves once the read that is running, if any, has ended. */
  async idle(): Promise<void> {
    while (this.running) await this.done.catch(() => undefined);
  }

  /** Reads into the project in `project`, or the one of the file in front. */
  async read(project?: vscode.Uri): Promise<HookResult<PullReport>> {
    const fail = (msg: string): HookResult<PullReport> => {
      void notifyError(msg);
      return hookFail(msg);
    };
    if (this.running) return fail("nautilus: a read from the controller is already running");
    const file = project ?? activeFileUri();
    if (!file) return fail("nautilus: open a file of the Logix project first");
    const dir = project ?? (await projectDirFor(file));
    const manifest = vscode.Uri.joinPath(dir, "nautilus.yaml");
    try {
      const yaml = new TextDecoder().decode(await vscode.workspace.fs.readFile(manifest));
      if (!declaresLogixTarget(yaml)) return fail(`nautilus: ${manifest.fsPath} declares no target: logix, so there is no controller to read`);
    } catch {
      return fail(`nautilus: no nautilus.yaml in ${dir.fsPath}`);
    }
    // pull reads the project from disk and may rewrite files in it.
    const docs = vscode.workspace.textDocuments.filter((d) => d.uri.scheme === "file");
    const unsaved = unsavedInProject(dir.path, docs.map((d) => ({ path: d.uri.path, dirty: d.isDirty })));
    if (unsaved.length > 0) {
      const pick = await notifyWarning(`Save ${unsaved.join(", ")}? The pull compares the project on disk, so unsaved edits would not count as yours.`, { modal: true }, SAVE_AND_PLAN);
      if (pick !== SAVE_AND_PLAN) return hookFail("unsaved edits in the project");
      for (const d of docs.filter((d) => d.isDirty && d.uri.path.startsWith(dir.path.replace(/\/+$/, "") + "/"))) await d.save();
    }
    this.problems.clear();
    this.running = true;
    let ended = () => undefined as void;
    this.done = new Promise<void>((r) => (ended = r));
    try {
      return await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: "nautilus: reading the Logix controller into the project…" }, async () => {
        this.out.appendLine(`$ naut ${pullArgs(dir.fsPath).join(" ")}`);
        const pulled = this.onPull();
        const res = await run(pullArgs(dir.fsPath), dir.fsPath, PULL_TIMEOUT_MS);
        const report = parsePull(res.stdout);
        if (typeof report === "string") {
          this.out.appendLine(res.stderr);
          return fail(`nautilus: ${report}${res.stderr.trim() ? " — " + res.stderr.trim().split("\n").pop() : ""}`);
        }
        this.problems.set(
          manifest,
          problems(report).map((p) => {
            const d = new vscode.Diagnostic(new vscode.Range(0, 0, 0, 0), p.message, p.severity === "warning" ? vscode.DiagnosticSeverity.Warning : vscode.DiagnosticSeverity.Information);
            d.source = "nautilus logix pull";
            return d;
          })
        );
        const line = headline(res.code, report);
        this.out.appendLine(line);
        const doc = await vscode.workspace.openTextDocument({ content: pullDocument(res.code, report), language: "plaintext" });
        await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true, viewColumn: vscode.ViewColumn.Beside });
        // Files pull wrote reload on their own in open editors: they were saved
        // before the run, so none holds an edit that would be lost.
        const o = outcome(res.code);
        if (o === "pulled") pulled(report.controller);
        void (o === "pulled" ? notifyInfo("nautilus: " + line) : o === "stopped" ? notifyWarning("nautilus: " + line) : notifyError("nautilus: " + line));
        return hookOk(report);
      });
    } finally {
      this.running = false;
      ended();
    }
  }

  dispose(): void {
    this.problems.dispose();
    this.out.dispose();
  }
}
