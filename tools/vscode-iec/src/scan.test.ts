// Plain-Node tests for the identifier scanner (no vscode dependency).
// Run via `npm test` (compiles then executes with node:test).

import { test } from "node:test";
import * as assert from "node:assert/strict";
import { scanIdentifiers, formatValue, formatValueHover, parseWriteValue } from "./scan";

test("parseWriteValue: numbers and booleans, rejects the rest", () => {
  assert.equal(parseWriteValue("68"), 68);
  assert.equal(parseWriteValue(" 63.5 "), 63.5);
  assert.equal(parseWriteValue("-4"), -4);
  assert.equal(parseWriteValue("1e3"), 1000);
  assert.equal(parseWriteValue("TRUE"), true);
  assert.equal(parseWriteValue("false"), false);
  assert.equal(parseWriteValue(""), undefined);
  assert.equal(parseWriteValue("sixty"), undefined);
  assert.equal(parseWriteValue("68 68"), undefined);
  assert.equal(parseWriteValue("NaN"), undefined);
});

const values = new Map<string, unknown>([
  ["levelpct", 59.887482],
  ["pumprun", true],
  ["tempsp", 65],
]);

test("finds identifiers case-insensitively", () => {
  const sites = scanIdentifiers("IF levelPct < 40.0 THEN PumpRun := TRUE; END_IF;", values);
  assert.deepEqual(
    sites.map((s) => s.path.toLowerCase()),
    ["levelpct", "pumprun"]
  );
});

test("end offset lands just past the identifier", () => {
  const text = "TempSP := 65.0;";
  const [site] = scanIdentifiers(text, values);
  assert.equal(text.slice(0, site.end), "TempSP");
});

test("skips line comments, block comments, and strings", () => {
  const text = [
    "// LevelPct in a line comment",
    "(* PumpRun in a block comment *)",
    "msg := 'LevelPct in a string';",
    'msg2 := "TempSP too";',
    "LevelPct := 1.0;",
  ].join("\n");
  const sites = scanIdentifiers(text, values);
  assert.deepEqual(
    sites.map((s) => s.path.toLowerCase()),
    ["levelpct"]
  );
});

test("does not match partial words", () => {
  const sites = scanIdentifiers("LevelPctX := LevelPct2;", values);
  assert.equal(sites.length, 0);
});

test("formatValue renders compactly", () => {
  assert.equal(formatValue(59.887482), "59.887");
  assert.equal(formatValue(65), "65");
  assert.equal(formatValue(true), "TRUE");
  assert.equal(formatValue(false), "FALSE");
  assert.equal(formatValue(null), "—");
  assert.equal(formatValue(1e9), "1000000000"); // integers never go exponential
  assert.equal(formatValue(1234567.89), "1.23e+6");
});

test("formatValue renders compound values as size hints", () => {
  assert.equal(formatValue({ AI: -4, ALMDLY: 30 }), "{…}");
  assert.equal(formatValue([1, 2, 3, 4]), "[4]");
  assert.equal(formatValue([]), "[0]");
});

test("formatValueHover expands structs TypeScript-style", () => {
  const timer = { PRE: 1200000, ACC: 0, DN: false };
  assert.equal(
    formatValueHover(timer),
    "{\n  PRE: 1200000\n  ACC: 0\n  DN: FALSE\n}"
  );
  assert.equal(
    formatValueHover({ Header: { Valid: true }, Count: 12 }),
    "{\n  Header: {\n    Valid: TRUE\n  }\n  Count: 12\n}"
  );
  assert.equal(formatValueHover(65.5), "65.500");
});

test("formatValueHover elides long arrays and deep floods", () => {
  const arr = Array.from({ length: 14 }, (_, i) => i);
  const out = formatValueHover(arr);
  assert.ok(out.includes("[0]: 0"));
  assert.ok(out.includes("… (4 more elements)"));
  // A wide struct truncates by line count instead of flooding the tooltip.
  const wide: Record<string, number> = {};
  for (let i = 0; i < 60; i++) wide["m" + i] = i;
  const wideOut = formatValueHover(wide);
  assert.ok(wideOut.split("\n").length <= 41);
  assert.ok(wideOut.includes("more lines"));
});

test("resolves member and index accessors to the child value", () => {
  const vals = new Map<string, unknown>([
    ["rtu", { VALUE: -25.019, Header: { Displacement: 3.5 } }],
    ["plt", [{ Count: 10 }, { Count: 20 }]],
  ]);
  const sites = (text: string) => scanIdentifiers(text, vals);

  // A member reference shows the child value, and the chip lands past .VALUE.
  const [m] = sites("X := RTU.VALUE;");
  assert.equal(m.value, -25.019);
  assert.equal(m.path, "RTU.VALUE");

  // Nested member.
  assert.equal(sites("X := RTU.Header.Displacement;")[0].value, 3.5);

  // Case-insensitive member key.
  assert.equal(sites("X := rtu.value;")[0].value, -25.019);

  // A bare struct reference stays the whole object (hover expands it).
  const [whole] = sites("RTU : Analog;");
  assert.equal(typeof whole.value, "object");
  assert.equal(whole.path, "RTU");

  // Array index + member.
  assert.equal(sites("X := Plt[1].Count;")[0].value, 20);

  // An unknown member stops the walk at the deepest resolved value.
  const [partial] = sites("X := RTU.Nope;");
  assert.equal(typeof partial.value, "object");
  assert.equal(partial.path, "RTU");
});

test("FUNCTION_BLOCK regions and instance scoping", () => {
  const src = [
    "(* libs *)",
    "FUNCTION_BLOCK RateOfChange",
    "VAR_INPUT IN : REAL; DT : REAL; END_VAR",
    "VAR_OUTPUT OUT : REAL; END_VAR",
    "VAR prev : REAL; END_VAR",
    "OUT := (IN - prev) / DT;",
    "prev := IN;",
    "END_FUNCTION_BLOCK",
    "",
    "FUNCTION_BLOCK Other",
    "VAR x : REAL; END_VAR",
    "x := 1.0;",
    "END_FUNCTION_BLOCK",
  ].join("\n");
  const { scanFbRegions, scanInstanceDecls, instanceScope } = require("./scan");

  const regions = scanFbRegions(src);
  assert.deepEqual(
    regions.map((r: { type: string }) => r.type),
    ["RateOfChange", "Other"]
  );
  // The body slice starts below the header and covers the block.
  const body = src.slice(regions[0].bodyStart, regions[0].end);
  assert.ok(body.includes("prev := IN"));
  assert.ok(!body.includes("FUNCTION_BLOCK RateOfChange"));
  assert.equal(regions[0].headerLine, 1);

  // Instance declarations across languages: ST VAR blocks and FBD calls.
  const decls = [
    "PROGRAM Reports",
    "VAR r0 : RateOfChange; END_VAR",
    "FBD",
    "  r1 : RateOfChange(IN := TempC, DT := RepDtS)",
    "END_FBD",
    "END_PROGRAM",
  ].join("\n");
  assert.deepEqual(scanInstanceDecls(decls, "RateOfChange"), ["r0", "r1"]);
  // The FUNCTION_BLOCK header itself is not an instance.
  assert.deepEqual(scanInstanceDecls(src, "RateOfChange"), []);

  // Scoping: bare members resolve through the instance struct.
  const vals = new Map<string, unknown>([
    ["r1", { IN: 54.2, DT: 1.0, OUT: -0.4, prev: 54.6 }],
    ["tempc", 54.2],
  ]);
  const scoped = instanceScope(vals, "r1")!;
  const sites = scanIdentifiers("OUT := (IN - prev) / DT;", scoped);
  assert.deepEqual(
    sites.map((s) => [s.path, s.value]),
    [
      ["OUT", -0.4],
      ["IN", 54.2],
      ["prev", 54.6],
      ["DT", 1.0],
    ]
  );
  // A non-struct value scopes to nothing.
  assert.equal(instanceScope(vals, "tempc"), undefined);
});

// The instance picker (findInstances): only declarations count, never a
// comment, and a member of another block is a path through that block's
// instances. All names are made up.
test("findInstances: a comment declares nothing", () => {
  const { findInstances } = require("./scan");
  const lib = [
    "FUNCTION_BLOCK Scaler",
    "(* Linear scaling.",
    "   Imported from AOI:Scaler by `naut logix import`. *)",
    "// Old : Scaler",
    "/* Older : Scaler */",
    "VAR_INPUT Raw : REAL; END_VAR",
    "END_FUNCTION_BLOCK",
  ].join("\n");
  assert.deepEqual(findInstances(lib, "Scaler"), []);

  // A keyword inside a comment opens no section, and a comment in front of
  // a declaration does not hide it.
  const prog = [
    "PROGRAM Main",
    "(* moved out of VAR_GLOBAL Old : Scaler; END_VAR *)",
    "VAR",
    "  (* spare channel *) Spare : Scaler;",
    "  /* was */ Live : Scaler; // Gone : Scaler;",
    "END_VAR",
    "END_PROGRAM",
  ].join("\n");
  assert.deepEqual(findInstances(prog, "Scaler"), ["Spare", "Live"]);

  // (* *) nests: the tail after an inner comment is still comment. /* */
  // does not: its first */ ends it.
  const nested = [
    "PROGRAM Main",
    "VAR",
    "  (* a (* b *) c Hidden : Scaler; *)",
    "  /* d /* e */ Shown : Scaler;",
    "END_VAR",
    "END_PROGRAM",
  ].join("\n");
  assert.deepEqual(findInstances(nested, "Scaler"), ["Shown"]);
});

test("findInstances: sections, qualifiers, lists, FBD statements", () => {
  const { findInstances } = require("./scan");
  const src = [
    "PROGRAM Main",
    "VAR RETAIN",
    "  LevelScale, FlowScale : Scaler;",
    "  Spare : ARRAY[0..3] OF Scaler;",
    "  Note : STRING := 'Fake : Scaler';",
    "END_VAR",
    "VAR_EXTERNAL GlobalScale : Scaler; END_VAR",
    "VAR_TEMP Tmp : Scaler; END_VAR",
    "VAR_IN_OUT Borrowed : Scaler; END_VAR",
    "FBD",
    "  Drawn : Scaler(Raw := 1.0)",
    "END_FBD",
    "END_PROGRAM",
    "FUNCTION_BLOCK Uses",
    "VAR_IN_OUT Ref : Scaler; END_VAR",
    "VAR_TEMP Scratch : Scaler; END_VAR",
    "VAR Own : Scaler; END_VAR",
    "END_FUNCTION_BLOCK",
    "PROGRAM Second",
    "VAR U1 : Uses; END_VAR",
    "END_PROGRAM",
    "VAR_GLOBAL Plant : Scaler; END_VAR",
  ].join("\n");
  // VAR_TEMP lives one call and VAR_IN_OUT is someone else's instance, in a
  // program and in a block alike (U1.Ref, U1.Scratch are not offered); an
  // ARRAY OF a block is not one instance; a string is not a declaration.
  assert.deepEqual(findInstances(src, "Scaler"), ["LevelScale", "FlowScale", "GlobalScale", "Drawn", "Plant", "U1.Own"]);
});

test("findInstances: a member is offered through each instance of its block, or not at all", () => {
  const { findInstances } = require("./scan");
  const src = [
    "FUNCTION_BLOCK Analog",
    "VAR_INPUT Raw : REAL; END_VAR",
    "END_FUNCTION_BLOCK",
    "FUNCTION_BLOCK Station",
    "VAR Inner : Analog; END_VAR",
    "END_FUNCTION_BLOCK",
    "FUNCTION_BLOCK Unused",
    "VAR Analog : Analog; END_VAR",
    "END_FUNCTION_BLOCK",
    "FUNCTION_BLOCK Site",
    "VAR St : Station; END_VAR",
    "END_FUNCTION_BLOCK",
    "PROGRAM Main",
    "VAR North, South : Station; Whole : Site; END_VAR",
    "END_PROGRAM",
  ].join("\n");
  // Unused has no instance, so its member has nothing live behind it.
  assert.deepEqual(findInstances(src, "Analog"), ["North.Inner", "South.Inner", "Whole.St.Inner"]);
});

test("findInstances: a block that contains itself does not loop", () => {
  const { findInstances } = require("./scan");
  const src = [
    "FUNCTION_BLOCK A",
    "VAR b : B; END_VAR",
    "END_FUNCTION_BLOCK",
    "FUNCTION_BLOCK B",
    "VAR a : A; END_VAR",
    "END_FUNCTION_BLOCK",
    "PROGRAM P VAR x : A; END_VAR END_PROGRAM",
  ].join("\n");
  assert.deepEqual(findInstances(src, "B"), ["x.b"]);
});

test("findInstances: a tag typed as the block is an instance (#1668)", () => {
  const { findInstances, tagFileTypes } = require("./scan");
  const tagFile = [
    "# Generated by `naut logix import`.",
    "- { name: Lift1, role: state, type: Analog, desc: \"wet well, level\" }",
    "- { name: Plain, role: input, init: 0.0 }",
    "- name: Lift2",
    "  role: state",
    "  type: Analog",
    "- name: Other",
    "  type: REAL",
  ].join("\n");
  const manifest = [
    "name: demo",
    "programs:",
    "  - { name: Main, type: Analog }",
    "tags:",
    "  - { name: Lift3, role: state, type: Analog }",
    "tag-files: [tags/logix.yaml]",
  ].join("\n");
  const tags = [...tagFileTypes(manifest, true), ...tagFileTypes(tagFile)];
  // Only the manifest's tags: section counts: programs: is not a tag list.
  assert.deepEqual(tags.map((t: { name: string }) => t.name), ["Lift3", "Lift1", "Lift2", "Other"]);
  assert.deepEqual(findInstances("", "Analog", tags), ["Lift3", "Lift1", "Lift2"]);
});

test("instanceScope: a member instance's path walks into its outer instance", () => {
  const { instanceScope } = require("./scan");
  const vals = new Map<string, unknown>([["north", { Inner: { Raw: 12.5, Out: 3 } }]]);
  const scoped = instanceScope(vals, "North.Inner")!;
  assert.equal(scoped.get("raw"), 12.5);
  assert.equal(instanceScope(vals, "North.Missing"), undefined);
});
