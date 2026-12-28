// The question codeChangeLogic.ts asks, in VS Code.

import * as vscode from "vscode";
import { CODE_CHANGED, CodeChangeNotice, logixController, NOT_NOW, PULL } from "./codeChangeLogic";
import { declaresLogixTarget } from "./logixDeployLogic";
import { LogixRead } from "./logixRead";
import { notifyInfo } from "./testHooks";

const ANSWERED = "nautilus.logix.codeChange.";
const TOOK = "nautilus.logix.codeChangeTaken.";

/** The projects open here whose manifest names this controller; if none does,
 * those that leave the name out (it is then the program's). */
export async function projectsNaming(controller: string): Promise<string[]> {
  const out: string[] = [];
  const unnamed: string[] = [];
  for (const uri of await vscode.workspace.findFiles("**/nautilus.yaml", "**/node_modules/**")) {
    try {
      const yaml = new TextDecoder().decode(await vscode.workspace.fs.readFile(uri));
      const dir = vscode.Uri.joinPath(uri, "..").fsPath;
      const name = logixController(yaml);
      if (name?.toLowerCase() === controller.toLowerCase()) out.push(dir);
      else if (!name && declaresLogixTarget(yaml)) unnamed.push(dir);
    } catch {
      // gone meanwhile
    }
  }
  return (out.length > 0 ? out : unnamed).sort();
}

export function codeChangeNotice(state: vscode.Memento, read: LogixRead): CodeChangeNotice {
  const notice = new CodeChangeNotice({
    projects: projectsNaming,
    ask: async () => notifyInfo(CODE_CHANGED, PULL, NOT_NOW),
    pull: async (projects) => {
      const dir = projects.length === 1 ? projects[0] : await vscode.window.showQuickPick(projects, { placeHolder: "Which project takes the controller's logic?" });
      if (dir) await read.read(vscode.Uri.file(dir));
    },
    idle: () => read.idle(),
    answered: (controller) => state.get<string>(ANSWERED + controller),
    remember: (controller, id) => void state.update(ANSWERED + controller, id),
    took: (controller) => state.get<string>(TOOK + controller),
    noteTook: (controller, id) => void state.update(TOOK + controller, id),
  });
  read.onPull = () => notice.pulling();
  return notice;
}
