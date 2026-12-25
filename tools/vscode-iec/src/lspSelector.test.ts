import { test } from "node:test";
import assert from "node:assert/strict";
import { LSP_DOCUMENT_SELECTOR } from "./lspSelector";

const takes = (scheme: string, language: string) =>
  LSP_DOCUMENT_SELECTOR.some((f) => (!f.scheme || f.scheme === scheme) && f.language === language);

test("the language server gets the files being edited", () => {
  for (const lang of ["iec-st", "iec-fbd", "iec-ld", "iec-sfc", "yaml", "plaintext"]) {
    assert.ok(takes("file", lang), `file ${lang}`);
    assert.ok(takes("untitled", lang), `untitled ${lang}`);
  }
});

test("it gets no copy of a file: a diff's old side, a pull request's, a compare", () => {
  for (const scheme of ["git", "gitfs", "pr", "review", "vscode-local-history", "nautilus-remote", "nautilus-local"]) {
    for (const lang of ["iec-st", "iec-fbd", "iec-ld", "iec-sfc", "yaml", "plaintext"]) {
      assert.ok(!takes(scheme, lang), `${scheme} ${lang}`);
    }
  }
});
