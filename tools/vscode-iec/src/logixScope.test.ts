// A Logix ST routine's names read in its scope, never a namesake's.

import { strict as assert } from "node:assert";
import { test } from "node:test";
import { scopedValues } from "./logixScope";
import { cursorWritable, pillWritable, scanIdentifiers } from "./scan";

const values = new Map<string, unknown>([
  ["count", 99],
  ["mainprogram_count", 4],
  ["flowraw", 5.5],
  ["mainprogram_tankscale", { Raw: 8.5, Span: null, Count: 1 }],
  ["bank", [{ Raw: 10 }, { Raw: 11 }]],
  ["aux_count", 7],
]);

test("a program routine reads its own tags over a controller namesake, and controller tags", () => {
  const v = scopedValues(values, "Program:MainProgram", ["Count", "TankScale"])!;
  assert.equal(v.get("count"), 4);
  assert.equal(v.get("flowraw"), 5.5);
  assert.deepEqual(v.get("tankscale"), { Raw: 8.5, Span: null, Count: 1 });
  assert.equal(scopedValues(values, "Program:Aux", ["Count"])!.get("count"), 7);
  assert.equal(scopedValues(values, "Program:Other", [])!.get("count"), 99, "the program declares no Count: the controller's");
});

// The review's should-fix: a name the program declares is its own tag even
// when serve does not serve it — it shows nothing, never the controller
// namesake. And a program called Main does not see Main_Sub's tags.
test("a declared but unserved program tag shows nothing, not the namesake", () => {
  const v = scopedValues(values, "Program:Other", ["Count"])!;
  assert.equal(v.has("count"), false);
  const w = new Map<string, unknown>([["main_sub_x", 1], ["x", 2]]);
  assert.equal(scopedValues(w, "Program:Main", [])!.get("x"), 2, "Main_Sub's X is not Main's");
});
test("an AOI routine reads the picked instance's members, and nothing without one", () => {
  const v = scopedValues(values, "AOI:Scaler@MainProgram_TankScale")!;
  assert.equal(v.get("raw"), 8.5);
  assert.equal(v.get("count"), 1, "the member, not the controller's Count");
  assert.equal(v.get("span"), null, "a refused member stays blank");
  assert.equal(v.has("flowraw"), false, "no controller tags inside an AOI");
  assert.equal(scopedValues(values, "AOI:Scaler@Bank[1]")!.get("raw"), 11);
  assert.equal(scopedValues(values, "AOI:Scaler"), undefined, "no instance: no values");
  assert.equal(scopedValues(values, "AOI:Scaler@Ghost"), undefined, "an instance not served");
  assert.equal(scopedValues(values, "AOI:Scaler@Bank[9]"), undefined);
});

// The controller's `retain` is served as `retain_` inside a structure.
test("a Logix routine's text finds a member whose name is an IEC keyword", () => {
  const w = new Map<string, unknown>([["line_m1", { retain_: 7, Id: 1 }]]);
  const inst = scopedValues(w, "AOI:Keep@Line_m1")!;
  assert.deepEqual(scanIdentifiers("N := retain + Id;", inst, true).map((s) => [s.path, s.value]), [["retain", 7], ["Id", 1]]);
  const prog = scopedValues(w, "Program:Line", ["m1"])!;
  assert.deepEqual(scanIdentifiers("N := m1.Retain;", prog, true).map((s) => [s.path, s.value]), [["m1.Retain", 7]]);
  assert.equal(scanIdentifiers("N := m1.retain;", prog)[0].path, "m1", "nautilus source names what is served");
});

// A pill in a Logix routine offers no live write: Set value / Force by the
// bare name would reach a namesake tag, not the one the pill shows.
test("no live-write links in a Logix routine; as before elsewhere", () => {
  assert.equal(pillWritable("", true, "Count"), false, "a Logix routine");
  assert.equal(pillWritable("", undefined, "Count"), true, "program text");
  assert.equal(pillWritable("", false, "P101.Speed"), true, "a member path in program text");
  assert.equal(pillWritable("tank.", undefined, "prev"), false, "an FB body's member");
  assert.equal(pillWritable("", undefined, "Hist[2]"), false, "an indexed path");
});

// The review's must-fix: Set value / Force / Toggle bit run without a tag
// take the word under the cursor — never in a Logix routine.
test("no cursor-word writes in a Logix routine", () => {
  assert.equal(cursorWritable({ uri: { scheme: "nautilus-logix" }, languageId: "logix-st" }), false);
  assert.equal(cursorWritable({ uri: { scheme: "file" }, languageId: "iec-st" }), true);
  assert.equal(cursorWritable({ uri: { scheme: "file" }, languageId: "iec-ld" }), true);
});
