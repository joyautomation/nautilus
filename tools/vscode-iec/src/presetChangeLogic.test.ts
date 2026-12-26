import { test } from "node:test";
import * as assert from "node:assert/strict";
import { Deps, itemText, itemTooltip, LOGIC_TOO, NOT_NOW, PRESETS_DIFFER, PresetChange, presetChangeIn, PresetNotice, presetsAgreeIn, question, UPDATE } from "./presetChangeLogic";

const change = (id: string, controller = "Line1"): PresetChange => ({
  id,
  controller,
  presets: [{ name: "Fill.d.PRE", controller: "7000", project: "2000" }],
});
const drivers = (c: unknown) => [{ kind: "logix", extra: { codeChange: { id: "x", controller: "Line1" }, presetChange: c } }];

test("presetChangeIn reads the driver block, and takes nothing for a change that is none", () => {
  assert.deepEqual(presetChangeIn([{ kind: "mqtt" }, null, ...drivers(change("a"))]), change("a"));
  const two = { ...change("a"), presets: [{ name: "T.PRE", controller: "1", project: "2" }, { name: 3 }] };
  assert.deepEqual(presetChangeIn(drivers(two))?.presets, [{ name: "T.PRE", controller: "1", project: "2" }]);
  for (const none of [undefined, {}, [], [{ kind: "logix" }], drivers(change("")), drivers(change("a", "")), drivers({ ...change("a"), presets: [] }), drivers({ id: "a", controller: "L" })]) {
    assert.equal(presetChangeIn(none), undefined);
  }
});

test("the item says how many, and its tooltip each value on both sides", () => {
  assert.equal(itemText(change("a")), "$(watch) A preset differs");
  const two = { ...change("a"), presets: [...change("a").presets, { name: "Boxes[1].PRE", controller: "20", project: "12" }] };
  assert.equal(itemText(two), "$(watch) 2 presets differ");
  assert.match(itemTooltip(two), /Fill\.d\.PRE: 7000 on the controller, 2000 in the project\nBoxes\[1\]\.PRE: 20 on the controller, 12 in the project/);
  assert.equal(question(false), PRESETS_DIFFER);
  assert.equal(question(true), PRESETS_DIFFER + " " + LOGIC_TOO);
});

function rig(state = new Map<string, string>(), projects = ["/p"]) {
  const log: string[] = [];
  const shown: (string | undefined)[] = [];
  let answer: (a: string | undefined) => void = () => undefined;
  const deps: Deps = {
    projects: async () => (log.push("projects"), projects),
    show: (c) => void shown.push(c?.id),
    ask: (text) => (log.push("ask " + text), new Promise((r) => (answer = r))),
    pull: async (p) => void log.push("pull " + p.join()),
    dismissed: (c) => state.get(c),
    dismiss: (c, id) => void state.set(c, id),
    forget: (c) => void state.delete(c),
  };
  const n = new PresetNotice(deps);
  const tick = () => new Promise((r) => setImmediate(r));
  return {
    n,
    state,
    shown,
    last: () => shown[shown.length - 1],
    asks: () => log.filter((l) => l.startsWith("ask")),
    looks: () => log.filter((l) => l === "projects").length,
    pulls: () => log.filter((l) => l.startsWith("pull")),
    see: async (c: PresetChange | undefined, logicToo = false, asking = false, agree?: string) => (await n.seen(c, logicToo, asking, agree), await tick()),
    click: async () => (void n.click(), await tick()),
    answer: async (a: string | undefined) => (answer(a), await tick(), await tick()),
  };
}

test("an item, never a question by itself; the question and the pull only on a click", async () => {
  const r = rig();
  await r.see(change("a"));
  await r.see(change("a"));
  await r.see(change("a"));
  assert.deepEqual(r.shown, ["a"], "shown once, however many frames");
  assert.equal(r.asks().length, 0);
  assert.equal(r.looks(), 1, "projects looked for once a change");
  await r.click();
  assert.deepEqual(r.asks(), ["ask " + PRESETS_DIFFER]);
  await r.answer(UPDATE);
  assert.deepEqual(r.pulls(), ["pull /p"]);
  await r.see(undefined);
  assert.equal(r.last(), undefined, "gone once serve says they agree");
});

test("Not now holds until the values change again, over a reload", async () => {
  const state = new Map<string, string>();
  const r = rig(state);
  await r.see(change("a"));
  await r.click();
  await r.answer(NOT_NOW);
  assert.equal(r.last(), undefined);
  assert.deepEqual(r.pulls(), []);
  await r.see(change("a"));
  assert.equal(r.last(), undefined, "the same values stay put off");
  const again = rig(state);
  await again.see(change("a"));
  assert.deepEqual(again.shown, [], "put off over a reload");
  await again.see(change("b"));
  assert.equal(again.last(), "b", "other values show again");
  // A click with no answer (the notice closed) changes nothing.
  await again.click();
  await again.answer(undefined);
  assert.deepEqual(again.pulls(), []);
  assert.equal(state.get("line1"), "a");
});

test("hidden while the logic's question stands, and the question says when the pull takes logic too", async () => {
  const r = rig();
  await r.see(change("a"), true, true);
  assert.deepEqual(r.shown, []);
  await r.see(change("a"), true, false);
  assert.equal(r.last(), "a");
  await r.click();
  assert.deepEqual(r.asks(), ["ask " + PRESETS_DIFFER + " " + LOGIC_TOO]);
  // While its own question stands, frames do not show it again.
  await r.see(change("a"), true, false);
  await r.answer(UPDATE);
  assert.deepEqual(r.pulls(), ["pull /p"]);
});

test("no project here names the controller: nothing shown", async () => {
  const r = rig(new Map(), []);
  await r.see(change("a"));
  await r.see(change("a"));
  assert.deepEqual(r.shown, []);
  await r.click();
  assert.deepEqual(r.asks(), []);
});

test("presetsAgreeIn reads the controller serve found no difference on", () => {
  assert.equal(presetsAgreeIn([{ kind: "mqtt" }, null, { kind: "logix", extra: { presetsAgree: "Line1" } }]), "Line1");
  for (const none of [undefined, [], [{ kind: "logix" }], [{ extra: { presetsAgree: "" } }], [{ extra: { presetsAgree: 1 } }]]) {
    assert.equal(presetsAgreeIn(none), undefined);
  }
});

// Review of #2182: the id is of the controller's values only, so a Not now
// kept for good would hide the same values set there again, later.
test("Not now is forgotten once serve finds the presets agree: the same values set again show again", async () => {
  const state = new Map<string, string>();
  const r = rig(state);
  await r.see(change("a"));
  await r.click();
  await r.answer(NOT_NOW);
  assert.equal(r.last(), undefined);
  // Set back on the controller: serve compares and finds nothing.
  await r.see(undefined, false, false, "Line1");
  await r.see(undefined, false, false, "Line1");
  assert.equal(state.has("line1"), false, "the Not now is forgotten");
  // Weeks later the same value again.
  await r.see(change("a"));
  assert.equal(r.last(), "a", "shown the second time");
});

test("Not now holds over a reload and a restart of serve: no frame that lacks the change forgets it", async () => {
  const state = new Map<string, string>();
  const r = rig(state);
  await r.see(change("a"));
  await r.click();
  await r.answer(NOT_NOW);
  // VS Code reloads, serve restarts: no compare yet, so no presetsAgree.
  const again = rig(state);
  await again.see(undefined);
  await again.see(undefined);
  await again.see(change("a"));
  assert.deepEqual(again.shown, [], "still put off");
  assert.equal(state.get("line1"), "a");
});

test("a pull forgets the Not now, and hides what it took until serve compared again", async () => {
  const state = new Map<string, string>();
  const r = rig(state);
  await r.see(change("a"));
  await r.click();
  await r.answer(NOT_NOW);
  await r.see(change("b"));
  assert.equal(r.last(), "b");
  r.n.pulled("LINE1");
  assert.equal(state.has("line1"), false, "the Not now is forgotten");
  assert.equal(r.last(), undefined, "hidden at once");
  await r.see(change("b"));
  assert.equal(r.last(), undefined, "serve still reports it until its next compare: not shown again");
  await r.see(undefined, false, false, "Line1");
  // A, put off before the pull, is set again later: shown.
  await r.see(change("a"));
  assert.equal(r.last(), "a");
  // A change that comes after the pull shows at once.
  r.n.pulled("Line1");
  await r.see(change("c"));
  assert.equal(r.last(), "c");
});
