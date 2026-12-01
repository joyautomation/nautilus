// "nautilus: Report a Problem…" (#1600 R3): runs `naut report` with the
// errors this window showed on its stdin and shows what it printed. The
// report is entirely naut report's (what goes in, what is scrubbed, the
// file, the links); the extension only passes it the error lines and its
// own and VS Code's versions, shows its output, and opens the link the
// person picks. It sends nothing. Not in the web build (no naut there).

import * as fs from "node:fs";
import * as path from "node:path";
import * as vscode from "vscode";
import { cliCommand, resolveCliNow, showCliMissing } from "./cli";
import { errorRing, setReportHandler, showErrorNoReport } from "./errorPopup";
import { mailtoLink, noReportCommand, parseReportOutput, reportArgs } from "./problemReportLogic";
import { runWithStdin } from "./problemReportRun";

export function registerProblemReport(context: vscode.ExtensionContext): void {
  // Reports go in the extension's own storage, never the project: a report
  // in the repository is one `git add .` from being committed.
  const reportsDir = path.join(context.globalStorageUri.fsPath, "reports");
  const versions = {
    extensionVersion: String((context.extension.packageJSON as { version?: string }).version ?? ""),
    vscodeVersion: vscode.version,
  };
  const run = () => void reportProblem(reportsDir, versions);
  setReportHandler(run);
  context.subscriptions.push(
    vscode.commands.registerCommand("nautilus.reportProblem", run),
    { dispose: () => setReportHandler(undefined) }
  );
}

let running = false;

async function reportProblem(reportsDir: string, versions: { extensionVersion: string; vscodeVersion: string }): Promise<void> {
  if (running) return;
  running = true;
  let written: { file: string; issueUrl?: string; email?: string } | undefined;
  try {
    const cli = resolveCliNow();
    if (!cli.found) {
      showCliMissing(cli.command);
      return;
    }
    const project = await pickProject();
    if (project === null) return;
    fs.mkdirSync(reportsDir, { recursive: true });
    const args = reportArgs({ project, ...versions });
    const r = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: "nautilus: making a problem report (naut check runs first)…" },
      () => runWithStdin(cli.command, args, errorRing.stdin(), { cwd: reportsDir })
    );
    if (r.missing) {
      showCliMissing(cliCommand());
      return;
    }
    if (noReportCommand(r.stderr)) {
      void showErrorNoReport("nautilus: this naut has no `naut report` command — update naut (nautilus: Install or Update the naut CLI).");
      return;
    }
    const out = parseReportOutput(r.stdout);
    if (r.code !== 0 || !out.file) {
      // naut report prints the preview before it writes the file: without
      // "Wrote …" there is no report to send.
      const why = r.timedOut ? "it took too long and was stopped" : r.stderr.trim().split(/\r?\n/).pop() || `it exited with ${r.code}`;
      void showErrorNoReport(`nautilus: naut report did not write a report: ${why}`);
      return;
    }
    const doc = await vscode.workspace.openTextDocument({ content: r.stdout, language: "markdown" });
    await vscode.window.showTextDocument(doc, { preview: false });
    written = { file: path.resolve(reportsDir, out.file), issueUrl: out.issueUrl, email: out.email };
  } finally {
    running = false;
  }
  // Outside the guard: the toast's promise stays pending until the person
  // dismisses it, and a new report must not wait for that.
  if (written) await offerSend(written.file, written.issueUrl, written.email);
}

/** The project to report on: undefined for none (naut report still
 * reports versions and errors), null when the person cancelled the pick. */
async function pickProject(): Promise<string | undefined | null> {
  const found = await vscode.workspace.findFiles("**/nautilus.yaml", "**/node_modules/**", 200);
  const dirs = [...new Set(found.map((u) => path.dirname(u.fsPath)))].sort();
  if (dirs.length <= 1) return dirs[0];
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? "";
  const pick = await vscode.window.showQuickPick(
    dirs.map((d) => ({ label: path.relative(root, d) || path.basename(d), dir: d })),
    { placeHolder: "Which project is the problem in?" }
  );
  return pick ? pick.dir : null;
}

/** Asks how to send the report, until the person picks a way or closes
 * the toast. Showing the file brings the toast back. */
async function offerSend(file: string, issueUrl: string | undefined, email: string | undefined): Promise<void> {
  const ISSUE = "Open issue (public)";
  const EMAIL = "E-mail (private)";
  const SHOW = "Show the file";
  const buttons = [...(issueUrl ? [ISSUE] : []), ...(email ? [EMAIL] : []), SHOW];
  for (;;) {
    const pick = await vscode.window.showInformationMessage(
      `nautilus: wrote ${path.basename(file)}. Read it (opened beside), then send it: a GitHub issue is public, an e-mail is private. Attach the file either way.`,
      ...buttons
    );
    if (pick === SHOW) {
      await vscode.commands.executeCommand("revealFileInOS", vscode.Uri.file(file));
      continue;
    }
    // A string, not a Uri: VS Code opens a string exactly as given, while a
    // Uri is re-encoded on the way and its query's & and = break.
    if (pick === ISSUE && issueUrl) await vscode.env.openExternal(issueUrl as unknown as vscode.Uri);
    if (pick === EMAIL && email) await vscode.env.openExternal(mailtoLink(email) as unknown as vscode.Uri);
    return;
  }
}
