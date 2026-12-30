// Hands a prompt to the person's AI tool: opens the chat with it, or copies
// it when no chat command is there.
import * as vscode from "vscode";

export async function openPrompt(prompt: string, log: (line: string) => void): Promise<void> {
  const commands = new Set(await vscode.commands.getCommands(true));
  if (commands.has("workbench.action.chat.open")) {
    try {
      await vscode.commands.executeCommand("workbench.action.chat.open", { query: prompt, isPartialQuery: true });
      return;
    } catch (err) {
      log("chat.open failed: " + String(err));
    }
  }
  await vscode.env.clipboard.writeText(prompt);
  if (commands.has("claude-vscode.sidebar.open")) {
    void vscode.window.showInformationMessage("nautilus: the prompt is on the clipboard — paste it into Claude Code.");
    await vscode.commands.executeCommand("claude-vscode.sidebar.open");
  } else {
    void vscode.window.showInformationMessage("nautilus: the prompt is on the clipboard — paste it into your AI chat (Copilot Chat, Claude Code, …).");
  }
}
