#!/usr/bin/env node
// Joins the changelog fragments of a package into its CHANGELOG.md at release
// time (RELEASING.md). A PR adds one file, <package>/changes/<slug>.md, so two
// open PRs never edit the same lines.
//
//   changelog-join.mjs <package dir> '<release heading>'   join and delete
//   changelog-join.mjs --check [<package dir>...]          validate only
//
// A fragment is one or more "### Kind" headings, each followed by its entries.
// The join writes the release heading above the newest one, one section per
// kind, a kind's entries in fragment file name order.
import { readFileSync, readdirSync, writeFileSync, rmSync } from "node:fs";
import { join } from "node:path";

// The kinds each package may use, in the order the release lists them, and the
// shape of its release heading. vscode-stable.yml finds a section by "## [".
const packages = {
  "tools/vscode-iec": {
    kinds: ["Changed", "Added", "Deprecated", "Removed", "Fixed", "Security"],
    heading: /^## \[\d+\.\d+\.\d+\] - \d{4}-\d{2}-\d{2}$/,
    example: "## [0.21.6] - 2027-01-15",
  },
  hmi: {
    kinds: ["Fixed", "Added", "Changed", "Deprecated", "Removed", "Security", "Upgrading"],
    heading: /^## \d+\.\d+\.\d+ — \d{4}-\d{2}-\d{2}( \(.+\))?$/,
    example: "## 0.12.0 — 2027-01-15 (minor: additive, no breaking changes)",
  },
};

function fail(msg) {
  console.error(`changelog-join: ${msg}`);
  process.exit(1);
}

const trim = (lines) => {
  while (lines.length && !lines[0].trim()) lines.shift();
  while (lines.length && !lines.at(-1).trim()) lines.pop();
  return lines;
};

// fragments returns the fragment file names, README.md (the format's note,
// which also keeps the directory in git) left out.
function fragments(dir) {
  let names;
  try {
    names = readdirSync(join(dir, "changes"), { withFileTypes: true });
  } catch (e) {
    if (e.code === "ENOENT") return [];
    throw e;
  }
  return names
    .filter((n) => n.name !== "README.md")
    .map((n) => {
      // Anything else would be left behind by the join without a word.
      if (!n.isFile() || !n.name.endsWith(".md")) fail(`${dir}/changes/${n.name}: not a .md file`);
      return n.name;
    })
    .sort();
}

// read returns a package's CHANGELOG. An Unreleased section there is notes the
// join would not pick up (a hand-resolved merge conflict can bring one back).
function read(dir) {
  const file = join(dir, "CHANGELOG.md");
  const log = readFileSync(file, "utf8");
  if (/^## \[?Unreleased\]?/im.test(log)) fail(`${file} still has an Unreleased section: move it into ${dir}/changes/`);
  return log;
}

// sections reads every fragment into { kind: [entry block, ...] }.
function sections(dir, { kinds }) {
  const out = {};
  for (const name of fragments(dir)) {
    const file = `${dir}/changes/${name}`;
    const found = [];
    for (const line of readFileSync(join(dir, "changes", name), "utf8").replace(/\r\n/g, "\n").split("\n")) {
      if (/^#{1,3} /.test(line)) {
        const kind = line.startsWith("### ") ? line.slice(4).trim() : "";
        if (!kinds.includes(kind)) fail(`${file}: heading "${line}" is not one of ${kinds.map((k) => "### " + k).join(", ")}`);
        found.push({ kind, lines: [] });
      } else if (found.length) {
        found.at(-1).lines.push(line);
      } else if (line.trim()) {
        fail(`${file}: text before the first "### " heading`);
      }
    }
    if (!found.length) fail(`${file}: empty, it needs a "### " heading and an entry`);
    for (const { kind, lines } of found) {
      if (!trim(lines).length) fail(`${file}: "### ${kind}" has no entry`);
      (out[kind] ??= []).push(lines.join("\n"));
    }
  }
  return out;
}

const [first, second, ...rest] = process.argv.slice(2);
if (first === "--check") {
  const dirs = [second, ...rest].filter(Boolean);
  for (const dir of dirs.length ? dirs : Object.keys(packages)) {
    if (!packages[dir]) fail(`no package "${dir}"`);
    read(dir);
    sections(dir, packages[dir]);
  }
} else {
  const pkg = packages[first];
  if (!pkg || !second || rest.length) fail(`usage: changelog-join.mjs <${Object.keys(packages).join("|")}> '<release heading>' | --check`);
  if (!pkg.heading.test(second)) fail(`heading "${second}" is not like "${pkg.example}"`);
  const file = join(first, "CHANGELOG.md");
  const log = read(first);
  // A second section for one version would split its notes, and the stable
  // release notes would show only the first.
  const version = second.match(/\d+\.\d+\.\d+/)[0];
  if (new RegExp(`^## \\[?${version.replaceAll(".", "\\.")}(?![\\d.])`, "m").test(log)) fail(`${file} already has a ${version} section`);
  const at = log.search(/^## /m);
  if (at < 0) fail(`${file} has no "## " release heading to insert above`);
  const found = sections(first, pkg);
  const body = pkg.kinds.filter((k) => found[k]).map((k) => `### ${k}\n\n${found[k].join("\n")}\n\n`);
  if (!body.length) fail(`no fragments in ${first}/changes/: nothing to release`);
  writeFileSync(file, `${log.slice(0, at)}${second}\n\n${body.join("")}${log.slice(at)}`);
  for (const name of fragments(first)) rmSync(join(first, "changes", name));
}
