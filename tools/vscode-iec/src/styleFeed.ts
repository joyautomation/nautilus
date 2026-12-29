// Feeds a mimic editor, and the style page, what it draws the project's style with: the facts from
// `naut hmi style --json` and the style file's text as it is now, saved or
// not. The webview reads the values out of the text itself.

import { execFile } from "node:child_process";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions } from "./cli";
import { confined, mayReplace, readFacts, StyleFacts } from "./styleFeedLogic";

export interface StyleMessage {
  type: "mimicStyle";
  facts?: StyleFacts;
  /** The style file's text; "" when the project names none or it isn't there. */
  text: string;
  problem?: string;
}

const DEBOUNCE_MS = 300;

/** The nearest directory at or above the file with a nautilus.yaml. */
export async function manifestRoot(file: vscode.Uri): Promise<vscode.Uri | undefined> {
  let dir = vscode.Uri.joinPath(file, "..");
  for (let i = 0; i < 32; i++) {
    try {
      await vscode.workspace.fs.stat(vscode.Uri.joinPath(dir, "nautilus.yaml"));
      return dir;
    } catch {
      const parent = vscode.Uri.joinPath(dir, "..");
      if (parent.path === dir.path) return undefined;
      dir = parent;
    }
  }
  return undefined;
}

export interface StyleFeed extends vscode.Disposable {
  send(): void;
  /** Replaces the style file's text, if it still is `base`; saved unless it
   *  held other unsaved changes. A file the manifest names that isn't there
   *  yet is made. */
  edit(base: string, next: string): void;
  open(): void;
}

export function feedStyle(mimic: vscode.Uri, post: (m: StyleMessage) => void): StyleFeed {
  const subs: vscode.Disposable[] = [];
  let root: vscode.Uri | undefined;
  let last: { facts?: StyleFacts; problem?: string } = {};
  let seq = 0;
  let disposed = false;
  let factsTimer: NodeJS.Timeout | undefined;
  let textTimer: NodeJS.Timeout | undefined;

  // asked at each use: a link can be put there after the facts were read
  const styleUri = () =>
    root && last.facts?.style && confined(root.fsPath, last.facts.style)
      ? vscode.Uri.joinPath(root, last.facts.style)
      : undefined;

  const text = async (): Promise<string> => {
    const uri = styleUri();
    if (!uri) return "";
    try {
      return (await vscode.workspace.openTextDocument(uri)).getText();
    } catch {
      return "";
    }
  };

  const postNow = async () => {
    const t = await text();
    if (!disposed && root) post({ type: "mimicStyle", ...last, text: t });
  };

  const refresh = async () => {
    if (!root || root.scheme !== "file") return;
    const mine = ++seq;
    const got = await new Promise<ReturnType<typeof readFacts>>((resolve) => {
      execFile(cliCommand(), ["hmi", "style", "--json", root!.fsPath], cliExecOptions({ cwd: root!.fsPath }), (err, stdout, stderr) => {
        const code = err ? (typeof (err as { code?: unknown }).code === "number" ? (err as { code: number }).code : undefined) : 0;
        resolve(readFacts(code, String(stdout ?? ""), String(stderr ?? "")));
      });
    });
    // a slower, older run never overwrites a newer one
    if (mine !== seq || disposed) return;
    if ("facts" in got && got.facts.style && !confined(root.fsPath, got.facts.style)) {
      const problems = [...(got.facts.problems ?? []), `style: path "${got.facts.style}" is outside the project`];
      got.facts = { ...got.facts, style: "", problems };
    }
    last = got;
    await postNow();
  };

  const ready = manifestRoot(mimic).then((r) => {
    root = r;
    if (!r || disposed) return;
    const watcher = vscode.workspace.createFileSystemWatcher(
      new vscode.RelativePattern(r, "**/{*.yaml,*.yml,*.component.json,*.mimic.json,*.woff,*.woff2,*.ttf,*.otf}")
    );
    const again = () => {
      clearTimeout(factsTimer);
      factsTimer = setTimeout(() => void refresh(), DEBOUNCE_MS);
    };
    subs.push(watcher, watcher.onDidChange(again), watcher.onDidCreate(again), watcher.onDidDelete(again));
    return refresh();
  });

  subs.push(
    vscode.workspace.onDidChangeTextDocument((e) => {
      if (e.document.uri.toString() !== styleUri()?.toString()) return;
      clearTimeout(textTimer);
      textTimer = setTimeout(() => void postNow(), DEBOUNCE_MS);
    })
  );

  const apply = async (base: string, next: string) => {
    const uri = styleUri();
    if (!uri) return;
    const change = new vscode.WorkspaceEdit();
    let doc: vscode.TextDocument | undefined;
    try {
      doc = await vscode.workspace.openTextDocument(uri);
    } catch {
      change.createFile(uri, { ignoreIfExists: true });
    }
    if (!mayReplace(doc?.getText() ?? "", base)) {
      void vscode.window.showWarningMessage(`nautilus: ${last.facts?.style} changed while you were editing it; try again.`);
      await postNow();
      return;
    }
    const wasDirty = doc?.isDirty ?? false;
    if (doc) change.replace(uri, new vscode.Range(0, 0, doc.lineCount, 0), next);
    else change.insert(uri, new vscode.Position(0, 0), next);
    if (!(await vscode.workspace.applyEdit(change))) {
      await postNow();
      return;
    }
    if (!wasDirty) await (await vscode.workspace.openTextDocument(uri)).save();
  };
  // one at a time: the next is checked against what the last one wrote
  let queue = Promise.resolve();

  return {
    edit: (base, next) => {
      queue = queue.then(() => apply(base, next)).catch((err) => void vscode.window.showWarningMessage("nautilus: " + String(err)));
    },
    open: () => {
      const uri = styleUri();
      if (uri) void vscode.commands.executeCommand("vscode.open", uri, vscode.ViewColumn.Beside);
    },
    send: () => void ready.then(() => (last.facts || last.problem ? postNow() : undefined)),
    dispose: () => {
      disposed = true;
      clearTimeout(factsTimer);
      clearTimeout(textTimer);
      for (const s of subs) s.dispose();
    },
  };
}
