// VS Code's side of the logixd agent token (logixTokenLogic.ts): where it is
// kept, the password box, and "Forget Logix Agent Token". This is not
// nautilus.token, which is a nautilus controller's and goes over HTTP
// (apiAuth.ts).

import * as vscode from "vscode";
import { TokenDeps } from "./logixTokenLogic";
import { notifyInfo } from "./testHooks";

const SECRET = "nautilus.logixToken:";
/** The URLs a token is kept for (SecretStorage cannot list its keys in the
 * oldest VS Code the extension supports). */
const INDEX = "nautilus.logixToken.agents";

let context: vscode.ExtensionContext | undefined;

const agents = (): string[] => context?.globalState.get<string[]>(INDEX) ?? [];

export function initLogixToken(c: vscode.ExtensionContext): void {
  context = c;
  c.subscriptions.push(vscode.commands.registerCommand("nautilus.logix.forgetToken", forget));
}

export function tokenDeps(): TokenDeps {
  return {
    env: process.env,
    trusted: () => vscode.workspace.isTrusted,
    get: async (url) => context?.secrets.get(SECRET + url),
    save: async (url, token) => {
      if (!context) return;
      await context.secrets.store(SECRET + url, token);
      if (!agents().includes(url)) await context.globalState.update(INDEX, [...agents(), url]);
    },
    ask: async (url, replacing) =>
      vscode.window.showInputBox({
        title: `Logix agent token for ${url}`,
        prompt: (replacing ? "The agent refused the saved token. " : "The agent wants a token. ") + "Paste the contents of %ProgramData%\\logixd\\logixd.token from its machine. It is kept in VS Code's secret storage.",
        password: true,
        ignoreFocusOut: true,
      }),
  };
}

async function forget(): Promise<void> {
  const known = agents();
  if (known.length === 0) {
    void notifyInfo("nautilus: no Logix agent token is saved");
    return;
  }
  const url = known.length === 1 ? known[0] : await vscode.window.showQuickPick(known, { title: "Forget the token for which Logix agent?" });
  if (!url || !context) return;
  await context.secrets.delete(SECRET + url);
  await context.globalState.update(
    INDEX,
    agents().filter((u) => u !== url)
  );
  void notifyInfo(`nautilus: forgot the token for ${url}. A \`naut logix serve\` started with it keeps it until it is stopped.`);
}
