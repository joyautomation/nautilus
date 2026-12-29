import { test } from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { NEEDS_NEWER, confined, mayReplace, onStyleMessage, readFacts } from "./styleFeedLogic";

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

test("a style file outside the project is refused", (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "style-"));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const root = path.join(tmp, "p");
  fs.mkdirSync(path.join(root, "look"), { recursive: true });
  for (const ok of ["style.yaml", "look/style.yaml", "new/style.yaml"]) assert.equal(confined(root, ok), true, ok);
  for (const bad of ["../x.yaml", "look/../../x.yaml", path.join(tmp, "x.yaml"), ""]) assert.equal(confined(root, bad), false, bad);
  if (process.platform === "win32") return; // links need privileges there
  fs.writeFileSync(path.join(tmp, "x.yaml"), "");
  fs.symlinkSync(path.join(tmp, "x.yaml"), path.join(root, "link.yaml"));
  fs.symlinkSync(path.join(tmp, "gone.yaml"), path.join(root, "dangling.yaml"));
  fs.symlinkSync(tmp, path.join(root, "up"));
  fs.symlinkSync(path.join(tmp, "x.yaml"), path.join(root, "a\\b.yaml"));
  for (const bad of ["link.yaml", "dangling.yaml", "up/x.yaml", "up/new.yaml", "a\\b.yaml"]) assert.equal(confined(root, bad), false, bad);
});

test("the page's messages reach the feed, and a refused edit is said", () => {
  const got: unknown[] = [];
  const feed = { send: () => got.push("send"), edit: (b: string, n: string) => got.push([b, n]), open: () => got.push("open") };
  const warn = (t: string) => got.push(t);
  for (const m of [{ type: "styleReady" }, { type: "styleEdit", base: "a", text: "b" }, { type: "openStyle" }, { type: "mimicError", msg: "fix the file" }]) {
    onStyleMessage(m, feed, warn);
  }
  assert.deepEqual(got, ["send", ["a", "b"], "open", "nautilus: fix the file"]);
});
