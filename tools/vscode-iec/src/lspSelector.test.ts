import { test } from "node:test";
import assert from "node:assert/strict";
import { LSP_DOCUMENT_SELECTOR, LSP_MIDDLEWARE } from "./lspSelector";

/** What of open, change and close reaches the server for a scheme. */
async function sent(scheme: string): Promise<string[]> {
  const got: string[] = [];
  const doc = { uri: { scheme } };
  await LSP_MIDDLEWARE.didOpen(doc, async () => void got.push("open"));
  await LSP_MIDDLEWARE.didChange({ document: doc }, async () => void got.push("change"));
  await LSP_MIDDLEWARE.didClose(doc, async () => void got.push("close"));
  return got;
}

test("the selector leaves no filesystem out", () => {
  for (const f of LSP_DOCUMENT_SELECTOR) assert.equal((f as { scheme?: string }).scheme, undefined);
});

test("a file anywhere reaches the server, on a filesystem nobody listed too", async () => {
  for (const scheme of ["file", "untitled", "vscode-vfs", "sftp", "github", "some-new-fs"]) {
    assert.deepEqual(await sent(scheme), ["open", "change", "close"], scheme);
  }
});

test("a read-only copy does not: a diff's old side, a pull request's, a compare", async () => {
  for (const scheme of ["git", "gitfs", "vscode-local-history", "pr", "review", "nautilus-controller", "nautilus-workspace"]) {
    assert.deepEqual(await sent(scheme), [], scheme);
  }
});
