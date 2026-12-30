// "Ask for another option…" in the mimic editor's Style section. A kit symbol
// is first copied into the project (`naut hmi copy`, which also points the
// asset types and drawings at the copy); then the request, in the person's
// words, goes to their AI tool.
import { execFile } from "node:child_process";
import * as vscode from "vscode";
import { openPrompt } from "./chatPrompt";
import { cliCommand, cliExecOptions } from "./cli";
import { BUILTIN_COMPONENT_NAMES } from "./builtinComponents";
import { validateNewComponentName } from "./copyKitComponentLogic";
import { showError } from "./errorPopup";
import { manifestRoot } from "./styleFeed";
import { isComponentName, optionPrompt } from "./styleAskLogic";

const EXCLUDE = "**/{node_modules,.git,build,dist}/**";

export async function askForOption(mimic: vscode.Uri, component: unknown, kit: unknown, log: (line: string) => void): Promise<void> {
  if (!isComponentName(component)) return;
  const root = await manifestRoot(mimic);
  if (!root || root.scheme !== "file") return;

  let name = component;
  if (kit === true) {
    const got = await vscode.window.showInputBox({
      title: `${component} is the kit's: copy it into the project`,
      prompt: `The copy is yours to change, and every drawing and asset type that uses ${component} will use it. naut no longer updates it.`,
      value: `My${component}`,
      validateInput: (v) => validateNewComponentName(v, BUILTIN_COMPONENT_NAMES, []),
      ignoreFocusOut: true,
    });
    if (!got) return;
    name = got.trim();
  }
  const words = await vscode.window.showInputBox({
    title: `What should ${name} let you change?`,
    placeHolder: "the colour of the impeller while it runs",
    validateInput: (v) => (v.trim() ? null : "Say it in a few words"),
    ignoreFocusOut: true,
  });
  if (!words?.trim()) return;

  if (kit === true) {
    // naut rewrites the drawings and asset types on disk
    for (const doc of vscode.workspace.textDocuments) {
      if (doc.isDirty && /\.(mimic\.json|asset\.yaml)$/.test(doc.uri.path) && !(await doc.save())) {
        void showError(`nautilus: couldn't save ${vscode.workspace.asRelativePath(doc.uri)}: nothing copied.`);
        return;
      }
    }
    const failed = await new Promise<string | undefined>((resolve) => {
      execFile(cliCommand(), ["hmi", "copy", component, name, root.fsPath], cliExecOptions({ cwd: root.fsPath }), (err, stdout, stderr) => {
        log(String(stdout ?? "") + String(stderr ?? ""));
        resolve(err ? String(stderr ?? "").trim() || String(err) : undefined);
      });
    });
    if (failed !== undefined) {
      void showError(`nautilus: couldn't copy ${component} (a newer naut may be needed): ${failed}`);
      return;
    }
  }

  const files = await vscode.workspace.findFiles(new vscode.RelativePattern(root, `**/${name}.{svelte,component.json}`), EXCLUDE);
  await openPrompt(optionPrompt(name, files.map((f) => vscode.workspace.asRelativePath(f)).sort(), words), log);
}
