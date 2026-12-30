import { test } from "node:test";
import * as assert from "node:assert/strict";
import { compareDocument, diffArgs, diffHasReport, differing, headline, parseDiff, problems, uploadArgs } from "./logixCompareLogic";

const report = JSON.stringify({
  schema: 1,
  ok: false,
  complete: true,
  summary: { same: 1, changed: 1 },
  items: [
    { kind: "tag", name: "Fill.A", verdict: "SAME", details: [] },
    { kind: "task", name: "AMain", verdict: "EQUIVALENT-TEXT", details: [] },
    { kind: "routine", name: "Fill/Side", verdict: "CHANGED", details: ["rung 0 differs"] },
  ],
});

test("the calls only read: an upload and a diff, never a deploy", () => {
  assert.deepEqual(uploadArgs("/p", "/t/u.L5X"), ["logix", "upload", "-o", "/t/u.L5X", "/p"]);
  assert.deepEqual(diffArgs("/p", "/t/u.L5X"), ["logix", "diff", "--project", "/p", "--json", "--ignore-values", "/t/u.L5X"]);
  for (const a of [uploadArgs("/p", "x"), diffArgs("/p", "x")]) assert.ok(!a.some((s) => /deploy|push|download|--online|--yes/.test(s)));
});

test("only exits 0, 1 and 3 come with a report", () => {
  assert.deepEqual([0, 1, 2, 3, 4, undefined].map(diffHasReport), [true, true, false, true, false, false]);
});

test("a report is read, anything else is refused with a reason", () => {
  const r = parseDiff(report);
  assert.equal(typeof r, "object");
  assert.equal(typeof parseDiff("oops"), "string");
  assert.equal(typeof parseDiff('{"schema":2,"items":[]}'), "string");
});

test("the worst items come first, SAME is left out", () => {
  const r = parseDiff(report);
  if (typeof r === "string") throw new Error(r);
  assert.deepEqual(differing(r).map((i) => i.name), ["Fill/Side", "AMain"]);
  assert.match(headline("Tank", r), /Tank differs from the project: 1 changed/);
  assert.match(compareDocument("Tank", r), /CHANGED\s+routine Fill\/Side\n {4}rung 0 differs/);
  assert.match(compareDocument("Tank", r), /Nothing was sent/);
  assert.equal(problems(r)[0].severity, "warning");
});

test("equivalent text alone is a match", () => {
  const r = parseDiff(JSON.stringify({ schema: 1, ok: true, complete: true, summary: {}, items: [{ kind: "task", name: "M", verdict: "EQUIVALENT-TEXT", details: [] }] }));
  if (typeof r === "string") throw new Error(r);
  assert.match(headline("Tank", r), /matches the project/);
});

// `diff` exits 0 for these, so the items alone said "matches" (a TON preset).
test("a block setting that differs is not a match", () => {
  const r = parseDiff(
    JSON.stringify({ schema: 1, ok: true, complete: true, summary: {}, items: [], settings: [{ name: "Fill.T.PRE", routine: "Fill/Main", upload: "5000", project: "10000" }] }),
  );
  if (typeof r === "string") throw new Error(r);
  assert.equal(headline("Tank", r), "Tank differs from the project: 1 block setting.");
  const doc = compareDocument("Tank", r);
  assert.match(doc, /Fill\.T\.PRE: controller 5000, project 10000 \(routine Fill\/Main\)/);
  assert.doesNotMatch(doc, /Nothing differs/);
  assert.deepEqual(problems(r).map((p) => p.severity), ["info"]);
});

test("settings that could not be read are said, and the match is qualified", () => {
  const r = parseDiff(JSON.stringify({ schema: 1, ok: true, complete: true, summary: {}, items: [], settings: [], settings_unread: ["Fill/Main: PT is not a literal"] }));
  if (typeof r === "string") throw new Error(r);
  assert.equal(headline("Tank", r), "Tank matches the project as far as it could be compared.");
  assert.match(compareDocument("Tank", r), /Block settings not compared: Fill\/Main: PT is not a literal/);
});

test("hook results are plain data an agent can read: the report, or why there is none", async () => {
  const { hookOk, hookFail } = await import("./logixCompareLogic");
  assert.deepEqual(JSON.parse(JSON.stringify(hookOk({ a: 1 }))), { ok: true, report: { a: 1 } });
  assert.deepEqual(JSON.parse(JSON.stringify(hookFail("nope"))), { ok: false, error: "nope" });
});

// naut's flags are Go's: they end at the first argument that is not one, and
// what follows it is all positional. `logix upload <dir> -o x` printed usage.
test("no flag follows a positional argument", () => {
  const takesValue = new Set(["-o", "--project"]);
  for (const args of [uploadArgs("/p", "/t/u.L5X"), diffArgs("/p", "/t/u.L5X")]) {
    let i = 2; // past `logix <verb>`
    while (i < args.length && args[i].startsWith("-")) i += takesValue.has(args[i]) ? 2 : 1;
    assert.deepEqual(args.slice(i).filter((a) => a.startsWith("-")), [], args.join(" "));
  }
});
