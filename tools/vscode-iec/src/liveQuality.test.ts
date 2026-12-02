// A member the controller refuses arrives as 0 with "bad" beside its path:
// that 0 must never reach a pill as a reading (#1629).

import { strict as assert } from "node:assert";
import { test } from "node:test";
import { blankUnreadable, memberSteps } from "./liveQuality";

function frame(): Map<string, unknown> {
  return new Map<string, unknown>([
    ["flowscale", { Raw: 8.5, Span: 0, Ratio: 0.2, Hdr: { Valid: true, Code: 0 } }],
    ["bank", [{ Span: 0, Raw: 1 }, { Span: 0, Raw: 2 }]],
    ["mainprogram_tankscale", { Span: 0, Raw: 3 }],
    ["speed", 0],
  ]);
}

test("a refused member is blanked, its siblings kept", () => {
  const v = frame();
  blankUnreadable(v, { "FlowScale.Span": "bad", "FlowScale.Hdr.Code": "notConnected" });
  assert.deepEqual(v.get("flowscale"), { Raw: 8.5, Span: null, Ratio: 0.2, Hdr: { Valid: true, Code: null } });
});

test("members match case-insensitively; array elements by index; program-scope names as served", () => {
  const v = frame();
  blankUnreadable(v, { "FLOWSCALE.span": "bad", "Bank[1].SPAN": "bad", "MainProgram_TankScale.Span": "bad" });
  assert.equal((v.get("flowscale") as Record<string, unknown>).Span, null);
  assert.deepEqual(v.get("bank"), [{ Span: 0, Raw: 1 }, { Span: null, Raw: 2 }]);
  assert.deepEqual(v.get("mainprogram_tankscale"), { Span: null, Raw: 3 });
});

test("stale, substituted and good keep their value; a whole tag's quality is not this rule's", () => {
  const v = frame();
  blankUnreadable(v, { "FlowScale.Span": "stale", "FlowScale.Raw": "substituted", Speed: "bad", Bank: "notConnected" });
  assert.deepEqual(v, frame());
});

test("a path to nothing, or not a path, changes nothing", () => {
  const v = frame();
  blankUnreadable(v, { "Nope.X": "bad", "FlowScale.Nope": "bad", "Bank[9].Span": "bad", "Bank[5]": "bad", "FlowScale.Raw.Deeper": "bad", "!!": "bad" });
  blankUnreadable(v, undefined);
  assert.deepEqual(v, frame());
});

test("memberSteps", () => {
  assert.deepEqual(memberSteps("TRS.Header.Valid"), { root: "TRS", steps: ["Header", "Valid"] });
  assert.deepEqual(memberSteps("Arr[2].X"), { root: "Arr", steps: [2, "X"] });
  assert.equal(memberSteps("Speed"), undefined);
  assert.equal(memberSteps("A.[x]"), undefined);
});
