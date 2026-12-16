import { test } from "node:test";
import * as fs from "node:fs";
import * as path from "node:path";
import * as assert from "node:assert/strict";
import { connectTarget } from "./connectSave";

test("Connect writes the workspace setting in a trusted folder", () => {
  assert.equal(connectTarget(true, true), "workspace");
});

test("Connect writes to no target in an untrusted folder", () => {
  assert.equal(connectTarget(false, true), "refuse");
});

test("Connect with no folder open still uses the user setting", () => {
  assert.equal(connectTarget(true, false), "global");
  assert.equal(connectTarget(false, false), "global");
});

// The command must take the answer from connectTarget before it asks for a
// URL, and never fall back to a target of its own.
test("the connect command refuses before it asks, and writes only the chosen target", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "src", "extension.ts"), "utf8");
  const body = src.slice(src.indexOf('"nautilus.connect"'), src.indexOf('"nautilus.setValue"'));
  assert.match(body, /connectTarget\(vscode\.workspace\.isTrusted/);
  assert.ok(body.indexOf("connectTarget(") < body.indexOf("createQuickPick"));
  assert.match(body, /"refuse"/);
  assert.equal((body.match(/cfg\.update\(/g) ?? []).length, 1);
});
