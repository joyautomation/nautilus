import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as http from "node:http";
import { AddressInfo } from "node:net";
import { longRequest } from "./longRequest";
import { requestRun, runOutcomeMessage } from "./logixRunRequest";

type Handler = (req: http.IncomingMessage, res: http.ServerResponse) => void;

async function serve(handler: Handler, body: (url: string) => Promise<void>) {
  const server = http.createServer(handler);
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  try {
    await body(`http://127.0.0.1:${(server.address() as AddressInfo).port}`);
  } finally {
    server.closeAllConnections();
    server.close();
  }
}

const answer = (res: http.ServerResponse, status: number, v: unknown) => {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(v));
};

test("the mode the serve answers is what is said", async () => {
  await serve(
    (req, res) => {
      assert.equal(req.method, "POST");
      assert.equal(req.url, "/api/logix/run");
      setTimeout(() => answer(res, 200, { mode: "Run" }), 50);
    },
    async (url) => assert.deepEqual(await requestRun(url, longRequest), { kind: "run", mode: "Run" })
  );
});

test("a refusal carries its reason and the controller's mode", async () => {
  await serve(
    (_req, res) => answer(res, 502, { error: "putting the controller in Run: key switch in Program", mode: "Program" }),
    async (url) => {
      const said = runOutcomeMessage(await requestRun(url, longRequest), "DemoLine");
      assert.equal(said.level, "error");
      assert.match(said.text, /DemoLine in Run failed — .*key switch in Program \(the controller is in Program\)/);
    }
  );
});

test("no answer while the serve is still busy: still going", async () => {
  await serve(
    (req, res) => {
      if (req.url === "/api/program") answer(res, 200, { error: "a deploy is in progress" });
    },
    async (url) => {
      const o = await requestRun(url, longRequest, 100);
      assert.equal(o.kind, "going");
      assert.match(runOutcomeMessage(o, "DemoLine").text, /still being put in Run/);
    }
  );
});

test("a lost connection with the serve idle: unknown, not a claim either way", async () => {
  await serve(
    (req, res) => (req.url === "/api/program" ? answer(res, 200, {}) : req.socket.destroy()),
    async (url) => {
      const o = await requestRun(url, longRequest);
      assert.equal(o.kind, "unknown");
      assert.match(runOutcomeMessage(o, "DemoLine").text, /may still have happened, so check with `naut logix mode`/);
    }
  );
});

test("nothing listening: failed, naming where", async () => {
  let url = "";
  await serve(
    () => {},
    async (u) => void (url = u)
  );
  const o = await requestRun(url, longRequest);
  assert.equal(o.kind, "failed");
  assert.match(runOutcomeMessage(o, "DemoLine").text, /nothing answers at http:\/\/127\.0\.0\.1:\d+ \(.*ECONNREFUSED/);
});
