// PLC-style online edits: push the workspace's ST program to a running
// nautilus controller (warm swap — retained state carries over), diff what
// the controller is running against the workspace, and roll back the last
// push. Talks to the runtime's program API:
//
//   GET  <runtimeUrl>/api/program           running source + hash + dirty
//   PUT  <runtimeUrl>/api/program           {source, baseHash} → swap
//   POST <runtimeUrl>/api/program/rollback  one-step stateful undo
//
// The controller must opt in (server.online-edits in nautilus.yaml) — production
// controllers keep it off. Edits are ephemeral: a restart reverts to the
// deployed program; committing the file is what makes an edit permanent.
//
// Program composition is the runtime's, asked of the CLI (`naut compose`,
// see compose.ts) rather than re-implemented here: the PROGRAM-less .st,
// .ld and .fbd files in the project root and anywhere under lib/ are
// libraries — .st verbatim, then .ld/.fbd transpiled — and precede the
// program file. The same libraries join every program in a multi-program
// project, so a diff from a library file needs no task choice — it compares
// the shared library text against every task's copy (see diffLibraries).

import * as vscode from "vscode";
import { mirrorStatus, notifyError, notifyInfo, notifyWarning } from "./testHooks";
import { STATUS_SYNC, testState } from "./testState";
import { cliCommand } from "./cli";
import { nautCompose } from "./compose";
import { compositionKey, FileStamp, reuseComposition } from "./composeCli";
import { projectDirFor, projectFiles } from "./projectFiles";
import {
  controllerPrelude,
  downloadConfirmMessage,
  downloadPreview,
  downloadResult,
  forceDownloadConfirmMessage,
  normalize,
  runningForm,
  PullDocState,
  pullPlan,
  rollbackConfirmMessage,
  splitProgram,
} from "./programSync";
import { declaredBlockNames, referencesAnyBlock } from "./composeCli";
import { apiFetch } from "./apiFetch";
import { changedOutsideStatus } from "./codeChangeLogic";

/** One entry in the GET /api/program directory — every program in the
 * resource, source omitted. */
export type ProgramSummary = {
  task?: string;
  pou?: string;
  language?: string;
  hash: string;
  dirty: boolean;
};

export type ProgramInfo = {
  task?: string; // task name on the controller ("main", or a Task's name)
  pou?: string; // `PROGRAM <Name>` — the edit-routing identity
  source: string;
  language?: "st" | "fbd" | "ld" | "sfc"; // which language the controller's program is in
  hash: string;
  dirty: boolean;
  editable: boolean;
  /** The controller takes "dryRun": true on a PUT (a preview); an older
   * one ignores it and would make the edit, so it is asked only then. */
  dryRun?: boolean;
  canRollback: boolean;
  programs?: ProgramSummary[];
  error?: string;
  /** "logix" when the runtime URL is `naut logix serve --project`: the
   * Download there is an online edit to a Logix controller (logixDeploy.ts). */
  target?: string;
  /** serve's word that the controller's logic was changed outside the
   * project and not pulled yet: source is from before it. */
  changedOutside?: boolean;
};

/** All four IEC languages participate in online edits: a project's program
 * file may be .st, .fbd, .ld, or .sfc (the runtime accepts and serves any
 * of them — internal/stproject includes all four). */
function isIecLang(languageId: string): boolean {
  return languageId === "iec-st" || languageId === "iec-fbd" ||
    languageId === "iec-ld" || languageId === "iec-sfc";
}

const REMOTE_SCHEME = "nautilus-controller";
const LOCAL_SCHEME = "nautilus-workspace";
const POLL_MS = 3000;

const IEC_FILE = /\.(st|fbd|ld|sfc)$/i;

/** The IEC document the user is "in": the active text editor, or — because
 * the graphical editors are custom editors that never appear in
 * activeTextEditor — the active tab's custom-editor document. */
function activeIecUri(): vscode.Uri | undefined {
  const active = vscode.window.activeTextEditor?.document;
  if (active && isIecLang(active.languageId) && active.uri.scheme === "file") return active.uri;
  const input = vscode.window.tabGroups.activeTabGroup.activeTab?.input;
  if (input instanceof vscode.TabInputCustom && IEC_FILE.test(input.uri.path)) return input.uri;
  return undefined;
}

/** Is any IEC surface open — a text editor or one of our diagram tabs? */
function iecSurfaceVisible(): boolean {
  if (vscode.window.visibleTextEditors.some((e) => isIecLang(e.document.languageId))) return true;
  return vscode.window.tabGroups.all.some((g) =>
    g.tabs.some((t) => t.input instanceof vscode.TabInputCustom && t.input.viewType.startsWith("nautilus."))
  );
}

/** Is URI path `p` inside directory path `dir`? (Windows drive letters and
 * paths compare case-insensitively.) */
function under(p: string, dir: string): boolean {
  const norm = (x: string) => (process.platform === "win32" ? x.toLowerCase() : x);
  return norm(p).startsWith(norm(dir) + "/");
}

/** A file's CURRENT text: the open buffer's (unsaved edits included) when
 * VS Code has it open, the disk copy otherwise — same pattern as
 * mimicComponents.ts's readText, needed here to read a library's own source
 * (naut compose --json's prelude is every library joined, not this one
 * alone) when resolving Download/Rollback from a library file. */
async function readCurrentText(uri: vscode.Uri): Promise<string> {
  const open = vscode.workspace.textDocuments.find((d) => d.uri.toString() === uri.toString());
  if (open) return open.getText();
  try {
    return new TextDecoder().decode(await vscode.workspace.fs.readFile(uri));
  } catch {
    return "";
  }
}

/** How the workspace relates to the running controller — broadcast to the
 * diagram webviews so divergence is visible where the editing happens. */
export type SyncState = "sync" | "edit" | "differs" | "offline";

export class OnlineEdit implements vscode.Disposable {
  private status = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 89);
  private timer: NodeJS.Timeout;
  /** Virtual diff documents, keyed by scheme+path — a library diff can open
   * one view per divergent task, so a single remote/local slot is not enough. */
  private docs = new Map<string, string>();
  private disposables: vscode.Disposable[] = [];

  constructor(private readonly onState?: (state: SyncState, programUri?: vscode.Uri) => void) {
    this.status.name = STATUS_SYNC;
    this.status.command = "nautilus.program.diff";
    this.timer = setInterval(() => void this.refreshStatus(), POLL_MS);

    const provider: vscode.TextDocumentContentProvider = {
      provideTextDocumentContent: (uri) => this.docs.get(uri.scheme + uri.path) ?? "",
    };
    this.disposables.push(
      vscode.workspace.registerTextDocumentContentProvider(REMOTE_SCHEME, provider),
      vscode.workspace.registerTextDocumentContentProvider(LOCAL_SCHEME, provider)
    );
    void this.refreshStatus();
  }

  private runtimeUrl(): string {
    return vscode.workspace
      .getConfiguration("nautilus")
      .get<string>("runtimeUrl", "http://localhost:8080")
      .replace(/\/+$/, "");
  }

  /** Whether download() and rollback() should ask before writing to the
   * controller (nautilus.confirmControllerWrites). Defaults on — a local
   * tunnel can point at a real plant, so there's no "safe" URL to skip it
   * for; people iterating against a sim turn this off deliberately. */
  private confirmWritesEnabled(): boolean {
    return vscode.workspace.getConfiguration("nautilus").get<boolean>("confirmControllerWrites", true);
  }

  /** Headers for a write request: JSON. apiFetch adds the bearer token
   * (nautilus.token, by its rule) so online edits reach a token-gated
   * controller on the network. */
  private writeHeaders(): Record<string, string> {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    return headers;
  }

  /** Fetch a program's info. With a POU name, targets that program on a
   * multi-task controller; an unknown POU falls back to the main program
   * so single-program controllers (and renames) keep working. */
  private async fetchInfo(pou?: string): Promise<ProgramInfo | undefined> {
    try {
      if (pou) {
        const res = await apiFetch(this.runtimeUrl() + "/api/program?pou=" + encodeURIComponent(pou));
        if (res.ok) return (await res.json()) as ProgramInfo;
        if (res.status !== 404) return undefined;
        // 404: no program by that name — fall through to main.
      }
      const res = await apiFetch(this.runtimeUrl() + "/api/program");
      if (!res.ok) return undefined;
      return (await res.json()) as ProgramInfo;
    } catch {
      return undefined;
    }
  }

  /** Register a virtual document and return a URI for it — the query param
   * defeats VS Code's content cache so each diff shows fresh content. */
  private setDoc(scheme: string, path: string, content: string): vscode.Uri {
    this.docs.set(scheme + path, content);
    return vscode.Uri.parse(`${scheme}:${path}?${Date.now()}`);
  }

  /** Why the last composition failed ("" when it didn't) — the sync
   * status shows it instead of a misleading "program differs". */
  private composeError = "";

  /** The status poll's last composition and what it was composed from —
   * reused until an input changes (see compositionKey), so the 3-second
   * poll doesn't spawn `naut compose` on every tick. */
  private composeCache:
    | { key: string; at: number; failed: boolean; res: Awaited<ReturnType<typeof nautCompose>> }
    | undefined;

  /** Everything the composition of `target` depends on: a stat sweep of the
   * project's IEC files (root and lib/) and nautilus.yaml, the unsaved IEC
   * buffers' versions, and which CLI runs. No file contents are read. */
  private async compositionKeyFor(target: vscode.Uri): Promise<string> {
    let dir = target;
    try {
      if ((await vscode.workspace.fs.stat(target)).type !== vscode.FileType.Directory) dir = await projectDirFor(target);
    } catch {
      dir = await projectDirFor(target);
    }
    const files: FileStamp[] = [];
    const stamp = async (rel: string, uri: vscode.Uri) => {
      try {
        const st = await vscode.workspace.fs.stat(uri);
        files.push({ rel, mtime: st.mtime, size: st.size });
      } catch {
        /* gone between listing and stat: its absence is in the key */
      }
    };
    for (const { rel, uri } of await projectFiles(dir, IEC_FILE)) await stamp(rel, uri);
    await stamp("nautilus.yaml", vscode.Uri.joinPath(dir, "nautilus.yaml"));
    const dirty = vscode.workspace.textDocuments
      .filter((d) => d.isDirty && d.uri.scheme === "file" && IEC_FILE.test(d.uri.path))
      .map((d) => ({ path: d.uri.fsPath, version: d.version }));
    return compositionKey(target.fsPath + "|" + dir.fsPath, cliCommand(), files, dirty);
  }

  /**
   * Decompose the project the way the runtime does, by asking the CLI
   * (`naut compose --json`, the same composition `naut check`, `naut run`
   * and the controller use): the PROGRAM-less .st/.ld/.fbd files in the root
   * and under lib/ are libraries shared by every program — .ld/.fbd
   * transpiled into the prelude — and each root file with a PROGRAM (.st,
   * .fbd, .ld, or .sfc) is one program. Open editor buffers win over
   * on-disk content. `quiet` (the status poll) suppresses the error toast;
   * `cached` (also the status poll) reuses the last composition while its
   * inputs are unchanged.
   */
  private async composeAll(quiet = false, cached = false): Promise<
    | {
        dir: vscode.Uri;
        prelude: string;
        activeFile: string;
        programs: { file: string; uri: vscode.Uri; body: string; pou: string }[];
        libraries: { file: string; uri: vscode.Uri }[];
      }
    | undefined
  > {
    this.composeError = "";
    const activeUri = activeIecUri();
    const target = activeUri ?? vscode.workspace.workspaceFolders?.[0]?.uri;
    if (!target || target.scheme !== "file") return undefined;

    // The status poll reuses the last composition while nothing it depends
    // on changed; explicit commands always compose fresh (and refresh it).
    const key = await this.compositionKeyFor(target);
    let res: Awaited<ReturnType<typeof nautCompose>>;
    if (cached && this.composeCache && reuseComposition(this.composeCache, key, Date.now())) {
      res = this.composeCache.res;
    } else {
      res = await nautCompose(target);
      this.composeCache = { key, at: Date.now(), failed: "error" in res, res };
    }
    if ("error" in res) {
      this.composeError = res.error;
      if (!quiet) {
        if (res.tooOld) {
          const UPDATE = "Install or Update naut";
          void notifyError(res.error, UPDATE).then((pick) => {
            if (pick === UPDATE) void vscode.commands.executeCommand("nautilus.installCli");
          });
        } else {
          void notifyError(res.error);
        }
      }
      return undefined;
    }
    this.composeError = "";
    const c = res.ok;
    const dir = vscode.Uri.file(c.root);
    const at = (rel: string) => vscode.Uri.joinPath(dir, ...rel.split("/"));
    const activeFile = activeUri && under(activeUri.path, dir.path) ? activeUri.path.slice(dir.path.length + 1) : "";
    if (c.programs.some((p) => p.file === activeFile)) this.lastProgramFile = activeFile;
    return {
      dir,
      prelude: c.prelude,
      // Project-relative, like the program files: a lib/ file never names one.
      activeFile,
      programs: c.programs.map((p) => ({ file: p.file, uri: at(p.file), body: p.program, pou: p.pou })),
      libraries: c.libraries.map((file) => ({ file, uri: at(file) })),
    };
  }

  /** The last program file that was the active editor — what Rollback and
   * Download fall back to when the active tab names no program (a diff view). */
  private lastProgramFile = "";

  private async pickProgram<P extends { file: string; pou: string }>(
    programs: P[],
    action: string
  ): Promise<P | undefined> {
    const last = programs.find((p) => p.file === this.lastProgramFile);
    if (last) return last;
    const pick = await vscode.window.showQuickPick(
      programs.map((p) => ({ label: p.file, description: p.pou, program: p })),
      { title: `nautilus: choose the program to ${action}` }
    );
    return pick?.program;
  }

  /**
   * Compose the single program the active file names (or the only one) the
   * way the runtime does (stproject.Join): shared libraries, then the
   * program body. Download, pull, and rollback route to exactly one program,
   * so an ambiguous target is an error here — diff and the status poll use
   * composeAll and handle multi-program projects themselves.
   */
  private async compose(quiet = false, action = "download"): Promise<
    | {
        source: string;
        prelude: string;
        programFile: string;
        programUri: vscode.Uri;
        programBody: string;
        pou: string;
        dir: vscode.Uri;
      }
    | undefined
  > {
    const ws = await this.composeAll(quiet);
    if (!ws) return undefined;
    if (ws.programs.length === 0) {
      if (!quiet)
        void notifyError("nautilus: no IEC file with a PROGRAM found in " + ws.dir.fsPath);
      return undefined;
    }
    let program = ws.programs[0];
    if (ws.programs.length > 1) {
      const match = ws.programs.find((p) => p.file === ws.activeFile);
      if (match) {
        program = match;
      } else {
        // The active file may be a LIBRARY (motor.ld, blocks.st, ...) — no
        // program of its own to route by, but not necessarily ambiguous
        // either: whichever program(s) actually instantiate one of its
        // FUNCTION_BLOCKs is the real target, the same way `naut compose
        // <program>` already resolves it (naut compose <library> itself
        // refuses, same as here). Only a library with more than one
        // consumer — or none at all — still needs a human choice/refusal.
        const library = ws.libraries.find((l) => l.file === ws.activeFile);
        const names = library ? declaredBlockNames(await readCurrentText(library.uri)) : [];
        const consumers = names.length ? ws.programs.filter((p) => referencesAnyBlock(p.body, names)) : [];
        if (consumers.length === 1) {
          program = consumers[0];
        } else if (consumers.length > 1) {
          const pick = await vscode.window.showQuickPick(
            consumers.map((p) => ({ label: p.file, description: p.pou, program: p })),
            { title: `nautilus: choose the program to ${action} (${ws.activeFile} is a shared library)` }
          );
          if (!pick) return undefined;
          program = pick.program;
        } else {
          if (library) {
            if (!quiet)
              void notifyError(
                `nautilus: no program in this workspace instantiates a block from ${ws.activeFile} — open the one to ${action}`
              );
            return undefined;
          }
          // Neither a program nor a library (a diff tab, a settings file):
          // the last program that was active is the likeliest target, else ask.
          const picked = quiet ? undefined : await this.pickProgram(ws.programs, action);
          if (!picked) return undefined;
          program = picked;
        }
      }
    }
    return {
      source: ws.prelude + program.body,
      prelude: ws.prelude,
      programFile: program.file,
      programUri: program.uri,
      programBody: program.body,
      pou: program.pou,
      dir: ws.dir,
    };
  }

  /** The program a Logix deploy sends (logixDeploy.ts): the program file's
   * text as written — unsaved edits included — and the project directory.
   * The Logix writer takes the project's libraries itself, so no prelude. */
  async programForLogix(
    action: string
  ): Promise<{ programFile: string; programBody: string; pou: string; dir: vscode.Uri } | undefined> {
    const c = await this.compose(false, action);
    return c && { programFile: c.programFile, programBody: c.programBody, pou: c.pou, dir: c.dir };
  }

  /** Push the composed workspace program to the controller (warm swap). */
  async download(): Promise<void> {
    const composed = await this.compose();
    if (!composed) return;
    // Target the program the active file names — on a multi-task
    // controller the PUT routes by this POU, and the baseHash must come
    // from the same program or every task download would 409.
    const info = await this.fetchInfo(composed.pou);
    if (!info) {
      void notifyError(`nautilus: no controller at ${this.runtimeUrl()}`);
      return;
    }
    if (info.target === "logix") {
      // `naut logix serve --project`: Download here is an online edit to a
      // Logix controller, with its own confirmation and progress.
      await vscode.commands.executeCommand("nautilus.logix.onlineEdit");
      return;
    }
    if (!info.editable) {
      void notifyError(
        "nautilus: this controller has online edits disabled (set server.online-edits: true in nautilus.yaml)"
      );
      return;
    }
    if (this.confirmWritesEnabled()) {
      // Ask the controller first what the download restarts (a dry run):
      // a global instance whose block changed restarts at its
      // declaration, which the engineer sees before choosing.
      const preview = info.dryRun
        ? await this.previewDownload(composed.source)
        : downloadPreview(undefined, undefined); // an older controller: it would make the edit
      if (preview.refused !== undefined) {
        void notifyError("nautilus: the controller refuses this download — " + preview.refused);
        return;
      }
      const pick = await notifyWarning(
        downloadConfirmMessage(this.runtimeUrl(), composed.programFile, composed.pou, info.hash) + " " + preview.line,
        { modal: true },
        "Download"
      );
      if (pick !== "Download") return;
    }
    try {
      const res = await apiFetch(this.runtimeUrl() + "/api/program", {
        method: "PUT",
        headers: this.writeHeaders(),
        body: JSON.stringify({ source: composed.source, baseHash: info.hash }),
      });
      const body = (await res.json()) as { hash?: string; resets?: string[]; instanceResets?: string[]; error?: string };
      if (res.status === 409) {
        // The "Force download" choice below is itself an explicit
        // confirmation — no modal on top of it, but it names the target
        // (controller URL, program file/POU) just as plainly.
        const pick = await notifyWarning(
          forceDownloadConfirmMessage(this.runtimeUrl(), composed.programFile, composed.pou, body.error ?? ""),
          "Force download",
          "Show diff"
        );
        if (pick === "Force download") {
          await this.put(composed.source);
        } else if (pick === "Show diff") {
          await this.diff();
        }
        return;
      }
      if (!res.ok) {
        void notifyError("nautilus: download rejected — " + (body.error ?? res.statusText));
        return;
      }
      void notifyInfo(downloadResult(body.hash ?? "", body.resets, body.instanceResets));
    } catch (e) {
      void notifyError("nautilus: download failed — " + String(e));
    }
    void this.refreshStatus();
  }

  /** The controller's dry run of a download of source: the line the
   * confirmation adds, or its refusal (downloadPreview). */
  private async previewDownload(source: string): Promise<{ line: string; refused?: string }> {
    try {
      const res = await apiFetch(this.runtimeUrl() + "/api/program", {
        method: "PUT",
        headers: this.writeHeaders(),
        body: JSON.stringify({ source, dryRun: true }),
        signal: AbortSignal.timeout(10000),
      });
      let body: Parameters<typeof downloadPreview>[1];
      try {
        body = (await res.json()) as Parameters<typeof downloadPreview>[1];
      } catch {
        body = undefined;
      }
      return downloadPreview(res.status, body);
    } catch {
      return downloadPreview(undefined, undefined);
    }
  }

  private async put(source: string): Promise<void> {
    const res = await apiFetch(this.runtimeUrl() + "/api/program", {
      method: "PUT",
      headers: this.writeHeaders(),
      body: JSON.stringify({ source }),
    });
    const body = (await res.json()) as { hash?: string; error?: string };
    if (res.ok) {
      void notifyInfo(`nautilus: online edit live (${body.hash})`);
    } else {
      void notifyError("nautilus: download rejected — " + (body.error ?? res.statusText));
    }
    void this.refreshStatus();
  }

  /** Side-by-side against the controller. From a program file (or a
   * single-program project): that program's composed source vs what its
   * task runs. From a library file in a multi-program project there is no
   * single task to pick — the same libraries join every task's composition
   * — so diff the shared library text against every task instead. */
  async diff(): Promise<void> {
    const ws = await this.composeAll();
    if (!ws && this.composeError) return; // already said why
    const program =
      ws && (ws.programs.length === 1 ? ws.programs[0] : ws.programs.find((p) => p.file === ws.activeFile));
    if (ws && !program) return this.diffLibraries(ws);

    const info = await this.fetchInfo(program?.pou);
    if (!info) {
      void notifyError(`nautilus: no controller at ${this.runtimeUrl()}`);
      return;
    }
    const title = `nautilus: controller (${info.hash}${info.dirty ? " · online edit" : ""}) ↔ workspace`;
    if (ws && program) {
      const body = splitProgram(info.source, ws.prelude);
      if (body !== undefined) {
        // The controller carries this project's libraries, so the whole
        // difference lives in the program body — diff it against the real
        // file, which stays editable like any working-tree diff.
        const ext = /\.(fbd|ld|sfc)$/i.exec(program.file)?.[1].toLowerCase() ?? "st";
        const remote = this.setDoc(REMOTE_SCHEME, `/controller.${ext}`, body);
        await vscode.commands.executeCommand("vscode.diff", remote, program.uri, title);
        return;
      }
    }
    // Libraries diverge (or there's no workspace project): fall back to the
    // full composed source, read-only on both sides. Name the virtual docs
    // by the controller's language so the diff view gets the right syntax
    // highlighting (.fbd programs diff as .fbd).
    const ext =
      info.language === "fbd" || info.language === "ld" || info.language === "sfc" ? info.language : "st";
    const remote = this.setDoc(REMOTE_SCHEME, `/controller.${ext}`, info.source);
    const local = this.setDoc(LOCAL_SCHEME, `/workspace.${ext}`, ws && program ? runningForm(info.target, ws.prelude, program.body) : "");
    await vscode.commands.executeCommand("vscode.diff", remote, local, title);
  }

  /** Fetch the main program's info plus every other task's, walking the
   * directory the GET response carries. */
  private async fetchAllPrograms(main: ProgramInfo): Promise<ProgramInfo[]> {
    const infos: ProgramInfo[] = [main];
    for (const s of main.programs ?? []) {
      if (!s.pou || s.pou === main.pou) continue;
      const info = await this.fetchInfo(s.pou);
      // fetchInfo falls back to main on an unknown POU — skip such duplicates.
      if (info && !infos.some((i) => i.pou === info.pou)) infos.push(info);
    }
    return infos;
  }

  /** Diff the shared library text against every task on the controller.
   * Deployed, every task's composed source carries the same prelude, so no
   * task choice is needed. An online edit swaps one task's whole source, so
   * copies can diverge — that divergence is the finding, surfaced as one
   * diff per distinct copy rather than hidden behind a "pick one" prompt. */
  private async diffLibraries(ws: {
    prelude: string;
    programs: { pou: string; body: string }[];
    libraries: { file: string; uri: vscode.Uri }[];
  }): Promise<void> {
    const main = await this.fetchInfo();
    if (!main) {
      void notifyError(`nautilus: no controller at ${this.runtimeUrl()}`);
      return;
    }
    const infos = await this.fetchAllPrograms(main);
    const bodies = new Map(ws.programs.map((p) => [p.pou, p.body]));
    // Group tasks by what their composed source says the libraries are.
    const groups = new Map<string, { prelude: string; tasks: string[] }>();
    for (const info of infos) {
      const prelude = controllerPrelude(info.source, ws.prelude, bodies.get(info.pou ?? ""));
      const key = normalize(prelude);
      const g = groups.get(key) ?? { prelude, tasks: [] };
      g.tasks.push(info.task ?? info.pou ?? "?");
      groups.set(key, g);
    }
    if (groups.size > 1) {
      void notifyWarning(
        "nautilus: controller tasks disagree about the shared libraries — an online edit changed one task's copy: " +
          [...groups.values()].map((g) => g.tasks.join("+")).join(" vs ")
      );
    }
    let n = 0;
    for (const g of groups.values()) {
      const tasks = groups.size > 1 ? ` (${g.tasks.join(", ")})` : "";
      const remote = this.setDoc(REMOTE_SCHEME, `/controller-libraries-${n}.st`, g.prelude);
      // With a single .st library the workspace side IS that file — use it
      // directly so the diff stays editable, like any working-tree diff.
      // Several library files compose into one prelude, and a ladder/FBD
      // library joins it transpiled, so those can only be shown read-only.
      const local =
        ws.libraries.length === 1 && /\.st$/i.test(ws.libraries[0].file)
          ? ws.libraries[0].uri
          : this.setDoc(LOCAL_SCHEME, `/workspace-libraries-${n}.st`, ws.prelude);
      n++;
      await vscode.commands.executeCommand(
        "vscode.diff",
        remote,
        local,
        `nautilus: controller libraries${tasks} ↔ workspace`
      );
    }
  }

  /**
   * Pull the controller's running program into the workspace program file —
   * the inverse of download, so a field online-edit can be reviewed and
   * committed. Only the program file is rewritten; generated type files are
   * never touched. Shows the change and asks before saving.
   */
  async pull(): Promise<void> {
    const composed = await this.compose(false, "pull");
    if (!composed) return;
    const info = await this.fetchInfo(composed.pou);
    if (!info) {
      void notifyError(`nautilus: no controller at ${this.runtimeUrl()}`);
      return;
    }

    const program = splitProgram(info.source, composed.prelude);
    if (program === undefined) {
      void notifyError(
        "nautilus: the controller's type/library sources differ from this project — " +
          "re-run `naut eip import` to reconcile the generated types before pulling the program."
      );
      return;
    }
    if (program === composed.programBody) {
      void notifyInfo(`nautilus: ${composed.programFile} already matches the controller`);
      return;
    }

    // Preview the incoming change before writing.
    const pullExt = /\.(fbd|ld|sfc)$/i.exec(composed.programFile)?.[1].toLowerCase() ?? "st";
    const remote = this.setDoc(REMOTE_SCHEME, `/incoming.${pullExt}`, program);
    const local = this.setDoc(LOCAL_SCHEME, `/current.${pullExt}`, composed.programBody);
    await vscode.commands.executeCommand(
      "vscode.diff",
      local,
      remote,
      `nautilus: ${composed.programFile} (workspace ↔ controller ${info.hash})`
    );
    // An open program file is replaced through its buffer, never under it:
    // a disk write beneath a dirty editor left the pull invisible and let
    // the next Ctrl+S write the stale buffer back over it (#140).
    const openDoc = () =>
      vscode.workspace.textDocuments.find((d) => d.uri.toString() === composed.programUri.toString());
    const before = openDoc();
    const docState: PullDocState = !before ? "closed" : before.isDirty ? "dirty" : "clean";
    const plan = pullPlan(composed.programFile, docState);
    const buttons = plan.showDiff ? [plan.overwrite, plan.showDiff] : [plan.overwrite];
    const pick = await notifyWarning(plan.message, { modal: true }, ...buttons);
    if (plan.showDiff && pick === plan.showDiff) {
      // The controller beside the live, editable buffer — the Diff
      // command's orientation — so lines can be taken across by hand.
      await vscode.commands.executeCommand(
        "vscode.diff",
        remote,
        composed.programUri,
        `nautilus: controller ${info.hash} ↔ ${composed.programFile} (unsaved edits)`
      );
      void notifyInfo(
        `nautilus: nothing pulled — ${composed.programFile} keeps your unsaved edits; run Pull again to overwrite them`
      );
      return;
    }
    if (pick !== plan.overwrite) return;

    // Look again: the document may have been opened or closed while the
    // modal was up.
    const doc = openDoc();
    if (doc) {
      const edit = new vscode.WorkspaceEdit();
      edit.replace(doc.uri, new vscode.Range(doc.positionAt(0), doc.positionAt(doc.getText().length)), program);
      if (!(await vscode.workspace.applyEdit(edit))) {
        void notifyError(`nautilus: could not apply the controller's program to ${composed.programFile} — nothing pulled`);
        return;
      }
      if (!(await doc.save())) {
        void notifyError(
          `nautilus: pulled ${composed.programFile} into the editor but could not save it — save the file to keep the pull`
        );
        void this.refreshStatus();
        return;
      }
    } else {
      await vscode.workspace.fs.writeFile(composed.programUri, new TextEncoder().encode(program));
    }
    void notifyInfo(
      `nautilus: pulled ${composed.programFile} from controller — review the diff and commit to keep it`
    );
    void this.refreshStatus();
  }

  /** One-step stateful undo of the last download — of the program the
   * active file names, on a multi-task controller. */
  async rollback(): Promise<void> {
    const ws = await this.composeAll();
    // Without the composition the target program is unknown, and falling
    // through to main could undo the wrong task.
    if (!ws && this.composeError) return;
    let program =
      ws && (ws.programs.length === 1 ? ws.programs[0] : ws.programs.find((p) => p.file === ws.activeFile));
    if (ws && ws.programs.length > 1 && !program) {
      // Rolling back is per-task — falling through to main would undo the
      // wrong program, so resolve one (last active program, else ask).
      program = await this.pickProgram(ws.programs, "roll back");
      if (!program) return;
    }
    if (this.confirmWritesEnabled()) {
      const pick = await notifyWarning(
        rollbackConfirmMessage(this.runtimeUrl(), program?.pou ?? ""),
        { modal: true },
        "Roll back"
      );
      if (pick !== "Roll back") return;
    }
    const query = program?.pou ? "?pou=" + encodeURIComponent(program.pou) : "";
    try {
      const res = await apiFetch(this.runtimeUrl() + "/api/program/rollback" + query, { method: "POST", headers: this.writeHeaders() });
      const body = (await res.json()) as { hash?: string; error?: string };
      if (res.ok) {
        void notifyInfo(`nautilus: rolled back to ${body.hash}`);
      } else {
        void notifyWarning("nautilus: rollback — " + (body.error ?? res.statusText));
      }
    } catch (e) {
      void notifyError("nautilus: rollback failed — " + String(e));
    }
    void this.refreshStatus();
  }

  // ── sync status ─────────────────────────────────────────────────────────

  private async refreshStatus(): Promise<void> {
    try {
      await this.refreshStatusInner();
    } finally {
      mirrorStatus(this.status, STATUS_SYNC, this.statusShown);
    }
  }

  private async refreshStatusInner(): Promise<void> {
    // The item's command is set only where its text is: a click while a poll
    // is in flight acts on what the item says.
    if (!iecSurfaceVisible()) {
      this.hideStatus();
      return;
    }
    const ws = await this.composeAll(true, true);
    const program =
      ws && (ws.programs.length === 1 ? ws.programs[0] : ws.programs.find((p) => p.file === ws.activeFile));
    const info = await this.fetchInfo(program?.pou);
    if (!info) {
      this.hideStatus();
      this.reportState("offline", program?.uri);
      return;
    }
    if (!ws && this.composeError) {
      // The workspace doesn't compose (a broken library, a PROGRAM in lib/,
      // a naut without `compose`): there is nothing honest to compare.
      this.status.text = "$(warning) nautilus: can't compose the program";
      this.status.tooltip = this.composeError;
      this.status.command = "nautilus.program.diff";
      this.showStatus();
      return;
    }
    const outside = changedOutsideStatus(info);
    if (outside) {
      // Comparing with a source the controller no longer runs would say
      // nothing true: say what is, and offer the pull.
      this.status.text = outside.text;
      this.status.tooltip = outside.tooltip;
      this.status.command = "nautilus.logix.read";
      this.reportState("differs", program?.uri);
      this.showStatus();
      return;
    }
    let inSync = false;
    let dirty = info.dirty;
    if (ws && program) {
      inSync = normalize(runningForm(info.target, ws.prelude, program.body)) === normalize(info.source);
    } else if (ws && ws.programs.length > 1) {
      // A library file is active in a multi-program project: there is no
      // single program to compare, so the workspace is in sync when every
      // task runs its own composition — and every workspace program has a
      // task running it.
      const infos = await this.fetchAllPrograms(info);
      const bodies = new Map(ws.programs.map((p) => [p.pou, p.body]));
      inSync =
        infos.every((i) => {
          const body = bodies.get(i.pou ?? "");
          return body !== undefined && normalize(runningForm(i.target, ws.prelude, body)) === normalize(i.source);
        }) && ws.programs.every((p) => infos.some((i) => i.pou === p.pou));
      dirty = infos.some((i) => i.dirty);
    }
    if (inSync && !dirty) {
      this.hideStatus(); // running exactly what was deployed — nothing to say
      this.reportState("sync", program?.uri);
      return;
    }
    if (inSync && dirty) {
      this.status.text = "$(edit) nautilus: online edit active";
      this.status.tooltip =
        "The controller runs your latest download (matches the workspace) but not what it booted with.\n" +
        "Commit the file to keep it — a controller restart reverts. Click to diff.";
      this.reportState("edit", program?.uri);
    } else {
      this.status.text = "$(cloud-upload) nautilus: program differs";
      this.status.tooltip =
        "The controller is running a different program than the workspace. Click to diff, " +
        "then Download Program to Controller to push.";
      this.reportState("differs", program?.uri);
    }
    this.status.command = "nautilus.program.diff";
    this.showStatus();
  }

  private reportState(state: SyncState, programUri?: vscode.Uri): void {
    testState()?.update({ syncState: state });
    this.onState?.(state, programUri);
  }

  private statusShown = false;
  private hideStatus(): void {
    this.status.hide();
    this.statusShown = false;
  }
  private showStatus(): void {
    this.status.show();
    this.statusShown = true;
  }

  dispose(): void {
    clearInterval(this.timer);
    this.status.dispose();
    for (const d of this.disposables) d.dispose();
  }
}
