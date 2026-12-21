import { test } from "node:test";
import * as assert from "node:assert/strict";
import { headline, outcome, parsePull, problems, pullArgs, pullDocument, shown } from "./logixReadLogic";

const mk = (items: unknown[], extra: object = {}) =>
  JSON.stringify({ schema: 1, ok: true, stopped: false, controller: "Tank", summary: {}, items, written: [], warnings: [], notes: [], ...extra });
const get = (s: string) => {
  const r = parsePull(s);
  if (typeof r === "string") throw new Error(r);
  return r;
};

test("the call is a pull of the project and nothing that sends or loosens it", () => {
  assert.deepEqual(pullArgs("/p"), ["logix", "pull", "--project", "/p", "--json"]);
  assert.ok(!pullArgs("/p").some((s) => /deploy|push|download|online|--yes|--force|--accept|--comm-path|base/.test(s)));
});

test("exit 0 is a pull, 5 a stop, anything else a failure", () => {
  assert.deepEqual([0, 1, 2, 5, 3, undefined].map(outcome), ["pulled", "failed", "failed", "stopped", "failed", "failed"]);
});

test("a report is read, anything else is refused with a reason", () => {
  assert.equal(typeof parsePull(mk([])), "object");
  assert.equal(typeof parsePull("oops"), "string");
  assert.equal(typeof parsePull('{"schema":2,"items":[]}'), "string");
});

test("a stop says nothing was written and names each blocking item first", () => {
  const r = get(mk([
    { kind: "routine", name: "Fill/Main", verdict: "TAKEN", details: [] },
    { kind: "routine", name: "Fill/Side", verdict: "STOPPED", details: ["changed on both sides"] },
    { kind: "tags", name: "tags.yaml", verdict: "SAME", details: [] },
  ], { ok: false, stopped: true }));
  assert.deepEqual(shown(r).map((i) => i.name), ["Fill/Side", "Fill/Main"]);
  assert.match(headline(5, r), /stopped, nothing was written: 1 item/);
  assert.match(pullDocument(5, r), /STOPPED\s+routine Fill\/Side\n {4}changed on both sides/);
  assert.deepEqual(problems(r), [{ message: "routine Fill/Side: STOPPED — changed on both sides", severity: "warning" }]);
});

test("a kept local change is reported, and is not an error", () => {
  const r = get(mk([
    { kind: "routine", name: "Fill/Main", verdict: "TAKEN", details: [] },
    { kind: "routine", name: "Fill/Mine", verdict: "KEPT", details: ["only the project changed it"] },
  ], { written: ["Fill/Main.st"] }));
  assert.match(headline(0, r), /Pull done: 1 file taken from Tank, 1 of yours kept/);
  assert.equal(problems(r).length, 1);
  assert.equal(problems(r)[0].severity, "info");
  assert.match(pullDocument(0, r), /Written:\n {2}Fill\/Main\.st/);
});

test("a failure shows naut's error", () => {
  const r = get(mk([], { ok: false, error: "no controller" }));
  assert.match(headline(2, r), /Could not read Tank into the project: no controller/);
});
