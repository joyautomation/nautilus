// The Logix view: a Controller Organizer tree for the L5X in front of you,
// and each routine opened in its own read-only panel with the live-value
// overlay, the way Studio 5000 opens a routine in a tab.
//
// Everything reads the export through a LogixSource — the bytes plus when
// they were taken. Today that is the open L5X document; when the editor
// can upload what the controller is running, an upload is just another
// source, and nothing downstream changes. The decisions (CLI arguments,
// tree shape, what can be drawn) live in logixViewLogic.ts, untested
// code stays thin here.

import { execFile } from "child_process";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions, cliMissingMessage, isMissing } from "./cli";
import { readOnlyDiagramMessage } from "./diagramSelection";
import { showError } from "./errorPopup";
import { attachLiveValues, buildWebviewHtml, webviewOptions } from "./fbdPreview";
import { isL5X } from "./l5xRouting";
import { LiveValues } from "./liveValues";
import { setLogixDocScope } from "./logixDocs";
import {
  InstanceChoice,
  Outline,
  OutlineRoutine,
  aoiOf,
  inInstance,
  instanceChoices,
  resolveInstance,
  TreeNode,
  buildTree,
  drawable,
  graphFailure,
  modelMessage,
  notDrawnMessage,
  outlineArgs,
  routineArgs,
  routinePicks,
  routineTitle,
  viewOf,
} from "./logixViewLogic";

/** Where the view's L5X comes from: a file now, an upload later. */
export interface LogixSource {
  /** Stable identity: panels and the tree key on it. */
  readonly key: string;
  /** For titles: the file name, or the controller an upload came from. */
  readonly label: string;
  /** The export, and when it was taken (undefined: as of now). */
  read(): Promise<{ l5x: string; at?: Date }>;
  /** Fires when the export changes (an edit, a new upload). */
  readonly onDidChange: vscode.Event<void>;
  /** Show a routine's source at a line, for what cannot be drawn yet.
   * Undefined when the source has no text to show (an upload). */
  reveal?(line: number): Promise<void>;
}

/** An L5X document open in the editor. */
class DocumentSource implements LogixSource {
  private readonly changed = new vscode.EventEmitter<void>();
  readonly onDidChange = this.changed.event;
  private readonly sub: vscode.Disposable;

  constructor(private readonly doc: vscode.TextDocument) {
    this.sub = vscode.workspace.onDidChangeTextDocument((e) => {
      if (e.document.uri.toString() === doc.uri.toString()) this.changed.fire();
    });
  }
  get key(): string {
    return this.doc.uri.toString();
  }
  get label(): string {
    return this.doc.uri.path.split("/").pop() ?? "L5X";
  }
  async read(): Promise<{ l5x: string }> {
    return { l5x: this.doc.getText() };
  }
  async reveal(line: number): Promise<void> {
    // Opened as text explicitly: the L5X's default editor is the ladder.
    const pos = new vscode.Position(Math.max(0, line - 1), 0);
    await vscode.window.showTextDocument(this.doc, { selection: new vscode.Range(pos, pos), preview: false });
  }
  dispose(): void {
    this.sub.dispose();
    this.changed.dispose();
  }
}

/** Run `naut <args>` with the export on stdin; parse its JSON answer. */
function runGraph(args: string[], l5x: string): Promise<{ value?: unknown; error?: string }> {
  const cli = cliCommand();
  return new Promise((resolve) => {
    const child = execFile(cli, args, cliExecOptions({ maxBuffer: 64 * 1024 * 1024 }), (err, stdout, stderr) => {
      try {
        const parsed = JSON.parse(stdout) as { error?: string };
        if (parsed && typeof parsed === "object" && typeof parsed.error === "string") return resolve({ error: parsed.error });
        return resolve({ value: parsed });
      } catch {
        // fall through
      }
      if (isMissing(err)) return resolve({ error: cliMissingMessage(cli) });
      resolve({ error: graphFailure(String(stderr ?? ""), err ? String(err) : `naut ${args.join(" ")}: empty output`) });
    });
    child.stdin?.end(l5x);
  });
}

type Item = TreeNode & { source: LogixSource };

/** What opening a routine did: drew this many rungs, revealed a panel
 * already open, or why it drew nothing. */
export type OpenResult = { rungs?: number; elements?: number; lines?: number; revealed?: boolean; error?: string; instance?: string };

/** The scheme of a Logix ST routine's read-only document. */
const ST_SCHEME = "nautilus-logix";

/** The tree, for whichever L5X is in front of you. */
class OutlineTree implements vscode.TreeDataProvider<Item> {
  private readonly changed = new vscode.EventEmitter<Item | undefined>();
  readonly onDidChangeTreeData = this.changed.event;
  source?: LogixSource;
  outline?: Outline;
  error?: string;

  private gen = 0;
  private debounce?: NodeJS.Timeout;

  /** Outline `source` (none: empty the tree). The previous outline stays
   * up until the new one arrives, so a reload never flashes an empty
   * tree; a newer load wins over a slower older one. */
  async load(source: LogixSource | undefined): Promise<void> {
    if (this.debounce) clearTimeout(this.debounce);
    const gen = ++this.gen;
    if (source !== this.source) {
      this.outline = undefined;
      this.error = undefined;
    }
    this.source = source;
    let outline: Outline | undefined;
    let error: string | undefined;
    if (source) {
      const { l5x } = await source.read();
      const res = await runGraph(outlineArgs(), l5x);
      if (gen !== this.gen) return;
      if (res.error) error = res.error;
      else outline = res.value as Outline;
    }
    this.outline = outline;
    this.error = error;
    void vscode.commands.executeCommand("setContext", "nautilus.logixOutline.active", !!source);
    this.changed.fire(undefined);
  }

  /** A reload after an edit: once typing pauses, not per keystroke. */
  reloadSoon(): void {
    if (this.debounce) clearTimeout(this.debounce);
    const source = this.source;
    this.debounce = setTimeout(() => void this.load(source), 250);
  }

  getChildren(el?: Item): Item[] {
    const source = this.source;
    if (!source) return [];
    if (!el) {
      if (this.error) {
        return [{ kind: "folder", label: this.error, children: [], source }];
      }
      return this.outline ? buildTree(this.outline).map((n) => ({ ...n, source })) : [];
    }
    return el.kind === "routine" ? [] : el.children.map((n) => ({ ...n, source }));
  }

  getTreeItem(el: Item): vscode.TreeItem {
    if (el.kind === "routine") {
      const item = new vscode.TreeItem(el.label, vscode.TreeItemCollapsibleState.None);
      item.description = el.description;
      item.iconPath = new vscode.ThemeIcon(el.main ? "star-full" : drawable(el.routine.type) ? "symbol-event" : "circle-slash");
      item.tooltip = `${routineTitle(el.routine)} (${el.routine.type}) — line ${el.routine.line}`;
      item.command = { command: "nautilus.logix.openRoutine", title: "Open", arguments: [el.routine, el.source] };
      return item;
    }
    const open = el.kind === "folder" || el.kind === "task" ? vscode.TreeItemCollapsibleState.Expanded : vscode.TreeItemCollapsibleState.Collapsed;
    const item = new vscode.TreeItem(el.label, el.children.length ? open : vscode.TreeItemCollapsibleState.None);
    if (el.kind !== "folder") item.description = el.description;
    item.iconPath = new vscode.ThemeIcon(
      el.kind === "task" ? "watch" : el.kind === "program" ? "folder" : el.kind === "aoi" ? "symbol-class" : this.error ? "error" : "list-tree"
    );
    return item;
  }
}

/** One read-only diagram panel per routine (ladder or FBD, by its
 * language), re-rendered when the source
 * changes, with the live overlay. A panel outlives its source: reopening
 * the same L5X re-points it at the new one. */
class RoutinePanels implements vscode.Disposable {
  private readonly panels = new Map<
    string,
    {
      panel: vscode.WebviewPanel;
      point: (s: LogixSource) => Promise<OpenResult>;
      aoi?: string;
      sourceKey: () => string;
      source: () => LogixSource;
      post: () => Promise<OpenResult>;
    }
  >();
  /** The instance each AOI's routines read, by source key + "#" + AOI
   * (lowercased): shared by all of that AOI's open routines, as an IDE's
   * instance context is. */
  private readonly chosen = new Map<string, InstanceChoice>();
  /** The AOI routine (panel or ST editor) in front of you, for "Pick AOI
   * Instance…": by its key. */
  private activeAoi?: { aoi: string; key: string; source: () => LogixSource };
  /** ST routines open as read-only documents (scheme nautilus-logix), by
   * the same key as panels. */
  private readonly stDocs = new Map<
    string,
    {
      uri: vscode.Uri;
      aoi?: string;
      sourceKey: () => string;
      source: () => LogixSource;
      post: () => Promise<OpenResult>;
      dispose: () => void; // its source subscription and pending refresh
    }
  >();
  private readonly stText = new Map<string, string>(); // uri → text
  private readonly stChanged = new vscode.EventEmitter<vscode.Uri>();
  /** ST documents whose language is being set: VS Code closes and
   * reopens them, and that close is not the user's. */
  private readonly reopening = new Set<string>();
  private readonly subs: vscode.Disposable[] = [];

  constructor(
    private readonly context: vscode.ExtensionContext,
    private readonly outlineOf: (s: LogixSource) => Outline | undefined,
    private readonly live?: LiveValues
  ) {
    const changed = this.stChanged;
    const text = this.stText;
    this.subs.push(
      changed,
      // Read-only by construction: a content provider's documents take no
      // edits, so a Logix ST routine is viewed, never changed, here.
      vscode.workspace.registerTextDocumentContentProvider(ST_SCHEME, {
        onDidChange: changed.event,
        provideTextDocumentContent: (uri) => text.get(uri.toString()) ?? "",
      }),
      vscode.window.onDidChangeActiveTextEditor((ed) => {
        const k = ed && this.stKeyOf(ed.document.uri);
        if (k) {
          const d = this.stDocs.get(k)!;
          this.focus(k, d.aoi, d.source);
        }
      }),
      vscode.workspace.onDidCloseTextDocument((doc) => {
        const k = this.stKeyOf(doc.uri);
        if (!k) return;
        if (this.reopening.has(doc.uri.toString())) return; // setting its language
        this.forgetST(k, doc.uri);
      })
    );
  }

  /** An ST routine's document closed for good: forget it and its scope. */
  private forgetST(k: string, uri: vscode.Uri): void {
    this.stDocs.get(k)?.dispose();
    this.stDocs.delete(k);
    this.stText.delete(uri.toString());
    setLogixDocScope(uri.toString(), undefined);
    if (this.activeAoi?.key === k) {
      this.activeAoi = undefined;
      void vscode.commands.executeCommand("setContext", "nautilus.logixAoiPanel", false);
    }
  }

  private stKeyOf(uri: vscode.Uri): string | undefined {
    if (uri.scheme !== ST_SCHEME) return undefined;
    for (const [k, d] of this.stDocs) if (d.uri.toString() === uri.toString()) return k;
    return undefined;
  }

  /** A routine came to the front: "Pick AOI Instance…" acts on it. */
  private focus(key: string, aoi: string | undefined, source: () => LogixSource): void {
    this.activeAoi = aoi ? { aoi, key, source } : undefined;
    void vscode.commands.executeCommand("setContext", "nautilus.logixAoiPanel", !!aoi);
  }

  /** The instance an AOI's routine reads, kept in `chosen`. */
  private instanceFor(source: LogixSource, aoi: string): InstanceChoice | undefined {
    const k = source.key + "#" + aoi.toLowerCase();
    const inst = resolveInstance(this.chosen.get(k), this.outlineOf(source), aoi);
    if (inst) this.chosen.set(k, inst);
    else this.chosen.delete(k);
    return inst;
  }

  /** An ST routine: its text in a read-only document, its scope for the
   * live pills (an AOI's: the instance picked; none: no values). */
  private async openST(source: LogixSource, r: OutlineRoutine, key: string): Promise<OpenResult> {
    const existing = this.stDocs.get(key);
    let entry = existing;
    if (!entry) {
      let current = source;
      const aoi = aoiOf(r);
      const uri = vscode.Uri.from({ scheme: ST_SCHEME, path: "/" + routineTitle(r).replace(/:/g, "-") + ".st", query: current.key });
      const post = async (): Promise<OpenResult> => {
        const { l5x } = await current.read();
        const res = await runGraph(routineArgs(r.ref), l5x);
        if (res.error) return { error: res.error };
        const view = res.value as { text?: string; scope?: string; locals?: string[] };
        const inst = aoi ? this.instanceFor(current, aoi) : undefined;
        const scope = aoi ? (inst ? `AOI:${aoi}@${inst.served}` : `AOI:${aoi}`) : view.scope;
        this.stText.set(uri.toString(), view.text ?? "");
        this.stChanged.fire(uri);
        setLogixDocScope(uri.toString(), scope, aoi ? [] : (view.locals ?? []));
        return { lines: (view.text ?? "").split("\n").length - 1, ...(inst ? { instance: inst.label } : {}) };
      };
      let debounce: NodeJS.Timeout | undefined;
      const sub = source.onDidChange(() => {
        if (debounce) clearTimeout(debounce);
        debounce = setTimeout(() => void post(), 250);
      });
      const dispose = () => {
        if (debounce) clearTimeout(debounce);
        sub.dispose();
      };
      entry = { uri, aoi, sourceKey: () => current.key, source: () => current, post, dispose };
      this.stDocs.set(key, entry);
    }
    const res = await entry.post();
    if (res.error) return res;
    const opened = await vscode.workspace.openTextDocument(entry.uri);
    let doc = opened;
    if (opened.languageId !== "logix-st") {
      this.reopening.add(entry.uri.toString());
      try {
        doc = await vscode.languages.setTextDocumentLanguage(opened, "logix-st");
      } finally {
        this.reopening.delete(entry.uri.toString());
      }
    }
    await vscode.window.showTextDocument(doc, { preview: false });
    this.focus(key, entry.aoi, entry.source);
    return existing ? { ...res, revealed: true } : res;
  }

  /** Read an AOI's routines in an instance's context (by its label, or a
   * picker over the outline's instances), and redraw them. */
  async pickInstance(label?: string): Promise<OpenResult | undefined> {
    const a = this.activeAoi;
    if (!a) {
      void showError("nautilus: open an Add-On Instruction's routine first");
      return { error: "no AOI routine in front" };
    }
    const source = a.source(); // the panel's source now: it may have been re-pointed
    const choices = instanceChoices(this.outlineOf(source), a.aoi);
    if (choices.length === 0) {
      void showError(`nautilus: nothing in this project is an instance of ${a.aoi}`);
      return { error: "no instances" };
    }
    const choice =
      label !== undefined
        ? choices.find((c) => c.label.toLowerCase() === label.toLowerCase())
        : (await vscode.window.showQuickPick(
            choices.map((c) => ({ label: c.label, choice: c })),
            { title: `Read ${a.aoi} in the context of…` }
          ))?.choice;
    if (!choice) return label !== undefined ? { error: `no instance ${label}` } : undefined;
    this.chosen.set(source.key + "#" + a.aoi.toLowerCase(), choice);
    let last: OpenResult | undefined;
    for (const p of [...this.panels.values(), ...this.stDocs.values()]) {
      if (p.aoi?.toLowerCase() === a.aoi.toLowerCase() && p.sourceKey() === source.key) last = await p.post();
    }
    return last;
  }

  /** Open (or reveal) a routine. Resolves to what was drawn: the rung
   * count, or why nothing was (also shown in the panel). */
  async open(source: LogixSource, r: OutlineRoutine): Promise<OpenResult> {
    if (!drawable(r.type)) {
      const SHOW = "Show in L5X";
      void vscode.window.showInformationMessage(notDrawnMessage(r), ...(source.reveal ? [SHOW] : [])).then((pick) => {
        if (pick === SHOW) void source.reveal?.(r.line);
      });
      return { error: notDrawnMessage(r) };
    }
    const key = source.key + "#" + r.ref.toLowerCase();
    if (viewOf(r.type) === "st") return this.openST(source, r, key);
    const existing = this.panels.get(key);
    if (existing) {
      existing.panel.reveal();
      // In front now: don't wait for the view-state event to say so, or a
      // pick made right after the reveal acts on the panel before it.
      this.focus(key, existing.aoi, existing.source);
      const res = await existing.point(source);
      return res.error ? res : { revealed: true };
    }
    const panel = vscode.window.createWebviewPanel(
      "nautilus.logixRoutine",
      routineTitle(r),
      vscode.ViewColumn.Active,
      { ...webviewOptions(this.context.extensionUri), retainContextWhenHidden: true }
    );
    panel.webview.html = buildWebviewHtml(panel.webview, this.context.extensionUri);
    let current = source;
    let gen = 0;
    const aoi = aoiOf(r);
    // An AOI's routine reads one instance: the one picked for this AOI, or
    // the only one there is. None picked among several: no values, and
    // the title says to pick one.
    const instance = (): InstanceChoice | undefined => {
      if (!aoi) return undefined;
      const k = current.key + "#" + aoi.toLowerCase();
      const inst = resolveInstance(this.chosen.get(k), this.outlineOf(current), aoi);
      if (inst) this.chosen.set(k, inst);
      else this.chosen.delete(k);
      return inst;
    };
    const post = async (): Promise<OpenResult> => {
      const mine = ++gen;
      const { l5x } = await current.read();
      const res = await runGraph(routineArgs(r.ref), l5x);
      if (mine !== gen) return { revealed: true }; // a newer render is on its way
      const inst = instance();
      const context = !aoi ? "" : inst ? ` — in ${inst.label}` : " — pick an instance to see values";
      const title = `${current.label} — ${routineTitle(r)}${context}`;
      if (res.error) {
        void panel.webview.postMessage({ type: "error", message: res.error, title, lang: viewOf(r.type) ?? "ld" });
        return { error: res.error };
      }
      const model = aoi ? inInstance(res.value, aoi, inst?.served) : res.value;
      const { message, drawn } = modelMessage(r.type, model, title);
      void panel.webview.postMessage(message);
      return { ...drawn, ...(inst ? { instance: inst.label } : {}) };
    };
    let debounce: NodeJS.Timeout | undefined;
    let changeSub: vscode.Disposable | undefined;
    const point = (s: LogixSource): Promise<OpenResult> => {
      if (s === current && changeSub) return Promise.resolve({ revealed: true });
      current = s;
      changeSub?.dispose();
      changeSub = s.onDidChange(() => {
        if (debounce) clearTimeout(debounce);
        debounce = setTimeout(() => void post(), 250);
      });
      return post();
    };
    const sourceOf = () => current;
    this.panels.set(key, { panel, point, aoi, sourceKey: () => current.key, source: sourceOf, post });
    const viewState = panel.onDidChangeViewState(() => {
      if (panel.active) this.focus(key, aoi, sourceOf);
    });
    this.focus(key, aoi, sourceOf);
    const msgSub = panel.webview.onDidReceiveMessage((msg: { type?: string }) => {
      // Read-only and scoped: no live write from here, whatever arrives.
      if (readOnlyDiagramMessage(panel, msg)) return;
      if (msg?.type === "toggleLive") void vscode.commands.executeCommand("nautilus.liveValues.toggle");
      else if (msg?.type === "ldEdit" || msg?.type === "edit") {
        void vscode.window.showInformationMessage("nautilus: a Logix routine is read-only here.");
      }
      // "ldFbTypes" goes unanswered on purpose: it asks for the instances of
      // nautilus FUNCTION_BLOCK bodies drawn in the ladder, and a Logix rung
      // has none (an AOI's body opens as its own routine, read in the
      // instance context "Pick AOI Instance…" sets).
    });
    panel.onDidDispose(() => {
      if (debounce) clearTimeout(debounce);
      changeSub?.dispose();
      msgSub.dispose();
      viewState.dispose();
      this.panels.delete(key);
      if (this.activeAoi?.key === key) {
        this.activeAoi = undefined;
        void vscode.commands.executeCommand("setContext", "nautilus.logixAoiPanel", false);
      }
    });
    attachLiveValues(this.live, panel);
    readOnlyDiagramMessage(panel, { type: "diagramSelection" }); // focused means "a diagram, no tag"
    return point(source);
  }

  dispose(): void {
    for (const p of [...this.panels.values()]) p.panel.dispose();
    for (const d of this.stDocs.values()) d.dispose();
    for (const sub of this.subs) sub.dispose();
  }
}

/** The L5X document in front of you: a text editor or the ladder editor. */
function activeL5XDocument(): vscode.TextDocument | undefined {
  const ed = vscode.window.activeTextEditor?.document;
  if (ed && isL5X(ed.uri.path)) return ed;
  const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
  if (input instanceof vscode.TabInputCustom && isL5X(input.uri.path)) {
    return vscode.workspace.textDocuments.find((d) => d.uri.toString() === input.uri.toString());
  }
  return undefined;
}

export function registerLogixView(context: vscode.ExtensionContext, live?: LiveValues): void {
  const tree = new OutlineTree();
  const panels = new RoutinePanels(context, (s) => (tree.source === s ? tree.outline : undefined), live);
  const sources = new Map<string, DocumentSource>();
  const sourceFor = (doc: vscode.TextDocument): DocumentSource => {
    let s = sources.get(doc.uri.toString());
    if (!s) {
      s = new DocumentSource(doc);
      sources.set(doc.uri.toString(), s);
      s.onDidChange(() => {
        if (tree.source === s) tree.reloadSoon();
      });
    }
    return s;
  };
  // Follow the L5X in front of you; keep the last one while you work in
  // something else (a routine panel, the Live Values view).
  const follow = () => {
    const doc = activeL5XDocument();
    if (doc) {
      const s = sourceFor(doc);
      if (tree.source !== s) void tree.load(s);
    }
  };
  context.subscriptions.push(
    vscode.window.registerTreeDataProvider("nautilusLogix", tree),
    panels,
    vscode.window.onDidChangeActiveTextEditor(follow),
    vscode.window.tabGroups.onDidChangeTabs(follow),
    vscode.workspace.onDidCloseTextDocument((doc) => {
      const s = sources.get(doc.uri.toString());
      if (!s) return;
      sources.delete(doc.uri.toString());
      s.dispose();
      if (tree.source !== s) return;
      // Fall back to another L5X still open, if there is one.
      const other = vscode.workspace.textDocuments.find((d) => !d.isClosed && d !== doc && isL5X(d.uri.path));
      void tree.load(other ? sourceFor(other) : undefined);
    }),
    // From the tree: (routine, source). From the Command Palette: a
    // picker over the L5X in front of you. With a ref string ("Program:
    // MainProgram/MainRoutine"): that routine of the L5X in front of you,
    // for links and the end-to-end test.
    vscode.commands.registerCommand(
      "nautilus.logix.openRoutine",
      async (r?: OutlineRoutine | string, source?: LogixSource): Promise<OpenResult | undefined> => {
        if (r && typeof r === "object" && source) return panels.open(source, r);
        const doc = activeL5XDocument();
        const s = doc ? sourceFor(doc) : tree.source;
        if (!s) {
          void showError("nautilus: open an .L5X file first");
          return { error: "no L5X" };
        }
        if (tree.source !== s || !tree.outline) await tree.load(s);
        if (!tree.outline) {
          void showError(`nautilus: ${tree.error ?? "the L5X has no outline"}`);
          return { error: tree.error ?? "no outline" };
        }
        const picks = routinePicks(tree.outline);
        if (typeof r === "string") {
          const hit = picks.find((p) => p.routine.ref.toLowerCase() === r.toLowerCase());
          if (!hit) {
            void showError(`nautilus: ${s.label} has no routine ${r}`);
            return { error: `no routine ${r}` };
          }
          return panels.open(s, hit.routine);
        }
        const pick = await vscode.window.showQuickPick(picks, {
          title: `Open Logix Routine — ${s.label}`,
          matchOnDescription: true,
        });
        return pick ? panels.open(s, pick.routine) : undefined;
      }
    ),
    // Read an AOI's routines in one instance's context: a picker, or (for
    // links and the end-to-end test) the instance's label.
    vscode.commands.registerCommand("nautilus.logix.pickInstance", (label?: string) => panels.pickInstance(label)),
    { dispose: () => sources.forEach((s) => s.dispose()) }
  );
  follow();
}
