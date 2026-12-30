import test from "node:test";
import assert from "node:assert/strict";
import { isComponentName, optionPrompt } from "./styleAskLogic";

test("the request names the symbol, its files, the words and the check", () => {
  const p = optionPrompt("MyPump", ["symbols/MyPump.component.json", "symbols/MyPump.svelte"], "  the impeller's colour ");
  for (const want of ['"MyPump"', "symbols/MyPump.svelte", "the impeller's colour.", "3 to 8 options", "naut check --render"]) {
    assert.ok(p.includes(want), want);
  }
});

test("a component name is safe in a glob and a command", () => {
  assert.equal(isComponentName("MyPump"), true);
  for (const bad of ["", "../x", "a{b}", "-o", 3, undefined]) assert.equal(isComponentName(bad), false, String(bad));
});
