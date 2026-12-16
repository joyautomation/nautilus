import { test } from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";
import { bodyAttrs } from "./webviewBody";

test("bodyAttrs: take-focus only when asked", () => {
  assert.equal(bodyAttrs({}), "");
  assert.equal(bodyAttrs({ forwardKeys: true }), ' data-forward-keys="1"');
  assert.equal(bodyAttrs({ takeFocus: true }), ' data-take-focus="1"');
});

// Only the Logix routine panel (Active column, user's own action) takes
// focus; fbdPreview opens beside the text editor with preserveFocus.
test("only logixView.ts passes takeFocus", () => {
  const src = path.join(__dirname, "..", "src");
  const users = fs.readdirSync(src).filter((f) => f.endsWith(".ts") && !f.endsWith(".test.ts") &&
    /takeFocus: true/.test(fs.readFileSync(path.join(src, f), "utf8")));
  assert.deepEqual(users, ["logixView.ts"]);
});
