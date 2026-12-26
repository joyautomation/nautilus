// The item and question presetChangeLogic.ts shows, in VS Code.

import * as vscode from "vscode";
import { projectsNaming } from "./codeChange";
import { NOT_NOW, PresetNotice, UPDATE, itemText, itemTooltip } from "./presetChangeLogic";
import { LogixRead } from "./logixRead";
import { mirrorStatus, notifyInfo } from "./testHooks";

const DISMISSED = "nautilus.logix.presetChange.";
export const PRESET_CHANGE_COMMAND = "nautilus.logix.presetChange";

/** The item's text while it shows, for the end-to-end suite. */
let shownText: string | undefined;
export function presetItemText(): string | undefined {
  return shownText;
}

export function presetNotice(context: vscode.ExtensionContext, read: LogixRead): PresetNotice {
  const state = context.workspaceState;
  const item = vscode.window.createStatusBarItem("nautilus.logix.presets", vscode.StatusBarAlignment.Left, 0);
  item.name = "nautilus: Logix presets";
  item.command = PRESET_CHANGE_COMMAND;
  const notice = new PresetNotice({
    projects: projectsNaming,
    show: (c) => {
      if (c) {
        item.text = itemText(c);
        item.tooltip = itemTooltip(c);
        item.show();
      } else item.hide();
      shownText = c ? item.text : undefined;
      mirrorStatus(item, "logixPresets", !!c);
    },
    ask: async (text) => notifyInfo(text, UPDATE, NOT_NOW),
    pull: async (projects) => {
      const dir = projects.length === 1 ? projects[0] : await vscode.window.showQuickPick(projects, { placeHolder: "Which project takes the controller's presets?" });
      if (dir) await read.read(vscode.Uri.file(dir));
    },
    dismissed: (controller) => state.get<string>(DISMISSED + controller),
    dismiss: (controller, id) => void state.update(DISMISSED + controller, id),
    forget: (controller) => void state.update(DISMISSED + controller, undefined),
  });
  // A pull by any way (this item's Update, the rung question's Pull, the
  // command) tells the rung notice and this one; codeChangeNotice set its
  // part of onPull first.
  const before = read.onPull;
  read.onPull = () => {
    const done = before();
    return (controller) => {
      done(controller);
      notice.pulled(controller);
    };
  };
  context.subscriptions.push(item, vscode.commands.registerCommand(PRESET_CHANGE_COMMAND, () => notice.click()));
  return notice;
}
