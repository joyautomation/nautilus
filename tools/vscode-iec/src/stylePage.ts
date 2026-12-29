// "nautilus: Open Style Page": the project's style.yaml as a page, the
// whole-project options beside a board of the symbols (webview-ui's
// StyleApp.svelte). Edits go through the same feed as the mimic editor's.

import * as path from "node:path";
import * as vscode from "vscode";
import { webviewOptions } from "./fbdPreview";
import { feedStyle, manifestRoot } from "./styleFeed";
import { userComponentScriptTag, type UserComponentManager } from "./userComponents";

export const STYLE_PAGE_COMMAND = "nautilus.style.open";

async function pickProject(): Promise<vscode.Uri | undefined> {
  const found = await vscode.workspace.findFiles("**/nautilus.yaml", "**/node_modules/**", 200);
  const dirs = found.map((u) => vscode.Uri.joinPath(u, "..")).sort((a, b) => a.path.localeCompare(b.path));
  if (dirs.length === 0) void vscode.window.showWarningMessage("nautilus: no nautilus.yaml in this workspace.");
  if (dirs.length < 2) return dirs[0];
  const pick = await vscode.window.showQuickPick(
    dirs.map((uri) => ({ label: vscode.workspace.asRelativePath(uri), uri })),
    { placeHolder: "Which project?" }
  );
  return pick?.uri;
}

export function registerStylePage(context: vscode.ExtensionContext, userComponents: UserComponentManager): vscode.Disposable {
  const open = new Map<string, vscode.WebviewPanel>();

  const show = (root: vscode.Uri) => {
    const already = open.get(root.toString());
    if (already) return already.reveal();
    const panel = vscode.window.createWebviewPanel("nautilus.stylePage", `Style: ${path.posix.basename(root.path)}`, vscode.ViewColumn.Active, {
      ...webviewOptions(context.extensionUri, [userComponents.resourceRoot]),
      retainContextWhenHidden: true,
    });
    open.set(root.toString(), panel);
    const post = (m: unknown) => void panel.webview.postMessage(m);
    const feed = feedStyle(vscode.Uri.joinPath(root, "nautilus.yaml"), (m) => {
      // a project's own symbols on the board come from the user bundle
      userComponents.request(panel, Object.keys(m.facts?.components ?? {}));
      post(m);
    });
    const html = () => {
      const media = (file: string) => panel.webview.asWebviewUri(vscode.Uri.joinPath(context.extensionUri, "media", "dist", file));
      const nonce = Math.random().toString(36).slice(2) + Math.random().toString(36).slice(2);
      const userScript = userComponentScriptTag(panel.webview, userComponents, nonce);
      return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy"
      content="default-src 'none'; style-src ${panel.webview.cspSource} 'unsafe-inline'; script-src 'nonce-${nonce}'; font-src data:;">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<link rel="stylesheet" href="${media("mimic-editor.css")}">
<title>Style</title>
</head>
<body data-mimic-mode="style"${userScript ? " data-user-bundle" : ""}>
<div id="app"></div>
<script nonce="${nonce}" src="${media("mimic-editor.js")}"></script>${userScript}
</body>
</html>`;
    };
    const diagnostics = () =>
      post({ type: "userComponentDiagnostics", diagnostics: userComponents.lastDiagnostics(), building: userComponents.isBuilding() });
    userComponents.registerPanel(panel);
    const subs = [
      panel.webview.onDidReceiveMessage((msg: { type?: string; base?: unknown; text?: unknown }) => {
        if (msg?.type === "styleReady") {
          diagnostics();
          feed.send();
        } else if (msg?.type === "styleEdit" && typeof msg.base === "string" && typeof msg.text === "string") {
          feed.edit(msg.base, msg.text);
        } else if (msg?.type === "openStyle") {
          feed.open();
        }
      }),
      userComponents.onDidChange(() => {
        panel.webview.html = html();
      }),
      userComponents.onDidChangeBuilding(diagnostics),
      feed,
    ];
    panel.onDidDispose(() => {
      open.delete(root.toString());
      for (const s of subs) s.dispose();
    });
    panel.webview.html = html();
  };

  return vscode.commands.registerCommand(STYLE_PAGE_COMMAND, async (file?: vscode.Uri) => {
    const root = file ? await manifestRoot(file) : await pickProject();
    if (root) show(root);
  });
}
