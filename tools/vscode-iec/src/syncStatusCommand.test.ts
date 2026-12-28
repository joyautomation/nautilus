import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";

// onlineEdit.ts needs vscode, so its source is read. A poll that reset the
// status item's command before its awaits made a click on "changed outside,
// not pulled" open the diff while the poll was in flight.
test("the sync status poll leaves the item's command alone until it knows the state", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "src", "onlineEdit.ts"), "utf8");
  const start = src.indexOf("async refreshStatusInner(");
  assert.ok(start >= 0, "refreshStatusInner is gone");
  const firstAwait = src.indexOf("await ", start);
  assert.ok(!src.slice(start, firstAwait).includes("status.command"));
});
