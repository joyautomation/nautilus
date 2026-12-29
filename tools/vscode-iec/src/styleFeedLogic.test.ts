import { test } from "node:test";
import assert from "node:assert/strict";
import { NEEDS_NEWER, mayReplace, readFacts } from "./styleFeedLogic";

test("facts are read from the command's output", () => {
  const got = readFacts(0, '{"style":"style.yaml","plant":{"p1":"Pump"},"components":{},"fonts":{}}\n', "");
  assert.ok("facts" in got && got.facts.plant.p1 === "Pump");
});

test("an older naut is told apart from a broken project", () => {
  const usage = "usage: naut hmi build [-o dir] [project]\n";
  assert.deepEqual(readFacts(2, "", usage), { problem: NEEDS_NEWER });
  assert.deepEqual(readFacts(1, "", "naut hmi style: bad manifest\nmore\n"), {
    problem: "Style: naut hmi style: bad manifest",
  });
  assert.deepEqual(readFacts(undefined, "", ""), { problem: "Style: naut did not run" });
});

test("an edit made from text the file no longer has is refused", () => {
  assert.equal(mayReplace("a: 1\r\n", "a: 1\n"), true);
  assert.equal(mayReplace("a: 2\n", "a: 1\n"), false);
});
