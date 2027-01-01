// One request over node's http, waiting as long as it is told to: fetch()
// gives up on an answer's headers after 300 s. apiFetch.ts adds the token
// (apiLongFetch); this only sends what it is given.

import * as http from "node:http";
import * as https from "node:https";

export type Answer = { status: number; statusText: string; body: string };
export type LongInit = { method: string; headers?: Record<string, string>; body?: string; signal?: AbortSignal };
export type Send = (url: string, init: LongInit, waitMs: number) => Promise<Answer>;

export const longRequest: Send = (url, init, waitMs) =>
  new Promise((resolve, reject) => {
    const transport = url.startsWith("https:") ? https : http;
    const req = transport.request(url, { method: init.method, headers: init.headers, signal: init.signal }, (res) => {
      let text = "";
      res.setEncoding("utf8");
      res.on("data", (c: string) => (text += c));
      res.on("error", reject);
      res.on("end", () => {
        clearTimeout(timer);
        resolve({ status: res.statusCode ?? 0, statusText: res.statusMessage ?? "", body: text });
      });
    });
    const timer = setTimeout(() => req.destroy(new Error(`no answer in ${Math.round(waitMs / 60000)} minutes`)), waitMs);
    req.on("error", (e) => {
      clearTimeout(timer);
      reject(e);
    });
    req.end(init.body);
  });
