import { test } from "node:test";
import assert from "node:assert/strict";
import { GATEWAY_EVERY_MS, ServeNewTags, newTagsIn } from "./serveNewTags";

// The message as logix/facade/rebrowse.go words it.
const changed = (parts: string) => ({
  kind: "logix-gateway",
  message: `the controller's tags changed since this serve started: ${parts}. Restart \`naut logix serve\` to read them`,
});
const clean = { kind: "logix-gateway", message: "Polling 3 tags" };

function watch(answers: (object | number | Error)[]) {
  const told: string[] = [];
  const asked: string[] = [];
  const w = new ServeNewTags(
    async (url) => {
      asked.push(url);
      const a = answers.shift() ?? clean;
      if (a instanceof Error) throw a;
      const status = typeof a === "number" ? a : 200;
      return { status, ok: status === 200, json: async () => a };
    },
    (m) => told.push(m),
  );
  let now = 0;
  const check = () => w.check("http://192.0.2.1:8080", (now += GATEWAY_EVERY_MS));
  return { w, told, asked, check, at: (t: number) => w.check("http://192.0.2.1:8080", t) };
}

test("new tags are told once, not at every check", async () => {
  const two = changed("2 new (Pump, Valve)");
  const t = watch([clean, two, two, new Error("down"), two]);
  for (let i = 0; i < 5; i++) await t.check();
  assert.deepEqual(t.told, ["The controller has 2 new tags. Restart `naut logix serve` to see them."]);
  assert.equal(t.asked[0], "http://192.0.2.1:8080/api/logix/gateway");
});

test("a different set, or the same one after none, is told again", async () => {
  const one = changed("1 new (Pump)");
  const t = watch([one, changed("2 new (Pump, Valve), 1 gone (Old)"), clean, one]);
  for (let i = 0; i < 4; i++) await t.check();
  assert.equal(t.told.length, 3);
  assert.match(t.told[0], /1 new tag\. .* see it\./);
});

test("tags only gone or changed, or another server's message, say nothing", () => {
  assert.equal(newTagsIn(changed("1 gone (Old), 1 changed (Pump)")), undefined);
  assert.equal(newTagsIn({ message: changed("1 new (A)").message }), undefined);
  assert.equal(newTagsIn(null), undefined);
});

test("it asks at most every few seconds", async () => {
  const t = watch([]);
  await t.at(10_000);
  await t.at(10_000 + GATEWAY_EVERY_MS - 1);
  assert.equal(t.asked.length, 1);
});

test("a controller with no gateway is left alone until the next connection", async () => {
  const t = watch([404]);
  await t.check();
  await t.check();
  assert.equal(t.asked.length, 1);
  t.w.reconnected();
  await t.check();
  assert.equal(t.asked.length, 2);
});
