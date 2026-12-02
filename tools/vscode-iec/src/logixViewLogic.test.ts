// The Logix tree is how a Logix programmer finds a routine, so it has to
// hold every routine in every language — the view it replaces drew ladder
// only, and a program written in FBD looked like one NOP rung.

import { strict as assert } from "node:assert";
import { test } from "node:test";
import {
  Outline,
  TreeNode,
  buildTree,
  drawable,
  aoiOf,
  graphFailure,
  inInstance,
  instanceChoices,
  resolveInstance,
  servedName,
  modelMessage,
  notDrawnMessage,
  outlineArgs,
  routineArgs,
  routinePicks,
  routineTitle,
  viewOf,
} from "./logixViewLogic";

// Modelled on `naut logix graph --list lang/l5x/testdata/logixview.L5X`,
// with an SFC routine added (the fixture has none) so "not drawn" is tested.
const outline: Outline = {
  controller: "ViewDemo",
  tasks: [
    { name: "MainTask", type: "CONTINUOUS", programs: ["MainProgram"] },
    { name: "Fast", type: "PERIODIC", rateMs: 10, programs: ["aux"] },
  ],
  programs: [
    {
      name: "MainProgram",
      main: "MainRoutine",
      routines: [
        { name: "FlowLogic", type: "FBD", ref: "Program:MainProgram/FlowLogic", line: 162 },
        { name: "MainRoutine", type: "RLL", ref: "Program:MainProgram/MainRoutine", line: 150 },
        { name: "Totals", type: "ST", ref: "Program:MainProgram/Totals", line: 204 },
      ],
    },
    {
      name: "Aux",
      main: "Sequence",
      routines: [
        { name: "Sequence", type: "SFC", ref: "Program:Aux/Sequence", line: 240 },
        { name: "Tally", type: "RLL", ref: "Program:Aux/Tally", line: 245 },
      ],
    },
    { name: "Spare", main: "Main", disabled: true, routines: [{ name: "Main", type: "RLL", ref: "Program:Spare/Main", line: 258 }] },
  ],
  aois: [
    {
      name: "Scaler",
      revision: "1.0",
      routines: [
        { name: "Logic", type: "RLL", ref: "AOI:Scaler/Logic", line: 42 },
        { name: "Prescan", type: "ST", ref: "AOI:Scaler/Prescan", line: 59 },
      ],
      instances: [{ tag: "FlowScale" }, { tag: "TankScale", scope: "Program:MainProgram" }],
    },
  ],
};

function routinesUnder(nodes: TreeNode[]): string[] {
  return nodes.flatMap((n) => (n.kind === "routine" ? [n.routine.ref] : routinesUnder(n.children)));
}

test("the tree lists every routine in every language, AOIs included", () => {
  const refs = routinesUnder(buildTree(outline)).sort();
  assert.deepEqual(refs, [
    "AOI:Scaler/Logic",
    "AOI:Scaler/Prescan",
    "Program:Aux/Sequence",
    "Program:Aux/Tally",
    "Program:MainProgram/FlowLogic",
    "Program:MainProgram/MainRoutine",
    "Program:MainProgram/Totals",
    "Program:Spare/Main",
  ]);
});

test("tasks hold their programs in scan order; unscheduled programs and AOIs get folders", () => {
  const tree = buildTree(outline);
  assert.deepEqual(
    tree.map((n) => n.label),
    ["Tasks", "Unscheduled Programs", "Add-On Instructions"]
  );
  const tasks = tree[0].kind === "folder" ? tree[0].children : [];
  assert.deepEqual(
    tasks.map((t) => [t.label, t.kind === "task" ? t.description : "", t.kind === "task" ? t.children.map((p) => p.label) : []]),
    [
      ["MainTask", "Continuous", ["MainProgram"]],
      // A task names its programs case-insensitively, as Logix does.
      ["Fast", "Periodic, 10 ms", ["Aux"]],
    ]
  );
  const spare = tree[1].kind === "folder" ? tree[1].children[0] : undefined;
  assert.equal(spare?.label, "Spare");
  assert.equal(spare?.kind === "program" ? spare.description : "", "disabled");
  const aoi = tree[2].kind === "folder" ? tree[2].children[0] : undefined;
  assert.equal(aoi?.kind === "aoi" ? aoi.description : "", "v1.0");
});

test("a program lists its main routine first and marks it", () => {
  const tasks = buildTree(outline)[0];
  const main = tasks.kind === "folder" && tasks.children[0].kind === "task" ? tasks.children[0].children[0] : undefined;
  const rs = main && main.kind === "program" ? main.children : [];
  assert.deepEqual(
    rs.map((r) => (r.kind === "routine" ? [r.label, r.description, r.main] : [])),
    [
      ["MainRoutine", "RLL · main", true],
      ["FlowLogic", "FBD", false],
      ["Totals", "ST", false],
    ]
  );
});

test("no tasks and no AOIs: no empty folders", () => {
  const tree = buildTree({ controller: "X", tasks: [], programs: [{ name: "P", routines: [] }], aois: [] });
  assert.deepEqual(tree.map((n) => n.label), ["Unscheduled Programs"]);
});

test("the picker offers every routine, owner-qualified, saying what cannot be drawn", () => {
  const picks = routinePicks(outline).map((p) => [p.label, p.description]);
  assert.deepEqual(picks, [
    ["MainProgram/FlowLogic", "FBD"],
    ["MainProgram/MainRoutine", "RLL"],
    ["MainProgram/Totals", "ST"],
    ["Aux/Sequence", "SFC · not drawn yet"],
    ["Aux/Tally", "RLL"],
    ["Spare/Main", "RLL"],
    ["AOI:Scaler/Logic", "RLL"],
    ["AOI:Scaler/Prescan", "ST"],
  ]);
});

test("ladder, FBD and ST are shown, each by its own view; SFC not yet", () => {
  assert.equal(viewOf("RLL"), "ld");
  assert.equal(viewOf("rll"), "ld");
  assert.equal(viewOf("FBD"), "fbd");
  assert.equal(viewOf("fbd"), "fbd");
  assert.equal(viewOf("ST"), "st");
  assert.equal(viewOf("st"), "st");
  for (const t of ["SFC", ""]) {
    assert.equal(viewOf(t), undefined, t);
    assert.equal(drawable(t), false, t);
  }
  assert.equal(drawable("ST"), true);
  const sfc = outline.programs[1].routines[0];
  assert.match(notDrawnMessage(sfc), /Aux\/Sequence is Sequential Function Chart \(SFC\)/);
});
// The FBD preview takes a "model" message and the ladder view an
// "ldModel"; both read-only, and what was drawn is counted for the caller.
test("a routine's model goes to its own view, read-only", () => {
  const fbd = modelMessage("FBD", { nodes: [{}, {}, {}] }, "t");
  assert.deepEqual(fbd, { message: { type: "model", model: { nodes: [{}, {}, {}] }, title: "t", readOnly: true }, drawn: { elements: 3 } });
  const ld = modelMessage("RLL", { rungs: [{}] }, "t");
  assert.deepEqual(ld, { message: { type: "ldModel", model: { rungs: [{}] }, title: "t", readOnly: true }, drawn: { rungs: 1 } });
  assert.deepEqual(modelMessage("FBD", {}, "t").drawn, { elements: 0 });
});

test("titles drop Program: but keep AOI:", () => {
  assert.equal(routineTitle(outline.programs[0].routines[1]), "MainProgram/MainRoutine");
  assert.equal(routineTitle(outline.aois[0].routines[0]), "AOI:Scaler/Logic");
});

// Go's flag package stops at the first positional: -aois after "-" would
// be taken as the routine and the real ref as an extra argument.
test("CLI arguments put flags before the positionals", () => {
  assert.deepEqual(outlineArgs(), ["logix", "graph", "--list", "-"]);
  assert.deepEqual(routineArgs("AOI:Scaler/Logic"), ["logix", "graph", "-aois", "-", "AOI:Scaler/Logic"]);
});

// An older naut has no --list: say to update, not Go's flag error.
test("an older naut is told to update", () => {
  const old = "flag provided but not defined: -list\nUsage of logix graph:\n  -aois\n";
  assert.match(graphFailure(old, "exit 2"), /needs a newer naut/);
  assert.match(graphFailure("flag provided but not defined: -aois\n", "exit 2"), /needs a newer naut/);
  assert.equal(graphFailure("naut logix graph: something else\n", "exit 1"), "naut logix graph: something else");
  assert.equal(graphFailure("", "exit 1"), "exit 1");
});

// Studio lists a program under every task that scans it.
test("a program scanned by two tasks appears under both", () => {
  const two: Outline = {
    controller: "X",
    tasks: [
      { name: "A", type: "PERIODIC", rateMs: 50, programs: ["P"] },
      { name: "B", type: "EVENT", programs: ["P"] },
    ],
    programs: [{ name: "P", routines: [{ name: "R", type: "RLL", ref: "Program:P/R", line: 1 }] }],
    aois: [],
  };
  const tree = buildTree(two);
  assert.deepEqual(tree.map((n) => n.label), ["Tasks"]);
  const tasks = tree[0].kind === "folder" ? tree[0].children : [];
  assert.deepEqual(
    tasks.map((t) => [t.label, t.kind === "task" ? t.description : "", t.kind === "task" ? t.children.map((p) => p.label) : []]),
    [
      ["A", "Periodic, 50 ms", ["P"]],
      ["B", "Event", ["P"]],
    ]
  );
});

// The tag store serves a program's tag as Program_Tag (eip.Ident, which
// `naut logix serve` uses): the instance context has to name it that way.
test("servedName follows eip.Ident", () => {
  assert.equal(servedName("FlowScale"), "FlowScale");
  assert.equal(servedName("TankScale", "Program:MainProgram"), "MainProgram_TankScale");
  assert.equal(servedName("A__B", "Program:P-1"), "P_1_A_B");
  assert.equal(servedName("_x_"), "x");
  assert.equal(servedName("9Lives"), "Tag_9Lives");
});

test("an AOI's instances, an array's elements each one", () => {
  const o: Outline = {
    ...outline,
    aois: [{ name: "Scaler", routines: [], instances: [{ tag: "FlowScale" }, { tag: "TankScale", scope: "Program:MainProgram" }, { tag: "Bank", dims: "2" }] }],
  };
  assert.deepEqual(instanceChoices(o, "scaler"), [
    { label: "FlowScale", served: "FlowScale" },
    { label: "MainProgram.TankScale", served: "MainProgram_TankScale" },
    { label: "Bank[0]", served: "Bank[0]" },
    { label: "Bank[1]", served: "Bank[1]" },
  ]);
  assert.deepEqual(instanceChoices(o, "Nope"), []);
  assert.deepEqual(instanceChoices(undefined, "Scaler"), []);
  const big: Outline = { ...outline, aois: [{ name: "S", routines: [], instances: [{ tag: "B", dims: "1000" }] }] };
  assert.equal(instanceChoices(big, "S").length, 64, "a picker of thousands helps nobody");
});

test("aoiOf names an AOI routine's AOI, and nothing for a program's", () => {
  assert.equal(aoiOf(outline.aois[0].routines[0]), "Scaler");
  assert.equal(aoiOf(outline.programs[0].routines[0]), undefined);
});

// Read in an instance's context, the model's AOI scope names the instance;
// without one it is left alone, so it shows no values at all.
test("inInstance scopes a ladder's rungs and an FBD model to the instance", () => {
  const ld = { rungs: [{ scope: "AOI:Scaler", n: 1 }, { scope: "aoi:scaler" }, { scope: "Program:Main" }] };
  assert.deepEqual(inInstance(ld, "Scaler", "MainProgram_TankScale"), {
    rungs: [
      { scope: "AOI:Scaler@MainProgram_TankScale", n: 1 },
      { scope: "AOI:Scaler@MainProgram_TankScale" },
      { scope: "Program:Main" },
    ],
  });
  assert.deepEqual(inInstance({ scope: "AOI:Scaler", nodes: [] }, "Scaler", "FlowScale"), { scope: "AOI:Scaler@FlowScale", nodes: [] });
  assert.equal(inInstance(ld, "Scaler", undefined), ld, "no instance: unchanged");
  assert.deepEqual(inInstance({ scope: "AOI:Other" }, "Scaler", "X"), { scope: "AOI:Other" }, "another AOI's scope stays");
});

// A pick outlives nothing it should not: once the L5X no longer has that
// instance it is dropped (another tag may carry its name now); with one
// instance left that one is read; unknown outline keeps the pick.
test("resolveInstance keeps a pick the project still has, and only that", () => {
  const two: Outline = { ...outline, aois: [{ name: "Scaler", routines: [], instances: [{ tag: "FlowScale" }, { tag: "TankScale", scope: "Program:MainProgram" }] }] };
  const one: Outline = { ...outline, aois: [{ name: "Scaler", routines: [], instances: [{ tag: "FlowScale" }] }] };
  const tank = { label: "MainProgram.TankScale", served: "MainProgram_TankScale" };
  assert.deepEqual(resolveInstance(tank, two, "Scaler"), tank);
  assert.equal(resolveInstance(undefined, two, "Scaler"), undefined, "two and none picked: none");
  assert.deepEqual(resolveInstance(undefined, one, "Scaler"), { label: "FlowScale", served: "FlowScale" }, "the only one");
  assert.deepEqual(resolveInstance(tank, one, "Scaler"), { label: "FlowScale", served: "FlowScale" }, "a pick gone: the only one left");
  const none: Outline = { ...outline, aois: [{ name: "Scaler", routines: [], instances: [] }] };
  assert.equal(resolveInstance(tank, none, "Scaler"), undefined, "a pick gone and nothing left: none");
  assert.deepEqual(resolveInstance(tank, undefined, "Scaler"), tank, "outline unknown: keep it");
});
