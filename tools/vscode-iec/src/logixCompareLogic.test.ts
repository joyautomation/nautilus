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
  assert.deepEqual(uploadArgs("/p", "/t/u.L5X"), ["logix", "upload", "/p", "-o", "/t/u.L5X"]);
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

test("hook results are plain data an agent can read: the report, or why there is none", async () => {
  const { hookOk, hookFail } = await import("./logixCompareLogic");
  assert.deepEqual(JSON.parse(JSON.stringify(hookOk({ a: 1 }))), { ok: true, report: { a: 1 } });
  assert.deepEqual(JSON.parse(JSON.stringify(hookFail("nope"))), { ok: false, error: "nope" });
});
