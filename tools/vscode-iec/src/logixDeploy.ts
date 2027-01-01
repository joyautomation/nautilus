// Deploy to a Logix controller from the editor: Push Online Edit and
// Download Project, the two things `naut logix deploy --online|--download`
// does, as commands and editor-title buttons. Nothing is reimplemented
// here: `naut logix serve --project` (the runtime URL the live values
// already follow) runs the deploy through logixd and streams its progress
// back from POST /api/logix/deploy (logix/facade/program.go). Live values
// keep coming from the same server throughout — an online edit changes no
// tags, so nothing the editor polls goes away.
//
// The pure half (wording, the NDJSON stream, the fallbacks' command lines)
// is logixDeployLogic.ts.

import * as path from "node:path";
import { errorAwareChannel } from "./errorPopup";
import * as vscode from "vscode";
import { runCliInTerminal } from "./cli";
import { tokenDeps } from "./logixToken";
import { redact, refusedAgent, restartServeWithToken, TOKEN_ENV } from "./logixTokenLogic";
import { notifyError, notifyInfo, notifyWarning } from "./testHooks";
import { OnlineEdit } from "./onlineEdit";
import { projectDirFor } from "./projectFiles";
import {
  declaresLogixTarget,
  DeployEvent,
  DeployMode,
  doneSummary,
  downloadConfirmMessage,
  editPlanDocument,
  lostEdit,
  lostEditMessage,
  offerRunAfter,
  PendingEdit,
  PLAN_EDIT_AGAIN,
  SAVE_AND_PLAN,
  unsavedInProject,
  planDocument,
  planNeedsProgramMode,
  PLAN_AGAIN,
  PUT_IN_RUN,
  runAfterMessage,
  SHOW_PLAN,
  typedConfirmError,
  typedConfirmPrompt,
  LogixInfo,
  DOWNLOAD_PROJECT,
  onlineEditConfirmMessage,
  PUSH,
  PUSH_ANYWAY,
  readDeployStream,
  refusalButtons,
  runOnlineEdit,
  PlanHookResult,
  runPlanOnly,
  serveCliArgs,
  SHOW_OUTPUT,
} from "./logixDeployLogic";
import { apiFetch, apiLongFetch } from "./apiFetch";
import { requestRun, runOutcomeMessage, RUN_WAIT_MS } from "./logixRunRequest";

const CONTEXT_KEY = "nautilus.logixTarget";
/** Where a push without an answer yet is kept (workspaceState). */
const PENDING_KEY = "nautilus.logix.pendingEdit";
const IEC_FILE = /\.(st|ld|fbd|sfc)$/i;
const START = "Start naut logix serve";
/** failed()'s answer when serve was restarted with the agent's token: the
 * command runs again from its start. Not a button. */
const WITH_TOKEN = "restarted with the agent token";

function runtimeUrl(): string {
  return vscode.workspace
    .getConfiguration("nautilus")
    .get<string>("runtimeUrl", "http://localhost:8080")
    .replace(/\/+$/, "");
}

function writeHeaders(): Record<string, string> {
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  return headers;
}

/** The file the user is in: a text editor, or a diagram custom editor. */
function activeFileUri(): vscode.Uri | undefined {
  const doc = vscode.window.activeTextEditor?.document;
  if (doc && doc.uri.scheme === "file") return doc.uri;
  const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
  if (input instanceof vscode.TabInputCustom && input.uri.scheme === "file") return input.uri;
  return undefined;
}

type LogixProgram = { programFile: string; programBody: string; pou: string; dir: vscode.Uri };

export class LogixDeploy implements vscode.Disposable {
  private out = errorAwareChannel("nautilus Logix");
  private disposables: vscode.Disposable[] = [];
  private running = false;

  constructor(
    private readonly online: OnlineEdit,
    private readonly state: vscode.Memento
  ) {
    // The editor-title buttons show for a file whose project declares a
    // Logix target (package.json `when: nautilus.logixTarget`).
    const refresh = () => void this.refreshContext();
    const watcher = vscode.workspace.createFileSystemWatcher("**/nautilus.yaml");
    this.disposables.push(
      this.out,
      watcher,
      watcher.onDidChange(refresh),
      watcher.onDidCreate(refresh),
      watcher.onDidDelete(refresh),
      vscode.window.onDidChangeActiveTextEditor(refresh),
      vscode.window.tabGroups.onDidChangeTabs(refresh)
    );
    refresh();
    // A push this window did not see the end of, before it was closed.
    const pending = this.state.get<PendingEdit>(PENDING_KEY);
    if (pending) void this.follow(pending);
  }

  private lastKey: boolean | undefined;
  private async refreshContext(): Promise<void> {
    const uri = activeFileUri();
    // Only an IEC file or the manifest decides; anything else (an output
    // pane, a settings file) leaves the buttons as they were.
    if (!uri || !(IEC_FILE.test(uri.path) || path.posix.basename(uri.path) === "nautilus.yaml")) return;
    const on = await this.projectIsLogix(uri);
    if (on !== this.lastKey) {
      this.lastKey = on;
      void vscode.commands.executeCommand("setContext", CONTEXT_KEY, on);
    }
  }

  private async projectIsLogix(file: vscode.Uri): Promise<boolean> {
    const dir = await projectDirFor(file);
    try {
      const raw = await vscode.workspace.fs.readFile(vscode.Uri.joinPath(dir, "nautilus.yaml"));
      return declaresLogixTarget(new TextDecoder().decode(raw));
    } catch {
      return false;
    }
  }

  /** GET /api/program, answered by `naut logix serve --project` — or why
   * not, with the way out offered. */
  private async logixInfo(dir: vscode.Uri, action: string, pou = ""): Promise<LogixInfo | undefined> {
    const url = runtimeUrl();
    if (this.restarting) {
      void notifyWarning("nautilus: `naut logix serve` is being restarted with the agent token; try again when it has");
      return undefined;
    }
    let res: Awaited<ReturnType<typeof fetch>>;
    try {
      // A recorded project's server answers for the routine of that name; one
      // of a single routine has only the one.
      res = await apiFetch(url + "/api/program" + (pou && "?pou=" + encodeURIComponent(pou)), { signal: AbortSignal.timeout(5000) });
    } catch {
      const pick = await notifyError(
        `nautilus: nothing answers at ${url} — ${action} goes through \`naut logix serve --project\`, which also serves the live values`,
        START
      );
      if (pick === START) this.startServe(dir.fsPath);
      return undefined;
    }
    const body = (await res.json().catch(() => ({}))) as LogixInfo & { error?: string };
    if (res.status === 404 && body.target !== "logix" && /Logix/.test(body.error ?? "")) {
      const pick = await notifyError(
        `nautilus: the \`naut logix serve\` at ${url} was started without --project, so it can serve live values but not deploy. ` +
          "Stop it and start it with --project.",
        START
      );
      if (pick === START) this.startServe(dir.fsPath);
      return undefined;
    }
    if (!res.ok) {
      void notifyError(`nautilus: ${url} answered ${res.status} — ${body.error ?? res.statusText}`);
      return undefined;
    }
    if (body.target !== "logix") {
      void notifyError(
        `nautilus: ${url} is not a Logix target — ${action} needs \`naut logix serve --project\` from a naut newer ` +
          'than 0.17.0 (a nautilus controller takes "nautilus: Download Program to Controller")'
      );
      return undefined;
    }
    return body;
  }

  /** Push the program as an online edit: the routine's rungs replaced and
   * finalized in the running controller, which keeps its mode. */
  async onlineEdit(): Promise<void> {
    const prog = await this.online.programForLogix("push as an online edit");
    if (!prog) return;
    const info = await this.logixInfo(prog.dir, "an online edit", prog.pou);
    if (!info) return;
    let pushed = prog;
    await runOnlineEdit(info, prog.programFile, {
      oneStep: () => this.pushInOneStep(info, prog),
      plan: async () => {
        const saved = await this.savedForPlan(prog.dir);
        if (!saved) return undefined;
        // Composed again after a save: the text pushed is the file's, as saved.
        const again = saved === "saved" ? await this.online.programForLogix("push as an online edit") : prog;
        if (!again) return undefined;
        pushed = again;
        const planned = await this.send("online-plan", info, pushed, {}, "online edit plan");
        if (planned === undefined && this.running) return undefined;
        if (planned?.event === "done" && planned.plan) return planned;
        const next = await this.failed("online-plan", planned, {}, pushed.dir);
        if (next === PLAN_EDIT_AGAIN || next === WITH_TOKEN) await this.onlineEdit();
        return undefined;
      },
      show: async (routine, lines, refused) => {
        for (const l of lines) this.out.appendLine("  " + l);
        const doc = await vscode.workspace.openTextDocument({ content: editPlanDocument(info, routine, lines, refused), language: "plaintext" });
        await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true, viewColumn: vscode.ViewColumn.Beside });
      },
      nothingSent: (routine, refused) => {
        if (refused) void notifyError(`nautilus: nothing sent — ${refused}`);
        else void notifyInfo(`nautilus: nothing to send — ${routine} on ${info.controller || "the controller"} is as the project has it, or stays as it is (see the plan)`);
      },
      // Not a modal: the plan beside it must stay readable. It asks whatever
      // nautilus.confirmControllerWrites says.
      ask: async (c) => vscode.window.showQuickPick([c.no, c.yes], { title: c.title, ignoreFocusOut: true }),
      push: (token, routine) => this.pushPlan(info, pushed, token, routine),
    });
  }

  /** The plan alone, for an online edit or a download: the plan modes
   * only, shown beside the editor. It asks nothing and sends nothing, and
   * keeps no plan token. */
  async plan(arg?: string): Promise<PlanHookResult> {
    const none = (error: string): PlanHookResult => ({ ok: false, error });
    const kind = (arg === "online edit" || arg === "download" ? arg : await vscode.window.showQuickPick(["online edit", "download"], { title: "Plan which? (nothing is sent)", ignoreFocusOut: true })) as "online edit" | "download" | undefined;
    if (!kind) return none("cancelled");
    const prog = await this.online.programForLogix(kind === "download" ? "plan a download" : "plan an online edit");
    if (!prog) return none("no Logix project open");
    const info = await this.logixInfo(prog.dir, kind === "download" ? "a download plan" : "an online edit plan", kind === "download" ? "" : prog.pou);
    if (!info) return none("no Logix project info");
    let planProg: LogixProgram = prog;
    return runPlanOnly(kind, info, prog.programFile, runtimeUrl(), {
      plan: async (mode) => {
        if (mode === "online-plan") {
          const saved = await this.savedForPlan(prog.dir);
          if (!saved) return undefined;
          const again = saved === "saved" ? await this.online.programForLogix("plan an online edit") : prog;
          if (!again) return undefined;
          planProg = again;
        }
        const resetValues = vscode.workspace.getConfiguration("nautilus").get<boolean>("logix.resetValuesOnDownload", false);
        // A plan sends nothing, so it is safe to ask for again.
        for (;;) {
          const planned = await this.send(mode, info, planProg, mode === "plan" ? { resetValues } : {}, mode === "plan" ? "download plan" : "online edit plan");
          if (planned === undefined && this.running) return undefined;
          if (planned?.event === "done" && planned.plan) return planned;
          if ((await this.failed(mode, planned, {}, planProg.dir)) !== WITH_TOKEN) return undefined;
        }
      },
      show: async (content, lines) => {
        for (const l of lines) this.out.appendLine("  " + l);
        const doc = await vscode.workspace.openTextDocument({ content, language: "plaintext" });
        await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true, viewColumn: vscode.ViewColumn.Beside });
      },
      error: (m) => void notifyError(m),
    });
  }

  /** The push of a project of one routine. */
  private async pushInOneStep(info: LogixInfo, prog: LogixProgram): Promise<void> {
    if (vscode.workspace.getConfiguration("nautilus").get<boolean>("confirmControllerWrites", true)) {
      const pick = await notifyWarning(onlineEditConfirmMessage(info, prog.programFile), { modal: true }, PUSH);
      if (pick !== PUSH) return;
    }
    await this.deploy("online", info, prog, { baseHash: info.hash });
  }

  /** Sends the plan the person said yes to: the server sends that or
   * nothing. */
  private async pushPlan(info: LogixInfo, prog: LogixProgram, token: string, routine: string): Promise<void> {
    const pending: PendingEdit = { url: runtimeUrl(), pou: prog.pou, plan: token, routine, controller: info.controller || "the controller" };
    await this.state.update(PENDING_KEY, pending);
    const final = await this.send("online", info, prog, { plan: token }, "online edit");
    if (final === undefined && this.running) return this.state.update(PENDING_KEY, undefined);
    // No answer, or the line broke: the server ends the edit on its own.
    if (final === undefined || (final.event === "error" && final.status === undefined)) return this.follow(pending);
    await this.state.update(PENDING_KEY, undefined);
    if (final.event === "done") {
      for (const w of final.warnings ?? []) this.out.appendLine("  warning: " + w);
      const msg = doneSummary("online", info, final);
      this.out.appendLine("  " + msg);
      void notifyInfo(msg);
      return;
    }
    const next = await this.failed("online", final, {}, prog.dir);
    if (next === PLAN_EDIT_AGAIN) await this.onlineEdit();
    else if (next === WITH_TOKEN) this.runAgain();
  }

  /** The plan reads the project from disk. Offers to save what is not there;
   * undefined when something stays unsaved. */
  private async savedForPlan(dir: vscode.Uri): Promise<"clean" | "saved" | undefined> {
    const docs = vscode.workspace.textDocuments.filter((d) => d.uri.scheme === "file");
    const names = unsavedInProject(dir.path, docs.map((d) => ({ path: d.uri.path, dirty: d.isDirty })));
    if (names.length === 0) return "clean";
    const pick = await notifyWarning(
      `Save ${names.join(", ")}? The push compares the project on disk with the controller, so unsaved edits would not be in it.`,
      { modal: true },
      SAVE_AND_PLAN
    );
    if (pick !== SAVE_AND_PLAN) return undefined;
    for (const n of names) {
      const doc = docs.find((d) => d.uri.path === dir.path.replace(/\/+$/, "") + "/" + n);
      if (doc && !(await doc.save())) {
        void notifyError(`nautilus: ${n} could not be saved, so nothing was planned`);
        return undefined;
      }
    }
    return "saved";
  }

  private disposed = false;
  /** Asks the server how a push ended whose answer did not arrive. The push
   * is kept until somebody knows: a server that does not answer is asked
   * again, also by the next window. */
  private async follow(p: PendingEdit): Promise<void> {
    this.out.appendLine(`  waiting for the server at ${p.url} to say how the online edit of ${p.routine} ended`);
    while (!this.disposed) {
      const kept = this.state.get<PendingEdit>(PENDING_KEY);
      if (kept?.plan !== p.plan) return; // another push since
      let info: LogixInfo | undefined;
      try {
        const res = await apiFetch(p.url + "/api/program?pou=" + encodeURIComponent(p.pou), { signal: AbortSignal.timeout(5000) });
        if (res.ok) info = (await res.json()) as LogixInfo;
      } catch {
        /* not there (yet) */
      }
      const end = info && lostEdit(info, p.plan);
      if (end && end !== "running") {
        await this.state.update(PENDING_KEY, undefined);
        const { ok, message } = lostEditMessage(p, end);
        this.out.appendLine("  " + message);
        void (ok ? notifyInfo(message) : notifyError(message));
        return;
      }
      await new Promise((r) => setTimeout(r, 5000));
    }
  }

  /** Download the project: stops the controller. Always asks first, shows
   * the plan (built and compared, nothing sent), and goes only on the
   * controller's name typed. */
  async download(): Promise<void> {
    const prog = await this.online.programForLogix("download");
    if (!prog) return;
    const info = await this.logixInfo(prog.dir, "a download");
    if (!info) return;
    if (info.planEdits) {
      void notifyError(
        "nautilus: this project records several routines, and naut does not download such a project yet. " +
          "Push one routine as an online edit, or write the project onto an upload with `naut logix write --project . --onto UPLOAD.L5X -o OUT.L5X` and download that from Studio 5000."
      );
      return;
    }
    if (!info.canDownload || !info.canPlan) {
      void notifyError(
        "nautilus: run `naut logix deploy --download` instead. The server at " + runtimeUrl() +
          " does not take downloads from the editor: it has no download, or its `naut logix serve` is older than this extension " +
          "(without the plan and typed confirm). Updating naut brings the editor's download back."
      );
      return;
    }
    const resetValues = vscode.workspace.getConfiguration("nautilus").get<boolean>("logix.resetValuesOnDownload", false);
    const go = await notifyWarning(downloadConfirmMessage(info, prog.programFile, resetValues), { modal: true }, SHOW_PLAN);
    if (go !== SHOW_PLAN) return;

    const planned = await this.send("plan", info, prog, { resetValues }, "download plan");
    if (planned?.event !== "done" || !planned.plan) {
      if ((await this.failed("plan", planned, {}, prog.dir)) === WITH_TOKEN) await this.download();
      return;
    }
    const plan = planned.plan;
    const lines = planned.lines ?? [];
    for (const l of lines) this.out.appendLine("  " + l);
    const doc = await vscode.workspace.openTextDocument({ content: planDocument(prog.programFile, lines), language: "plaintext" });
    await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true, viewColumn: vscode.ViewColumn.Beside });
    if (plan.refused) {
      void notifyError(`nautilus: this download would be refused, so nothing was sent — ${plan.refused}`);
      return;
    }
    const name = planned.confirm || plan.controller || plan.projectController || "";
    const typed = await vscode.window.showInputBox({
      title: `Download ${prog.programFile} to ${name}`,
      prompt: typedConfirmPrompt(name, plan),
      placeHolder: name,
      ignoreFocusOut: true,
      validateInput: (v) => typedConfirmError(v, name),
    });
    if (typed !== name) return;
    await this.deploy("download", info, prog, {
      confirm: typed,
      plan: plan.token,
      programMode: planNeedsProgramMode(plan),
      resetValues,
    });
  }

  /** POST /api/logix/deploy, its progress in a notification and the
   * output channel; the result event, or undefined. */
  private async send(
    mode: DeployMode,
    info: LogixInfo,
    prog: { programFile: string; programBody: string; dir: vscode.Uri },
    extra: Record<string, unknown>,
    what: string
  ): Promise<DeployEvent | undefined> {
    if (this.running) {
      void notifyWarning("nautilus: a Logix deploy is already running — see the nautilus Logix output");
      return undefined;
    }
    this.running = true;
    this.refused = undefined;
    const token = this.serve?.token;
    const name = info.controller || "the Logix controller";
    this.out.appendLine(`── ${new Date().toLocaleTimeString()} ${what}: ${prog.programFile} → ${name}${info.commPath ? " (" + info.commPath + ")" : ""}`);
    try {
      return await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: `nautilus: ${what} → ${name}` },
        async (progress) => {
          const res = await apiFetch(runtimeUrl() + "/api/logix/deploy", {
            method: "POST",
            headers: writeHeaders(),
            body: JSON.stringify({ mode, source: prog.programBody, ...extra }),
          });
          const reader = res.body?.getReader();
          const dec = new TextDecoder();
          const read = async (): Promise<string | undefined> => {
            if (!reader) return undefined;
            const { done, value } = await reader.read();
            return done ? undefined : dec.decode(value, { stream: true });
          };
          // The result ends the notification at once; a download's stream
          // goes on (the online session for the next edit opening), and
          // what it says goes to the output channel only.
          const { result } = await readDeployStream(read, (message, after) => {
            const shown = redact(message, token);
            this.out.appendLine("  " + shown);
            if (!after) progress.report({ message: shown });
          });
          let last = result;
          if (!last && !res.ok) last = { event: "error", status: res.status, error: res.statusText };
          if (last?.event === "error" && last.status === undefined) last.status = res.status;
          if (last?.event === "done") {
            if (last.warnings) last.warnings = last.warnings.map((w) => redact(w, token));
            if (last.lines) last.lines = last.lines.map((l) => redact(l, token));
          }
          if (last?.event === "error") {
            this.refused = refusedAgent(last.error);
            last.error = redact(last.error, token);
            if (last.detail) last.detail = redact(last.detail, token);
          }
          return last;
        }
      );
    } catch (e) {
      return { event: "error", error: String(e) };
    } finally {
      this.running = false;
    }
  }

  private async deploy(
    mode: DeployMode,
    info: LogixInfo,
    prog: { programFile: string; programBody: string; dir: vscode.Uri },
    extra: Record<string, unknown>
  ): Promise<void> {
    const what = mode === "download" ? "download" : "online edit";
    const final = await this.send(mode, info, prog, extra, what);
    if (final === undefined && this.running) return;
    if (final?.event === "done") {
      const msg = doneSummary(mode, info, final);
      this.out.appendLine("  " + msg);
      void notifyInfo(msg);
      if (offerRunAfter(final)) await this.runAfter(info);
      return;
    }
    const pick = await this.failed(mode, final, extra, prog.dir);
    if (pick === WITH_TOKEN) return this.runAgain();
    if (pick === PUSH_ANYWAY) await this.deploy("online", info, prog, {});
    else if (pick === DOWNLOAD_PROJECT) await this.download();
    // The controller is not as the plan said: plan again, from the start.
    else if (pick === PLAN_AGAIN) await this.download();
    else if (pick === PLAN_EDIT_AGAIN) await this.onlineEdit();
  }

  /** Says why a deploy or plan did not go, and answers the button picked. */
  private async failed(mode: DeployMode, final: DeployEvent | undefined, extra: Record<string, unknown>, dir: vscode.Uri): Promise<string | undefined> {
    const what = { download: "download", plan: "download plan", online: "online edit", "online-plan": "online edit plan" }[mode];
    const err = final?.event === "error" ? final : { event: "error" as const, error: "the server closed the stream without a result" };
    this.out.appendLine("  FAILED: " + err.error);
    if (err.detail) this.out.appendLine("  the SDK said: " + err.detail.replace(/\n/g, "\n  "));
    const agent = final?.event === "error" ? this.refused : undefined;
    if (agent && (await this.restartServe(agent, dir.fsPath))) return WITH_TOKEN;
    const buttons = refusalButtons(mode, err, extra.programMode === true);
    // A status is the server's answer; without one the request never got one.
    const verdict = err.status !== undefined ? "refused" : "failed";
    const pick = await notifyError(`nautilus: ${what} ${verdict} — ${err.error}`, ...buttons);
    if (pick === SHOW_OUTPUT) this.out.show(true);
    return pick;
  }

  /** The second confirmation after a verified download that found the
   * controller running: back to Run, only on the person's word. */
  private async runAfter(info: LogixInfo): Promise<void> {
    const pick = await notifyWarning(runAfterMessage(info), { modal: true }, PUT_IN_RUN);
    if (pick !== PUT_IN_RUN) return;
    const url = runtimeUrl();
    const name = info.controller || "the controller";
    const outcome = await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title: `nautilus: putting ${name} in Run (this can take several minutes)`, cancellable: true },
      (_, cancel) => {
        const stop = new AbortController();
        cancel.onCancellationRequested(() => stop.abort());
        return requestRun(url, apiLongFetch, RUN_WAIT_MS, stop.signal);
      }
    );
    const said = runOutcomeMessage(outcome, name);
    const text = redact(said.text, this.serve?.token);
    this.out.appendLine("  " + text.replace(/^nautilus: /, ""));
    void { info: notifyInfo, warn: notifyWarning, error: notifyError }[said.level](text);
  }

  /** A push or download is never resent by itself: what is in front may no
   * longer be what was confirmed. */
  private runAgain(): void {
    void notifyInfo("nautilus: `naut logix serve` was restarted with the agent token. Run the command again.");
  }

  private refused: string | undefined;
  private restarting: Promise<boolean> | undefined;

  /** The `naut logix serve` this window started, while its terminal is open. */
  private serve: { terminal: vscode.Terminal; token: string } | undefined;

  /** Starts `naut logix serve` in a VS Code terminal, which still never
   * leaves the editor. env carries the agent token, when one is needed. */
  private startServe(cwd: string, env?: Record<string, string>): boolean {
    const terminal = runCliInTerminal({ name: "naut logix serve", cwd, args: serveCliArgs(runtimeUrl()), env });
    if (!terminal) return false;
    this.serve = { terminal, token: env?.[TOKEN_ENV] ?? "" };
    return true;
  }

  /** The agent refused what serve holds: starts it again with its token. */
  private restartServe(agent: string, cwd: string): Promise<boolean> {
    return (this.restarting ??= Promise.resolve(
      vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: "nautilus: restarting `naut logix serve` with the agent token (see its terminal)", cancellable: true }, (_, cancel) =>
        this.restartNow(agent, cwd, () => !!cancel?.isCancellationRequested)
      )
    ).finally(() => (this.restarting = undefined)));
  }

  private restartNow(agent: string, cwd: string, cancelled: () => boolean): Promise<boolean> {
    const open = () => (this.serve && vscode.window.terminals.includes(this.serve.terminal) ? this.serve : undefined);
    return restartServeWithToken(
      {
        ...tokenDeps(),
        own: open,
        stop: () => {
          open()?.terminal.dispose();
          this.serve = undefined;
        },
        answers: async () => {
          try {
            await apiFetch(runtimeUrl() + "/api/program", { signal: AbortSignal.timeout(2000) });
            return true;
          } catch {
            return false;
          }
        },
        start: (env) => this.startServe(cwd, env),
        askStopped: async () =>
          (await notifyWarning(
            `nautilus: the Logix agent at ${agent} refused the token \`naut logix serve\` has. It was not started from this window: stop it (Ctrl+C in its terminal), then choose ${START}.`,
            { modal: true },
            START
          )) === START,
        wait: () => new Promise((r) => setTimeout(r, 500)),
        cancelled,
        fail: (m) => void notifyError(m),
      },
      agent
    );
  }

  dispose(): void {
    this.disposed = true;
    for (const d of this.disposables) d.dispose();
  }
}
