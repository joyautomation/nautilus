// Plain-Node tests for the online-edit confirmation wording (no vscode
// dependency). Run via `npm test` (compiles then executes with node:test).

import { test } from "node:test";
import * as assert from "node:assert/strict";
import {
  downloadConfirmMessage,
  downloadPreview,
  downloadResult,
  forceDownloadConfirmMessage,
  pullPlan,
  rollbackConfirmMessage,
} from "./programSync";

const URL = "http://plant-line-3.local:8080";

test("downloadConfirmMessage names the controller, the program/POU, and its current hash", () => {
  const msg = downloadConfirmMessage(URL, "main.st", "Main", "abc123");
  assert.match(msg, /Download/);
  assert.match(msg, /main\.st \(Main\)/);
  assert.match(msg, new RegExp(URL.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  assert.match(msg, /abc123/);
});

test("downloadConfirmMessage falls back to the file name alone when the POU is unknown", () => {
  const msg = downloadConfirmMessage(URL, "main.st", "", "abc123");
  assert.match(msg, /Download main\.st to/);
  assert.doesNotMatch(msg, /\(\)/);
});

test("forceDownloadConfirmMessage is just as explicit about the target as the modal it replaces", () => {
  const msg = forceDownloadConfirmMessage(URL, "main.st", "Main", "baseHash mismatch");
  assert.match(msg, /main\.st \(Main\)/);
  assert.match(msg, new RegExp(URL.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
  assert.match(msg, /baseHash mismatch/);
});

test("rollbackConfirmMessage names the program and the controller", () => {
  assert.equal(rollbackConfirmMessage(URL, "Main"), `Roll back Main on ${URL} to the previous program?`);
});

test("rollbackConfirmMessage falls back to a generic label when the POU is unknown", () => {
  assert.equal(rollbackConfirmMessage(URL, ""), `Roll back the program on ${URL} to the previous program?`);
});

// ── Pull over the program file's editor state (#140) ────────────────────

test("pullPlan: a file that is not open is written to disk, with the plain confirmation", () => {
  const p = pullPlan("plant.st", "closed");
  assert.equal(p.message, "Overwrite plant.st with the controller's program?");
  assert.equal(p.overwrite, "Pull and overwrite");
  assert.equal(p.showDiff, undefined);
  assert.equal(p.write, "disk");
});

test("pullPlan: an open, clean file goes through the buffer so the editor shows the pull", () => {
  const p = pullPlan("plant.st", "clean");
  assert.equal(p.message, "Overwrite plant.st with the controller's program?");
  assert.doesNotMatch(p.message, /unsaved/);
  assert.equal(p.overwrite, "Pull and overwrite");
  assert.equal(p.showDiff, undefined);
  assert.equal(p.write, "buffer");
});

test("pullPlan: a dirty buffer is named, says its edits will be lost, and is never written under", () => {
  const p = pullPlan("plant.st", "dirty");
  assert.equal(
    p.message,
    "plant.st has unsaved edits. Overwrite the editor and the file with the controller's program? Your edits will be lost."
  );
  assert.equal(p.overwrite, "Overwrite");
  assert.equal(p.showDiff, "Show Diff");
  assert.equal(p.write, "buffer");
});

// ── What a download restarts, previewed by the controller's dry run (#1661) ──

test("downloadPreview names the global instances first, then counts the locals", () => {
  const p = downloadPreview(200, { dryRun: true, instanceResets: ["Mix1", "Mix2"], resets: ["a", "b", "c"] });
  assert.equal(p.line, "These global instances restart at their declarations: Mix1, Mix2 (and 3 local variables).");
  assert.equal(p.refused, undefined);
  assert.equal(
    downloadPreview(200, { dryRun: true, instanceResets: ["Mix1"] }).line,
    "These global instances restart at their declarations: Mix1."
  );
});

test("downloadPreview with only locals, or nothing, says so", () => {
  assert.equal(downloadPreview(200, { dryRun: true, resets: ["a"] }).line, "1 local variable restarts at its initial value.");
  assert.equal(downloadPreview(200, { dryRun: true, resets: ["a", "b"] }).line, "2 local variables restart at their initial values.");
  assert.equal(downloadPreview(200, { dryRun: true }).line, "All state carries over.");
});

test("downloadPreview never shows an empty list when the dry run did not answer what it would do", () => {
  const cannot = "What this download restarts could not be previewed.";
  // An older controller ignores dryRun: it would have SWAPPED, answering
  // without dryRun: true. Treated as unknown, never as "nothing restarts".
  assert.equal(downloadPreview(200, { hash: "abc" } as never).line, cannot);
  assert.equal(downloadPreview(undefined, undefined).line, cannot); // network error
  assert.equal(downloadPreview(503, { error: "switching over" }).line, cannot);
  assert.equal(downloadPreview(500, undefined).line, cannot);
});

test("downloadPreview passes on the controller's refusal of the download", () => {
  const p = downloadPreview(422, { error: "the edit changes block Cnt, which the global instance Mix1 holds" });
  assert.equal(p.refused, "the edit changes block Cnt, which the global instance Mix1 holds");
});

test("downloadResult names restarted global instances and reset locals", () => {
  assert.equal(
    downloadResult("abc", ["n"], ["Mix1"]),
    "nautilus: online edit live (abc) · restarted global instances: Mix1 · reset: n — commit the file to keep it"
  );
  assert.equal(downloadResult("abc", [], undefined), "nautilus: online edit live (abc) · all state carried — commit the file to keep it");
});
