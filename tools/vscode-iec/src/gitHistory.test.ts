import { test } from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";
import {
  parseGitLog,
  LOG_FORMAT,
  gitLog,
  gitShow,
  setGitTrust,
  setGitRunner,
  logArgs,
  showArgs,
  type GitRunner,
} from "./gitHistory";

const FS = "\x1f";
const RS = "\x1e";

test("before the extension says otherwise, git is not allowed", async () => {
  const s = spyFn();
  setGitRunner(s.runner);
  try {
    await gitLog("/p/a.fbd");
    assert.equal(s.calls.length, 0);
  } finally {
    setGitRunner(undefined);
  }
});

test("LOG_FORMAT separates five fields with US and records with RS", () => {
  assert.equal(LOG_FORMAT, `%h${FS}%H${FS}%ad${FS}%an${FS}%s${RS}`);
});

test("parseGitLog reads records newest first, with each commit's own path (renames)", () => {
  // Exactly what `git log --follow --name-only --format=LOG_FORMAT` prints:
  // fields, RS, blank line, the path at that commit, blank line.
  const stdout =
    ["78858b9", "78858b9aaaa", "2026-08-18", "James A Joy", "fix: cap the integral"].join(FS) +
    RS +
    "\n\nplant/program.fbd\n\n" +
    ["db554bf", "db554bfbbbb", "2026-08-17", "James A Joy", "test: settled is not done — stay there"].join(FS) +
    RS +
    "\n\nold/program.fbd\n";
  const commits = parseGitLog(stdout);
  assert.equal(commits.length, 2);
  assert.deepEqual(commits[0], {
    short: "78858b9",
    sha: "78858b9aaaa",
    date: "2026-08-18",
    author: "James A Joy",
    subject: "fix: cap the integral",
    path: "plant/program.fbd",
  });
  assert.equal(commits[1].subject, "test: settled is not done — stay there");
  assert.equal(commits[1].path, "old/program.fbd");
});

test("parseGitLog without --name-only output still yields commits, with an empty path", () => {
  const stdout = ["a1", "a1full", "2026-01-01", "x", "s"].join(FS) + RS + "\n";
  const commits = parseGitLog(stdout);
  assert.equal(commits.length, 1);
  assert.equal(commits[0].path, "");
});

test("parseGitLog tolerates empty output and drops malformed records", () => {
  assert.deepEqual(parseGitLog(""), []);
  assert.deepEqual(parseGitLog("\n"), []);
  const bad = ["abc", "abcdef"].join(FS) + RS;
  assert.deepEqual(parseGitLog(bad), []);
});

test("parseGitLog keeps a subject that itself contains the field separator", () => {
  const stdout = ["a1", "a1full", "2026-01-01", "x", `odd${FS}subject`].join(FS) + RS + "\n\nf.ld\n";
  assert.equal(parseGitLog(stdout)[0].subject, `odd${FS}subject`);
  assert.equal(parseGitLog(stdout)[0].path, "f.ld");
});

function spyFn() { return spy(); }
function spy(): { calls: { args: string[]; env: NodeJS.ProcessEnv }[]; runner: GitRunner } {
  const calls: { args: string[]; env: NodeJS.ProcessEnv }[] = [];
  return {
    calls,
    runner: (_f, args, opts, cb) => {
      calls.push({ args, env: opts.env });
      cb(null, "");
    },
  };
}

test("an untrusted workspace starts no git, for the log or a file's content", async () => {
  const s = spy();
  setGitRunner(s.runner);
  setGitTrust(() => false);
  try {
    assert.deepEqual(await gitLog("/p/a.fbd"), []);
    assert.equal(await gitShow("/p/a.fbd", "HEAD"), undefined);
    assert.equal(s.calls.length, 0);
  } finally {
    setGitRunner(undefined);
    setGitTrust(() => false);
  }
});

test("trust is asked on every call: granted later, git runs", async () => {
  const s = spy();
  setGitRunner(s.runner);
  let granted = false;
  setGitTrust(() => granted);
  try {
    await gitShow("/p/a.fbd", "HEAD");
    granted = true;
    await gitShow("/p/a.fbd", "HEAD");
    assert.equal(s.calls.length, 1);
  } finally {
    setGitRunner(undefined);
    setGitTrust(() => false);
  }
});

test("a trusted workspace's git runs nothing it does not need", async () => {
  const s = spy();
  setGitRunner(s.runner);
  setGitTrust(() => true);
  process.env.GIT_EXTERNAL_DIFF = "planted";
  try {
    await gitLog("/p/a.fbd");
    await gitShow("/p/a.fbd", "abc123", "old/a.fbd");
    assert.equal(s.calls.length, 2);
    for (const c of s.calls) {
      const a = c.args;
      assert.equal(a[0], "--no-pager");
      for (const want of ["core.fsmonitor=false", "core.hooksPath=/dev/null", "log.showSignature=false"]) {
        assert.ok(a.includes(want), want);
        assert.equal(a[a.indexOf(want) - 1], "-c");
      }
      for (const flag of ["--no-ext-diff", "--no-textconv", "--no-show-signature"]) assert.ok(a.includes(flag), flag);
      assert.equal(c.env.GIT_TERMINAL_PROMPT, "0");
      assert.equal(c.env.GIT_EXTERNAL_DIFF, undefined);
    }
    assert.ok(s.calls[0].args.includes("log"));
    assert.equal(s.calls[1].args.at(-1), "abc123:old/a.fbd");
    assert.deepEqual(logArgs("a.fbd").slice(-2), ["--", "./a.fbd"]);
    assert.equal(showArgs("x:y").at(-1), "x:y");
  } finally {
    delete process.env.GIT_EXTERNAL_DIFF;
    setGitRunner(undefined);
    setGitTrust(() => false);
  }
});

test("activate sets the git trust from the workspace's own", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "src", "extension.ts"), "utf8");
  assert.match(src, /setGitTrust\(\(\) => vscode\.workspace\.isTrusted\)/);
});
