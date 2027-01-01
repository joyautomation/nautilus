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
      assert.equal(req.headers["content-type"], "application/json");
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
      assert.match(runOutcomeMessage(o, "DemoLine").text, /still busy when checked; closing the request may stop it; check with `naut logix mode`/);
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

test("Cancel closes the request, then says what the serve says", { timeout: 5_000 }, async () => {
  for (const [program, said] of [
    [{ error: "a deploy is in progress" }, /stopped waiting .* was still busy when checked; closing the request may stop it; check with `naut logix mode`/],
    [{}, /stopped waiting .* was no longer busy when checked/],
  ] as const) {
    const stop = new AbortController();
    let closed!: () => void;
    const gone = new Promise<void>((r) => (closed = r));
    await serve(
      (req, res) => {
        if (req.url === "/api/program") return answer(res, 200, program);
        res.on("close", closed);
        stop.abort();
      },
      async (url) => {
        const o = await requestRun(url, longRequest, 60_000, stop.signal);
        assert.equal(o.kind, "stopped");
        assert.match(runOutcomeMessage(o, "DemoLine").text, said);
        await gone; // the serve saw the request closed
      }
    );
  }
});

// apiFetch.ts's own: the long wait carries the token like every request.
test("apiLongFetch sends the token to the configured controller", async () => {
  let configured = "";
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const Module = require("module");
  const load = Module._load;
  const values: Record<string, () => string> = { token: () => "fake-token", runtimeUrl: () => configured };
  const get = (key: string, d: string) => values[key]?.() ?? d;
  Module._load = function (request: string, ...rest: unknown[]) {
    if (request !== "vscode") return load.call(this, request, ...rest);
    return { env: {}, workspace: { getConfiguration: () => ({ get, inspect: (key: string) => ({ globalValue: values[key]?.() }) }) } };
  };
  try {
    // eslint-disable-next-line @typescript-eslint/no-require-imports
    const { apiLongFetch } = require("./apiFetch") as typeof import("./apiFetch");
    let sent: string | undefined;
    await serve(
      (req, res) => ((sent = req.headers.authorization), answer(res, 200, { mode: "Run" })),
      async (url) => {
        configured = url;
        assert.deepEqual(await requestRun(url, apiLongFetch), { kind: "run", mode: "Run" });
      }
    );
    assert.equal(sent, "Bearer fake-token");
  } finally {
    Module._load = load;
  }
});
