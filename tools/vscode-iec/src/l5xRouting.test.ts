// The ladder view serves two completely different kinds of file — nautilus
// .ld source and Rockwell .L5X exports — and the ONLY thing that
// distinguishes them downstream is which CLI verb produced the model. Get
// this dispatch wrong and an L5X is handed to `naut ld graph`, which
// reports a parse error on XML and looks like a broken reader.

import { strict as assert } from "node:assert";
import { test } from "node:test";
import { graphArgs, isL5X, noLadderNote } from "./l5xRouting";

test("isL5X recognises the export regardless of case", () => {
  for (const p of ["/w/DemoLine.L5X", "/w/demoline.l5x", "C:\\w\\A.L5x"]) {
    assert.equal(isL5X(p), true, p);
  }
  for (const p of ["/w/main.ld", "/w/main.st", "/w/l5x.ld", undefined]) {
    assert.equal(isL5X(p), false, String(p));
  }
});

test("an L5X routes to `logix graph`, nautilus source to `ld graph`", () => {
  assert.deepEqual(graphArgs("/w/DemoLine.L5X"), ["logix", "graph", "-aois", "-"]);
  assert.deepEqual(graphArgs("/w/main.ld"), ["ld", "graph", "-", "/w/main.ld"]);
});

// An untitled buffer has no path; it is nautilus source by definition
// (an L5X is always a file on disk), so it must not lose the ld verb.
test("no path still graphs as nautilus ladder", () => {
  assert.deepEqual(graphArgs(undefined), ["ld", "graph", "-"]);
});

// The L5X form takes no trailing path: `logix graph -` reads the whole
// controller from stdin, and a second argument there is a ROUTINE
// selector, so passing the file path would silently select nothing.
test("the L5X form never passes a path as a routine selector", () => {
  const args = graphArgs("/w/DemoLine.L5X");
  assert.equal(args[args.length - 1], "-", "stdin must be the last argument: anything after it is a routine selector");
  assert.ok(!args.some((a) => a.includes("DemoLine")), "the path must not appear");
});

// An L5X with nothing to draw as ladder opens as text with a note naming
// what it is, never as a red "no RLL routines (have: )" (names made up).
test("a hardware-only export opens as text, named as the hardware configuration", () => {
  const note = noLadderNote(
    { error: "l5x: no routines to draw: this export is a hardware configuration (controller Rig (1756-L83E), 2 modules)", kind: "no-ladder", routines: 0 },
    "hardware.L5X"
  );
  assert.ok(note);
  assert.match(note!, /hardware\.L5X is a hardware configuration/);
  assert.match(note!, /target\.logix/);
  assert.match(note!, /Studio 5000/);
});

test("an export of other languages only says which, and opens as text", () => {
  const note = noLadderNote(
    { error: "l5x: no ladder routines to draw: this export holds Main/Flow (FBD), open them from the Logix outline (controller Rig (1756-L83E), 0 modules)", kind: "no-ladder", routines: 1 },
    "flow.L5X"
  );
  assert.equal(note, "nautilus: flow.L5X: no ladder routines to draw: this export holds Main/Flow (FBD), open them from the Logix outline (controller Rig (1756-L83E), 0 modules). Opened as text.");
});

test("any other graph error is not a fallback", () => {
  assert.equal(noLadderNote({ error: "l5x: parse error at line 3" }, "x.L5X"), undefined);
  assert.equal(noLadderNote({}, "x.L5X"), undefined);
});
