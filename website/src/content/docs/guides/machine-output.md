---
title: Machine-readable output (--json)
description: The stable JSON that naut check and naut logix diff print, for scripts, CI and other tools.
---

`naut check --json` and `naut logix diff --json` print **one JSON object on
stdout** and nothing else. The exit code is the same as in the text form.

## The stability rule

Both objects carry a `schema` number (currently `1`).

- Within one schema number, changes are additive: new fields may appear, so
  ignore fields you do not know.
- Removing or renaming a field, or changing a field's type, bumps `schema`.
- The contract is the field names, the verdict and severity strings, the kind
  names, `ok`, and the exit codes. Free-text fields (`message`, `fix`,
  `details`, `cause`) are for people; do not parse them.

## naut check --json

```sh
naut check --json .
```

Exit 0 when there are no errors, 1 when there is at least one.

```json
{
  "schema": 1,
  "target": "",
  "files": 1,
  "errors": 1,
  "warnings": 0,
  "infos": 0,
  "complete": false,
  "render": "no-hmi",
  "render_pages": 0,
  "render_skipped": [],
  "silenced": [],
  "diagnostics": [
    {
      "file": "main.st",
      "line": 3,
      "col": 6,
      "severity": "error",
      "id": "st/compile",
      "message": "undeclared identifier \"y\" (declare in VAR_* or VAR_GLOBAL block)"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `file` | Project-relative, forward slashes; `""` when there is none. |
| `line`, `col` | 1-based; `0` when unknown. |
| `severity` | `error`, `warning` or `info`. An `info` is a notice and changes no exit code; for example `driver/memory-tags` names the tags a `memory` entry in `drivers:` owns. |
| `id` | The rule's code, for example `st/compile`; `""` while a site has none. |
| `fix` | Present only when there is an obvious fix. |
| `complete` (top level) | Whether the check looked at everything it was asked to, apart from the screens (`render`). With `false`, the diagnostics may not be all of them: fix what is listed and check again. See [What `complete` means](#what-complete-means). |
| `render` (top level) | What was looked at in a browser. **Only `done` says every screen was loaded** (every page, at desktop and phone size, and nothing failed). A caller that cares about screens requires `done`. The others: `incomplete` (some screens were not loaded: `render_skipped` says which and why; it can be given with no browser used at all, for a prebuilt screen or a nested project, even with `--render=false`; the exit code is not changed by it), `off` (`--render=false`, a screen naut generates whole, or errors stopped the check before the screens), `no-hmi` (no project in scope has a screen), `no-browser` (none on this machine, or it cannot run one: a blank page fails too) or `failed` (a page fails the browser twice, `hmi/render-failed`, a page never finishes loading, its address opens another page, none, or something that is not the screens, such as a path naut's server answers itself (`api/…`, `signin`, `_nautilus`), a page whose address is also a file of the build, such as one in `static/` (`hmi/error`, said with `--render=false` too), or the screen does not build). |
| `render_reason` (top level) | Present only while `render` is `no-browser`: `not-found` (no Chrome, Chromium or Edge, or `NAUT_BROWSER=none`), `listen` (naut could not listen on loopback: a fault of the machine, not a missing browser) or `browser-failed` (a browser was found and could not be used, or `NAUT_RENDER_TIMEOUT` or `NAUT_BROWSER_START_TIMEOUT` is not a duration). Over several projects, the first one. |
| `render_pages` (top level) | How many screen pages the browser opened: loaded at desktop and phone size, at the address that opens them, summed over the projects checked. A page that throws counts; a skipped one, one that never finished loading, failed the browser or opened another page does not. `0` when nothing was rendered. |
| `render_skipped` (top level) | The screens not looked at, each `{"page", "reason"}`; `[]` when none. Reasons: `budget` (the time for the whole render ran out: 3 minutes, or `NAUT_RENDER_TIMEOUT`), `route-parameter` (a route like `/[id]`: no one URL to open), `prebuilt` (`server.hmi` names a finished build, or one sits in `.naut/hmi`: naut serves it but does not open it) and `nested-project` (a project in a subdirectory with a screen, named by its path as you gave it to `naut check`, for example `plant` or `sub/plant`: naut checks the project in the directory it is given). A caller may accept a reason it knows, such as `route-parameter` alone. |
| `silenced` (top level) | Every warning that was switched off and would otherwise have been in `diagnostics`, by `check: disable:`, an `@allow` pragma (in a program, on a tag's entry, in an asset type or a screen) or a row's `allow:`; `[]` when none. Each is `{"id", "page", "file", "line", "reason"}`: `id` is the rule's own code (a Siemens warning is listed by its rule, once per place, where `diagnostics` may give one summary line); `page` is the screen's route for a screen warning and the file otherwise; `file` and `line` are present when there is one; `reason` is the text as written, and absent for `check: disable:` or a pragma with none. Errors cannot be switched off. Only what the check looked at is listed (see `complete` and `render`). A gate that must tell a clean project from a silenced one requires `[]`. |
| `sim_only` (top level) | Present only with [`--sim-only`](#checking-a-project-you-do-not-trust). `replaced` is everything that does something else than the project says. |

### What `complete` means

`complete` is `true` only when the check got to the end of everything it was
asked to look at. It says nothing about whether there are errors: a project
with a tag the manifest does not declare is checked to the end, and is
`"errors": 1, "complete": true`.

It is `false` when:

- a file has an error of its own (it does not parse or compile, a library it
  uses is broken, a `--target` writer refuses it, a file the manifest names is
  missing, the virtual devices do not load). The checks across the manifest and
  the programs (tags, alarms, scenes, screens and the rest) then do not run;
- the project stops loading or composing (`manifest/load`, `tags/invalid`,
  `alarms/invalid` and the like);
- one set of rules cannot run while the others do: the Siemens writer cannot
  read the project, `target.logix.hardware` or `target.logix.definitions` does
  not read, or the requirements file does not read or has the wrong shape;
- there is a manifest in scope that was not cross-checked. `naut check` checks
  one project: the first directory given that holds a manifest. A second
  project, named or found below, has its files compiled but not its manifest
  checked;
- `--sim-only` refuses the tree before reading it.

Sources under `.git`, `node_modules` and `vendor` that no manifest names are not
part of what is asked: `naut check` does not walk them.

A directory with no sources and no manifest is `true`: there was nothing to
look at. Naming files (`naut check main.st`) asks about those files only, so
`complete` can be `true` without any manifest check: name the project's
directory for a verdict on the project.

Screens are not part of it. `render` says what was looked at in a browser, and
`sim_only` what `--sim-only` replaced, so a caller that wants the screens too
requires `"complete": true` and `"render": "done"`.

### What `naut check` runs

- `naut check --render=false` runs nothing from the project. It starts no
  process, opens no network connection, opens no listener and looks no name up
  (an `opcua` endpoint that is not an address or `localhost` counts as reachable
  from outside, without a lookup). It parses and compiles; the HMI is built
  in-process. Use this mode when the project was written by someone you do not
  trust. What holds it: a run over the example projects with every address
  pointed at a listener the test owns sees no connection; a test counts name
  lookups; and `cmd/naut/testdata/check-reach.txt` lists every file in the module
  that can start a process, each with the reason `check` does not reach it.
  That is a list a person read, not a proof that no path reaches a process.
- With render on (the default), a project that has an HMI app is opened in the
  machine's Chrome, Chromium or Edge. **The project's JavaScript runs in that
  browser.** By default the browser reaches only the page's own origin (the
  local server naut starts): a request to any other host, a second port on this
  machine included, a `fetch`, an image, a WebSocket or a WebRTC
  connection, is refused and said as the warning `hmi/render-blocked`, once per
  host and page (the first 10 hosts, then one line for the rest), naming the
  host (a `file:` or `ftp:` URL, which has none, by its scheme) and never the
  URL. A worker's own requests are refused too but not said, and so are those
  of a window the page opens; asking to open one on another origin is said. The browser's own
  background traffic (component updates, Safe Browsing, metrics) is off,
  whatever else is set. `--render-external` lifts the block on the page's
  requests, for a screen that needs a CDN or a font host; `check: disable: [hmi/render-blocked]` in
  `nautilus.yaml` silences the warning. This is a guard on the browser naut
  starts, not a sandbox: for a project you do not trust, run `naut check` in a
  sandbox too (below), or use `--render=false`.
- The browser never gets naut's standard output, so it cannot write into the
  JSON. A page can still catch its own errors: `"render": "done"` means every page
  loaded, not that the page works. An error a page only hides from the browser
  (`window.onerror` returning `true`, `preventDefault()` on a rejection) is
  still an `hmi/render-error`. A page that misbehaves after it was looked at
  cannot be seen. Each page, at each size, has a browser context of its own and
  no service worker answers it, so no storage, cookie, cache or worker of one
  page reaches another. Pages of one check do share the render server's tag
  state (a tag one page sets is still set for the next).
- A 3D view the browser can give no WebGL context is the error `hmi/no-webgl`,
  once per page: the fault is the machine's (no GPU or software GL the
  browser can use), not the page's. The 3D kit's `SceneView` says so in place of
  the view, so the rest of the page is still looked at. A page that makes a
  three.js renderer itself and lets it throw gets the same ID, with three's line.
- A page that hangs or crashes the browser, before or after it answers naut's
  probe, is an `hmi/render-failed` error, after naut has tried again in a fresh
  browser and checked that a blank page loads. If a blank page fails too, the
  machine is the problem: the result is an `hmi/not-rendered` info and
  `"render": "no-browser"`. When the time for one project's whole render (3 minutes, or
  `NAUT_RENDER_TIMEOUT`, a Go duration such as `10m`) runs out, the
  screens not yet looked at are listed in `render_skipped` with `budget`, and
  `render` is `incomplete`.
- A page that uses up the machine (memory, processes) can end the check in
  `no-browser`, or with no JSON at all. **No JSON is not clean.**
- The pages can call the local server naut starts for the render. It has no
  project directory or driver behind it: a page can set or force a tag value in
  memory, and nothing else changes. No project file is written and no driver is written.
- A symlink inside the project is followed to wherever it points, except by the
  build of the screens: that uses only the project's own files, and anything else
  is an `hmi/outside-project` error
  ([operator screens](/guides/operator-screens/#files-outside-the-project)).
  `--sim-only`, below, stays the mode for a project you did not write.

### Running check under a sandbox

A sandbox holds even where a guard is wrong. With bubblewrap, no network at all
(the render talks to its own server on loopback, which the empty network
namespace still has), the machine and the project read-only
(the render writes nothing into the project):

```sh
bwrap --unshare-all --die-with-parent --ro-bind / / --dev /dev --proc /proc \
  --tmpfs /tmp --ro-bind "$PWD" /tmp/project \
  naut check --json /tmp/project
```

`--unshare-all` includes the network, so the page can reach nothing, with or
without `--render-external`. Chrome needs the `/dev` and `/proc` above and a
writable `/tmp` for its profile; on a machine that restricts user namespaces
(an AppArmor profile), Chrome's own sandbox may need `--no-sandbox`, which is
safe only inside a sandbox like this one. (Tried on a lift-station example:
the render ran to `done`, but a 3D screen could not get its WebGL context in
that sandbox; give the sandbox the GPU or software-GL files it needs, or accept
that for 3D screens.)

### Checking a project you do not trust

`naut check --sim-only DIR` is for a tool that checks projects other people or
programs wrote. Nothing in the project decides what naut touches:

- **No file outside `DIR` is read.** A link that leads out of the project, a `..`
  or absolute path to a virtual device's profile or process model, and a screen's
  import, `import.meta.glob`, `url()` or `static/` file from outside, or from
  the project's own `.git`, are each a
  `sim/outside-project` error. (A program, tag file or alarm file named that way
  is a `manifest/missing-file` error, as in every check.) With a link that leads
  out, the check stops there and compiles nothing. The message names the link or
  the path as the project writes it, never what is behind it. Links inside
  `node_modules` are not errors by themselves; a screen that imports through one
  that leads out is. A manifest or a library in a directory above `DIR` is not
  looked for. One exception, which the project has no say in: building a screen
  looks for a `package.json`, a `.pnp.cjs`, a `.pnp.js` and a `.pnp.data.json` in the
  directories above naut's own package cache (in the user's cache directory, or where
  `NAUT_HMI_PACKS` says). A broken one is named, not quoted. The first screen naut
  builds unpacks that cache.
- **Nothing real is built.** Each driver that reaches something is a simulated one
  with the same tags (`memory`, `runtime` and `replay` drivers reach nothing and
  run as they are), each channel reaches no peer, and the sections that listen, connect or write
  (`opcua:`, `sparkplug:`, `redundancy:`, a historian and others) are off.
- **A screen is built from its own files.** A `package.json` of the project counts
  for nothing, so what only it can decide is not judged: an import of a directory
  that has one, a `#name` import, and an error inside an npm package in the
  project's `node_modules` (a syntax error there is an `hmi/error` all the same).
  Neither is an `import()` or a `require()` of anything but a plain string, a script or style sheet in a `data:` URL, or an import that
  is no file, `$lib` or package name. Each is a `sim/screen-not-judged` warning,
  and the screen is then not known to build: run a plain check for that, if you
  trust the project. It is a warning, so the exit code is 0: a tool that needs a
  verdict on the screens looks for `sim/screen-not-judged`. A `browser` map in the
  app's own `package.json` is ignored without a word. `import.meta.glob` works as
  always, without `.git`. npm packages imported by name are an `hmi/error`, as in
  every check, unless a file in `node_modules` imports them: that is not judged.
- **No process starts**, git and the browser included, so `render` is never
  `done`. `--render` together with `--sim-only` is refused.

What the project asks for and does not get is listed twice: as a `sim/replaced`
info each, and in the JSON:

```json
"sim_only": {
  "replaced": [
    { "key": "server.historian", "action": "off" },
    { "key": "retain", "action": "state-dir" },
    { "key": "drivers", "name": "plc", "type": "eip", "action": "simulated" },
    { "key": "channels", "name": "press", "type": "cip", "action": "offline" }
  ]
}
```

| `action` | Meaning |
|---|---|
| `off` | The key has no effect. |
| `state-dir` | The path is not used. Only the person who starts naut says where this is kept; a check keeps nothing. |
| `simulated` | A simulated driver takes the driver's place. Its inputs hold their `init:` values. |
| `offline` | The channel reaches no peer: `READ` and `WRITE` report `STATUS` -2. For a driver, only from `naut run` with [`--sim-drivers=offline`](#running-a-project-you-do-not-trust): it is not connected. |

A manifest key or a driver type that naut has no decision for is an error when a
project uses it (`sim/undecided-key`, `sim/undecided-driver`), not a guess.

The flag goes **before** the directory: after it, the check is refused with exit
code 2, so that it is never silently ignored. It takes one directory, the one that
holds the manifest.

What it does not check: a replaced driver's own settings and its manifest file,
so run a plain `naut check --render=false` too before the project meets real
equipment. What it cannot see: a hard link is a file of the project like any
other, and a tree that somebody changes while the check runs is not the tree it
looked at. It is a rule inside naut and not a sandbox of the operating system;
it also sets no limit on time or memory.

### Running a project you do not trust

*New in v0.25: in v0.24 and earlier releases only `naut check` has `--sim-only`, not `naut run`.*

`naut run --sim-only [--state-dir STATE] [--sim-drivers=offline] [--retain-from-project] DIR` starts the controller under the same
rules: the project is looked at first, nothing is started when a link leads out of
it, and everything in the section above holds for as long as it runs. A file that
naut reads later, such as a page it serves, is judged when it is read, so a link
made after the start leads nowhere, and a special file (a named pipe) among the
pages answers 404. What is left is a change in the instant between the look and
the read. Later changes to `nautilus.yaml` have no
effect: the next start looks at everything again.

What a controller that stays up adds:

- **You say where it listens**, with `NAUTILUS_ADDR`; `server.addr` is ignored. Without
  it naut takes `localhost:8080`, or the next free port. With an address that other
  machines can reach, the banner says so.
- **You say where its state is.** The retained values, the audit journal, the users
  and the notes are in `--state-dir`, whatever the project names. Without it they are
  in a temporary directory that only you can open, removed at the end; a run that was
  killed leaves it behind (`naut-sim-*`). The directory may not be in the project, or
  hold it. Use one for each project: the users and the retained values of one would
  count in the other. A directory you keep also keeps a program that was edited
  online, and the next start runs that one in place of the project's file until the
  edit is rolled back. When other users of the machine have access to a directory
  you named, naut says so.
- **You say whether it starts from the project's retained values.** By default a twin starts at the
  `init:` values. With `--retain-from-project` it starts from the values in the file that
  `retain.file` names (`retain.json` without one), such as setpoints committed with the project.
  naut copies them into the state directory, once: when that already has a `retain.json`, that
  one counts, and stderr, the banner and `GET /api/state` say so. The project's file is only read, never written.
  - Copied are the tags, the retained members of wired instances and the `VAR RETAIN` locals of
    programs. As at any start, a value counts only where the project still declares it retained.
  - Not copied is everything else: programs edited online, so that the project's own source runs,
    the I/O configuration, acknowledged and shelved alarms, substitutes, and the state of a
    redundant pair, of push messages and of the parameters' write-back.
  - The path is relative to `DIR`, where a plain run takes it relative to the directory it is
    started in. A path outside the project, which an absolute one always is here, is not looked at.
  - A file that is outside, missing or broken stops nothing: the twin starts at `init:`, and
    stderr, the banner and the built-in dashboard at `/` say so. The dashboard does not when the
    project's own screens are at `/`.
  - `GET /api/state` has it as `simOnly.retained`: `used`, `file`, `copied` (how many `tags`,
    `instances` and `programs` the file has), `dropped` (the `name` and `reason` of what was not
    copied, without its values; a key that naut does not know is not listed) and, when `used` is false, the `reason`. For a broken file that is
    the line and what is wrong, not what is written there. Without the flag there is no
    `simOnly.retained`.
- **You say whether the devices answer.** By default each simulated driver does: its
  inputs hold their `init:` values with good quality, and its `__Online` tags read TRUE. A Sparkplug
  host's `<tag>__Reported` has the written tag's value from its first write on, and is
  `notConnected` before it. With
  `--sim-drivers=offline` it was never reached, as in a plain run with no network, so you see
  what the program does then: `__Online` (and a `siemens` driver's `__Run`) reads FALSE, the
  driver's other inputs and its outputs have the quality `notConnected`, what the program
  writes goes nowhere, and `GET /api/drivers` has a row for each driver with the state
  `offline`. It differs from a plain run in what only the driver's own manifest could say,
  because naut does not read that here. Every input and output that no `runtime` or
  `replay` driver has counts as one of the driver's, also one that no driver delivers. An
  output reads `notConnected` for every kind, where some real drivers report on inputs only. An
  input reads its `init:` (or zero) for every kind, where a plain run stops the scan with a
  fault for one that a `plcnext` or `optommp` driver has not delivered. A connection tag that the
  manifest gives a name not ending in `__Online` reads its `init:` too, and any input whose name
  ends in `__Outages`, `__WatchdogTrips`, `__LastPollMs` or `__LastBirthMs` counts as the driver's
  own counter and reads 0. One that ends in `__ReportedGood` reads FALSE. `memory`, `runtime` and
  `replay` drivers run as they are.
- **What is read outside `DIR` is yours or naut's own**: the state directory, the
  certificate and key of `NAUTILUS_TLS_CERT` and `NAUTILUS_TLS_KEY`, and the HMI
  packages that come with naut. Naut unpacks those once to `nautilus/hmi-packs` in
  your cache directory, or in the state directory when you have none or it cannot be
  written. (A check then uses a temporary one and removes it.) `HOME`,
  `XDG_CACHE_HOME` and `TMPDIR` therefore count as they do for any program.
- **Your environment is not the project's.** Of naut's variables only `NAUTILUS_ADDR`,
  `NAUTILUS_TLS_CERT`, `NAUTILUS_TLS_KEY`, `NAUTILUS_TOKEN`, `NAUTILUS_TOKEN_<NAME>`
  and `NAUTILUS_ALLOWED_HOSTS` count, the supervisor's (`NOTIFY_SOCKET` and the
  watchdog's), and those for naut itself: `NAUT_HMI_PACKS`, and the limits
  `GOMAXPROCS` and `NAUTILUS_RT_LIMIT_MS`. `NAUT_HMI_SHARED` does not.
- **Sign-in stays on.** A service token of the project whose `NAUTILUS_TOKEN_<NAME>` you
  have not set lets nobody in and is listed. To add a person, run
  `naut users --state-dir STATE add NAME` from a directory outside the project: this
  command reads the `nautilus.yaml` of the directory it is run in, or of `--project`,
  and follows links there.
- **The project is not written**, and git is not run: there is no program history,
  `activate` finds no commit, and changes to the I/O configuration answer 503. The
  program can be edited online where `server.online-edits` allows it; the edit is in
  the retained state and not in the project's files.
- **The kernel refuses the network too**, on Linux on amd64 and arm64. Once naut listens,
  and before it reads the project, no new socket can be made by naut or by any program
  started from it, except Unix sockets and netlink's route ones, which tell
  the machine's own addresses. It is a second barrier behind the rules above, and only `naut run --sim-only` has it: `check`, `build` and `hmi` with `--sim-only` do not.
  It does not cover files or Unix sockets. Nor does it cover sockets that are open already: native
  code running inside naut, though nothing in naut itself, could point the listening socket or an
  accepted connection at another address. Where you do not trust the network, set `NAUTILUS_ADDR` to
  a loopback address, such as `127.0.0.1:8080`. Where the kernel
  or a container does not allow it, or on another system, naut runs without it: the banner
  says `kernel backstop: off` and why. `GET /api/state` has it as
  `"simOnly": {"kernelBackstop": "on"}`, or `"off"` with a `reason`.
- **What is off is listed as off.** `GET /api/state` has `simOnly.replaced`, the list that
  `naut check --sim-only --json` prints as `sim_only.replaced` (with `--sim-drivers=offline`, a driver's `action` is `offline`). `GET /api/cameras` lists the
  project's cameras with `id`, `label`, `asset`, `view`, `"off": true` and a `reason`; a snapshot,
  a stream and an HLS file of one answer 503, and naut's camera panel says why there is no picture. A
  row with no usable `id`, with the `id` of a row before it, or with no `asset` is not in the list. The others are as the project writes them, so
  an `asset` that `plant.yaml` does not have, which a plain check refuses, is listed too. A live view that is asked for is in the audit journal as `camera.view`, `refused` or `error`. The routes that move a camera
  and those of the pictures kept for alarms are not there (404). A project with `sparkplug:` has a
  row in `GET /api/drivers` with the state `offline` and the message `switched off in sim-only`. None
  of them has an address, a broker or a user name, nor the Sparkplug group and node names.
- **It says what it is.** Each replaced item is a line on stderr, the banner says
  `sim-only`, and every response that naut's handlers give has the header `Naut-Sim-Only: 1`. (A
  request that is not valid HTTP is answered before it gets to them.)
- **Names in the project cannot steer your terminal** or make a line of their own. What
  naut prints of the project in this mode has line ends, control characters and marks that
  turn text around as escapes (`\n`, `\x1b`, `\u202e`), so a message of several lines is one
  line here. A line that is longer than your terminal is wide still runs on in the next
  row; in the banner the project's names are in quotes, and naut breaks none of them.
  `naut check --sim-only` does the same; its `--json` has them as JSON escapes,
  which a parser reads back as the text they were.
- **Only the pages that need what is not judged are missing.** Where a page, a layout above it, its
  `load` or a file one of them imports is not judged in this mode (see above), naut puts a module of
  its own in that file's or import's place, which only throws. At its address the page says
  `not shown in sim-only:`, the file, the line where it is known, and the rule; the other
  pages run. What such a page imports before that module has run by then. A page that asks for the
  module only with `import()` may open without it: naut cannot tell whether the page waits for it at once,
  and then it is not shown either. stderr lists the pages, and `GET /api/state` has them as `simOnly.screens`:
  `{"built": true, "leftOut": [{"page": "/trend", "message": "hmi/src/lib/x.js:3:9: …"}]}`, with
  `"partly": true` for one that may open. naut's own `/components` page has the components
  of the project's mimics in it, so one that is not judged takes it out too. The built-in dashboard is at `/` instead when the
  screens cannot be built: a mistake in them, a file outside the project, an import in a style sheet
  that is not judged, a package in the project's `node_modules` that does not build, or every page needs
  such a module at once.
  It says why, stderr does too, and `simOnly.screens` has `"built": false` and the `errors`.
  With `auth:` on, `/api/state` needs a sign-in, and so does opening a page, but the scripts of the
  screens, with these reasons in them, do not.

Apart from that, it is not a sandbox of the operating system. It sets no limit on processor time, on
memory or on the disk space the state takes, and the project's pages run their
JavaScript in the browser of whoever opens them.

### A clean check means the named files were read

When a `nautilus.yaml` is in scope, `naut check` always checks it, even when
the directory walk finds no `.st`, `.ld`, `.fbd` or `.sfc` file.

- Every manifest is checked: the one in each path argument, and any in a
  subdirectory. With `-m`, only the path arguments are checked, not nested
  manifests of that name.
- Every program a task names, and every `tag-files:` and `alarm-files:` entry,
  must be a file. A name that does not exist, is a directory, or points outside
  the project (`../x`) is an error with id `manifest/missing-file`, at the
  manifest line and column of the path.
- Only the path is checked. A symlink inside the project is followed to
  wherever it points, but not with `--sim-only`.
- A program under a directory the walk skips (`vendor/`, `node_modules/`,
  `.git/`) is compiled like any other, so it cannot hide there.
- A missing file is reported with the other errors, and the check goes on.
- A manifest that does not read is a `manifest/load` error in the JSON, as well
  as a message on stderr.

So `files: 0` with `errors: 0` happens only for a tree with no manifest under
the paths given.

## naut logix diff --json

```sh
naut logix diff --json controller-export.L5X --project ./my-project
```

It lists **every** item, `SAME` ones included, whether or not you pass `-v`.
The exit codes are the ones in [Checking a round trip](/guides/logix-diff/).

```json
{
  "schema": 1,
  "ok": false,
  "complete": true,
  "summary": {
    "same": 1,
    "equivalent_text": 0,
    "changed": 1,
    "refused": 0,
    "not_carried": 0
  },
  "values_compared": true,
  "cause": "",
  "items": [
    {
      "kind": "tag",
      "name": "Main.Count",
      "verdict": "SAME",
      "details": []
    },
    {
      "kind": "routine",
      "name": "Main/Run",
      "verdict": "CHANGED",
      "details": [
        "rung 2 differs"
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `ok` | `true` exactly when the exit code is 0. |
| `complete` | `false` when anything is `REFUSED` or `NOT-CARRIED`: the comparison did not judge everything, so a clean-looking list proves nothing. |
| `summary` | The number of items per verdict. |
| `values_compared` | `false` with `--ignore-values`: tag values were left out, so `ok` says nothing about them. |
| `values_only` | Only with `--ignore-values`: how many tags differ, or cannot be compared, in their values alone. |
| `settings` | Only with `--ignore-values`: the block settings the source states that the upload has at another value, each with `name`, `routine`, `upload` and `project`. `upload` is empty when the upload has no value for it. They do not count in `ok`. |
| `settings_unread` | Only when the settings of a routine could not be read: one line for each, with the reason. |
| `cause` | Why part of the project could not be rendered; `""` when there is none. |
| `items[].kind` | `controller`, `module`, `task`, `program`, `tag`, `udt`, `udt-member`, `aoi`, `aoi-param`, `routine`, or `task-file`. |
| `items[].verdict` | `SAME`, `EQUIVALENT-TEXT`, `CHANGED`, `REFUSED` or `NOT-CARRIED`. |
| `items[].details` | What differs, one sentence each. Not part of the contract. |

## naut logix pull --json

```sh
naut logix pull --project ./my-project --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' --json
```

One object on stdout, always, including when it stops or fails (progress and
agent events go to stderr). Exit codes: `0` pulled (a project-only change kept
is still 0), `5` stopped with nothing written, `2` usage or the project cannot
be read, `1` the upload or a write failed.

```jsonc
{
  "schema": 1,
  "ok": false,
  "stopped": true,
  "fresh": false,
  "controller": "Line",
  "comm_path": "AB_ETH-1\\10.0.0.5\\Backplane\\0",
  "summary": { "same": 3, "kept": 1, "stopped": 1, "gone": 1 },
  "items": [
    { "kind": "routine", "name": "Fill_Side.ld", "verdict": "STOPPED", "details": ["changed on both sides since the last import or pull: ..."] },
    { "kind": "routine", "name": "Fill_Old.ld", "verdict": "GONE", "details": ["the controller no longer has it: ..."] },
    { "kind": "manifest", "name": "target.logix.programs.Fill", "verdict": "MANIFEST", "details": ["routine Fill/Extra is new on the controller and not in nautilus.yaml: ..."] }
  ],
  "written": [],
  "warnings": [],
  "notes": [],
  "diff": { "schema": 1, "ok": false, "complete": true, "summary": {}, "items": [] }
}
```

`items[].verdict` is `SAME`, `TAKEN`, `ADDED`, `KEPT`, `STOPPED`, `GONE` or `MANIFEST` (the last three stop the pull: exit 5, `ok` false, nothing written);
`kind` is `routine`, `tags`, `types`, `aoi`, `definitions`, `file` or
`manifest`. `warnings` names each preset that changed on the controller and that no
project file states. `written` lists what the pull wrote, `diff` is the
`naut logix diff --json` object (described above) of the project
against the upload (`null`, with `diff_error`, when it could not be made), and
`error` is present when `ok` is false for a reason other than a stop.

## naut logix drift --json

`naut logix drift --json --comm-path P repo.L5X` prints
`{"schema":1,"ok":…,"drift":…,"logic_only":…,"comm_path":…,"repo":…,"differences":[…]}`
with the exit codes of the text form (0 no drift, 1 drift). `differences` lists
each difference with `--logic` and is empty without it.

## naut diagram model

```sh
naut diagram model unit.ld
naut diagram model - --at project/unit.ld < unit.ld
```

It prints the drawable model of one `.ld`, `.fbd` or `.sfc` file as **one JSON
object on stdout**, for a viewer or a review tool that has no editor. Give
it a file, or `-` for stdin; `--at <path>` names the file the source belongs to
so the project's library blocks are in scope (a file argument is its own
`--at`). To compare two commits, export each one to a directory and give both
files to [`naut diagram diff`](#naut-diagram-diff).

| Exit | Meaning |
|---|---|
| 0 | `model` is present. |
| 1 | The unit has no usable diagram: `error` is present. |
| 2 | The file could not be read (`error.code` is `read`). Wrong arguments (no file, a second file, `--at` without a value) also exit 2, with the usage on stderr and nothing on stdout. |

A file holds one diagram language, so there is one `lang` and one `model`.
Ladder files may hold several `PROGRAM`/`FUNCTION_BLOCK` units; the ladder model
carries them all (each rung has `pou`). A function block diagram or a sequential
function chart file holds one body.

```jsonc
{"schema": 1, "file": "seal.ld", "lang": "ld", "model": {"name": "Seal", "rungs": [ ... ]}}
{"schema": 1, "file": "level.fbd", "lang": "fbd", "model": {"name": "Level", "nodes": [ ... ], "edges": [ ... ]}}
{"schema": 1, "file": "seq.sfc", "lang": "sfc", "model": {"name": "Seq", "steps": [ ... ], "trans": [ ... ]}}
{"schema": 1, "file": "a.ld", "lang": "ld", "error": {"code": "no_diagram", "message": "..."}}
```

The envelope: `schema`, `file` (as given, `""` for stdin), `lang` (`ld`, `fbd` or
`sfc`; absent when it could not be told), `model`, `notDrawn` and `error` with `code`,
`message` and, only when the parser said where, `line` and `col`. The `code` is
the contract, the `message` is for people:

| `error.code` | Why |
|---|---|
| `read` | The file could not be read. |
| `unknown_language` | An empty source with no `.ld`, `.fbd` or `.sfc` name. |
| `no_diagram` | No `LD`, `FBD` or `SFC` body at all (also a body written with another keyword). |
| `mixed_diagrams` | Bodies of two diagram languages in one file. |
| `multiple_bodies` | More than one `FBD` or `SFC` body in a file; the model carries one. |
| `wrong_language` | The file name says one language, its body is another. |
| `parse` | The body does not parse. |

`notDrawn` lists, as `name`, `kind` (`PROGRAM`, `FUNCTION_BLOCK` or `FUNCTION`) and `line`, every unit of the file that has no body of this language: a Structured Text block beside a ladder program, or a body written with a keyword nautilus does not know. The model draws the other units; it is omitted when every unit is drawn. A variable of such a unit carries its unit's name in `pou`, in all three languages.

A new, empty `.ld`, `.fbd` or `.sfc` is a valid model with `blank: true`.
The model leaves out what changes with the project around a file, so two
commits that differ elsewhere give equal models for an unchanged unit: no
manifest tags, no block catalogue (an FBD node carries its own pins; a ladder
model's `fbTypes` lists only the blocks its rungs use).

### Ids that survive an edit

- **FBD** `nodes[].id` and `edges` are built from names: `c:<coil>`, `f:<instance>`,
  `v:<name>`, and `b:c.<coil>` for a call (a second assignment to one coil adds `#2`,
  an argument adds `.<position>`). They survive any edit that does not rename or
  reorder those. `cm:<n>` (comments) and `net`/`exec`/`layer` are positions and
  do not.
- **SFC** `steps[].id` is `st:<step>`, `actions[].id` is `ac:<action>`, and
  `trans[].id` is `tr:<name>`. An unnamed transition's `id` is `tr:<line>`, which
  moves with the text: match transitions by `trans[].key` instead, the name or
  `<from>><to>` (steps joined by `,`), with `~2`, `~3` on a repeat.
- **LD** a rung's `key` is `<pou>/<name>` (just `<name>` in the `PROGRAM`) for a
  rung the author named; a repeated name gets `~2`, `~3`. An unnamed rung is
  `<pou>/#<n>` (`#<n>` in the `PROGRAM`), the n-th unnamed rung of that unit. A
  `#<n>` key is a position: it moves when an unnamed rung is inserted above, and
  `name` (`rung<line>`) is only the line. A rung the author named `rung<n>` after its own line number reads as unnamed.
- **Line numbers** are never keys. Match by `key` for rungs and transitions.

### Fields

Within one `schema`, changes are additive; ignore fields you do not know.

| Field | Meaning |
|---|---|
| `name` | The unit's name (`""` in a library with no `PROGRAM`). |
| `blank` | A new, empty file. |
| `vars[]` | `name`, `type`, `section`, `init`, `line`, `pou` (the unit the variable belongs to when that unit is not the one drawn: a block, a function, or a program in `notDrawn`). |
| `comments[]` | Free comments: `line`, `endLine`, `text`. |
| `line`, `endLine`, `col`, `endCol`, `text` | 1-based positions in the source. Positions are for showing, not for matching. |
| `rungs[]` | Ladder rungs, in order: `name`, `key`, `comment`, `line`, `endLine`, `pou`, `inline`, `scope`, `noAccess` (a Logix rung's operands at External Access None), `verbatim`, `elements`, `coils`. |
| `elements[]`, `coils[]`, `legs[]` | Ladder elements: `kind`, `ref`, `neg`, `mode`, `fn`, `args`, `inst`, `type`, `text`, `trig`, `powerIn`, `powerOut`, `pass` (a Logix timer or counter block: the rung condition leaves it unchanged, not its `.DN`), `legs` (the parallel branches), `inner`. |
| `blocks[]` | The `FUNCTION_BLOCK`s of a ladder file: `name`, `line`, `endLine`, `pins`. |
| `fbTypes[]`, `funcs[]` | Block types the ladder uses: `name`, `detail`, `args`, `prefix`, `user`, `result`, `powerIn`, `powerOut`, `pins` (`name`, `type`, `dir`). |
| `nodes[]` | FBD nodes: `id`, `kind`, `label`, `type`, `inputs`, `outputs`, `wire`, `layer`, `net`, `exec`, `line`, `src`, `ghost`, `x`, `y`, `init`, `body`. |
| `edges[]` | FBD wires: `from`, `fromPin`, `to`, `toPin`, `wire`, `negated`, `feedback`, `arg`, `not`. |
| `networks[]` | FBD sheets: `number`, `title`, `line`, `implicit`. |
| `block`, `layout`, `layoutRelative`, `noAccess` | Whether the unit is a function block; pinned positions (`x`, `y`), and what they are relative to; a Logix routine's variable chips at External Access None. |
| `steps[]` | SFC steps: `id`, `name`, `initial`, `attrs`, `maxTime`, `line`, `endLine`, `actions` (`qualifier`, `target`, `time`, `line`). |
| `trans[]` | SFC transitions: `id`, `key`, `name`, `from`, `to`, `cond`, `kind` (`normal`, `alt`, `simDiverge`, `simConverge`), `line`, `endLine`. |
| `actions[]` | SFC action blocks: `id`, `name`, `body`, `line`, `endLine`. |
| `mode`, `section`, `dir` | A coil's mode (`S`, `R`, `P`, `N`, `RETURN`); a variable's section; a pin's direction (`in`, `out`). |

## naut diagram diff

```sh
naut diagram diff base/unit.ld head/unit.ld
git show HEAD~1:unit.ld | naut diagram diff - unit.ld --at-base unit.ld
```

It says what changed between two sources of one diagram file, as **one JSON
object on stdout**, so a tool that shows the diagram does not have to work that
out from two models. `<base>` and `<head>` are files; one of them may be `-`
for stdin. `--at-base` and `--at-head` name the file a side belongs to, for its
project's library blocks (a file argument is its own). For a file that was
added or removed, give an empty source with no `.ld`, `.fbd` or `.sfc` name for
the side where it does not exist, such as `/dev/null`.

```jsonc
{"schema": 1, "lang": "ld", "changed": true, "items": [
  {"kind": "rung", "key": "Fill", "change": "changed", "fields": ["coils"]},
  {"kind": "var", "key": "LEVEL", "change": "removed"},
  {"kind": "rung", "key": "Drain", "change": "moved"}
]}
```

| Exit | Meaning |
|---|---|
| 0 | The two were compared. `changed` says whether anything differs. |
| 1 | A side has no usable diagram, or the two are different languages (`language_mismatch`): `error` and `side` (`base` or `head`) are present, with the `error.code` values of `naut diagram model`. |
| 2 | A file could not be read (`error.code` is `read`), or wrong arguments (usage on stderr, nothing on stdout). |

An item has `kind`, `key`, `change` (`added`, `removed`, `changed` or
`moved`), `fields` for a changed one, and `pou` when it belongs to a block.
An item that changed and also moved is listed twice. Match on `key`; the
identifiers in it and the text compared are not case sensitive.

| `kind` | `key` | `fields` | `moved` |
|---|---|---|---|
| `rung` | The rung's `key` | `comment`, `elements`, `coils`, `verbatim` | Its order in its unit |
| `var` | The name | `type`, `init`, `section` (with `CONSTANT`, `RETAIN`), `declaration` (such as an address) | A block's pin changed place among the inputs, outputs or in-outs |
| `unit` | The program or block; `""` for the file around them | `body` (a unit that is not drawn), `declarations` (the rest of a drawn one, such as a return type), `pragmas` (its `@logix` pragmas) | Its order in the file |
| `node` | The FBD node `id`; a variable that is read is one `v:<name>`, however many chips draw it | `label`, `type`, `inputs`, `outputs` (its pins) | A statement's execution order |
| `edge` | `<from>[.pin] -> <to>[.pin]` | `negated`, `wire` | |
| `step` | The step's name | `initial`, `attrs`, `actions` | |
| `transition` | The transition's `key` | `from`, `to`, `cond` | Its priority |
| `action` | The action's name | `body` | |
| `comment` | The text of a free comment or a network title | | |

`moved` names the fewest items that account for the new order, so inserting one
rung moves nothing else. When two items swap places, which of them is named is
not specified. Unnamed rungs are paired by identical content first and
by their `#<n>` key only after that, so inserting one reports just the new rung.
(The VS Code diff view matches them by key alone.) A block that is not drawn is
reported as changed without saying how.

A change to a block declared in another file shows where a diagram draws it:
in an FBD node's `inputs` and `outputs`, or in a ladder rung whose power pins
moved.

Never reported: line and column numbers, pinned positions and layout,
comments other than free comments and `@logix` pragmas, spacing, and the
project's tags and block catalogue.

## POST /api/program/activate refusals

A refused [activation](/guides/program-history/#what-activation-cannot-do)
answers `409` with one JSON object. `id` is the contract; `error` is for
people.

```json
{
  "error": "commit 747473c changes more than the programs: tags/plant.yaml (changed); activation applies logic only, so deploy that commit instead",
  "files": [{"path": "tags/plant.yaml", "change": "changed"}],
  "id": "activate/not-logic",
  "sha": "747473c656725a3891b80c1f90548f0668d2d4c3",
  "short": "747473c"
}
```

| `id` | When | What to do |
| --- | --- | --- |
| `activate/not-logic` | The commit changes a file other than a program or a library, or the tags a library's file-level `VAR_GLOBAL` declares, against what the controller booted from. `files` lists each, sorted by `path`, with `change` one of `added`, `removed`, `changed` | Deploy that commit |
| `activate/io-live` | A live I/O change is in effect, so what runs is no commit's I/O | Revert the I/O change, or deploy |
| `activate/topology` | The commit adds, renames or drops a task | Deploy that commit |

`sha` and `short` name the commit. A `"dryRun": true` request is refused
the same way. A `409` with no `id` is a commit whose sources cannot be
rebuilt from the captured history.
