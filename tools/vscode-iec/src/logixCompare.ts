// "nautilus: Compare Project with Logix Controller": does the controller
// still hold what the project says? It runs two naut verbs that only read
// (`naut logix upload`, then `naut logix diff --json --ignore-values`), shows
// the result beside the editor and in the Problems panel, and sends nothing
// to the controller. The pure half is logixCompareLogic.ts.

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { errorAwareChannel } from "./errorPopup";
import { declaresLogixTarget, SAVE_AND_PLAN, unsavedInProject } from "./logixDeployLogic";
import { compareDocument, diffArgs, diffHasReport, DiffReport, headline, hookFail, hookOk, HookResult, parseDiff, problems, uploadArgs } from "./logixCompareLogic";
import { tokenDeps } from "./logixToken";
import { runNaut } from "./logixRun";
import { refusedAgent, withAgentToken } from "./logixTokenLogic";
import { projectDirFor } from "./projectFiles";
import { notifyError, notifyInfo, notifyWarning } from "./testHooks";

/** An upload takes about 40 s; a big project far longer. */
const UPLOAD_TIMEOUT_MS = 15 * 60_000;

function activeFileUri(): vscode.Uri | undefined {
  const doc = vscode.window.activeTextEditor?.document;
  if (doc && doc.uri.scheme === "file") return doc.uri;
  const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
  if (input instanceof vscode.TabInputCustom && input.uri.scheme === "file") return input.uri;
  return vscode.workspace.workspaceFolders?.[0]?.uri;
}

export class LogixCompare implements vscode.Disposable {
  private out = errorAwareChannel("nautilus Logix");
  private problems = vscode.languages.createDiagnosticCollection("nautilus-logix-compare");
  private running = false;

  async compare(): Promise<HookResult<DiffReport>> {
    const fail = (msg: string): HookResult<DiffReport> => {
      void notifyError(msg);
      return hookFail(msg);
    };
    if (this.running) return fail("nautilus: a comparison with the controller is already running");
    const file = activeFileUri();
    if (!file) return fail("nautilus: open a file of the Logix project first");
    const dir = await projectDirFor(file);
    const manifest = vscode.Uri.joinPath(dir, "nautilus.yaml");
    let controller = "";
    try {
      const yaml = new TextDecoder().decode(await vscode.workspace.fs.readFile(manifest));
      if (!declaresLogixTarget(yaml)) return fail(`nautilus: ${manifest.fsPath} declares no target: logix, so there is no controller to compare with`);
      controller = /^\s*controller:\s*["']?([^"'\s#]+)/m.exec(yaml)?.[1] ?? "";
    } catch {
      return fail(`nautilus: no nautilus.yaml in ${dir.fsPath}`);
    }
    // The comparison reads the project from disk.
    const docs = vscode.workspace.textDocuments.filter((d) => d.uri.scheme === "file");
    const unsaved = unsavedInProject(dir.path, docs.map((d) => ({ path: d.uri.path, dirty: d.isDirty })));
    if (unsaved.length > 0) {
      const pick = await notifyWarning(`Save ${unsaved.join(", ")}? The comparison reads the project from disk, so unsaved edits would not be in it.`, { modal: true }, SAVE_AND_PLAN);
      if (pick !== SAVE_AND_PLAN) return hookFail("unsaved edits in the project");
      for (const d of docs.filter((d) => d.isDirty && d.uri.path.startsWith(dir.path.replace(/\/+$/, "") + "/"))) await d.save();
    }
    // What the last run said may no longer be so, and a run that cannot read
    // the controller must not leave it standing.
    this.problems.clear();
    this.running = true;
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "nautilus-compare-"));
    try {
      return await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: "nautilus: reading the Logix controller…" }, async () => {
        const upload = path.join(tmp, "controller.L5X");
        this.out.appendLine(`$ naut ${uploadArgs(dir.fsPath, upload).join(" ")}`);
        const up = await withAgentToken(
          tokenDeps(),
          (env) => runNaut(uploadArgs(dir.fsPath, upload), dir.fsPath, UPLOAD_TIMEOUT_MS, env),
          (r) => (r.code === 0 ? undefined : refusedAgent(r.stderr))
        );
        if (up.code !== 0) {
          this.out.appendLine(up.stderr);
          return fail(`nautilus: could not read the controller — ${up.stderr.trim().split("\n").pop() || "naut logix upload failed"}`);
        }
        const cmp = await runNaut(diffArgs(dir.fsPath, upload), dir.fsPath, 120_000);
        if (!diffHasReport(cmp.code)) {
          this.out.appendLine(cmp.stderr);
          return fail(`nautilus: the comparison failed — ${cmp.stderr.trim().split("\n").pop() || "naut logix diff failed"}`);
        }
        const report = parseDiff(cmp.stdout);
        if (typeof report === "string") return fail("nautilus: " + report);
        this.problems.set(
          manifest,
          problems(report).map((p) => {
            const d = new vscode.Diagnostic(new vscode.Range(0, 0, 0, 0), p.message, p.severity === "warning" ? vscode.DiagnosticSeverity.Warning : vscode.DiagnosticSeverity.Information);
            d.source = "nautilus logix compare";
            return d;
          })
        );
        this.out.appendLine(headline(controller, report));
        const doc = await vscode.workspace.openTextDocument({ content: compareDocument(controller, report), language: "plaintext" });
        await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true, viewColumn: vscode.ViewColumn.Beside });
        void notifyInfo("nautilus: " + headline(controller, report));
        return hookOk(report);
      });
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
      this.running = false;
    }
  }

  dispose(): void {
    this.problems.dispose();
    this.out.dispose();
  }
}
