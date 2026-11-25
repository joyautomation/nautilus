// Exercise the installed extension, including its runtime dependencies and
// all four webview outputs. No VS Code GUI or marketplace access is needed.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { createRequire } = require("node:module");
const root = process.argv[2];
const manifest = require(path.join(root, "package.json"));
assert.equal(`${manifest.publisher}.${manifest.name}`, "joyauto.vscode-iec");
assert.ok(fs.statSync(path.resolve(root, manifest.main)).size > 0);
for (const file of [
  "media/dist/fbd-flow.js", "media/dist/fbd-flow.css",
  "media/dist/mimic-editor.js", "media/dist/mimic-editor.css",
  "media/dist/scene-editor.js", "media/dist/scene-editor.css",
  "media/dist/diagram-export.cjs",
  ...manifest.contributes.grammars.map(grammar => grammar.path),
]) {
  assert.ok(fs.statSync(path.join(root, file)).size > 0, file);
}
const fromExtension = createRequire(path.join(root, manifest.main));
fromExtension.resolve("vscode-languageclient/node");
assert.ok(fromExtension("esbuild").transformSync("let value: number = 1", { loader: "ts" }).code);
assert.ok(require(path.join(root, "media/dist/diagram-export.cjs")));
