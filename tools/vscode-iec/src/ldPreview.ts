// Ladder Diagram preview: renders a .ld file's rungs in the shared diagram
// webview (App switches to ladder mode on the ldModel message). Layout is
// canonical — the drawing is a pure function of the source — and live
// values paint power flow through contacts, branches, and coils. Editable:
// every gesture resolves through `naut ld edit` into a text edit on the
// source, and the ladder re-renders from the result.

import { execFile } from "child_process";
import { dirname } from "node:path";
import * as vscode from "vscode";
import { handleDiagramLiveMessage } from "./diagramSelection";
import { applyDiagramKey, isDiagramKeyMessage, registerPreviewKeys, serialQueue, sourceDocument } from "./diagramKeys";
import { followActiveDoc } from "./previewFollow";
import { cliCommand, cliExecOptions, cliMissingMessage, isMissing } from "./cli";
import { graphArgs, isL5X } from "./l5xRouting";
import { LiveValues } from "./liveValues";
import { OmronWatch, omronSourceKey } from "./omronWatch";
import {
  addSyncTarget,
  attachLiveValues,
  buildWebviewHtml,
  docTitle,
  fetchControllerProgram,
  gitShowHead,
  postDiagnostics,
  webviewOptions,
} from "./fbdPreview";
import { pickRevisions } from "./revisionPick";
import { findReferencesFromDiagram, isXrefMessage, onProjectTagsChange, postDescriptions } from "./diagramXref";

/** An L5X is a Rockwell export, not nautilus source — but `naut logix
 * graph` renders it into the SAME ladder model `naut ld graph` emits,
 * so every consumer downstream (preview, custom editor, revision diff,
 * live values) works on Allen-Bradley rungs without knowing it. The only
 * thing that differs is which CLI verb produces the model, and whether the
 * result is editable — it is not: you do not hand-edit a vendor export. */
export function ldGraph(source: string | Uint8Array, at?: string): Promise<{ model?: unknown; error?: string }> {
  const cli = cliCommand();
  const omron = isOmronCXT(at);
  const args = omron ? ["omron", "graph", "-"] : graphArgs(at);
  return new Promise((resolve) => {
    const child = execFile(cli, args, cliExecOptions(), (err, stdout, stderr) => {
      try {
        const parsed = JSON.parse(stdout) as { error?: string };
        if (parsed.error) return resolve({ error: parsed.error });
        return resolve({ model: parsed });
      } catch {
        // fall through
      }
      if (isMissing(err)) return resolve({ error: cliMissingMessage(cli) });
      if (omron && stderr.trim()) return resolve({ error: stderr.trim() });
      resolve({ error: err ? String(err) : "naut ld graph: empty output" });
    });
    // A CLI without this command may close stdin before consuming the source.
    child.stdin?.on("error", () => {});
    child.stdin?.end(source);
  });
}

function isOmronCXT(at?: string): boolean {
  return !!at && /\.cxt$/i.test(at);
}

type LdTextEdit = { line: number; col: number; endLine: number; endCol: number; newText: string };

// Every gesture and op lands here ("Output → nautilus ladder") — when an
// edit seems to do nothing, this channel says whether the webview fired,
// what op was posted, and how Go answered.
let ldLog: vscode.OutputChannel | undefined;
function logLd(msg: string): void {
  ldLog ??= vscode.window.createOutputChannel("nautilus ladder");
  ldLog.appendLine(`[${new Date().toISOString()}] ${msg}`);
}

/** Run `naut ld edit`: resolve op against source, get rung-level edits. */
function ldEdit(source: string, op: unknown, at?: string): Promise<{ edits?: LdTextEdit[]; error?: string }> {
  const cli = cliCommand();
  return new Promise((resolve) => {
    const child = execFile(cli, ["ld", "edit"], cliExecOptions(), (err, stdout) => {
      try {
        const parsed = JSON.parse(stdout) as { edits?: LdTextEdit[]; error?: string };
        if (parsed.error) return resolve({ error: parsed.error });
        return resolve({ edits: parsed.edits ?? [] });
      } catch {
        // fall through
      }
      if (isMissing(err)) return resolve({ error: cliMissingMessage(cli) });
      resolve({ error: err ? String(err) : "naut ld edit: empty output" });
    });
    child.stdin?.end(JSON.stringify({ source, op, file: at }));
  });
}

/** Ladder ops apply strictly in order (same rule as the FBD queue): each
 * must read the text AFTER the previous edit landed. */
let ldEditQueue: Promise<void> = Promise.resolve();

function isL5XDoc(doc: vscode.TextDocument): boolean {
  return isL5X(doc.uri.path);
}

function handleLdMessage(doc: vscode.TextDocument, msg: { type?: string; op?: unknown }): void {
  if (msg?.type === "toggleLive") {
    void vscode.commands.executeCommand("nautilus.liveValues.toggle");
    return;
  }
  if (msg?.type === "ldTrace") {
    logLd("webview: " + String((msg as { msg?: unknown }).msg ?? ""));
    return;
  }
  if (msg?.type === "diffLive") {
    void vscode.commands.executeCommand("nautilus.ld.diffController");
    return;
  }
  if (isXrefMessage(msg)) return void findReferencesFromDiagram(doc, msg);
  if (msg?.type !== "ldEdit" || !msg.op) return;
  // An L5X is a vendor export rendered read-only. `naut ld edit` writes
  // nautilus rung text, so letting a gesture through here would rewrite XML
  // as something else entirely. Refuse, and say why.
  if (isL5XDoc(doc)) {
    void vscode.window.showInformationMessage(
      "nautilus: an L5X export is read-only here — it renders as ladder, but edits belong in Logix Designer or in the nautilus source it was generated from."
    );
    return;
  }
  ldEditQueue = ldEditQueue
    .then(async () => {
      logLd("op: " + JSON.stringify(msg.op));
      const res = await ldEdit(doc.getText(), msg.op, docPath(doc));
      if (res.error) {
        logLd("  -> refused: " + res.error);
        void vscode.window.showWarningMessage("nautilus: " + res.error);
        return;
      }
      if (!res.edits || res.edits.length === 0) {
        logLd("  -> no edits");
        return;
      }
      const edit = new vscode.WorkspaceEdit();
      for (const e of res.edits) {
        edit.replace(
          doc.uri,
          new vscode.Range(e.line - 1, e.col - 1, e.endLine - 1, e.endCol - 1),
          e.newText
        );
      }
      const ok = await vscode.workspace.applyEdit(edit);
      logLd(`  -> ${res.edits.length} edit(s), applied=${ok}`);
    })
    .catch((err) => logLd("  -> exception: " + String(err)));
}

function editableOmronSource(doc: vscode.TextDocument, saved: Uint8Array): boolean {
  if (doc.uri.scheme !== "file" || doc.getText().includes("\uFFFD")) return false;
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(saved);
    return doc.isDirty || text.replace(/\r\n/g, "\n") === doc.getText().replace(/\r\n/g, "\n");
  } catch {
    return false;
  }
}

type OmronRungMessage = { path: string; op: unknown; version: number };

async function editOmronRung(doc: vscode.TextDocument, msg: OmronRungMessage): Promise<void> {
  if (typeof msg.path !== "string" || !msg.op || typeof msg.op !== "object" || msg.version !== doc.version) {
    throw new Error("The CXT changed. Wait for the diagram to refresh and try again.");
  }
  const saved = await vscode.workspace.fs.readFile(doc.uri);
  if (!editableOmronSource(doc, saved)) throw new Error("Ladder editing requires an editable UTF-8 CXT file.");
  const cli = cliCommand();
  const source = doc.getText();
  const edit = await new Promise<LdTextEdit>((resolve, reject) => {
    const child = execFile(cli, ["omron", "edit-ladder"], cliExecOptions(), (err, stdout, stderr) => {
      if (err) {
        reject(new Error(isMissing(err) ? cliMissingMessage(cli) : stderr.trim() || err.message));
        return;
      }
      try {
        resolve(JSON.parse(stdout) as LdTextEdit);
      } catch (error) {
        reject(error);
      }
    });
    child.stdin?.on("error", () => {});
    const op = msg.op as { type?: string; fb?: unknown };
    const fb = op.type === "insertFBCall" || op.type === "rebindFBCall"
      ? { fb: op.fb, projectDir: dirname(doc.uri.fsPath) }
      : {};
    child.stdin?.end(JSON.stringify({ source, path: msg.path, op: msg.op, ...fb }));
  });
  if (doc.isClosed || doc.version !== msg.version) {
    throw new Error("The CXT changed. Wait for the diagram to refresh and try again.");
  }
  if (edit.line === 0) return;
  const workspaceEdit = new vscode.WorkspaceEdit();
  workspaceEdit.replace(doc.uri, new vscode.Range(edit.line - 1, 0, edit.endLine - 1, 0), edit.newText);
  if (!await vscode.workspace.applyEdit(workspaceEdit)) throw new Error("VS Code could not edit this CXT file.");
}

const DEBOUNCE_MS = 250;

/** The on-disk path a document belongs to, for library resolution;
 * undefined for untitled/virtual documents, which have no project. */
function docPath(doc: vscode.TextDocument): string | undefined {
  return doc.uri.scheme === "file" ? doc.uri.fsPath : undefined;
}

/** The FUNCTION_BLOCKs a ladder webview draws (it posts them as its model
 * changes): their instances are found and monitored so each body's live
 * values read from one. True when the message was this. */
function watchLdFbTypes(live: LiveValues | undefined, panel: vscode.WebviewPanel, uri: vscode.Uri, msg: unknown): boolean {
  const m = msg as { type?: unknown; types?: unknown } | undefined;
  if (m?.type !== "ldFbTypes") return false;
  const types = Array.isArray(m.types) ? m.types.filter((t): t is string => typeof t === "string") : [];
  live?.watchFbTypes(panel, uri, types);
  return true;
}

/** Post the ladder model (or the parse error) into a webview. */
async function postLdModel(webview: vscode.Webview, doc: vscode.TextDocument, watch?: OmronWatch): Promise<void> {
  const omron = isOmronCXT(doc.uri.path);
  const version = doc.version;
  let res: Awaited<ReturnType<typeof ldGraph>>;
  let canEditOmron = false;
  let sourceKey: string | undefined;
  try {
    // Read saved CXT bytes so the CLI can decode legacy files itself.
    const saved = omron ? await vscode.workspace.fs.readFile(doc.uri) : undefined;
    canEditOmron = saved !== undefined && editableOmronSource(doc, saved);
    const source = saved !== undefined && (!doc.isDirty || !canEditOmron) ? saved : doc.getText();
    res = await ldGraph(source, omron ? doc.uri.path : docPath(doc));
    if (omron) sourceKey = omronSourceKey(doc.uri, source);
  } catch (error) {
    res = { error: String(error) };
  }
  if (omron && doc.version !== version) return;
  if (res.error) {
    void webview.postMessage({ type: "error", message: res.error, title: docTitle(doc), lang: "ld" });
  } else {
    void webview.postMessage({
      type: "ldModel",
      model: res.model,
      title: docTitle(doc),
      readOnly: isL5XDoc(doc) || (omron && (!canEditOmron || !(res.model as { cxt?: unknown })?.cxt)),
      version,
      readOnlyLabel: omron ? "Omron CXT" : undefined,
    });
    if (omron) {
      watch?.bind(res.model, sourceKey);
      return;
    }
    postDiagnostics(webview, doc);
    void postDescriptions(webview, doc);
  }
}

/** "Open With → Ladder Diagram": the ladder as a real editor over the .ld
 * document, exactly like the FBD custom editor (text remains the default).
 * The view is a faithful projection: edit the text — including through the
 * text editor side by side — and the ladder follows. */
export class LdEditorProvider implements vscode.CustomTextEditorProvider {
  static readonly viewType = "nautilus.ldDiagram";
  /** The same provider serves Rockwell L5X exports: `naut logix graph`
   * renders them into the identical ladder model, so the editor, the live
   * overlay and the revision diff need no idea which one they are looking
   * at. Only editing differs, and that is refused for an L5X. */
  static readonly l5xViewType = "nautilus.l5xDiagram";
  static readonly omronViewType = "nautilus.omronLadder";

  constructor(
    private readonly context: vscode.ExtensionContext,
    private readonly live?: LiveValues
  ) {}

  register(viewType: string = LdEditorProvider.viewType): vscode.Disposable {
    return vscode.window.registerCustomEditorProvider(viewType, this, {
      webviewOptions: { retainContextWhenHidden: true },
      supportsMultipleEditorsPerDocument: true,
    });
  }

  async resolveCustomTextEditor(
    document: vscode.TextDocument,
    panel: vscode.WebviewPanel
  ): Promise<void> {
    panel.webview.options = webviewOptions(this.context.extensionUri);
    panel.webview.html = buildWebviewHtml(panel.webview, this.context.extensionUri);
    const omron = isOmronCXT(document.uri.path);
    const watch = omron ? new OmronWatch(panel.webview, this.live) : undefined;

    let debounce: NodeJS.Timeout | undefined;
    const changeSub = vscode.workspace.onDidChangeTextDocument((e) => {
      if (e.document.uri.toString() !== document.uri.toString()) return;
      watch?.reset();
      if (debounce) clearTimeout(debounce);
      debounce = setTimeout(() => void postLdModel(panel.webview, document, watch), DEBOUNCE_MS);
    });
    const editInOrder = serialQueue();
    const messageSub = panel.webview.onDidReceiveMessage((msg: { type?: string; op?: unknown } & Partial<OmronRungMessage>) => {
      if (watch) {
        if (msg?.type === "toggleOmronWatch") void watch.toggle();
        if (msg?.type === "omronOpenSource") {
          void vscode.window.showTextDocument(document, { viewColumn: vscode.ViewColumn.Beside });
        }
        if (msg?.type === "omronEditRung" || msg?.type === "omronSaveSource") void editInOrder(async () => {
          try {
            if (msg.type === "omronEditRung") await editOmronRung(document, msg as OmronRungMessage);
            else if (document.isDirty && !await document.save()) throw new Error("VS Code could not save this CXT file.");
          } catch (error) {
            void vscode.window.showWarningMessage(error instanceof Error ? error.message : String(error));
          }
        });
        return;
      }
      if (handleDiagramLiveMessage(panel, msg, (command, tag) => void vscode.commands.executeCommand(command, tag))) return;
      if (watchLdFbTypes(this.live, panel, document.uri, msg)) return;
      handleLdMessage(document, msg);
    });
    const diagSub = vscode.languages.onDidChangeDiagnostics((e) => {
      if (e.uris.some((u) => u.toString() === document.uri.toString())) {
        postDiagnostics(panel.webview, document);
      }
    });
    const syncSub = omron ? undefined : addSyncTarget(panel.webview, () => document.uri);
    // The model carries the project's tags: a manifest or tag-file save
    // re-posts it, or an offer to declare a now-declared tag stays up.
    const tagsSub = omron ? undefined : onProjectTagsChange(() => void postLdModel(panel.webview, document));
    panel.onDidDispose(() => {
      this.live?.unwatchFbTypes(panel);
      if (debounce) clearTimeout(debounce);
      watch?.dispose();
      tagsSub?.dispose();
      changeSub.dispose();
      messageSub.dispose();
      diagSub.dispose();
      syncSub?.dispose();
    });
    if (!omron) attachLiveValues(this.live, panel);

    await postLdModel(panel.webview, document, watch);
  }
}

export class LdPreview implements vscode.Disposable {
  private panel?: vscode.WebviewPanel;
  private docUri?: vscode.Uri;
  private debounce?: NodeJS.Timeout;
  /** Set while diffing: the frozen base source + title. Edits RE-DIFF
   * against it (the overlay tracks your changes live); the toolbar's
   * "exit diff" or reopening the preview leaves diff mode. `headSrc` is
   * set when the newer side is a git revision too — then both sides are
   * frozen and edits leave the overlay alone. */
  private diffBase?: { src: string; title: string; headSrc?: string };
  private disposables: vscode.Disposable[] = [];

  constructor(
    private readonly context: vscode.ExtensionContext,
    private readonly live?: LiveValues
  ) {
    this.disposables.push(
      vscode.workspace.onDidChangeTextDocument((e) => {
        if (this.panel && e.document.uri.toString() === this.docUri?.toString()) {
          this.scheduleUpdate(e.document);
        }
      }),
      vscode.window.onDidChangeActiveTextEditor((ed) => {
        // Follow the active .ld file, like the markdown preview.
        if (this.panel && ed && ed.document.languageId === "iec-ld") {
          // Diff state belongs to one document: kept when you click into
          // the same file's text, dropped when the preview moves to another.
          const next = followActiveDoc(
            { docUri: this.docUri?.toString(), diffBase: this.diffBase },
            ed.document.uri.toString()
          );
          this.docUri = ed.document.uri;
          this.diffBase = next.diffBase;
          this.scheduleUpdate(ed.document);
        }
      }),
      vscode.languages.onDidChangeDiagnostics((e) => {
        if (!this.panel || !this.docUri) return;
        if (!e.uris.some((u) => u.toString() === this.docUri?.toString())) return;
        void sourceDocument(this.docUri).then((doc) => {
          if (doc && this.panel) postDiagnostics(this.panel.webview, doc);
        });
      })
    );
  }

  /** The .ld document the user is "in": active editor, active diagram tab,
   * the tracked one, or any open .ld as a last resort. */
  private async activeLdDoc(): Promise<vscode.TextDocument | undefined> {
    const ed = vscode.window.activeTextEditor?.document;
    if (ed && (ed.languageId === "iec-ld" || isL5XDoc(ed))) return ed;
    const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
    if (
      input instanceof vscode.TabInputCustom &&
      (input.uri.path.toLowerCase().endsWith(".ld") || isL5X(input.uri.path))
    ) {
      const custom = vscode.workspace.textDocuments.find(
        (d) => d.uri.toString() === (input as vscode.TabInputCustom).uri.toString()
      );
      if (custom) return custom;
    }
    const tracked = await sourceDocument(this.docUri);
    if (tracked) return tracked;
    return vscode.workspace.textDocuments.find((d) => d.languageId === "iec-ld" || isL5XDoc(d));
  }

  /** Visual diff: the working tree (current buffer) vs git HEAD. */
  async diff(): Promise<void> {
    const doc = await this.activeLdDoc();
    if (!doc) {
      void vscode.window.showErrorMessage("nautilus: open a .ld or .L5X file first");
      return;
    }
    if (doc.uri.scheme !== "file") {
      void vscode.window.showErrorMessage("nautilus: ladder diff needs a file on disk");
      return;
    }
    const baseSrc = await gitShowHead(doc.uri.fsPath);
    if (baseSrc === undefined) {
      void vscode.window.showErrorMessage(
        `nautilus: ${doc.uri.path.split("/").pop()} has no committed version (not in git HEAD)`
      );
      return;
    }
    await this.showDiff(doc, baseSrc, `${docTitle(doc)} — HEAD ↔ working tree`);
  }

  /** Visual diff: the working tree vs what the controller is running — the
   * controller serves each task's ORIGINAL source, so .ld diffs as rungs. */
  async diffController(): Promise<void> {
    const doc = await this.activeLdDoc();
    if (!doc) {
      void vscode.window.showErrorMessage("nautilus: open a .ld or .L5X file first");
      return;
    }
    if (isL5XDoc(doc)) {
      void vscode.window.showErrorMessage(
        "nautilus: an L5X is a Logix export — diff it against a git revision, or use `naut logix drift` to compare it with what the controller is actually running."
      );
      return;
    }
    const info = await fetchControllerProgram(doc.getText());
    if (!info) return;
    if (info.language !== "ld") {
      void vscode.window.showErrorMessage(
        `nautilus: the controller runs this program as ${info.language ?? "st"} — use "Diff Program with Controller" for the text diff`
      );
      return;
    }
    await this.showDiff(
      doc,
      info.source,
      `${docTitle(doc)} — controller ${info.hash}${info.dirty ? " · online edit" : ""} ↔ workspace`
    );
  }

  /** Visual diff between any two revisions of the file in git — or one
   * revision and the working tree. Every commit that touched the file is
   * offered, newest first; with two commits chosen both sides are frozen. */
  async diffRevisions(): Promise<void> {
    const doc = await this.activeLdDoc();
    if (!doc) {
      void vscode.window.showErrorMessage("nautilus: open a .ld or .L5X file first");
      return;
    }
    if (doc.uri.scheme !== "file") {
      void vscode.window.showErrorMessage("nautilus: ladder diff needs a file on disk");
      return;
    }
    const pair = await pickRevisions(doc.uri.fsPath);
    if (!pair) return;
    await this.showDiff(
      doc,
      pair.base.src,
      `${docTitle(doc)} — ${pair.base.label} ↔ ${pair.head?.label ?? "working tree"}`,
      pair.head?.src
    );
  }

  /** Enter diff mode: freeze the base (and the head, when given) and post
   * the first overlay. */
  private async showDiff(
    doc: vscode.TextDocument,
    baseSrc: string,
    title: string,
    headSrc?: string
  ): Promise<void> {
    this.docUri = doc.uri;
    this.ensurePanel();
    this.diffBase = { src: baseSrc, title, headSrc };
    await this.postDiff(doc);
  }

  /** Graph the frozen base + the CURRENT text and post the overlay. */
  private async postDiff(doc: vscode.TextDocument): Promise<void> {
    if (!this.panel || !this.diffBase) return;
    const at = docPath(doc);
    const headSrc = this.diffBase.headSrc ?? doc.getText();
    const [base, head] = await Promise.all([ldGraph(this.diffBase.src, at), ldGraph(headSrc, at)]);
    if (base.error || head.error) {
      // Mid-edit the head may not parse for a moment — stay in diff mode,
      // surface the message, and the next edit re-diffs.
      void this.panel.webview.postMessage({
        type: "error",
        message: head.error ?? base.error,
        title: docTitle(doc),
        lang: "ld",
      });
      return;
    }
    this.panel.title = "Ladder: diff";
    void this.panel.webview.postMessage({
      type: "ldDiff",
      base: base.model,
      head: head.model,
      title: this.diffBase.title,
    });
  }

  /** Open (or reveal) the ladder preview for the active .ld editor. */
  async preview(): Promise<void> {
    const doc = await this.activeLdDoc();
    if (!doc) {
      void vscode.window.showErrorMessage("nautilus: open a .ld or .L5X file to preview its ladder");
      return;
    }
    this.docUri = doc.uri;
    this.diffBase = undefined;
    this.ensurePanel();
    await this.update(doc);
  }

  private ensurePanel(): void {
    if (!this.panel) {
      this.panel = vscode.window.createWebviewPanel(
        "nautilus.ldPreview",
        "Ladder",
        vscode.ViewColumn.Beside,
        // Like FBD's: selection, clipboard and scroll survive a tab switch.
        { ...webviewOptions(this.context.extensionUri), retainContextWhenHidden: true }
      );
      this.panel.webview.html = buildWebviewHtml(this.panel.webview, this.context.extensionUri, {
        forwardKeys: true,
      });
      // The source resolves through sourceDocument (open in an editor or
      // not — a closed text tab must not strand the preview's gestures),
      // one message at a time so an edit never overtakes the one before it.
      const inOrder = serialQueue();
      const onMessage = (msg: { type?: string; op?: unknown }) => void inOrder(async () => {
        if (this.panel && handleDiagramLiveMessage(this.panel, msg, (command, tag) => void vscode.commands.executeCommand(command, tag))) return;
        if (this.panel && this.docUri && watchLdFbTypes(this.live, this.panel, this.docUri, msg)) return;
        const doc = await sourceDocument(this.docUri);
        if (isDiagramKeyMessage(msg)) {
          if (doc && this.panel) {
            await applyDiagramKey(msg.action, doc, this.panel, { diffing: this.diffBase !== undefined, readOnly: isL5XDoc(doc) });
          }
          return;
        }
        if (msg?.type === "exitDiff") {
          this.diffBase = undefined;
          if (doc) void this.update(doc);
          return;
        }
        if (doc) handleLdMessage(doc, msg);
        else if (msg?.type === "toggleLive") void vscode.commands.executeCommand("nautilus.liveValues.toggle");
      });
      this.panel.webview.onDidReceiveMessage(onMessage);
      // The same keys when they reach the workbench instead (diagramKeys.ts).
      registerPreviewKeys(this.panel, (action) => onMessage({ type: "diagramKey", action } as { type?: string }));
      attachLiveValues(this.live, this.panel);
      const sync = addSyncTarget(this.panel.webview, () => this.docUri);
      const panel = this.panel;
      this.panel.onDidDispose(() => {
        this.live?.unwatchFbTypes(panel);
        sync.dispose();
        this.panel = undefined;
        this.diffBase = undefined;
      });
    } else {
      this.panel.reveal(undefined, true);
    }
  }

  private scheduleUpdate(doc: vscode.TextDocument): void {
    if (this.debounce) clearTimeout(this.debounce);
    this.debounce = setTimeout(() => void this.update(doc), 250);
  }

  private async update(doc: vscode.TextDocument): Promise<void> {
    if (!this.panel) return;
    // A text change while diffing keeps the diff LIVE: re-overlay the
    // current text onto the frozen base. Two frozen revisions don't move.
    if (this.diffBase) {
      if (this.diffBase.headSrc === undefined) await this.postDiff(doc);
      return;
    }
    this.panel.title = "Ladder: " + docTitle(doc);
    await postLdModel(this.panel.webview, doc);
  }

  dispose(): void {
    if (this.debounce) clearTimeout(this.debounce);
    this.panel?.dispose();
    for (const d of this.disposables) d.dispose();
  }
}
