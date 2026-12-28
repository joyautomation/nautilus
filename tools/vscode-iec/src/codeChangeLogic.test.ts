import { test } from "node:test";
import * as assert from "node:assert/strict";
import { changedOutsideStatus, codeChangeIn, CodeChangeNotice, Deps, logixController, NOT_NOW, PULL } from "./codeChangeLogic";

const drivers = (id: string, controller = "Line1") => [{ kind: "logix", extra: { codeChange: { id, atMs: 1, controller } } }];

test("codeChangeIn reads the driver block, and takes nothing for a change that is none", () => {
  assert.deepEqual(codeChangeIn([{ kind: "mqtt" }, null, ...drivers("a")]), { id: "a", controller: "Line1" });
  for (const none of [undefined, {}, [], [{ kind: "logix" }], drivers(""), drivers("a", ""), [{ extra: { codeChange: { id: 3 } } }]]) {
    assert.equal(codeChangeIn(none), undefined);
  }
});

test("logixController reads target.logix.controller in block and flow form", () => {
  for (const [yaml, want] of [
    ["name: x\ntarget:\n  logix:\n    host: 192.0.2.1\n    # controller: Old\n\n    controller: Line1 # here\nother:\n  controller: No\n", "Line1"],
    ["target: { logix: { host: h, controller: Line1 } }\n", "Line1"],
    ['target:\r\n  logix:\r\n    controller: "Line1"\r\n', "Line1"],
    ["target:\n  logix:\n    host: h\nother:\n  controller: No\n", undefined],
    ["controller: No\n", undefined],
  ] as const) {
    assert.equal(logixController(yaml), want, yaml);
  }
});

function rig(state = new Map<string, string>(), projects = ["/p"]) {
  const log: string[] = [];
  let fails = false;
  let during: () => Promise<unknown> = async () => undefined;
  let answer: (a: string | undefined) => void = () => undefined;
  const deps: Deps = {
    projects: async () => (log.push("projects"), projects),
    ask: () => (log.push("ask"), new Promise((r) => (answer = r))),
    pull: async (p) => {
      log.push("pull " + p.join());
      if (fails) throw new Error("refused");
      const pulled = n.pulling();
      await during();
      pulled("Line1");
    },
    answered: (c) => state.get(c),
    remember: (c, id) => void state.set(c, id),
  };
  const n = new CodeChangeNotice(deps);
  const tick = () => new Promise((r) => setImmediate(r));
  return {
    n,
    state,
    asks: () => log.filter((l) => l === "ask").length,
    looks: () => log.filter((l) => l === "projects").length,
    pulls: () => log.filter((l) => l.startsWith("pull")),
    fail: () => (fails = true),
    during: (f: () => Promise<unknown>) => (during = f),
    see: async (id: string) => (void n.seen(codeChangeIn(drivers(id))).catch(() => undefined), await tick()),
    answer: async (a: string | undefined) => (answer(a), await tick()),
  };
}

test("one question a change, and a pull only on the click", async () => {
  const r = rig();
  await r.see("a");
  await r.see("a");
  assert.equal(r.asks(), 1);
  assert.deepEqual(r.pulls(), []);
  await r.answer(PULL);
  assert.deepEqual(r.pulls(), ["pull /p"]);
  await r.see("a");
  assert.equal(r.asks(), 1);
  await r.see("b");
  assert.equal(r.asks(), 2);
});

test("a dismissed change stays dismissed, over a reload too; the next one asks", async () => {
  for (const no of [NOT_NOW, undefined]) {
    const r = rig();
    await r.see("a");
    await r.answer(no);
    assert.deepEqual(r.pulls(), []);
    const again = rig(r.state);
    await again.see("a");
    assert.equal(again.asks(), 0);
    await again.see("b");
    assert.equal(again.asks(), 1);
  }
});

test("a question not answered comes back after a reload", async () => {
  const r = rig();
  await r.see("a");
  const again = rig(r.state);
  await again.see("a");
  assert.equal(again.asks(), 1);
});

test("a change that comes while the question stands is answered with it", async () => {
  const r = rig();
  await r.see("a");
  await r.see("b");
  assert.equal(r.asks(), 1);
  await r.answer(PULL);
  await r.see("b");
  assert.equal(r.asks(), 1);
  assert.equal(r.pulls().length, 1);
});

test("a pull that failed is not offered again for the same change; the next change is", async () => {
  const r = rig();
  r.fail();
  await r.see("a");
  await r.answer(PULL);
  await r.see("a");
  assert.equal(r.asks(), 1);
  await r.see("b");
  assert.equal(r.asks(), 2);
});

test("a pull by the command answers it; a controller with no project here is not asked about", async () => {
  const r = rig();
  await r.see("a");
  await r.answer(NOT_NOW);
  r.state.clear();
  r.n.pulling()("LINE1");
  await r.see("a");
  assert.equal(r.asks(), 1);

  const none = rig(undefined, []);
  await none.see("a");
  await none.see("a");
  assert.equal(none.asks(), 0);
  assert.equal(none.looks(), 1);
});

test("a change that comes while a pull runs is offered after it", async () => {
  const r = rig();
  let end: () => void = () => undefined;
  r.during(() => new Promise<void>((done) => (end = done)));
  await r.see("a");
  await r.answer(PULL);
  await r.see("b");
  assert.equal(r.asks(), 1);
  end();
  await new Promise((done) => setImmediate(done));
  await r.see("b");
  assert.equal(r.asks(), 2);

  // The same when the pull was started by the command.
  const byHand = rig();
  const pulled = byHand.n.pulling();
  await byHand.see("a");
  await byHand.answer(undefined);
  byHand.state.clear();
  pulled("Line1");
  await byHand.see("a");
  assert.equal(byHand.asks(), 2);
});

test("an answer given while a pull runs stands after it", async () => {
  const r = rig();
  await r.see("a");
  const pulled = r.n.pulling();
  await r.see("b");
  await r.answer(NOT_NOW);
  pulled("Line1");
  await r.see("b");
  assert.equal(r.asks(), 1);
});

test("a change no pull took is untaken, whatever was answered: a pull now would take it", async () => {
  const answered = new Map<string, string>();
  const took = new Map<string, string>();
  let answer: (a: string | undefined) => void = () => undefined;
  const n: CodeChangeNotice = new CodeChangeNotice({
    projects: async () => ["/p"],
    ask: () => new Promise((r) => (answer = r)),
    pull: async (): Promise<void> => n.pulling()("Line1"),
    answered: (c) => answered.get(c),
    remember: (c, id) => void answered.set(c, id),
    took: (c) => took.get(c),
    noteTook: (c, id) => void took.set(c, id),
  });
  const tick = () => new Promise((r) => setImmediate(r));
  const a = { id: "a", controller: "Line1" };
  assert.equal(n.untaken(undefined), false);
  void n.seen(a);
  await tick();
  assert.equal(n.asking, true);
  answer(NOT_NOW);
  await tick();
  assert.equal(n.asking, false);
  assert.equal(n.untaken(a), true, "put off, still on the controller only");
  const b = { id: "b", controller: "Line1" };
  void n.seen(b);
  await tick();
  answer(PULL);
  await tick();
  await tick();
  assert.equal(n.untaken(b), false, "taken by the pull");
});

test("changedOutsideStatus speaks only when serve says changedOutside", () => {
  assert.match(changedOutsideStatus({ changedOutside: true })!.text, /changed outside, not pulled/);
  for (const none of [{}, { changedOutside: false }, { changedOutside: "true" }]) {
    assert.equal(changedOutsideStatus(none), undefined);
  }
});

test("Pull clicked while another pull runs waits for it, not refused", async () => {
  const log: string[] = [];
  let free: () => void = () => undefined;
  const running = new Promise<void>((r) => (free = r));
  const n = new CodeChangeNotice({
    projects: async () => ["/p"],
    ask: async () => PULL,
    idle: () => running,
    pull: async () => log.push("pull"),
    answered: () => undefined,
    remember: () => undefined,
  });
  const asked = n.seen(codeChangeIn(drivers("a")));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(log, []);
  free();
  await asked;
  assert.deepEqual(log, ["pull"]);
});
