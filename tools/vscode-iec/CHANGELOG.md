# Changelog

All notable changes to the **nautilus IEC 61131-3** extension are documented
here. The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [0.21.7] - 2027-01-01

Works with naut v0.23.x, v0.24.x, v0.25.0 and v0.26.0. naut v0.26.0 is needed for the entries below
that say "needs a naut newer than 0.25.0"; with an earlier naut those do not apply and the rest works
as in 0.21.6.

### Changed

- **Behaviour change**: a `sparkplug-host` keepalive under 1s was silently
  off; it is now refused.

### Added

- **Manifest schema: `sparkplug-host`'s `command-max-age`**: completion and hover for how long after
  the program's value changed a command may still go out (default 10s, 1s to 1h). Needs a naut newer
  than 0.25.0.
- **Manifest schema: `sparkplug`'s `keepalive`**: the edge node's MQTT
  keepalive (default 30s, 1s to 65535s), so a broker notices a hung
  controller sooner. Needs a naut newer than 0.25.0.

### Fixed

- **Put Controller in Run said "fetch failed" on a slow Run**: the extension
  now waits for the controller (past the 5 minutes it gave up at), and says
  whether it is in Run, why it failed, or that the outcome is unknown. The
  wait can be cancelled.

## [0.21.6] - 2026-12-31

Works with naut v0.23.x, v0.24.x and v0.25.0. naut v0.25.0 is needed for the entries below that say
"needs a naut newer than 0.24.1" or "with a naut newer than 0.24.1"; with an earlier naut those do
not apply and the rest works as in 0.21.5.

### Changed

- The mimic editor offers the Valve's `fault` to bind, and its Style section lists the Valve's options.
- The mimic editor offers a `Motor` in its palette, with its bindings and Style options.
- With a naut newer than 0.24.1, live values show the tags that a download or an online edit to a
  Logix controller adds, by themselves: `naut logix serve` no longer has to be restarted.
- The mimic editor offers a `Conveyor` too.
- The mimic editor's Style section draws and names the values a kind of equipment takes from its base type (a contactor-started motor from `Motor`).
- The mimic editor knows the kit's `PeristalticPump` symbol: its ports, preview and style options.
- A `Tank` in the mimic editor has Style options and binds its alarm levels.

### Added

- A Logix agent that wants a token now asks for it: compare, pull, plan, online edit and
  download prompt once, keep it in VS Code's secret storage by the agent's URL and reuse it. No
  more starting VS Code with `NAUTILUS_LOGIXD_TOKEN` set (which still wins when it is). A deploy
  restarts `naut logix serve` with the token; a push or
  download is then yours to run again. **nautilus: Forget Logix Agent Token** removes it.
- **Ask for another option** in the mimic editor's Style section: a kit symbol is copied into the
  project (`naut hmi copy`; naut stops updating it) and the request, in your words, opens in your
  AI chat.
- The mimic editor's Pump takes `fault`, the input the new `naut equipment add Pump` template binds.
- **nautilus: Open Style Page**: the whole project's fonts, text size, spacing, corners and
  colours beside a board of the symbols in each state, dark and light, with what `naut check` says
  about `style.yaml`. Also opened from the mimic editor's Style section.
- The mimic editor draws symbols with the project's `style.yaml`, and its inspector has a **Style**
  section: change what a symbol lets you change, for this one or every one of its asset type, and
  reset a row. The change is written to `style.yaml`, keeping its comments; undo it there. Needs a
  naut newer than 0.24.1.
- Completion and hover for `style:` in `nautilus.yaml`, and for `options` in a component's
  `.component.json`.
- `nautilus.yaml` completion and checking accept the right `syslog` for a Siemens web server user.
- An I/O list module may name a Modbus RTU serial device: `serial`, `baud`, `parity` and
  `stop-bits` complete and are checked.
- When a Logix controller's logic is changed outside the project (a rung edited in Studio 5000, a
  download from another computer), the extension says so and offers to pull it. *Pull* runs
  **nautilus: Read Controller into Project**; *Not now* leaves that change alone for good. Nothing
  is pulled without the click. It works while live values are connected to `naut logix serve
  --project`, and needs a naut newer than 0.24.1.
- When a timer's or counter's preset on a Logix controller differs from the project's (set from an
  HMI, or typed in Studio 5000), a status-bar item says so, and nothing pops up: operators change
  presets in normal running. A click asks whether to update the project; *Update the project* runs
  **nautilus: Read Controller into Project**, and the question says when that pull takes a logic
  change too. *Not now* hides the item for those values, until the controller holds others or serve
finds the two sides agree again (then the same values set later show again). It needs a naut
  newer than 0.24.1.
- Array initial values in Structured Text declarations: `[1, 2, 3]`, repeat counts `n(v)`, nested and row-order lists, arrays of structures. The Logix writer writes a list on a program's one-dimensional array of numbers or BOOLs (ladder and ST); it and the Siemens writer refuse other lists on a variable.
- Logix import keeps the values of a program's array that stays its program's `VAR` (several programs, or `<Program>_<Tag>` is taken) as a `[...]` list, where they were noted as not carried.
- The mimic editor offers a `Loop` (a control loop's bubble) in its palette, with its bindings and Style options.

### Fixed

- **Compare Project with Logix Controller** no longer says the controller matches when only a block
  setting differs (a timer's preset): it counts and lists them, and says where settings could not be
  read. A project with no `target.logix.comm-path` is told so instead of being shown `naut logix
  upload`'s usage (needs a naut newer than 0.24.1).
- `naut hmi scheme`, `equipment add` and `devices add` bring an untouched `AGENTS.md` up to date when
  their files add a section to it, and the warning about one no longer calls it "older than this
  naut's" when it is not. Needs a naut newer than 0.24.1.
- `naut new a/b/plant` now names the project `plant` (its `name:`, PROGRAM, test file and build
  output, and `PROGRAM Plant` where it was `ABPlant`), not the whole path. Needs a naut newer than
  0.24.1.
- With a naut newer than 0.24.1, a Logix pull after an import no longer takes files of a
  controller that has not changed: neither the first line naming the source nor the export date
  in `definitions.L5X` is a change.
- The Function Block Diagram's network frames hold their feedback wires, which could run past the
  right, left or bottom edge (in the editor and in exported diagrams).
- **Compare Project with Logix Controller** works: it asked `naut logix upload` for the controller's
  program in an order naut read as a usage error.
- A Logix project with a block that keeps a rung as Logix text (`@logix verbatim`, from an import
  that could not carry it) can be pushed, downloaded and compared from the editor again. It failed
  with "nautilus cannot run it, or write it for any target but Logix" though the target was Logix.
  Needs a naut newer than 0.24.1.
- A comment before `RUNG` on its line is an error that says where to write it; it crashed the ladder
  compiler. A comment before `FUNCTION_BLOCK` no longer crashes the diagram of a ladder block. Needs
  a naut newer than 0.24.1.
- A click on the sync status while it is being refreshed does what the item says (for one reading
  "changed outside, not pulled", it pulls rather than opening the diff).
- The FBD viewer no longer opens with the end of a diagram cut off: it waits for every block's size
  before it frames the view.
- After a change made in Studio 5000 is pulled into the project, the status bar no longer says
  "program differs": `naut logix serve` now takes the pulled file as what the controller runs (also
  after a deploy from a terminal). Between such a change and its pull the status bar says
  "changed outside, not pulled", and a click pulls it. Needs a naut newer than 0.24.1.
- A live Logix TON or CTU block no longer shows `?, ?` above its values, and a function box line
  too long for it leads with "no access" (then the tags at External Access: None), so the cut does
  not remove the words; the whole line is in the tooltip.
- The diagram viewer takes what a host sends it from `naut diagram model`: ladder and SFC diffs
  match rungs and transitions by `key`, and a read-only SFC shows no edit toolbar. The extension's
  own diffs use `naut ld graph` and `naut sfc graph`, which carry no keys, and match as before
  (#2122).
- The old side of a git diff (and of a pull request or timeline compare) no longer shows a false
  error on a ladder, FBD or SFC file. The language server is no longer sent those read-only copies.
- With a pull already running, *Pull* on the Studio-change notice now waits for it and then pulls,
  instead of being refused and never offering that change again.

## [0.21.5] - 2026-12-21

Works with naut v0.23.x and v0.24.0. naut v0.24.0 is needed for the entries below that say "needs a
naut newer than 0.23"; with naut v0.23.x those do not apply and the rest works as in 0.21.4.

### Added

- **Agent hooks for the Logix commands.** *Compare*, *Read* and *Plan* now return what they show
  (the report, or why there is none) from `executeCommand`, so an agent in the editor can call
  them. The plan result carries the plan's words and refusal, never a plan token. `naut agents`
  writes matching `.vscode/tasks.json` tasks for a Logix project (never over a file you have). Needs a naut newer than 0.23.
- **`nautilus: Plan Online Edit / Download`.** Today's plan step on its own: asks which, requests
  only the server's `online-plan` / `plan` mode and shows the plan beside the editor. No question
  to confirm, no plan token sent back, nothing sent to the controller. Refusals show the server's reasons.
  Push Online Edit and Download Project are unchanged. Needs a naut newer than 0.23.
- **`nautilus: Read Controller into Project`.** Runs `naut logix pull --json`: uploads what the
  controller runs (read only) and brings the project's files up to it. A routine only you
  changed is kept; one both sides changed stops the pull with nothing written (naut's own
  rule, the command passes no flag that loosens it). The verdicts open beside the editor and
  in the Problems panel. It sends nothing to the controller. Needs a naut newer than 0.23.
- **`nautilus: Compare Project with Logix Controller`.** Uploads what the controller runs
  (`naut logix upload`, read only) and compares it with the project (`naut logix diff --json
  --ignore-values`): the differences open beside the editor and in the Problems panel. It
  sends nothing to the controller. Needs a naut newer than 0.23.
- **`check.disable` offers `logix/reset-unused`.** It is the warning for a counter's
  `(* @logix reset: RES *)` mark when no rung binds the counter's `R`, so the mark has
  nothing to write.
- **A timer or counter block in a ladder shows its live values.** TON, TOF, RTO, CTU,
  CTD and the rest draw a line of their own under the arguments: `1200 / 5000 ms` for a
  timer, `3 / 10` for a counter, with `· DN` once it is done. On a Logix controller it
  reads ACC and PRE; on a nautilus program ET/PT and CV/PV. The line is reserved
  whether the diagram is live or not, so the box never changes size. On a Logix rung
  the green wire after the block is the rung condition, as on the controller (not
  `.DN`, which a Logix timer's output is not); a block whose tag the server does not
  serve looks as it did.

- **Push Online Edit to Logix Controller** works in a project with several Logix
  routines (`target.logix.programs`), from a ladder, an ST or an FBD routine, in the
  text and the diagram editor. It first shows the plan: the routine that would go,
  and everything else that differs and is not sent. What you then push is that plan;
  if the project or the controller changed since, nothing is sent and the editor
  offers to plan again. Close the window while it runs, and the next one says how it
  ended. Needs a naut newer than 0.23.
- A Logix ladder view with live values says "no access" (full words "External Access:
  None" in the tooltip) under an operand the controller holds at External Access None,
  in place of the blank: a tag, an alias, or a member whose type says None. It replaces
  only a blank, only while live, and an older `naut` leaves the blank. The Logix FBD view
  does the same for a variable chip.
- `nautilus.yaml` completes and validates a `docs:` key (company, customer, number,
  revision, date, title, `intro:`, and the same per document under `io:`, `spec:` and
  `fat:`), the header and introduction `naut docs` prints.
- `nautilus.yaml` completes and validates `target.logix.definitions` (the data types and
  Add-On Instructions no program uses, which `naut logix import` keeps as the controller
  has them) and `target.logix.definitions.tags` (tag data the program files cannot state).
- `nautilus.yaml` completes and validates `logix/tag-not-written` in `check: disable:`, the
  warning for a tag that no program names and that cannot be written to the controller.

### Changed

- The help text in `nautilus.yaml` on downloads confirmed by flags shows the plan token
  they now need: `naut logix deploy --download --yes --confirm NAME --plan TOKEN`.
  `naut logix download` of an ACD needs one too.
  Download Project to Logix Controller in the editor is unchanged.

### Fixed

- A Logix routine's view and text show the live value of a member whose name is an IEC
  keyword (`Motor.retain`), in a program and in an Add-On Instruction's instance. They
  were blank.
- Connect to Controller in an untrusted workspace writes nothing, says why, and offers
  Manage Workspace Trust. It used to save a workspace value that VS Code ignores there.
- The status bar no longer says "program differs" for every Logix project that has
  blocks in `lib/`.
- A second Logix routine view opened in a window takes keyboard focus, so Ctrl+Shift+P
  and F1 work right away instead of after a click.
- An FBD routine with nothing drawn says "This routine is empty" in its band, and
  an empty network beside drawn ones says "This network is empty", instead of a
  bare frame.
- An FBD routine whose first networks are empty opens framed on the first network
  that has content, not on the empty band at the top.

### Added

- A Logix ladder box (CPT, MOVE, GE and the like) shows the live value of each
  of its operands under it, including members, array elements and operands
  inside an expression. Read through an Add-On Instruction instance, the
  values are the instance's members. Nothing is shown for a literal or an
  operand the server sends no value for.

## [0.21.4] - 2026-12-16

Works with naut v0.23.x (the current release). A security update; updating is
recommended. Entries below that say "needs a naut newer than 0.23" or name the
next naut release belong to a naut release that is not out yet.

With naut v0.23:

- **Download Project to Logix Controller from the editor is refused.** It needs
  the download plan, which only a newer naut has; 0.21.3 could do it. The
  message names the way that works today: `naut logix deploy --download`
  (add `--program-mode` if the controller is not in Program already, and
  `--yes`). Online edits, Rollback and live values work as before.
- The Logix tree (the outline of an L5X's programs, routines and Add-On
  Instructions) and **nautilus: Report a Problem…** need a newer naut too;
  neither existed in 0.21.3. Everything else here works as in 0.21.3.

### Security

- A folder's name is no longer part of the command line the extension types
  into a terminal: `naut logix serve` starts in the project's folder, and the
  naut path is quoted for the terminal's shell (PowerShell, cmd, bash, fish).
  A relative `nautilus.cliPath`, or a path the terminal's shell cannot take
  safely, gets a message instead of a terminal. Starting `naut logix serve`
  from the editor needs a trusted workspace. A relative `audit.path` or
  `auth.state-dir` in the manifest now counts from the project's folder.
- Git history needs a trusted workspace. The revision picker and the HEAD
  diffs start no git in an untrusted workspace; they say so, and work as
  soon as you trust it. In a trusted one, git runs without hooks, a file
  system monitor, external diff or text conversion programs, or a signature
  check.
- An untrusted workspace's own `nautilus.cliPath`,
  `nautilus.confirmControllerWrites` and `nautilus.logix.resetValuesOnDownload`
  are ignored, as `runtimeUrl` and `token` already were.
- A naut that was not found is not started by its bare name. A relative
  entry on PATH is no longer searched for it.

### Added

- A rung `naut logix import` kept as Logix text (`@logix verbatim`) is a
  warning in a project with `target: logix`: the rest of the file and
  the blocks it uses are analysed around it, as `naut check` does. In any
  other project it stays an error. Needs a naut with it (the language
  server is naut's).

- Download Project to Logix Controller goes plan first. After the first
  warning, nautilus builds the project and shows, in a read-only document,
  what the download will do. Nothing is sent at this step. The plan shows
  the controller's mode and that it stops (Run → Program, and it stays
  there), its name, processor and serial, its I/O modules (every output
  goes to its Program-mode state) and any the download would remove, the
  tag values kept and reset, and the logic differences. To go ahead, you
  type the controller's name. A plan the server refuses (another project
  or processor on the controller, a module the download would remove)
  stops there. After a verified download of a controller that was
  running, a second confirmation offers to put it back in Run. Needs a
  naut with the plan (`canPlan`). An older `naut logix serve` is refused
  with a message to update.
- `io.yaml`, the I/O list, has a schema: completion, hover text and a
  squiggle on an unknown key for its modules, channel groups and signal
  rows. `check.disable` offers IO010 and IO012.
- The Download confirmation says what the download restarts, from the
  controller's dry run of it: the global block instances whose block
  changed (they restart at their declarations), then a count of local
  variables. A download the controller would refuse is refused before the
  confirmation. A controller too old for a dry run (or one that does not
  answer) shows that the resets could not be previewed. Needs a naut newer
  than 0.23.

### Changed

- **Breaking:** Download Project to Logix Controller and Put Controller in
  Run need `target.logix.downloads: allowed` in the project's
  `nautilus.yaml`, as a download confirmed by flags does (#1795).
  Without it, the plan says the download would be refused before you type
  the name, and both are refused with nothing sent; the message names the
  setting. The naut server decides this, from its next release (not out yet; a
  naut v0.23 does not enforce it): the extension itself did not change.
- **Breaking:** an online edit of a Logix controller from the editor
  needs `target.logix.writes: allowed` in the project's `nautilus.yaml`.
  Without it the edit is refused with nothing sent, and the message names
  the setting. The naut server decides this, from its next release (not out yet; a
  naut v0.23 does not enforce it): the extension itself did not change.
- **Breaking:** setting a value on a Logix controller (live values, the
  Live Values panel, a mimic) needs the same `target.logix.writes:
  allowed`, and `naut logix serve` started with `--project` (#1894).
  Without them the set-value is refused with nothing sent, and the
  message says why; a serve without `--project` shows values but sets
  none. The naut server decides this, from its next release (not out yet; a
  naut v0.23 does not enforce it): the extension itself did not change.

### Fixed

- Structured Text highlights `/* ... */` block comments (IEC 61131-3 3rd
  edition's second block-comment form, which Logix ST writes) as comments,
  and `naut check`, rename and the FBD/LD/SFC headers read them as comments
  too.
- A struct member the controller refuses to serve (an Add-On Instruction
  local with External Access None, read through `naut logix serve` or an
  `eip` driver) showed as `0` in live values. It shows `—` now, everywhere
  live values appear, with a naut that reports it (newer than 0.23).
- The instance picker of a FUNCTION_BLOCK's live values offered names that
  are not instances: a comment ("Imported from AOI:Scaler" offered `AOI`)
  and a member declared inside another block, as if it stood alone. It now
  reads declarations only (VAR sections and FBD statements). A member of
  another block is offered through each instance of that block
  (`North.Inner`), or not at all when that block has none. A tag the
  manifest or a tag file types as the block (a global instance) is offered
  too.
- Against `naut logix serve`, the instance picker lists the controller's
  own Add-On Instruction instances, controller- and program-scoped
  (`MainProgram_Pump_AI`), straight from the controller: serve now reports
  each struct tag's type on `/api/meta`, so no project file has to type
  them. Needs a naut with this release.
- A nested `(* … (* … *) … *)` comment no longer ends at its first `*)`
  when the picker reads declarations.
- The picker's chip in a ladder FUNCTION_BLOCK's heading leads the heading:
  after the parameter list it sat off-screen on a block with a few dozen
  parameters.
- The I/O-only `hardware.L5X` that `naut logix import --project` writes
  (the controller and its modules, no routines) opened in the ladder view
  to a red "no RLL routines in this export (have: )". It opens as text,
  with a note naming it as the hardware configuration. An export holding
  only FBD, ST or SFC routines opens as text too, naming them: they open
  from the Logix outline.

### Added

- An FBD diagram can keep a layout per network: a `(* @layout relative`
  block places each pinned element from the top of its own network, so a
  routine drawn on sheets (an FBD routine imported from Logix) keeps each
  sheet's drawing, and its frame grows to hold it. Dragging stores the
  position the same way.

- A test marked `skip:` (and the file's `skip:` / `skip-until:` keys) shows as
  skipped in the Test Explorer, and the test schema knows both keys.
- **nautilus: Report a Problem…** runs `naut report` (a naut newer than 0.23;
  an older one says to update) with the errors this window showed, opens what it wrote for you to read, and
  offers to open a prefilled GitHub issue (public) or an e-mail (private); you
  attach the file. It sends nothing itself, and the file goes in the
  extension's own storage, not your project. An unexpected error (naut
  panicking, the language server crashing, a bug in the extension) gets a
  **Report…** button that does the same.
- A **Logix** view in the nautilus side bar for the open `.L5X`: tasks and
  the programs they scan, unscheduled programs, and Add-On Instructions,
  with every routine listed in its language (needs a naut newer than
  0.23). A ladder or FBD routine, a program's or an AOI's, opens in its own
  read-only panel with live values (FBD one network per sheet); ST and SFC
  routines are listed and say they are not drawn yet. An ST routine opens
  as read-only text (Logix Structured Text) with live values read in its
  own scope — a program tag over a namesake controller tag, an AOI's names
  in the instance picked — and no Set value or Force on them. **nautilus: Open Logix Routine…** picks one
  from the Command Palette. The L5X ladder editor now draws AOI routines too.
- An Add-On Instruction's routine in the Logix view reads one instance's
  values, as a Logix IDE's instance context does: the only instance there
  is, or the one **nautilus: Pick AOI Instance…** (the panel's title bar)
  picks, for all of that AOI's open routines. With several and none picked
  it shows no values and says to pick one.

## [0.21.3] - 2026-11-27

Works with naut 0.22.0, and is the one to use with naut 0.23.0: the schemas
below know its new keys.

### Added

- **The `nautilus.yaml` schema knows naut 0.23.0's new blocks.** `auth:` (roles,
  areas, users, `oidc:`, `session:`, `elevation:`, `service-tokens:`, `sparkplug:`,
  `opcua-certificates:`), `audit:` (`path`, `keep-days`, a Postgres `sink` with
  `dsn-env` and `anchor-every`), `substitutes:` (`defaults`, `rules`), `plant:`,
  `parameters:` (`writeBack`), `checkout:`, `pwa:`, `cameras:`,
  `camera-snapshots:` and `camera-streams:`, and under `server:` the `tls:` and
  `trusted-proxies:` keys.
- **Alarm keys.** Escalation policies and levels (`via`, `notify`, `after`,
  `repeat`), on-call rosters and shifts, the channels (`email`, `sms`, `voice`,
  `webhook`, `push`), `oncall:` acknowledge-by-reply keys, `chatter:` and
  `flood:` detection, and a rule's or alarm's `equipment`, `suppress-when`,
  `suppress-reason`, `consequence`, `response` and `rationalization`.
- **Device and tag keys.** A device's `driver:`, `ports:`, `validate:` and
  `offline-alarm:`, a driver's `validate:` and `reassert-on-reconnect:`, a
  tag's `min:` and `max:`, a Sparkplug `device-death-delay:`, and a Siemens
  target's `block-prefix:` and a CPU's `access-control:` and
  `configuration-protection:`.
- **`nautilus-test.yaml`: `repeat:`, `steps:` (groups), `substitute:`,
  `ack-substitutes:` and `restore:`.** A failed step inside a group or a
  repeat names its path and which repetition failed.

## [0.21.2] - 2026-11-18

Works with naut 0.21.0, and is the one to use with naut 0.22.0: a 0.22.0
controller with a token, reached by a DNS name, answers only requests that
carry the token, and this release sends it on every request (below).

### Added

- **The `nautilus.yaml` schema knows naut 0.22.0's new keys.** A
  `type: runtime` driver with its `tags:` (`task:`, and a `status:` of
  `demoted`, `faulting`, `logic-errors`, `late` or `overruns`), a task's
  `priority-guard: rt-limit:`, and the update times a Siemens IO system
  allows for a `profinet-manifest` device (16 ms to 512 ms, powers of two).

### Added

- **`nautilus.yaml`: `devices:`.** The schema knows a project's devices
  declared by profile (naut newer than 0.21.0): `name`, `profile`,
  `endpoint`, `unit-id`, `points`, `params`, `desc`, with hovers that
  say what each row derives (a struct tag of the profile's type and a
  command tag per writable point).

### Fixed

- **Enter indents after `IF … THEN`, and `END_IF` outdents again.** The
  indentation rules were written with `(?i)`, which JavaScript's RegExp
  rejects, so VS Code dropped both, on the desktop as well as in the
  playground. They now use `{ pattern, flags: "i" }` (#903).

- **The token goes with every request to the controller, and only
  there.** With `nautilus.token` set, live values, the tag table, online
  edit, the FBD preview, SFC commands, the mimic editor and the page
  preview now send it on reads and on the live stream, not only on writes.
  A controller with a token answers a name it doesn't trust (anything but
  `localhost`, an IP, or a name in its `NAUTILUS_ALLOWED_HOSTS`) only when
  the request carries the token (#819), so a `nautilus.runtimeUrl` by DNS
  name would otherwise get 403 on every read.
- **A workspace can't send your token elsewhere.** The token goes only to
  `nautilus.runtimeUrl`. A token from your user settings goes to a
  `runtimeUrl` that a workspace's settings chose only after you answer
  *Send it to …* once for that address (remembered). In a remote window
  (dev container, SSH, WSL), where a repository's `devcontainer.json` can
  set user-scope settings, any `runtimeUrl` but the default needs that
  approval. In an untrusted workspace, its own `nautilus.runtimeUrl` and
  `nautilus.token` are ignored (restricted settings).

## [0.21.1] - 2026-11-17

Works with naut 0.20.0: Toggle Bit and the diagram live actions use the
controller's tag API the extension already writes through. The AGENTS.md
offer needs naut 0.21.0, the first with `naut agents`. Deleting one leg
of a ladder branch (its ✕) needs a naut newer than 0.21.0, whose
`naut ld edit` has `deleteLeg`; an older one refuses the edit.

### Added

- **Test files: `devices: true` and `plant:`.** The schema knows the keys a
  test file uses to run against a project's virtual devices
  (`virtual-devices.yaml`, naut newer than 0.21.0): `devices: true` at the
  top, `plant:` in a step to make the process plug or trip.
- **Mimic editor: `SetpointGroup` in the palette.** The kit's setpoint
  panel, with sample props; it reads live values.

- **Mimic editor: `OffPage` in the palette.** The kit's off-page
  connector, with its four ports.

- **Mimic editor: pipes as the screen draws them.** One line on an
  ISA-101 mimic, the walled tube on a realistic one, as the kit's
  `<Mimic>` now draws them.

- **Mimic editor: tees and crossings as the screen draws them.** A pipe
  ending on another run gets a dot there, and a pipe crossing under a
  header is broken either side of it, as the kit's `<Mimic>` draws them,
  so the editor shows which drop joins which header.

- **Component preview: SVG parts, and the props a component needs.** A
  component whose root is a `<g>` or a `<path>` (a part drawn inside a
  page's own `<svg>`) rendered as an empty 0 × 0 stage. It is now shown
  in an svg fitted to what it draws, marked "svg part". And when the
  component has props with no default and no sample value, the pane
  names them, on the stage and in the Props strip, where a click on one
  starts its sample value.

- **Component preview: 3D parts.** A part of a 3D scene (a component
  that imports Threlte and has no canvas of its own: rain, a light, a
  mesh) is shown in a bare scene: a 1 m grid on the ground, light, and a
  camera that starts on the whole part and orbits with a drag, zooms with
  the wheel. Its props are sample values like any other component's. On a
  desktop it is built with the project's own Threlte and three; in the
  playground, on a 3D runtime (three, `@threlte/core`,
  `@threlte/extras`) the pane loads when such a part is opened.

- **Component preview: overlay panels.** A panel that is closed until a
  prop opens it (`open`, `selected`) drew nothing and the pane had
  nothing to suggest: it now names the props to try, each a click away.
  Opened, a panel positioned over its page (absolute or fixed) collapsed
  to a sliver on a 0 × 0 stage: it is shown over a frame the size of the
  pane, marked "overlay".

- **The component preview in the playground.** A `{Name}.svelte` (or its
  `.component.json`) opens its live preview in the browser too, compiled
  with the playground's Svelte as you type, with its sample props and
  ports. **Edit Component Ports…** works there as well. Both were
  desktop-only, and the preview button said its command was not found.

- **Operator screens you can operate.** With live values on and a
  controller running, a mimic's controls write to it: the kit's
  `CommandButton` (a momentary pushbutton) and `WriteToggle` (a lamp and a
  switch) are on the palette, and every piece of equipment, your own
  components included, is handed `write(name, value)` for its own buttons.
  A click on a control operates it instead of selecting the equipment; a
  refused write (live values off, no controller, a forced tag) shows its
  reason beside the control. The write is the same POST Toggle Bit makes.

- **Toggle Bit, as in Studio 5000.** Select a tag's element in a
  diagram (a ladder contact or coil, an FBD variable chip, an SFC action
  association or a transition whose condition is one variable) and press
  **Ctrl+T** (**Cmd+T** on macOS) to write the opposite of its BOOL tag's
  live value, or press **T** (in ladder, beside its other one-letter keys
  N, P, M, B, O). **nautilus: Toggle Bit** is also in the right-click menu
  of a diagram element, of IEC text editors (the tag under the cursor) and
  of the Live Values view, and a BOOL's hover in text offers **Toggle
  bit** beside Set value…. A tag that is not a BOOL, has no live value
  yet, or is forced (the force would win) is refused with a message that
  says which. Ctrl+T in a text editor stays VS Code's Go to Symbol in
  Workspace. A read-only diagram (a diff) selects nothing, so there it is
  the right-click menu.
- **Set Live Value and Force from the diagrams.** Right-click a ladder
  contact, edge contact or coil, an FBD variable chip, or an SFC action
  association or one-variable transition for **Set Live Value…**,
  **Force…** and, while forces are active, **Unforce**, for that
  element's tag (a transition keeps Fire Transition beside them). The
  palette's Set Live Value, Force and Unforce now act on the diagram's
  selected element while a ladder, FBD or SFC diagram has focus, editor or
  preview, as they act on the identifier under the cursor in text;
  before, they asked for a text cursor. A FUNCTION_BLOCK body's pins and
  locals, member or element references, literals, constants, steps and
  ACTIONs are left out, as the text editor's hover link leaves them out.
  The shortcut help of all three diagrams gains a Live group.

- **AGENTS.md for AI assistants, offered when it is missing or stale.**
  Opening a project that has no `AGENTS.md` (the guidance Claude Code,
  Copilot, Cursor and Codex read before writing its programs), or an older
  naut's copy, offers to add or update it: *Add*, *Not now*, *Never for
  this project*. **nautilus: Add or Update AGENTS.md** does it at any time.
  The text comes from `naut agents`, so it always matches your naut's
  checks, and notes you write outside its markers are kept. Needs a naut
  with `naut agents`; with an older one the offer never appears. Turn it
  off with `nautilus.agentsMd.offer`. (#645)
- **Ladder: an OR tab on every branch, and delete one leg.** A branch
  was selectable only by its thin rails, so there was no visible way to
  delete it. Each branch now has a small **OR** tab on its left rail:
  click it to select the branch, then **Del** or ✕ deletes it. A selected
  branch shows a red ✕ beside each leg that deletes that leg alone; a
  branch left with one leg becomes plain series contacts. Deleting a leg
  needs the next naut (its `naut ld edit` gains `deleteLeg`).
- **Ladder: bigger ⊕ insert points.** The blue ⊕ spots for inserting a
  contact, a coil or a leg are about half again as big, easier to see
  and to hit.

- **The diagrams' vars panel lists the project tags the logic uses.** A
  program may use the tags `nautilus.yaml` and its tag-files declare
  without a `VAR_EXTERNAL` block, and the panel listed only header
  declarations, so a ladder written straight against project tags showed
  one variable (its timer) for rungs that use five tags. The ladder, FBD
  and SFC panel now has a read-only **project tags used here** section
  under the declarations, with its own count: each tag the logic names
  that the header does not declare, with its type, unit, role,
  description and live value. Names match case-insensitively; block
  instances, FUNCTION_BLOCK bodies (pins and locals), steps and actions are
  left out. The count beside "variables" still counts the header's
  declarations (and the block instances rungs declare).

### Fixed

- **Ladder: live values inside a FUNCTION_BLOCK.** A block's rungs name
  its pins and locals bare (`Sealed`), but on the controller they are
  members of an instance (`tank.Sealed`), so the diagram showed nothing
  for a block's internal variables — and showed a controller tag's value
  for any pin that happened to share its name. The rungs now read from
  the instance the body monitors, the same choice as the text editor's
  CodeLens: auto-picked when the project declares one instance, and
  switched from a chip on the block's heading when it declares more. A
  VAR_EXTERNAL name is still the controller's tag. This is the PLC-Lab
  example's shape, and an imported Logix AOI's.

- **Ladder: Toggle Bit / Force inside a FUNCTION_BLOCK.** T, Ctrl+T and
  the right-click live actions on a block's pin or local acted on a
  controller tag of the same name. They now act only on a VAR_EXTERNAL.

- **Waiting looks like waiting, not like a failure.** A custom component
  still being built shows as a quiet "compiling…" placeholder, not the
  red `Name?` chip that means it is missing. In the playground, which
  compiles components in the browser, that takes a few seconds the first
  time. While the playground's controller compiles and starts the
  project, the live pills and the status bar say "starting…", not
  "offline"; a project that fails to start says "offline" at once.

- **Custom components that import a Svelte library.** On a desktop, a
  project component importing a package that exports only under the
  `svelte` condition (Threlte, most Svelte component libraries) failed
  with "Could not resolve": the build now reads that condition.
- **`<svelte:window>` in the playground's first component.** In the
  playground, a project component using `<svelte:window>`,
  `<svelte:document>` or `<svelte:body>` threw "Cannot read properties of
  undefined (reading 'addEventListener')" when it was the first one
  shown, in the preview or on a screen: it read Svelte's runtime as it
  stood before the first mount.
- **A mimic whose pipe has no points opens.** A pipe anchored at both ends
  may leave `points` out; the mimic editor reads it as `[]` and writes the
  empty list back on the next edit, instead of failing on it.
- **One broken component no longer blanks a whole screen.** A project
  component that threw when it mounted stopped the rest of the mimic from
  drawing, with nothing said. It now shows why in its own box, and every
  other component draws.
- **A prop named `state` beside `$state(...)` is caught at compile.**
  Svelte reads `$state` as a store subscription to that prop, and the
  component threw on every mount. The build stops on Svelte's own warning
  (`store_rune_conflict`) and shows it, with the file and line, where the
  component goes.

- **Mimic editor: a project component fills its box.** A `*.svelte`
  component placed on a mimic gets a box of the document's `width` and
  `height` (and follows a resize drag), so one drawn at 100% fills it
  instead of rendering 300 × 150 in the corner. The Operator screens guide
  now documents pipe points, ports and `{Name}.component.json`, and walks
  through a P&ID.
- **Undo, redo and save keep working in a diagram preview.** After an
  undo or redo in an FBD, ladder or SFC preview, the preview sometimes
  stayed the active tab without holding the keyboard: every Ctrl+Z,
  Ctrl+Y and Ctrl+S after that did nothing until you clicked the diagram.
  Those keys now reach the preview's document either way.
- **Diagrams follow a tag added to nautilus.yaml.** A ladder, FBD or SFC
  diagram that was already open when you added its tags to `nautilus.yaml`
  (or a `tags/` file) kept offering **⚠ declare N names…** until its own
  text changed, though the program compiled and ran. The diagram editors
  now re-read the project's tags when the manifest or a tag file is saved.
- **Live values stay live through `naut run` in the playground.** Running
  a project while one was already running turned the live values grey
  about 3 s later, for about 5 s: the old controller's stream stayed open
  and silent until the watchdog gave up on it. The playground now ends a
  controller's streams when it stops or is replaced, and the extension
  reconnects at once (200 ms, not 2 s) when a stream that was delivering
  frames ends cleanly, the sign of a controller restarting in place.
- **FBD zoom survives a parse error.** With an FBD diagram open beside
  its text, typing that left the text briefly unparseable (half a
  statement) refitted the diagram to the whole program once the text
  parsed again, throwing away your zoom and scroll. The diagram now keeps
  its view; it still frames itself when it first opens, including a file
  that fails to parse at first.
- **FBD diagram title.** A `.fbd` file that defines an ST FUNCTION_BLOCK
  ahead of its PROGRAM titled the diagram with the block's name; it now
  names the program that owns the FBD body.

## [0.21.0] - 2026-11-05

The pre-release line after the stable release 0.20.0. Same contents as
[0.20.0]; pre-release builds from `main` carry new work under
`[Unreleased]` from here on. Requires naut 0.20.0 or later.

## [0.20.0] - 2026-11-05

The fifth stable release, for everyone on the stable channel since
[0.18.0]. Everything below shipped first in the pre-releases `0.19.1` and
`0.19.2` (kept in full further down this file) or is new in this release,
and is consolidated here, newest first. **Requires naut 0.20.0 or later.**

Highlights: **export and print diagrams** (LD, FBD and SFC as PDF or SVG);
**`naut` on your terminal PATH** after the extension installs it, with
consent and undo; **structure warnings** that point at diagrams that will
draw badly; a **component preview** pane and **page preview** for HMI
work; the **mimic editor** resizes equipment, anchors ports to parts and
switches between the ISA-101 and realistic looks; a first **3D scene
editor** and **kind editor** to play with; a multi-leg OR in one ladder
step; FBD blocks inserted where you click; and manifest schema for the
OPC UA server, PLCnext and groov EPIC drivers and Logix hardware.

### Added

- **Export and print diagrams.** **nautilus: Export Diagram…** writes an
  LD, FBD or SFC diagram (or a Rockwell `.L5X` ladder) as a paginated PDF
  or as one SVG image; **nautilus: Print Diagram…** opens the same PDF in
  the system's PDF viewer to print (in a remote window, such as SSH, WSL
  or Codespaces, it saves the PDF instead). Both are in a diagram's "…" menu, on
  the editor's and the Explorer's right-click menu, and in the Command
  Palette. The printout is black on white with no selection, palette or
  diagnostics; pages break between rungs, networks and SFC ranks, never
  through one, and carry the POU's name, the file name and "Page n of N".
  An SFC prints its ACTION bodies after the chart. New settings
  `nautilus.export.paper` (Letter or A4, by default from the system
  locale) and `nautilus.export.orientation`. With a controller connected,
  the export can include its live values. Needs no other software: the
  PDF is written by the extension itself.

- **Structure warnings on the diagrams and in Problems.** The language
  server reports the shapes that make a ladder, FBD or SFC diagram hard to
  read (LD001–LD006, FBD001–FBD003, SFC001–SFC002) as warnings with the
  rule ID as the diagnostic code, so they show in the Problems panel and
  on the diagrams; each message says what to write instead.
  `nautilus.yaml`'s new `check:` section (thresholds, rules switched off)
  is in the manifest schema, and one POU opts out with an
  `(* @allow ID: reason *)` pragma. (#574)
- **Manifest schema: `opcua.anonymous-writes`, `sparkplug-host`'s
  `rebirth-requests`, and array indexes in `opcua.writable`.** Completion
  and hover for the lab-only anonymous writes switch, the host's switch
  for Rebirth requests, and `writable` patterns such as `Counts[2]` and
  `Drives[*].Speed`. (#555, #575, #577)

- **See a component while you edit it.** Open a `{Name}.svelte` and press
  the preview button in its editor title (or **nautilus: Open Component
  Preview**): a pane beside the text renders the component for real,
  compiled with the project's own Svelte as you type, not only on save. A
  compile error shows over the last good render instead of blanking the
  pane. Sample props live in the sidecar's new `preview.props` key
  (`{Name}.component.json`, created next to the `.svelte` on the first
  add) and are edited from the pane's props strip: values read as JSON
  when they parse (`62`, `true`, `[1, 2]`), else as text. The pane follows
  the active `.svelte` editor and zooms 50 to 400 %. The sidecar's
  `ports` are drawn on the render as dots and edited in the same pane:
  turn **ports** on in the header, then drag a dot, double-click the
  render to add one on the nearer edge, double-click a dot to remove it,
  or use the panel to rename, delete, set an exit direction or add at a
  free slot — the same gestures as the mimic editor's ports mode. The
  pane is now THE editor for a `{Name}.component.json`: the file opens
  as plain JSON (hand-editable, diffable, with a schema for hover help
  and validation) with the same preview button in its title, which lands
  the pane on the component it describes — a
  built-in (Tank, Pump, …) rendered from the kit's own registry, showing
  the kit's default ports until the first change writes the project's
  override. **Edit Component Ports…** opens this pane for every
  component. The standalone Component Editor for sidecars is gone (it
  also ran away sizing a component with a plain HTML root).
  Needs workspace trust, like the mimic editor's user components.
- **Copy Kit Component to Project….** Start your own symbol from one the
  kit ships: pick a kit component (the mimic built-ins first), name the
  copy (MyTank), and its `.svelte` lands in the project's `src/lib` as a
  component of the project's own — the kit's source as written, its
  relative imports rewritten to `@joyautomation/nautilus-hmi` (which
  exports the helpers), a header saying where it came from. A mimic
  built-in's copy gets a `{Name}.component.json` with the kit's ports
  and sample props, so pipes connect where they did. The copy opens with
  the preview beside it. Register it on a page with
  `<Mimic registry={{ MyTank }}>` and point equipment at it by name.
- **Preview a page for use.** Open a `+page.svelte` (or `+layout.svelte`)
  and press its browser button, or run **nautilus: Preview HMI Page**: the
  project's own `npm run dev` starts in a terminal on a free port (reused
  while that terminal lives) and the file's route opens in VS Code's
  Simple Browser beside the text. Vite's hot reload keeps it current as
  you type; the dev server is pointed at `nautilus.runtimeUrl` through
  `CONTROLLER_URL`, and when nothing answers there the extension offers
  to start `naut run .` in the project above. The Svelte Inspector is on
  in that server: hold **Alt+X** in the page (or press its corner button)
  and hover to see which `.svelte` drew what, click to open it at the
  line — in this window, local or Remote SSH. Works from a Remote SSH
  window (the port is forwarded). Needs workspace trust.
- **A 3D kind editor, and kinds in files of their own.** A scene's
  `kinds` entry may now be the path of a `{Name}.kind.json` relative to the
  scene (`"pump": "hmi/src/lib/kinds/pump.kind.json"`), holding the same
  keys an inline entry does, so one pump is declared once and placed in
  every scene; the schema knows the file (`nautilus-kind.schema.json`,
  derived from the scene schema's kind contract) and the scene editor
  inlines it, captions the kind `glTF · file` and offers **edit kind**.
  The file opens as the kind itself: its model on a turntable (`T`), in
  any look; the model's named objects fill every drive row's mesh menu
  and a name the model lacks is flagged; sample values per member drive
  the meshes and preview the `status` text without touching the file;
  `type`, `members`, `model`, `status`, `labelAt`, `bounds` and the
  drives (mesh, channel, fields; **Add drive**, `×`) are edited beside it,
  each change one text edit with one drive per line. `naut check` reads
  the file next to the scene. `examples/lift-station`'s six kinds moved
  into `hmi/src/lib/kinds/`. **Click a part on the model to pick it**:
  the part under the pointer lights, a click picks it (again on the same
  spot: the part behind), the panel names it with what it sits in and
  its drives, **Add drive** starts on it, the **Parts** list picks by
  name, and a hovered name or drive row lights its part; `Esc` clears.
- **Ports and anchored pipes (design §3g, slice 3).** A kind declares
  `ports` in its own frame; in the kind editor **Add port here** puts one
  where the last click landed on the model, facing out of the surface,
  and each port is a mark on the model and a row in the panel (rename,
  `at`, `dir`, **here**, `×`). In the scene editor every node's ports
  wear a mark that follows the gizmo; **click a port, then another** to
  run a pipe — one `addPipe` anchored at both ends (`from` / `to` as
  `{ node, port }`) with an orthogonal route between them as its points,
  so the pipe follows its nodes when they move; the panel lists the
  scene's pipes with `×`. `naut check` and the schema know ports and
  anchors; `hmi-3d` resolves them.
- **A point by name, and a colour from a number.** A port's `at` and the
  kind's `labelAt` may be a place on a box — `{ "part": "Motor",
  "anchor": "top" }`, or `"top"` for the bounds, with `offset` — resolved
  once the model is loaded, so it survives a re-export; **Add port at…**
  offers the faces of the picked part, and each row has a mode menu. A
  tint or emissive drive may be a **ramp** of `[value, colour]` stops over
  a number instead of on / off.
- **Blink and pulse, in one click.** Two presets in the kind editor —
  **Blink on {member}** (a glow on the picked part that flashes twice a
  second while the member is true) and **Pulse on {member}** (the part
  breathes, ±10 % once a second) — each a drive row like any other
  afterwards: every boolean row (`tint`, `emissive`, `visible`) has a
  **blink** field in Hz, and the new `pulse` channel has **Hz** and **±**
  (`"pulse": { "bind": "Alarm", "hz": 1, "amount": 0.1 }`). The schema,
  `naut check` and `hmi-3d` carry both.
- **Eject to component…** (kind editor header): writes `{Name}.svelte`
  beside the kind file — a `<script module>` exporting the contract
  (`type`, `members`, `bounds`, `labelAt`, `ports`, `status`) and an
  instance holding the model and the drive rows as data, rendered by
  `hmi-3d`'s new `<ModelNode>` — offers to re-point every scene naming
  the file at the component, and opens it beside. Nothing is lost on the
  way out; the file is open ground for anything Threlte. The kind file
  stays.
- **Ask AI…** (kind editor header): picks one of five prompts about this
  file — a model from a picture, sensible part names, drives for the
  UDT's members, a variant of the kind, or a stub to finish — and opens
  the editor's chat with it, or copies it (and opens Claude Code's
  sidebar when it is installed).
- **Vertex drag, and pipes that follow a move** (scene editor). Select a
  pipe in the panel and its points wear handles on the stage; a click
  on one puts the gizmo on it, a drag posts one `setPipePoints`, `Del`
  drops the point, `Esc` clears the point then the pipe. Moving a node
  whose anchored pipe still has the suggested run re-routes the run in
  the same edit as the move; a run someone laid by hand is left alone.
  The built-in tank, pump and valve have ports (`inlet` / `outlet`,
  `suction` / `discharge`, `in` / `out`), and `examples/lift-station`'s
  kinds carry ports as box points with the scene's pipes anchored to
  them.
- **Mimic editor: resize equipment, pick a look, anchor ports to parts.**
  The selected equipment has resize handles (right edge, bottom edge,
  corner) and a **height** field beside **width**; the toolbar's **Look**
  picks ISA-101 or realistic for every component. In ports mode, a
  double-click on a part of the drawing (a vessel, a valve body) adds a
  port anchored to that part, and dropping a dragged port on a part
  anchors it there (off every part, to the box), so it stays put when the
  equipment is resized. The component preview pane does the same. The
  palette has
  the kit's new **Heater**.
- **Mimic editor: the canvas previews the HMI's own colours.** The canvas
  (and the component preview pane's stage) used to repaint the kit's equipment in
  VS Code theme colours, which flattered it: outlines that are faint on
  the real HMI looked crisp in the editor. It now draws in the kit's
  palette, on the kit's card colour, following VS Code's light/dark; the
  toolbar's **Dark / Light** switch previews the other theme. That switch
  is a view setting and never touches the file: the operator's screen
  picks dark or light.
- **Mimic editor: Shift-click to select several, drag to move them
  together.** Shift-click (or Ctrl-click, as before) adds equipment or a
  label to the selection or takes it out; dragging any of the selection
  moves all of it, and a pipe between two selected instances moves whole,
  bends and all. Arrow keys and Del act on the labels too. Shift-drag on
  empty canvas draws a box and adds what lies wholly inside it; a
  Shift-press on an item adds it and can drag the lot from the same press.
- **Mimic editor: drag the canvas edge to resize it.** The canvas's right
  edge, bottom edge and corner are handles (grid-snapped, the size shown
  while you drag); the **canvas w / h** fields still take exact numbers.
- **Mimic editor: zoom.** Ctrl+wheel or pinch zooms around the pointer,
  Ctrl+= / Ctrl+- and the corner buttons step, Ctrl+0 (or the fit button)
  fits the canvas to the pane width again, and a middle-drag pans — the
  same gestures as the ladder and SFC editors.

- **A 3D scene editor, a first version to play with.** It still needs
  work, but it is already useful. A `*.scene.json` now opens as the 3D
  view itself (the same `@joyautomation/nautilus-hmi-3d` renderer the
  built HMI uses, in its own webview bundle), with a palette of the
  document's kinds, a move/turn gizmo on the selected node (`G` / `R`,
  snapped to the grid cell and 15°, Shift for free), a panel that edits
  the node's fields by number, `Del`, `Esc` and **Save view**. The toolbar
  switches the look (lit, flat, paper) as a preview; **Use … as the
  scene's look** writes it. A click picks through glass — the pump inside
  the wet well, not the well — and clicking the same spot again cycles
  through what is stacked there; a label picks its node. The JSON stays
  canonical: every gesture is one text edit (undo is text undo; a move
  diffs as one `pos` line), and a hand edit beside it re-renders live.
  Models, textures and HDRIs resolve where `naut check` looks (next to the
  scene, `hmi/static/`, `hmi/build/`); a missing file is named in a banner
  and draws as a grey box, as does a component kind (the app builds those,
  not the editor). Live values come from `nautilus.runtimeUrl` as the
  mimic's do. *Open With → Text Editor* is a right-click away; a window
  without WebGL says so instead of failing. Setting:
  `nautilus.scene.snapToGrid`.
- **A multi-leg OR in one step, and a branch you can select (ladder).**
  Ctrl- or Shift-click several elements of one series (the rung, or one
  leg of a branch), then press `O` or the toolbar's **OR**: they become
  ONE parallel branch with a leg each (`a b c` → `[ a | b | c ]`), in a
  single edit. A branch is now an element of its own: click its rails to
  select it, then `O` adds a leg, `Del` deletes it, Ctrl+C/X copies or
  cuts it. With one element selected, `O` is `B` (a 2-leg OR around it).
  In the DOM a branch is `<g class="branch" data-kind="branch">` with an
  aria label ("OR branch, 3 legs") wrapping a `<g class="leg">` per leg,
  so it is addressable from tests. (#91)
- **Insert an FBD block right where you want it.** Double-click empty
  canvas: the **+ add** palette opens, and what you insert lands at that
  point. With an element selected, **+ add** inserts one column to its
  right. Either way it moves down to the first clear place if that spot
  is taken: an insert never lands on another element. (#78)
- **Manifest schema: `opcua:`.** A controller serves its tag store as an
  OPC UA address space (read-only: browse, read, subscribe) when the
  section is present; `endpoint` (default `opc.tcp://localhost:4840`) is
  its one key, with completion and hover. `naut check` refuses an endpoint
  that is not `opc.tcp://host:port`. (#416)
- **Manifest schema: `driver: {type: plcnext}` and `{type: optommp}`.**
  Completion and validation for the two open-controller drivers (Phoenix
  Contact PLCnext and Opto 22 groov EPIC), whose own manifests
  `naut plcnext` and `naut optommp import` write. (#436, #437, #438)
- **`target.logix.hardware` in `nautilus.yaml`.** Completion and
  validation for the option that names the project's hardware
  configuration: an L5X (`hardware.L5X`, written by `naut logix import
  --project` from an export with I/O modules) whose `<Modules>` section
  the Logix writer carries into the project unchanged, so tags with an
  `alias:` of a rack point (`Local:1:I.Data.0`, `Remote1:1:I.Data.0`)
  have their modules and the project builds and downloads. An alias of a
  module the configuration lacks is refused at write time, naming the
  module. (#397)

### Changed

- **"Install or Update the naut CLI" can put `naut` on your PATH.** Until
  now the CLI landed in the extension's storage, where only the extension
  could find it, so `naut run` failed in a terminal. Now, when the extension
  runs its own copy:
  - Terminals inside VS Code find it at once (new ones; relaunch open ones).
    They always get the same `naut` the extension runs: when that is a `naut`
    of your own (on PATH, or `nautilus.cliPath`), their PATH is left alone.
  - For terminals outside VS Code the extension asks first, once the install
    is done and the language server already runs the new `naut`, listing
    every change: on macOS and Linux a link `~/.local/bin/naut`, and, if
    `~/.local/bin` is not on PATH yet, one marked line that appends it in your
    shell's startup file (`.zprofile` or `.bash_profile` on macOS; `.profile`,
    or `.zshrc` for zsh, on Linux; plus `.bashrc`/`.zshrc`/`.bash_profile`
    where they exist) and a `conf.d/nautilus.fish` for fish; on Windows the
    extension's folder appended to your user PATH, no admin rights. **Not
    now** is remembered; **nautilus: Add naut to PATH** asks again.
  - Appending means a `naut` you installed yourself (Homebrew,
    `/usr/local/bin`, `go install`) keeps winning, and one already at
    `~/.local/bin/naut` is never replaced.
  - **nautilus: Remove naut from PATH** undoes all of it (only the lines and
    link the extension made). (#558)

### Fixed

- **A multi-statement `{ … }` box in the ladder no longer overflows.** An
  assignment box with several statements drew them as one long line that
  ran past its box, over the neighbouring contact's label and off the
  rung's left edge. It now stacks one statement per line inside a box sized
  to hold them (a very long statement ends in `…`; the tooltip has the
  full text). A `$'` or `$$` inside a string no longer splits a statement
  there, in the ladder view or in `naut` itself.
- **A jump-back transition's name no longer overlaps its step.** The
  loop-back glyph and its name hang clear of the step box, a second
  loop-back out of the same step stacks below the first instead of on top
  of it, and the chart widens to fit the glyph's label and name.
- **Loop-backs no longer collide with the step's forward transition.** A
  loop-back under an action table hangs just below the table, and a step
  with several loop-backs gets a taller gap to its next step, so the
  glyphs and their labels stay clear of the forward bar's name and
  condition and of the next step's box (`batch-skid/phases.sfc`: ChargeA,
  ChargeB, Hold).
- **An alternative branch labelled over its own bar stops short of the
  source's stem.** A long condition or name on a branch that runs left of
  its source ends in `…` instead of being written across the stem (the
  tooltip has the full text).

- **Create Project…: the name box has the focus from the start.** Run from
  the Welcome page, the first step sometimes opened with the focus left on
  the page behind it, so typing went nowhere until you clicked the box. The
  steps are now one quick input that is never closed between them, so the
  focus stays on it. (#443)
- **Create Project…: Browse works with the simple file dialog.** With
  `files.simpleDialog.enable` on, the parent-folder step's Browse button
  ended Create Project instead of opening the picker. Browse now opens the
  folder picker: "Create project here" on a folder creates the project there,
  and Escape brings you back to the step. (#528)
- **A tag error in `nautilus.yaml` is shown on `nautilus.yaml`.** If the
  language server could not read a tag (an unknown `role:`, or a setpoint
  with neither `init:` nor `type:`), it used to drop every tag. Each
  program then said its first tag was an undeclared identifier, and the
  manifest showed nothing. Now:
  - The error appears in Problems on that tag's `name:`, in
    `nautilus.yaml` or in the tag-file that declares it.
  - The other tags stay in scope.
  - A program that uses the bad tag is not blamed for it. A name that is
    not a tag at all is still reported.
  - A manifest or tag-file that does not read at all (an unknown field,
    bad YAML) is shown on the file and line the error names.
  - The extension now tells the server when YAML files change, so saving
    a fix, or deleting the manifest, clears the error without a keystroke
    in a program.

  Rename and find-references now also find a tag declared in a tag-file.
- **"Online edits disabled" names the setting to change.** Download
  Program to Controller on a controller with online edits off said
  `(server.Options.OnlineEdits)`, a Go field; it now says to set
  `server.online-edits: true` in `nautilus.yaml`, as the controller's own
  refusal does.
- **A port dot can be dragged after a double-click added it.** In the
  sidecar editor (and the new preview pane) the double-click that adds a
  port left the render's text selected; the next drag on a dot then
  started the browser's native drag of that selection a few pixels in,
  which cancelled the pointer and took the dot's capture with it — the
  dot stopped, or the drop never reached the sidecar. The gesture now
  cancels the selection and the native drag, and the dot commits the
  drop on its own pointerup and pointercancel, not only on the window's.
  A capture lost while the button is still down is not a drop (Chromium
  can lose it at the first move), so the drag carries on.
- **A built-in's ports in the preview pane are the kit's.** "Edit
  Component Ports…" on Tank, Pump or Valve showed (and the first edit wrote
  into the project's `{Name}.component.json`) the box fractions the kit
  used before its default ports moved onto the parts of each drawing — so
  an override started from ports the runtime no longer draws. The pane now
  starts from the kit's part-anchored ports; Heater is offered as a
  built-in, and a copied kit component starts from the registry's own
  sample props.
- **A port dot dragged toward the right of a narrow preview pane lands
  under the cursor.** The coordinate readout beside a dragged dot ran past
  the pane's stage, a scrollbar came up mid-drag, the render re-centred
  under the pointer and the dot was dropped a few pixels off, then jumped
  again when the readout went away. The readout now floats over the pane
  without taking part in its layout.
- **Quick port edits in the preview pane stick.** Each edit saves the whole
  ports list and the host answers with the file as saved. Two edits in a
  row (a direction stepped twice from the keyboard, a rename right after a
  drag) could have the answer to the FIRST arrive after the second, put the
  older list back on screen, and the next edit was then built from it,
  silently undoing the second. The pane now holds the host's ports back
  until its latest edit is confirmed.

- **An FBD insert no longer re-lays out a network you arranged.** Adding
  a block that joins a network re-ran that network's auto-layout, so
  blocks you had placed could swap rows (in a take, existing blocks
  jumped). Now, once a network has any position you set by dragging, an
  insert keeps every one of its blocks where it was (pinned in
  `(* @layout *)` alongside the new block); a network you never arranged
  stays fully auto-laid-out and re-flows around the new block as before.
  An insert with no place asked for (nothing selected, the toolbar's
  **+ add**) still goes where auto-layout puts it — into an arranged
  network, clear of the blocks that held still. A structural edit also
  no longer re-fits the whole view: the camera stays, and pans only to
  bring a new element into view. (#78)
- **The FBD editor opens at a readable zoom.** It used to fit the whole
  program, so a big one opened with ~4 px pins and ~5 px text. It now
  opens fitted only while that keeps text readable (zoom ≥ 0.9); a bigger
  program opens at that zoom on its top-left (the first network), to pan
  or zoom out from. Ctrl+0 and the fit button still fit everything. Pins
  are also easier to hit: a pin takes a press or a dropped wire within
  5 px of its dot. (#79)
- **Create Project…: Enter in the parent-folder step now accepts.** The step
  was VS Code's open dialog, which with `files.simpleDialog.enable` (VS Code
  for the web, remote setups) is a plain input where Enter navigates instead
  of confirming "Create project here". It is now an input box with the
  workspace folder (or home) prefilled: Enter accepts, a typed or `~` path
  works, and a folder button still opens the system picker. (#86)
- **Create Project…: the name, template and language steps no longer vanish
  on a fresh window.** After the parent-folder step closed, VS Code returned
  focus to the Welcome page, whose step media is a webview that takes focus
  a moment later; the next step closed on that focus loss before anything
  could be typed. Those steps now ignore focus-out (Escape still cancels).
  (#405)

## [0.19.2] - 2026-11-03

Requires a `naut` built from main (after 0.19.0) for the items that
`naut check` or the language server answer: the kind, port and pipe checks,
and tag errors shown on `nautilus.yaml`. Everything else works with naut
0.19.0.

### Added

- **See a component while you edit it.** Open a `{Name}.svelte` and press
  the preview button in its editor title (or **nautilus: Open Component
  Preview**): a pane beside the text renders the component for real,
  compiled with the project's own Svelte as you type, not only on save. A
  compile error shows over the last good render instead of blanking the
  pane. Sample props live in the sidecar's new `preview.props` key
  (`{Name}.component.json`, created next to the `.svelte` on the first
  add) and are edited from the pane's props strip: values read as JSON
  when they parse (`62`, `true`, `[1, 2]`), else as text. The pane follows
  the active `.svelte` editor and zooms 50 to 400 %. The sidecar's
  `ports` are drawn on the render as dots and edited in the same pane:
  turn **ports** on in the header, then drag a dot, double-click the
  render to add one on the nearer edge, double-click a dot to remove it,
  or use the panel to rename, delete, set an exit direction or add at a
  free slot — the same gestures as the mimic editor's ports mode. The
  pane is now THE editor for a `{Name}.component.json`: the file opens
  as plain JSON (hand-editable, diffable, with a schema for hover help
  and validation) with the same preview button in its title, which lands
  the pane on the component it describes — a
  built-in (Tank, Pump, …) rendered from the kit's own registry, showing
  the kit's default ports until the first change writes the project's
  override. **Edit Component Ports…** opens this pane for every
  component. The standalone Component Editor for sidecars is gone (it
  also ran away sizing a component with a plain HTML root).
  Needs workspace trust, like the mimic editor's user components.
- **Copy Kit Component to Project….** Start your own symbol from one the
  kit ships: pick a kit component (the mimic built-ins first), name the
  copy (MyTank), and its `.svelte` lands in the project's `src/lib` as a
  component of the project's own — the kit's source as written, its
  relative imports rewritten to `@joyautomation/nautilus-hmi` (which
  exports the helpers), a header saying where it came from. A mimic
  built-in's copy gets a `{Name}.component.json` with the kit's ports
  and sample props, so pipes connect where they did. The copy opens with
  the preview beside it. Register it on a page with
  `<Mimic registry={{ MyTank }}>` and point equipment at it by name.
- **Preview a page for use.** Open a `+page.svelte` (or `+layout.svelte`)
  and press its browser button, or run **nautilus: Preview HMI Page**: the
  project's own `npm run dev` starts in a terminal on a free port (reused
  while that terminal lives) and the file's route opens in VS Code's
  Simple Browser beside the text. Vite's hot reload keeps it current as
  you type; the dev server is pointed at `nautilus.runtimeUrl` through
  `CONTROLLER_URL`, and when nothing answers there the extension offers
  to start `naut run .` in the project above. The Svelte Inspector is on
  in that server: hold **Alt+X** in the page (or press its corner button)
  and hover to see which `.svelte` drew what, click to open it at the
  line — in this window, local or Remote SSH. Works from a Remote SSH
  window (the port is forwarded). Needs workspace trust.
- **A 3D kind editor, and kinds in files of their own.** A scene's
  `kinds` entry may now be the path of a `{Name}.kind.json` relative to the
  scene (`"pump": "hmi/src/lib/kinds/pump.kind.json"`), holding the same
  keys an inline entry does, so one pump is declared once and placed in
  every scene; the schema knows the file (`nautilus-kind.schema.json`,
  derived from the scene schema's kind contract) and the scene editor
  inlines it, captions the kind `glTF · file` and offers **edit kind**.
  The file opens as the kind itself: its model on a turntable (`T`), in
  any look; the model's named objects fill every drive row's mesh menu
  and a name the model lacks is flagged; sample values per member drive
  the meshes and preview the `status` text without touching the file;
  `type`, `members`, `model`, `status`, `labelAt`, `bounds` and the
  drives (mesh, channel, fields; **Add drive**, `×`) are edited beside it,
  each change one text edit with one drive per line. `naut check` reads
  the file next to the scene. `examples/lift-station`'s six kinds moved
  into `hmi/src/lib/kinds/`. **Click a part on the model to pick it**:
  the part under the pointer lights, a click picks it (again on the same
  spot: the part behind), the panel names it with what it sits in and
  its drives, **Add drive** starts on it, the **Parts** list picks by
  name, and a hovered name or drive row lights its part; `Esc` clears.
- **Ports and anchored pipes (design §3g, slice 3).** A kind declares
  `ports` in its own frame; in the kind editor **Add port here** puts one
  where the last click landed on the model, facing out of the surface,
  and each port is a mark on the model and a row in the panel (rename,
  `at`, `dir`, **here**, `×`). In the scene editor every node's ports
  wear a mark that follows the gizmo; **click a port, then another** to
  run a pipe — one `addPipe` anchored at both ends (`from` / `to` as
  `{ node, port }`) with an orthogonal route between them as its points,
  so the pipe follows its nodes when they move; the panel lists the
  scene's pipes with `×`. `naut check` and the schema know ports and
  anchors; `hmi-3d` resolves them.
- **A point by name, and a colour from a number.** A port's `at` and the
  kind's `labelAt` may be a place on a box — `{ "part": "Motor",
  "anchor": "top" }`, or `"top"` for the bounds, with `offset` — resolved
  once the model is loaded, so it survives a re-export; **Add port at…**
  offers the faces of the picked part, and each row has a mode menu. A
  tint or emissive drive may be a **ramp** of `[value, colour]` stops over
  a number instead of on / off.
- **Blink and pulse, in one click.** Two presets in the kind editor —
  **Blink on {member}** (a glow on the picked part that flashes twice a
  second while the member is true) and **Pulse on {member}** (the part
  breathes, ±10 % once a second) — each a drive row like any other
  afterwards: every boolean row (`tint`, `emissive`, `visible`) has a
  **blink** field in Hz, and the new `pulse` channel has **Hz** and **±**
  (`"pulse": { "bind": "Alarm", "hz": 1, "amount": 0.1 }`). The schema,
  `naut check` and `hmi-3d` carry both.
- **Eject to component…** (kind editor header): writes `{Name}.svelte`
  beside the kind file — a `<script module>` exporting the contract
  (`type`, `members`, `bounds`, `labelAt`, `ports`, `status`) and an
  instance holding the model and the drive rows as data, rendered by
  `hmi-3d`'s new `<ModelNode>` — offers to re-point every scene naming
  the file at the component, and opens it beside. Nothing is lost on the
  way out; the file is open ground for anything Threlte. The kind file
  stays.
- **Ask AI…** (kind editor header): picks one of five prompts about this
  file — a model from a picture, sensible part names, drives for the
  UDT's members, a variant of the kind, or a stub to finish — and opens
  the editor's chat with it, or copies it (and opens Claude Code's
  sidebar when it is installed).
- **Vertex drag, and pipes that follow a move** (scene editor). Select a
  pipe in the panel and its points wear handles on the stage; a click
  on one puts the gizmo on it, a drag posts one `setPipePoints`, `Del`
  drops the point, `Esc` clears the point then the pipe. Moving a node
  whose anchored pipe still has the suggested run re-routes the run in
  the same edit as the move; a run someone laid by hand is left alone.
  The built-in tank, pump and valve have ports (`inlet` / `outlet`,
  `suction` / `discharge`, `in` / `out`), and `examples/lift-station`'s
  kinds carry ports as box points with the scene's pipes anchored to
  them.
- **Mimic editor: resize equipment, pick a look, anchor ports to parts.**
  The selected equipment has resize handles (right edge, bottom edge,
  corner) and a **height** field beside **width**; the toolbar's **Look**
  picks ISA-101 or realistic for every component. In ports mode, a
  double-click on a part of the drawing (a vessel, a valve body) adds a
  port anchored to that part, and dropping a dragged port on a part
  anchors it there (off every part, to the box), so it stays put when the
  equipment is resized. The component preview pane does the same. The
  palette has
  the kit's new **Heater**.
- **Mimic editor: the canvas previews the HMI's own colours.** The canvas
  (and the component preview pane's stage) used to repaint the kit's equipment in
  VS Code theme colours, which flattered it: outlines that are faint on
  the real HMI looked crisp in the editor. It now draws in the kit's
  palette, on the kit's card colour, following VS Code's light/dark; the
  toolbar's **Dark / Light** switch previews the other theme. That switch
  is a view setting and never touches the file: the operator's screen
  picks dark or light.
- **Mimic editor: Shift-click to select several, drag to move them
  together.** Shift-click (or Ctrl-click, as before) adds equipment or a
  label to the selection or takes it out; dragging any of the selection
  moves all of it, and a pipe between two selected instances moves whole,
  bends and all. Arrow keys and Del act on the labels too. Shift-drag on
  empty canvas draws a box and adds what lies wholly inside it; a
  Shift-press on an item adds it and can drag the lot from the same press.
- **Mimic editor: drag the canvas edge to resize it.** The canvas's right
  edge, bottom edge and corner are handles (grid-snapped, the size shown
  while you drag); the **canvas w / h** fields still take exact numbers.
- **Mimic editor: zoom.** Ctrl+wheel or pinch zooms around the pointer,
  Ctrl+= / Ctrl+- and the corner buttons step, Ctrl+0 (or the fit button)
  fits the canvas to the pane width again, and a middle-drag pans — the
  same gestures as the ladder and SFC editors.

### Fixed

- **Create Project…: the name box has the focus from the start.** Run from
  the Welcome page, the first step sometimes opened with the focus left on
  the page behind it, so typing went nowhere until you clicked the box. The
  steps are now one quick input that is never closed between them, so the
  focus stays on it. (#443)
- **Create Project…: Browse works with the simple file dialog.** With
  `files.simpleDialog.enable` on, the parent-folder step's Browse button
  ended Create Project instead of opening the picker. Browse now opens the
  folder picker: "Create project here" on a folder creates the project there,
  and Escape brings you back to the step. (#528)
- **A tag error in `nautilus.yaml` is shown on `nautilus.yaml`.** If the
  language server could not read a tag (an unknown `role:`, or a setpoint
  with neither `init:` nor `type:`), it used to drop every tag. Each
  program then said its first tag was an undeclared identifier, and the
  manifest showed nothing. Now:
  - The error appears in Problems on that tag's `name:`, in
    `nautilus.yaml` or in the tag-file that declares it.
  - The other tags stay in scope.
  - A program that uses the bad tag is not blamed for it. A name that is
    not a tag at all is still reported.
  - A manifest or tag-file that does not read at all (an unknown field,
    bad YAML) is shown on the file and line the error names.
  - The extension now tells the server when YAML files change, so saving
    a fix, or deleting the manifest, clears the error without a keystroke
    in a program.

  Rename and find-references now also find a tag declared in a tag-file.
- **"Online edits disabled" names the setting to change.** Download
  Program to Controller on a controller with online edits off said
  `(server.Options.OnlineEdits)`, a Go field; it now says to set
  `server.online-edits: true` in `nautilus.yaml`, as the controller's own
  refusal does.
- **A port dot can be dragged after a double-click added it.** In the
  sidecar editor (and the new preview pane) the double-click that adds a
  port left the render's text selected; the next drag on a dot then
  started the browser's native drag of that selection a few pixels in,
  which cancelled the pointer and took the dot's capture with it — the
  dot stopped, or the drop never reached the sidecar. The gesture now
  cancels the selection and the native drag, and the dot commits the
  drop on its own pointerup and pointercancel, not only on the window's.
  A capture lost while the button is still down is not a drop (Chromium
  can lose it at the first move), so the drag carries on.
- **A built-in's ports in the preview pane are the kit's.** "Edit
  Component Ports…" on Tank, Pump or Valve showed (and the first edit wrote
  into the project's `{Name}.component.json`) the box fractions the kit
  used before its default ports moved onto the parts of each drawing — so
  an override started from ports the runtime no longer draws. The pane now
  starts from the kit's part-anchored ports; Heater is offered as a
  built-in, and a copied kit component starts from the registry's own
  sample props.
- **A port dot dragged toward the right of a narrow preview pane lands
  under the cursor.** The coordinate readout beside a dragged dot ran past
  the pane's stage, a scrollbar came up mid-drag, the render re-centred
  under the pointer and the dot was dropped a few pixels off, then jumped
  again when the readout went away. The readout now floats over the pane
  without taking part in its layout.
- **Quick port edits in the preview pane stick.** Each edit saves the whole
  ports list and the host answers with the file as saved. Two edits in a
  row (a direction stepped twice from the keyboard, a rename right after a
  drag) could have the answer to the FIRST arrive after the second, put the
  older list back on screen, and the next edit was then built from it,
  silently undoing the second. The pane now holds the host's ports back
  until its latest edit is confirmed.

## [0.19.1] - 2026-10-26

Requires naut 0.19.0 or later for the items marked so; everything else
works with naut 0.18.0.

### Added

- **A 3D scene editor, a first version to play with.** It still needs
  work, but it is already useful. A `*.scene.json` now opens as the 3D
  view itself (the same `@joyautomation/nautilus-hmi-3d` renderer the
  built HMI uses, in its own webview bundle), with a palette of the
  document's kinds, a move/turn gizmo on the selected node (`G` / `R`,
  snapped to the grid cell and 15°, Shift for free), a panel that edits
  the node's fields by number, `Del`, `Esc` and **Save view**. The toolbar
  switches the look (lit, flat, paper) as a preview; **Use … as the
  scene's look** writes it. A click picks through glass — the pump inside
  the wet well, not the well — and clicking the same spot again cycles
  through what is stacked there; a label picks its node. The JSON stays
  canonical: every gesture is one text edit (undo is text undo; a move
  diffs as one `pos` line), and a hand edit beside it re-renders live.
  Models, textures and HDRIs resolve where `naut check` looks (next to the
  scene, `hmi/static/`, `hmi/build/`); a missing file is named in a banner
  and draws as a grey box, as does a component kind (the app builds those,
  not the editor). Live values come from `nautilus.runtimeUrl` as the
  mimic's do. *Open With → Text Editor* is a right-click away; a window
  without WebGL says so instead of failing. Setting:
  `nautilus.scene.snapToGrid`.
- **A multi-leg OR in one step, and a branch you can select (ladder).**
  Ctrl- or Shift-click several elements of one series (the rung, or one
  leg of a branch), then press `O` or the toolbar's **OR**: they become
  ONE parallel branch with a leg each (`a b c` → `[ a | b | c ]`), in a
  single edit. A branch is now an element of its own: click its rails to
  select it, then `O` adds a leg, `Del` deletes it, Ctrl+C/X copies or
  cuts it. With one element selected, `O` is `B` (a 2-leg OR around it).
  In the DOM a branch is `<g class="branch" data-kind="branch">` with an
  aria label ("OR branch, 3 legs") wrapping a `<g class="leg">` per leg,
  so it is addressable from tests. Needs naut 0.19.0 or later (the
  `wrapOr` op). (#91)
- **Insert an FBD block right where you want it.** Double-click empty
  canvas: the **+ add** palette opens, and what you insert lands at that
  point. With an element selected, **+ add** inserts one column to its
  right. Either way it moves down to the first clear place if that spot
  is taken: an insert never lands on another element. (#78)
- **Manifest schema: `opcua:`.** A controller serves its tag store as an
  OPC UA address space (read-only: browse, read, subscribe) when the
  section is present; `endpoint` (default `opc.tcp://localhost:4840`) is
  its one key, with completion and hover. `naut check` refuses an endpoint
  that is not `opc.tcp://host:port`. Needs naut 0.19.0 or later. (#416)
- **Manifest schema: `driver: {type: plcnext}` and `{type: optommp}`.**
  Completion and validation for the two open-controller drivers (Phoenix
  Contact PLCnext and Opto 22 groov EPIC), whose own manifests
  `naut plcnext` and `naut optommp import` write. Needs naut 0.19.0 or
  later. (#436, #437, #438)
- **`target.logix.hardware` in `nautilus.yaml`.** Completion and
  validation for the option that names the project's hardware
  configuration: an L5X (`hardware.L5X`, written by `naut logix import
  --project` from an export with I/O modules) whose `<Modules>` section
  the Logix writer carries into the project unchanged, so tags with an
  `alias:` of a rack point (`Local:1:I.Data.0`, `Remote1:1:I.Data.0`)
  have their modules and the project builds and downloads. An alias of a
  module the configuration lacks is refused at write time, naming the
  module. Needs naut 0.19.0 or later. (#397)

### Fixed

- **An FBD insert no longer re-lays out a network you arranged.** Adding
  a block that joins a network re-ran that network's auto-layout, so
  blocks you had placed could swap rows (in a take, existing blocks
  jumped). Now, once a network has any position you set by dragging, an
  insert keeps every one of its blocks where it was (pinned in
  `(* @layout *)` alongside the new block); a network you never arranged
  stays fully auto-laid-out and re-flows around the new block as before.
  An insert with no place asked for (nothing selected, the toolbar's
  **+ add**) still goes where auto-layout puts it — into an arranged
  network, clear of the blocks that held still. A structural edit also
  no longer re-fits the whole view: the camera stays, and pans only to
  bring a new element into view. (#78)
- **The FBD editor opens at a readable zoom.** It used to fit the whole
  program, so a big one opened with ~4 px pins and ~5 px text. It now
  opens fitted only while that keeps text readable (zoom ≥ 0.9); a bigger
  program opens at that zoom on its top-left (the first network), to pan
  or zoom out from. Ctrl+0 and the fit button still fit everything. Pins
  are also easier to hit: a pin takes a press or a dropped wire within
  5 px of its dot. (#79)
- **Create Project…: Enter in the parent-folder step now accepts.** The step
  was VS Code's open dialog, which with `files.simpleDialog.enable` (VS Code
  for the web, remote setups) is a plain input where Enter navigates instead
  of confirming "Create project here". It is now an input box with the
  workspace folder (or home) prefilled: Enter accepts, a typed or `~` path
  works, and a folder button still opens the system picker. (#86)
- **Create Project…: the name, template and language steps no longer vanish
  on a fresh window.** After the parent-folder step closed, VS Code returned
  focus to the Welcome page, whose step media is a webview that takes focus
  a moment later; the next step closed on that focus loss before anything
  could be typed. Those steps now ignore focus-out (Escape still cancels).
  (#405)

## [0.19.0] - 2026-10-15

The pre-release line after the stable release 0.18.0. Same contents as
[0.18.0]; pre-release builds from `main` carry new work under
`[Unreleased]` from here on. Requires naut 0.18.0 or later.

## [0.18.0] - 2026-10-15

The fourth stable release, for everyone on the stable channel since
[0.16.0]. **Requires naut 0.18.0 or later.**

Highlights: **deploy to a Logix controller without leaving the editor**
(Push Online Edit and Download Project, with the controller's tag values
kept across a download); an imported Logix project writes back with the
same logic, tags where the export had them, and the right `Local` module
for ControlLogix 5580 and CompactLogix 5370/5380; conversions and integer
division on a Logix target are written exactly or squiggle; and new
`nautilus.yaml` options for Sparkplug (`primary-host-offline`,
`store-forward-file`). **Breaking:** a function block can no longer be a
tag's type, and a ladder rung with no coil must end at its last block.

### Added

- **`sparkplug.store-forward-file` in `nautilus.yaml`.** Completion and
  validation for the new option that journals the store-and-forward
  buffer to a file, so a restart during a broker or primary-host outage
  no longer loses it: the next start replays it, marked historical, after
  its first birth. Omitted, the buffer stays in memory, as before.

- **Deploy to a Logix controller without leaving the editor.** In a
  project whose `nautilus.yaml` has a `target: logix` section, with
  `naut logix serve --project` at `nautilus.runtimeUrl`:
  **nautilus: Push Online Edit to Logix Controller** (a button in the
  editor title bar of a ladder or ST program) replaces the routine's rungs
  in the running controller, as `naut logix deploy --online` does, and
  **nautilus: Download Project to Logix Controller** (the title bar's `…`
  menu) downloads the project, as `naut logix deploy --download --yes`
  does, after a modal that says it stops the controller, with a choice to
  switch it to Program mode first. Progress shows in a notification and
  the **nautilus Logix** output channel; live values keep streaming
  throughout. **nautilus: Download Program to Controller** on a Logix
  server now runs the same online edit. If nothing answers, the commands
  offer to start `naut logix serve --project` in a terminal.

- **`sparkplug.primary-host-offline` in `nautilus.yaml`.** Completion
  and validation for the new option that says what an edge node does when
  its primary host goes offline: `buffer` (the default, as before) keeps
  the session and holds data back, and `disconnect` ends the session as
  Sparkplug 3.0 has it (NDEATH, reconnect, and birth once the host is
  back).
- **`target.logix.continuous` in `nautilus.yaml`.** Completion and
  validation for the option that schedules the program in a CONTINUOUS
  Logix task, as the controller it was imported from did; `naut logix
  import --project` sets it.
- **`target.logix.all-tags` and `target.logix.controller-scoped` in
  `nautilus.yaml`.** Completion and validation for the two options
  `naut logix import --project` now sets, so an imported project writes
  back with the export's tags where the export had them: `all-tags: true`
  writes every typed manifest tag the Logix target can carry as a
  controller tag, named by a program or not (a tag only an EtherNet/IP
  client writes is still the controller's), and `controller-scoped` lists program variables, such as
  a timer the export had at controller scope, written back as controller
  tags with their descriptions. Without `all-tags`, a tag no program names
  is still not written.

### Changed

- **A plain Logix download to a controller in Run is refused at once.**
  The server reads the controller's mode first and, in Run or Remote Run
  without Program mode requested, answers with the "Switch to Program Mode
  and Download" offer in seconds, instead of after the whole upload,
  import and build (~76 s). A failed mode read does not block the
  download. An online edit's result no longer carries the download-only
  `valuesKept` and `resets`.

- **Logix deploys from the editor report sooner and say more.** A
  download's summary now shows as soon as the download is verified,
  instead of after the server has reopened the online session for the
  next edit (about 50 s later); that reopening goes on in the **nautilus
  Logix** output channel, and an edit pushed meanwhile waits for it and
  says so. Every summary's time is the whole wait — the first edit's
  includes the minute its online session took to open. A warm online
  edit shows its progress as it happens. A plain **Download** the
  controller refuses because it is in Run says so in plain words, with
  the SDK's own text in the output channel, and offers **Switch to
  Program Mode and Download** as a button.

- **Download Project to Logix Controller keeps the controller's tag
  values.** Each tag whose name, scope, type and dimensions are unchanged
  starts with the value it had on the controller; new and changed tags
  start at the project's values, and a timer's or counter's preset comes
  from the project. The modal says so, and the summary after the download
  says how many values were kept and which tags were reset, and why. The
  new setting `nautilus.logix.resetValuesOnDownload` starts every tag at
  the project's value instead, and the modal says that when it is on.
- **Breaking: a manifest tag can no longer be an array of function
  blocks.** `type: ARRAY[1..2] OF TON` used to load; it is now refused, as
  `type: TON` already was, with `tag Timers: ARRAY[1..2] OF TON — TON is a
  function block; an instance is program state, not a tag`. The same goes
  for an array of a FUNCTION_BLOCK the project declares (which used to
  read "unknown type"), an array of arrays of blocks, and a TYPE whose
  STRUCT has a block member; and to a tag with no `type:` that a program
  declares as any of these (`VAR_EXTERNAL Timers : ARRAY[1..2] OF TON;`),
  refused as `tag Timers: program Main declares it ARRAY[1..2] OF TON — …`.
  A project that declared one no longer loads
  (`naut run`, `naut check`): move the instances into the program's `VAR`
  and publish the values they produce as tags.

- **A ladder rung with no coil must end at its last block.** In
  `Start t1:TON(PT := T#5S) Stop`, the `Stop` contact drove nothing and was
  dropped without a word; it is now an error that says to end the rung
  with a coil or at the block. A block mid-rung with a coil after it is
  unchanged.

- **SFC indicator variables are named as such.** `Valve(N, Ind);` was
  reported as a time argument on an untimed qualifier, and
  `TRANSITION t FROM S0 TO S1 (Ind) := ...` as `expected ':='`; both now
  say indicator variables are not supported and list the forms that are.

- **Logix target squiggles say what to write instead.** More `logix/*`
  diagnostics name the alternative: a tag name with doubled or trailing
  underscores suggests the rename, a wrong block pin lists the block's
  parameters, a timer or counter member lists the readable ones, and a
  BOOL array gives the size to declare. A manifest tag typed as a
  FUNCTION_BLOCK the project declares now reads "is a function block", as
  a standard block does, not "unknown type".

### Fixed

- **A Logix target no longer writes a conversion as a plain move.** In an
  ST program with a `target: logix` section, `DINT_TO_INT(x)` went to the
  controller as `x`, so it did not wrap (70000 stayed 70000, nautilus
  gives 4464), and `REAL_TO_DINT(r) + 1` rounded differently. Each
  conversion is now written so the controller computes nautilus's result
  (narrowing as a wrap, integer to REAL as `(v * 1.0)` where it would
  otherwise divide as integers, BOOL to a number as an `IF`), or it
  squiggles with the new rule `logix/conversion` and says what to write
  instead: REAL to an integer inside an expression, unsigned and
  bit-string types, LINT, LTIME and STRING. (#255)

- **`REAL_TO_DINT(r)` no longer squiggles as a whole right-hand side.**
  A Logix controller rounds a REAL halves to even as it stores it into an
  integer, as nautilus does (verified on an Echo controller), so
  `d := REAL_TO_DINT(r);` and its INT, SINT, `TO_DINT` and `REAL_TO_TIME`
  forms are written as a plain store when the tag is of the conversion's
  own type. Inside an expression, into a tag of another type, or from an
  LREAL it still squiggles. Out of range the controller wraps silently
  where nautilus faults.

- **An integer division that meets a REAL squiggles on a Logix target.**
  The controller divides integers in REAL once the quotient is stored
  into a REAL, sits beside a REAL, or is compared with one: `r := a / 2;`
  gave 3.5 on the controller for `a = 7`, where nautilus gives 3, and
  `a / 2 > x` with `x` REAL compared differently. These now squiggle with
  `logix/conversion` and say to compute the quotient into a DINT tag
  first; an all-integer division is written unchanged. (#361)

- **The same integer division squiggles on a ladder rung, and so does an
  expression bound to a block input in ST.** On a Logix controller,
  `{ r := a / 2 }` into a REAL (written as DIV or CPT) and `GT(a / 2, x)`
  with `x` REAL divide in REAL too (3.5 for `a = 7`; nautilus gives 3).
  These now squiggle with `logix/conversion`; into an integer they are
  written as before. In an ST call to a user block, `p(x := a / b)` used to
  be written as-is, and Logix rejects any expression as a block input at
  build time. It now squiggles with `logix/fb-pin` and says to compute the
  value into a tag first. (#368)

## [0.17.0] - 2026-10-14

The pre-release line after the stable release 0.16.0. Same contents as
[0.16.0]; pre-release builds from `main` carry new work under
`[Unreleased]` from here on. Requires naut 0.17.0 or later.

## [0.16.0] - 2026-10-14

The third stable release, for everyone on the stable channel since
[0.14.0]. **Requires naut 0.17.0 or later.**

Highlights: **a Logix project's target rules squiggle as you type**, with
`FIRST_SCAN()` and `LOCAL_TIME` in completion and the palettes; the
manifest schema's `sparkplug.writable` (an edge node is now read-only by
default) and `sparkplug.flatten-udts`, and one Sparkplug device per field
connection; and a set of correctness fixes: constructs the editor
accepted but did not run as written (`^`, `TOD#`, text after
`END_PROGRAM`, a write to an undeclared tag) are now errors, a rung's
coils see one evaluation of its condition, and rename edits only the
symbol.

### Added

- **A Logix project's target rules squiggle as you type.** In a project
  whose `nautilus.yaml` has a `target: logix` section, a construct the
  Allen-Bradley writer cannot express (a `TP` instance, a user FUNCTION,
  an array that does not start at 0) is an error on its line while you
  type, with the rule ID (`logix/fb`) in the Problems panel. These are the
  diagnostics `naut check` already printed for such a project; they show
  once the file compiles.

- **`FIRST_SCAN()` and `LOCAL_TIME`** in completion, signature help and
  the diagram editors' palettes. `FIRST_SCAN()` is TRUE for a program's
  first scan after a start or download (a ladder function contact, or
  `IF FIRST_SCAN() THEN` in ST); `LOCAL_TIME` is a block whose outputs are
  the calendar now (`YEAR` … `MILLISECOND`), sitting on the rail in a rung.
  On a Logix target they are `S:FS` and `GSV(WallClockTime,,
  LocalDateTime,…)`.

- **Manifest schema: `sparkplug.writable`.** Globs over tag names or UDT
  member paths (`Pump*.SpeedSP`) that an NCMD/DCMD may write. A Sparkplug
  edge node is now read-only by default: every other write is refused and
  only `Node Control/Rebirth` is honoured.

- **`sparkplug.flatten-udts` in `nautilus.yaml`** — completion and
  validation for the new option that publishes each UDT member as a plain
  Sparkplug metric (`P101/Running`) instead of a Template, for hosts that
  do not read Templates.

### Changed

- **Naming another task's variable says why it fails.** `t1.Q` in one
  task's program, where `t1` is a timer in another task's program (or
  `Owner.t1.Q` through that program's name), was a bare "undeclared
  identifier". The squiggle now names the program that owns `t1` and says
  that tasks share only tags: publish the value to a tag there and read
  the tag.

- **Manifest schema: `sparkplug.device` is removed** and squiggles with
  the reason. Each field connection is now its own Sparkplug device —
  named after its driver (`eip`, `sparkplug-host`) or its source id
  (`modbus`, `snmp`, `redfish`, `prometheus`) — with its own DBIRTH and
  DDEATH, so one dead meter no longer takes every device offline.

### Fixed

- **A pointer dereference (`x := p^;`) is now an error in ST.** `naut check`
  and the editor accepted `^` and read it as the bare name; it now says the
  dereference operator is not supported, as `REF_TO` already was.

- **`TOD#`, `TIME_OF_DAY#`, `D#` and `DT#` literals are now errors in ST.**
  `TOD#12:00:00` and `D#20` compiled as plain integers while the page says
  date and time-of-day values do not evaluate. They are now refused with a
  diagnostic naming the literal, as `DATE#` and `DT#` were.

- **An inline FBD or ladder instance is declared whatever another block
  calls its locals.** With a function block earlier in the same `.fbd` or
  `.ld` file declaring `VAR t1`, a program's inline `t1 : TON(...)` (or
  rung `t1:TON(...)`) was not declared, and the file showed `undeclared
  identifier "t1"`. Only the POU's own header now counts. (#332)

- **An FB instance named like a FUNCTION runs its block.** With
  `f : Counter;` declared and a library `FUNCTION F` in the project,
  `f(IN := 1);` called the function and the block never ran, with no
  diagnostic. The instance in scope now wins, and its declaration carries
  a warning (`instance f shadows FUNCTION F`); using the instance in an
  expression is an error that names the function. (#336)

- **Writing an undeclared tag name is refused, not created.** A write to a
  name no tag declares (a typo, or a CONSTANT's name) through `POST /api/tags`,
  and so from an HMI, a faceplate or the dashboard, answered 204 and created a
  stray top-level tag. It is now a 400 that names the tag.

- **Integer arithmetic has the operands' width in diagnostics.** `d1 + d2`
  on two DINTs was reported as an INT ("cannot assign INT to STRING"); it
  is now a DINT, and `INT + DINT` a DINT, `INT + UINT` a DINT, `DINT + 1`
  a DINT, the same for the ADD, SUB, MUL, DIV and MOD blocks. Only the type
  a diagnostic names changes: what compiles, and every value, is as
  before. (#326)

- **Text after `END_PROGRAM` is an error, not silently ignored.** A
  `FUNCTION_BLOCK` (or anything else) placed after `END_PROGRAM` was never
  compiled, yet the file showed no diagnostics and `naut check` passed it.
  It is now an error on that line; declare function blocks and functions
  before `END_PROGRAM`. Comments and blank lines after it are still fine.

- **No completions inside comments or strings.** Typing prose in a
  `(* … *)` comment, a `//` comment or a `'string'` offered keywords, and a
  space after "while" or "real" turned it into `WHILE` or `REAL`. The
  completion list is now empty there; code right after a closed comment
  completes as before.

- **The nearest port wins when two sit close together on a mimic.** Ports
  about 16 px apart shared a hit area and the one earlier in the file took
  the click; a pipe now snaps to whichever port is closest to the cursor.
  (#95)

- **Rollback and Download ask which program when the active tab names
  none.** Right after closing a diff view they refused with "multiple
  program files"; they now use the last program you had open, or offer a
  picker. (#84)

- **A retag editor near the pane's edge stays on screen.** The floating
  editor on the ladder and other diagrams is kept 8 px inside the pane, and
  its suggestion list shifts or flips when it would run off the edge. (#83)

- **New input-reference chips no longer stack on the FBD canvas.** "+ add
  → input reference" places the chip at the middle of the view, offset
  from any chip already there, and a chip you wire is placed by
  auto-layout with its network rather than staying at its drop spot. (#80, #81)

- **The "?" shortcuts list says what `B` does to the new leg.** It arrives
  with a `_` placeholder to retag. (#77)

- **A rung's coils see one evaluation of its condition.** In a rung where
  a coil writes a tag the condition reads, such as `/Lamp ( Lamp ) ( Horn )`,
  later coils re-evaluated the condition after the earlier coil's write, so
  `Horn` got the opposite of the rung's result. The condition is now
  evaluated once, as the ladder page says and as a controller does, and held
  in a generated BOOL, `<rung>__power`, which shows among the program's
  locals. **Programs with such a rung compute different (correct) values
  after upgrading.** Rungs without the pattern are unchanged. (#258)

- **Rename only renames the symbol.** Renaming a local `Q` also rewrote
  the member in `t1.Q`, renaming a local `T` turned `T#2s` into `Flag#2s`,
  and a name used undeclared in another POU of the file was renamed along
  with the local it is not. Rename now edits exactly what Find All
  References finds. Renaming a FUNCTION_BLOCK's variable, from its
  declaration or from `p1.Run` / `p1(Run := …)`, also renames it where
  instances of that FB in the same file use it; a builtin's member such as
  `t1.Q` cannot be renamed. (#195)

## [0.15.0] - 2026-10-12

The pre-release line after the stable release 0.14.0. Same contents as
[0.14.0]; pre-release builds from `main` carry new work under
`[Unreleased]` from here on. Requires naut 0.16.0 or later.

## [0.14.0] - 2026-10-12

The second stable release, for everyone on the stable channel since
[0.10.0]. Everything below shipped first in the pre-releases `0.13.1`,
`0.13.2` and `0.13.3` (kept in full further down this file) and is
consolidated here, newest first. **Requires naut 0.16.0 or later.**

Highlights: **live values on a Logix routine find program-scope tags**, so
an `.L5X` opened against `naut logix serve` shows the controller's values
on every rung; the whole IEC conversion matrix, enumerations, and
case-insensitive names; signature help, the Outline and Find All
References, including from the diagrams; a Force table and online SFC
step and transition commands; SFC timed qualifiers and step supervision;
ladder, FBD and SFC editor parity work; the Testing view's value-first
failure messages; and a JSON Schema for `*.scene.json`.

### Added

- **The whole IEC conversion matrix.** Every `<A>_TO_<B>` between `BOOL`,
  the integers, the bit strings, `REAL`/`LREAL`, `TIME`/`LTIME` and
  `STRING` (`DINT_TO_REAL`, `WORD_TO_INT`, `STRING_TO_TIME`, …), the
  overloaded `TO_<type>(x)` and `TRUNC_<int>` — offered by completion and
  signature help. Narrowing wraps to the target width as on Codesys
  (`DINT_TO_INT(70000)` is 4464); a REAL or a STRING with no value in the
  target faults the scan. `REAL_TO_WORD` and its kin, which the standard
  does not define, are a compile error that says what to write. Needs a
  `naut` 0.16.0 or later. (#244)

- **A write into an enumerated member of a struct lands named.** Set Value
  or Force of `Recipe.Mode` (or an array element, `Recipe.Steps[2].Mode`)
  with the member's integer now stores the member — the pill shows `Run`,
  not an unnamed `10` — as a write of a whole enumerated tag already did.
  The controller also takes the member name over the API (a name that is
  no member is refused with the list). Needs `naut` 0.16.0 or later.
  (#247)

- **Manifest tags are in scope in every program without `VAR_EXTERNAL`**,
  the way a TIA tag table, a Codesys GVL or Logix controller scope is.
  Hover, completion (with the tag's unit and description), go-to-definition
  (the tag's entry in `nautilus.yaml`), Find All References and rename all
  reach a tag a program names without declaring it. A tag's type is its
  `type:`, else what its `init:` implies; `VAR_EXTERNAL` stays legal and
  must agree with a stated `type:`. A program's own local of a tag's name
  shadows it, with a warning. Function blocks still name the tags they use
  in their own `VAR_EXTERNAL`. In the diagrams: the ladder's **declare …**
  offer no longer lists a typed tag, an SFC association naming a tag is no
  longer taken for a new action, and the FBD palette and retags offer the
  manifest's tags. `naut new`'s minimal programs drop their `VAR_EXTERNAL`
  blocks. Needs `naut` 0.16.0 or later. (#177, #210)

- **A tag's `type:` takes any IEC elementary type** (`INT`, `BOOL`, `REAL`,
  `TIME`, `STRING`, …) or an `ARRAY`, as well as a UDT, and `init:` must
  agree with it. A `TIME` member of a struct tag seeds from `T#2s`, `2s` or
  milliseconds; an array member from a list. (#200, #201)

- **A Codesys-style GVL file** — a library `.st` holding only a
  `VAR_GLOBAL` block — declares its globals for every program instead of
  breaking each one with "undeclared identifier <ProgramName>". (#175)

- **Enumerated types show their member names live.** A variable or tag of
  an enumeration (`TYPE Mode : (Idle, Run, Fault); END_TYPE`) shows `Run`,
  not `1`, in the inline live values, the Live Values panel and the
  acceptance test results; completion after `Mode#` lists the members, and
  the project's constants and members join the completion list. Needs a
  `naut` 0.16.0 or later. (#238)

- **An enumerated value reads as a member, not as text.** Live values used
  to quote an enumeration's member like a `STRING` (`"Run"`), so the two
  could not be told apart. The inline pills, the Live Values panel and the
  ladder, FBD and SFC live values now show it bare (`Run`) in its own style
  (blue italic; the enum icon in the panel), with the type on hover
  (`Mode · enum`); a `STRING` keeps its quotes. **Set Live Value…** and
  **Force…** on an enumerated tag offer its members as a pick list, and
  still take a typed member, `Mode#Run` or an integer; on a `STRING` tag
  their input takes a quoted string (`'text'`, the pill's own form), which
  it used to refuse as not a number. The types come from
  the controller's `/api/meta`, so this needs `naut` 0.16.0 or later;
  against an older one values show as before. (#246)

- **`REGION … END_REGION` folds and shows in the Outline.** TIA SCL's
  regions group statements: each region is a fold range and an Outline
  entry (nested regions under theirs, under their POU), and `REGION` /
  `END_REGION` are highlighted. The Outline needs `naut` 0.16.0 or
  later. (#202)

- **FBD networks.** A `.fbd` body can be divided into numbered networks
  with titles, the way TIA Portal and CODESYS lay out an FBD block: a
  `NETWORK 'title'` line starts one, and networks execute in order. The
  diagram draws each as a numbered band with its title, its notes and its
  logic, and every statement carries a badge with its execution order. Click
  a band's header and **+ add** inserts into that network; ▲ ▼ move it, +
  adds one after it, ✕ removes its `NETWORK` line, double-click renames;
  the palette has a *network* entry. A file without `NETWORK` lines is one
  network, as before. Needs `naut` 0.16.0 or later. (#207)

- **EN/ENO on every FBD block** (IEC execution control): wire `EN` and the
  block runs only while it is TRUE — a function's result is not written, a
  function block's outputs hold — and `ENO` reports that it ran without an
  error (`DIV`/`MOD`: a zero divisor). The pins draw when bound; the small
  **EN** toggle on a block shows them as open pins to wire. ST takes the
  same `EN := …` / `ENO => …` formal arguments. Needs `naut` 0.16.0 or
  later. (#206)

- **The FBD palette's function field offers the project's own FUNCTIONs**
  by their declared names, with their inputs and return type, beside the
  standard functions; a user FUNCTION block draws its declared pin names.
  (#204)

- **Find All References from a diagram element.** Select a ladder contact,
  coil or block, an FBD variable chip, FB instance or FB pin, or an SFC
  step or action association and press **Shift+F12**, or right-click it →
  *Find All References*. The References view opens on that name: every
  program that reads or writes it, on the diagram files' own lines, plus
  its declaration in `nautilus.yaml` or a tag file. Studio 5000's
  Ctrl+E cross-reference, in all three diagram editors. (#218)

- **Tag descriptions on diagram elements.** A tag's `desc` (from
  `nautilus.yaml` or a tag file), or the trailing comment on a variable's
  VAR line (`Run : BOOL; (* motor running *)`), now shows in the element's
  tooltip in the ladder, FBD and SFC editors, and as a second line under
  each ladder contact and coil, the way Studio 5000 draws it. The new
  setting `nautilus.diagram.showDescriptions` (default on) controls the
  ladder's second line; tooltips always carry the description. Editing a
  tag file now refreshes hover and these descriptions without a restart.
  Comes from `naut lsp` (the new `nautilus/descriptions` request), so it
  needs `naut` 0.16.0 or later. (#216)

- **Ladder: edge contacts, from the palette, a key or a retag.** The
  palette has rising- and falling-edge contacts (`⊣P⊢`, `⊣N⊢`, the Logix
  ONS habit); `P` cycles a selected contact NO → P → N → NC; and
  double-clicking a contact and typing `+Tag`, `-Tag` or `/Tag` sets its
  form with the tag (a bare tag keeps it). Needs `naut` 0.16.0 or
  later. (#213)

- **Ladder: copy and paste a whole rung.** With a rung's name selected,
  Ctrl+C (or ⧉) copies the rung and Ctrl+V (or ⎘) pastes it below the
  selected rung, named on from the original (`m1` → `m2`), its block
  instances renamed the same way and its comment kept. ⧉ and ✂ are
  disabled while nothing copyable is selected. Needs `naut` 0.16.0 or
  later. (#217)

- **Ladder: a FUNCTION_BLOCK's pins from the diagram.** Inside a
  `FUNCTION_BLOCK`, the amber declare offer makes a name a pin
  (`VAR_INPUT` for one the rungs read, `VAR_OUTPUT` for one a coil writes)
  or a local, and the variables panel groups declarations by POU, declares
  pins (`in` → `out` → `in/out` → `local`) and renames a declaration on a
  double-click, together with its references and, for a pin, the calls'
  named bindings in that file. Needs `naut` 0.16.0 or later. (#214)

- **Forcing.** *Force…* holds a tag — or one member of a struct tag — at a
  value against the field and the logic until it is removed: a forced input
  beats the driver every scan, a forced output beats the logic. From the
  editor's context menu, a live pill's hover, or the lock on a Live Values
  row; *Remove Force* and *Remove All Forces* undo it. Forced values are
  marked with an amber **F** on the inline pills, in the Live Values panel
  (a *Forces* group first), and on the FBD, ladder and SFC diagrams, and a
  status-bar item reads **N forces active** until the last is removed (click
  it to list and remove). Force and Remove All ask first while
  `nautilus.confirmControllerWrites` is on. Needs `naut` 0.16.0 or later
  (the controller's force table). (#211)

- **SFC online commands.** Right-click a step in a live SFC diagram for
  *Set Active Step* (jump the chart there once, Codesys's *set step*), or a
  transition for *Fire Transition* (take it once, if its source steps are
  active); both are in the Command Palette too, picking from the running
  charts. Needs `naut` 0.16.0 or later. (#192)

- **SFC: timed qualifiers, IEC associations, step supervision** (naut).
  `L`, `D`, `SD`, `DS`, `SL` now compile with the standard's semantics
  (`D Detergent(T#3S);` was an error), the IEC textual form
  `Detergent(D, T#3S);` is read as the same association, and a step can
  carry a maximum time, `STEP Fill (MAXTIME := T#60S, ERROR := FillOverrun):`,
  setting `Fill.ERR` and a tag an alarm binds to. The `.sfc` grammar
  highlights the IEC-form qualifier, `MAXTIME`/`ERROR` and `Step.ERR`.

- **Create Project… asks for the program language.** After a Minimal or
  SDK template the command offers Structured Text, Ladder, Function Block
  Diagram or Sequential Function Chart and passes `naut new --language`, so
  a ladder programmer's first project opens as `program.ld` without a
  terminal. The Get Started walkthrough's step is the same command (#221).

- **SFC: the keyboard walks the chart.** The arrow keys move the selection
  along the flow: ↓ from a step to its first transition (highest priority)
  and on to its target, ↑ back, ← → to the neighbouring step or alternative
  branch, → from a step into its actions. Enter edits the selection in place
  (a step's name, a transition's condition, an action's body, a note), F2
  renames, Del deletes. (#76)

- **SFC: transition names on the chart.** A named transition shows its name
  above its condition; the add forms (+ step chained, + transition, + alt
  branch) take one, and F2 or a double-click on the name renames it
  (`naut sfc edit` op `renameTransition`). (#76)

- **SFC: reorder alternative branches.** Branches out of one step carry
  their priority number (file order); ◀ priority / priority ▶ in the
  palette, or Alt+← / Alt+→, move the selected one earlier or later
  (op `moveTransition`), so an abort drawn last can be given priority. (#181)

- **SFC: a new action's body from the chart.** Double-clicking an
  association whose target is not an ACTION or a declared variable yet opens
  the ST-body editor; saving it writes `ACTION <name>`. Rows for such a
  target are marked, and a double-click on the qualifier column edits the
  association line. (#182)

- **SFC vars panel: constants and initial values.** The section toggle
  cycles ext / local / const (`VAR CONSTANT`), an init field takes the value
  (`TIME` `:= T#60S`), and a declare the CLI refuses keeps the typed name.
  Constants list with a `const` badge. Needs `naut` 0.16.0 or later.
  (#180)

- **Signature help: a call's parameters while you type it.** Typing `(`
  after a function or a function block instance opens the parameter-hints
  widget with the callee's signature, and `,` moves the highlight on —
  `LIMIT(MN : ANY_NUM, IN : ANY_NUM, MX : ANY_NUM) : ANY_NUM` for a builtin
  or a conversion, `Scale(Raw : INT, Span : REAL) : REAL` for your own
  FUNCTION, and for a block (`settle(IN := …`) its inputs with their types
  and its outputs after `=>`, the highlight on the pin being bound (`PT :=`).
  Works while the line is still unfinished, in nested calls, for blocks
  declared in a project library, and on a netlist line of a `.fbd` (the
  operator blocks `ADD`, `GT`, `AND`, … included). Comes from `naut lsp`,
  so it needs `naut` 0.16.0 or later.

- **Find all references** (Shift+F12 / *Go to References* / *Find All
  References*) on any name in `.st`, `.fbd`, `.ld` and `.sfc`. A tag lists
  every program that binds it in `VAR_EXTERNAL` — diagram programs on the
  diagram file's own lines — plus where `nautilus.yaml` or a tag file names
  it (its declaration, `dt-tag`, `tag-meta`, `tag-classes`); a local lists
  only its own POU; a member (`t1.Q`) lists that instance's `Q`, including
  `t1(Q => …)`, never another timer's. Works mid-edit, while the buffer does
  not parse. Comes from `naut lsp`, so it needs `naut` 0.16.0 or later.

- **Outline view, breadcrumbs and Go to Symbol in Editor for `.st`, `.fbd`,
  `.ld` and `.sfc`.** They were empty. Each POU (PROGRAM, FUNCTION_BLOCK,
  FUNCTION) and TYPE now lists its VAR sections and their declarations as
  `name : type`, and a STRUCT lists its fields. A diagram file then lists its
  body: one entry per FBD netlist statement, named by what it assigns or
  calls (`t1 : TON(...)` is t1, `Run := latch` is Run), one per ladder RUNG
  with its name and comment, and the SFC steps (the initial step marked),
  transitions (`Fill → Hold`) and actions. A half-typed line does not empty
  the outline. Comes from `naut lsp` (`textDocument/documentSymbol`). An
  older `naut` leaves the outline empty, as before.

- **Ladder: the assignment element `{ y := expr }`.** A rung can make an
  assignment where it has power — `Run { Hours := Hours + ScanH }` — and
  pass the power on unchanged; several go in one element with `;`. The
  ladder editor draws it as a box with its text, the palette has a
  `{ := }` button, and double-clicking edits it with tag completion.
  Needs `naut` 0.16.0 or later to compile.

- **Live values on bits of a word.** A contact or coil on `Status.3` (bit
  access, new in the language) shows that bit's live state, read out of
  the word the runtime streams.

- **`nautilus.yaml`: `dialect:`, a tag's `alias:`, and `target: logix`**
  in the schema, with completion and hover. `dialect: logix` adds blocks
  with Allen-Bradley semantics (`TONR`); `alias:` is a tag's vendor-side
  binding (`Local:1:I.Data.3`); `target: logix` names the Logix controller
  a project is deployed to (experimental — the *Authoring for Logix*
  guide).

- **A JSON Schema for `*.scene.json`**, the 3D HMI scene documents
  `@joyautomation/nautilus-hmi-3d` renders — completion and validation in
  the editor, matching `naut check`'s scene pass. Covers kinds as data
  (`model`, `drive`, `status`, `bounds`), the `environment` block and
  textured `plane` fixtures (`docs/design/spatial-hmi.md` §3c).

- **Manifest schema: `late-threshold`, `cpu` and `priority` per task.**
  How late a scan may start before the runtime counts it late; pin the
  task's thread to a core; run it under SCHED_FIFO. Hover text says what
  each needs from the kernel.

- **Test hooks for the VS Code rig.** With `NAUTILUS_TEST_STATE=<file>` set,
  the extension writes a JSON snapshot (CLI path and version, runtime URL,
  connection and sync state, open editors, status-bar items, last
  notification and error) on activation and on every change. Status-bar
  items carry stable names (`nautilus.live`, `nautilus.sync`) and a
  `[name]` tooltip prefix; the SFC delete-step confirm has `data-testid`s.
  Inert unless the variable is set.
- **Clips of the webview gesture harness.** With `GESTURE_CLIPS=<dir>` set,
  `npm run test:gestures` records every test's run (CDP screencast, then
  ffmpeg) as `<dir>/<suite>/NN-<test>.mp4`, with `index.html`/`index.md`
  listing each clip and its PASS/FAIL. CI uploads them as the
  `gesture-clips` artifact. Unset, nothing changes.

### Changed

- **Mimic and component editors carry testability attributes.** Equipment,
  pipes (and their vertex and segment handles), labels, ports, palette
  items and the ports panel rows now render `data-id` (equipment id, pipe
  id, label index, port name) and `data-kind`, so a test finds P101 by name
  instead of by its position in the file. No visible change.

- **The webview gesture harness runs in CI** (`vscode-iec-gestures`), and its Ladder palette test now drives the `FB…` block picker it went stale against. Chrome's `--no-sandbox` is opt-in via `GESTURE_NO_SANDBOX=1`.

- **Testability ids in the FBD, ladder and SFC editors.** Every clickable,
  draggable or selectable element (nodes, pins, edges, rungs, contacts,
  coils, FBs, steps, transitions, action rows, comments, palette and vars
  chips) now carries `data-id` (the model's identity) and `data-kind`, and
  pins carry `data-pin`, so UI tests no longer depend on CSS or DOM order.
  No behaviour change.

### Fixed

- **An error in a library file is reported once, on its own line** —
  in `naut check` and in the Problems panel — instead of again at 1:1 on
  every file that composes the library. (#199)

- **Identifiers are case-insensitive** (IEC 61131-3, as in TIA Portal,
  Codesys and Studio 5000). `Level`, `LEVEL` and `level` are one name — a
  variable, tag, POU, type, FB instance or pin, struct member, SFC step or
  action. A project FUNCTION is reached from FBD however it is spelled (the
  block keeps the spelling it was given, instead of being upper-cased), and
  `startedge(CLK := Start)` reaches `startEdge`. Everything shows the name as
  declared. Two declarations differing only in case in one scope are now a
  duplicate-declaration error naming both. Needs `naut` 0.16.0 or
  later. (#197)

- **The FB picker leaves an input with a declared default unbound.** It
  wrote every input as `_`, and `_` is an error, so `doseA : Dosing(...)`
  was red until even `NoFlowTime` (declared `:= T#5S`) was wired or
  deleted. An input with an initial value now arrives unbound — it keeps
  that value, like an unconnected FB input in TIA — and only inputs without
  one (and in-outs) arrive as open `_` pins. (#205)

- **The `(* @layout *)` block stays out of the logic.** It was written where
  the body ended at the first drag, so statements added later landed after
  it and it read as part of a network. It now lives right after `END_FBD`,
  and a file with one mid-body moves it there on the next layout write.
  (#208)

- **A blank `.fbd`/`.ld`/`.sfc` seeds the POU name `naut new` would**:
  `main.fbd` becomes `PROGRAM Main`, not `PROGRAM main`. (#209)

- **Find All References from another file now finds a program that defines
  a FUNCTION_BLOCK ahead of its PROGRAM.** Such a file was not recognized
  as a program at all, so its reads and writes of a tag were missing from
  the list whenever the search started anywhere else. (Found by the X44
  smoke row.)

- **Ladder: an edge contact (`+Tag`, `-Tag`) is drawn.** The diagram
  dropped it and wired the block behind it straight to the rail, as if the
  call were unconditional. It now draws as a P or N contact, and with live
  values on it lights for the scan its one-shot fires. (#212)

- **Ladder: the declare offer types a name from its use.** A counter's
  `CV => M1_Starts` was offered as `VAR_EXTERNAL : REAL` because the
  manifest seed `init: 0` types the tag REAL; the offer now takes the pin's
  type (`INT`), a comparison's other operand, or BOOL for a contact, and
  its `VAR` choice uses the same type. (#219)

- **Ladder: the variables panel lists block instances and closes on
  Escape.** The instances rungs declare by their calls (`m1:MotorStarter(…)`,
  the AOI's backing tag) are listed read-only as `m1 : MotorStarter` with
  their rung. (#220)

- **SFC: "+ action" adds at the end.** Associations landed first, so a
  step's list read upside down against the order it was typed. (#186)

- **SFC: the action field no longer drops text it cannot read.**
  `D Detergent T#3S` (qualifier, name, time in columns) is now accepted;
  anything else stays in the field with the form it expects. (#183)

- **SFC: a join whose legs differ in length draws as a convergence** under
  both legs instead of a `↩` jump under one of them. (#187)

- **SFC: a new, empty `.sfc` is one warning, not an error.** The Problems
  view and `naut check` say to initialize it (`naut` 0.16.0 or later);
  `naut check` stays clean until a task names it. (#179)

- **The FB monitor CodeLens shows the real position.** It said "1 of 2"
  whichever instance was monitored; monitoring the second one now reads
  "2 of 2" (#146).

- **Restart Language Server no longer leaves another "nautilus Structured Text" output channel.** The extension owns one channel and every language client reuses it. (#137)
- **Live Values: the Connect button is an icon** (plug) instead of 185 px of text that squeezed the view title. (#138)
- **Ladder: dragging an element no longer text-selects the rung labels it passes over**, and nothing stays highlighted after the drop. (#131)

- **Pull Program from Controller no longer writes under unsaved edits.** With the program file open and dirty, the pull went to disk beneath the editor: the pulled change was nowhere on screen, and the next Ctrl+S wrote the stale buffer back over it without a prompt. The confirmation now names the file and says its unsaved edits will be lost (Overwrite / Show Diff / Cancel), and an open program file is replaced through its editor buffer and saved, so the editor, any diagram view and the file all show the pulled program. Show Diff puts the controller's program beside the live buffer and pulls nothing. (#140)

- **A diagnostic about a name squiggles that name.** An undeclared
  identifier, an unknown FB member or input (`settle.Qx`), an unknown
  function, or a mistyped operand used to be reported at the statement's
  first token, so `IF Heatr THEN` underlined `IF` and hovering `Heatr`
  showed nothing. The squiggle now covers the name itself, and `naut check`
  prints its column (`plant.st:28:4`, not `plant.st:28:1`). Diagrams still
  land on the rung or netlist line. Comes from `naut lsp`, so it needs
  `naut` 0.15.0 or later. (#141)

- **Testing view: a failing acceptance test shows the tag value that broke, inline on the assertion.** The inline message used to read only `step 3, t=0.300s of virtual time` and sat on the step's `- given:` line; it now leads with `PumpRun = false, want true`, puts the step, its line and the virtual time on the line below, and sits on the failing tag inside `expect:` (or the `always:` term, or the `alarms:` key). Needs `naut` 0.15.0 or later, which reports the assertion's line in `naut test -json` (`failure.line`, with the step's line now in `failure.stepLine`); an older CLI still gets the value-first message, anchored on the step. (#145)

- **Component editor: dragging a port dot keeps the port's explicit exit direction.** The drag rebuilt the port from name and position only, so a `dir` set in the sidecar vanished on the first move. Found by the rig self-test's `component_move_port-dir` row. (#130)

- **Closing the Show Source text tab no longer loses the diagram's unsaved edits.** The diagram editor and the text view share one document, so VS Code asks Save / Don't Save when the text tab closes dirty — and *Don't Save* used to revert the file under a diagram that was still open. The extension now puts the diagram's edits back (status bar: "the diagram keeps its unsaved edits"); only the text view goes away. (#117)

- **`nautilus.fb.monitor` is now declared.** The CodeLens command was
  registered but missing from `contributes.commands`; it is declared and
  hidden from the command palette.

- **Live values on a Logix routine find program-scope tags.** A rung in
  `MainProgram` names its tag `Counts`, but `naut logix serve` serves it
  as `MainProgram_Counts`, so the ladder overlay showed nothing for any
  program tag. It now looks up the program's tag first and falls back to
  the controller tag, the order Logix itself uses. An indexed operand
  (`Recipe[2]`) resolves too, because Logix arrays always start at 0. A
  routine inside an Add-On Instruction shows no values: its operands are
  the parameters of whichever instance runs, and a controller tag that
  shares a name is not one of them. (Needs the matching `naut` CLI.)

## [0.13.3] - 2026-10-12

Requires naut 0.16.0 or later for the items marked so; everything else
works with naut 0.15.0.

### Added

- **The whole IEC conversion matrix.** Every `<A>_TO_<B>` between `BOOL`,
  the integers, the bit strings, `REAL`/`LREAL`, `TIME`/`LTIME` and
  `STRING` (`DINT_TO_REAL`, `WORD_TO_INT`, `STRING_TO_TIME`, …), the
  overloaded `TO_<type>(x)` and `TRUNC_<int>` — offered by completion and
  signature help. Narrowing wraps to the target width as on Codesys
  (`DINT_TO_INT(70000)` is 4464); a REAL or a STRING with no value in the
  target faults the scan. `REAL_TO_WORD` and its kin, which the standard
  does not define, are a compile error that says what to write. Needs a
  `naut` 0.16.0 or later. (#244)

- **A write into an enumerated member of a struct lands named.** Set Value
  or Force of `Recipe.Mode` (or an array element, `Recipe.Steps[2].Mode`)
  with the member's integer now stores the member — the pill shows `Run`,
  not an unnamed `10` — as a write of a whole enumerated tag already did.
  The controller also takes the member name over the API (a name that is
  no member is refused with the list). Needs `naut` 0.16.0 or later.
  (#247)

- **Manifest tags are in scope in every program without `VAR_EXTERNAL`**,
  the way a TIA tag table, a Codesys GVL or Logix controller scope is.
  Hover, completion (with the tag's unit and description), go-to-definition
  (the tag's entry in `nautilus.yaml`), Find All References and rename all
  reach a tag a program names without declaring it. A tag's type is its
  `type:`, else what its `init:` implies; `VAR_EXTERNAL` stays legal and
  must agree with a stated `type:`. A program's own local of a tag's name
  shadows it, with a warning. Function blocks still name the tags they use
  in their own `VAR_EXTERNAL`. In the diagrams: the ladder's **declare …**
  offer no longer lists a typed tag, an SFC association naming a tag is no
  longer taken for a new action, and the FBD palette and retags offer the
  manifest's tags. `naut new`'s minimal programs drop their `VAR_EXTERNAL`
  blocks. Needs `naut` 0.16.0 or later. (#177, #210)

- **A tag's `type:` takes any IEC elementary type** (`INT`, `BOOL`, `REAL`,
  `TIME`, `STRING`, …) or an `ARRAY`, as well as a UDT, and `init:` must
  agree with it. A `TIME` member of a struct tag seeds from `T#2s`, `2s` or
  milliseconds; an array member from a list. (#200, #201)

- **A Codesys-style GVL file** — a library `.st` holding only a
  `VAR_GLOBAL` block — declares its globals for every program instead of
  breaking each one with "undeclared identifier <ProgramName>". (#175)

- **Enumerated types show their member names live.** A variable or tag of
  an enumeration (`TYPE Mode : (Idle, Run, Fault); END_TYPE`) shows `Run`,
  not `1`, in the inline live values, the Live Values panel and the
  acceptance test results; completion after `Mode#` lists the members, and
  the project's constants and members join the completion list. Needs a
  `naut` 0.16.0 or later. (#238)

- **An enumerated value reads as a member, not as text.** Live values used
  to quote an enumeration's member like a `STRING` (`"Run"`), so the two
  could not be told apart. The inline pills, the Live Values panel and the
  ladder, FBD and SFC live values now show it bare (`Run`) in its own style
  (blue italic; the enum icon in the panel), with the type on hover
  (`Mode · enum`); a `STRING` keeps its quotes. **Set Live Value…** and
  **Force…** on an enumerated tag offer its members as a pick list, and
  still take a typed member, `Mode#Run` or an integer; on a `STRING` tag
  their input takes a quoted string (`'text'`, the pill's own form), which
  it used to refuse as not a number. The types come from
  the controller's `/api/meta`, so this needs `naut` 0.16.0 or later;
  against an older one values show as before. (#246)

- **`REGION … END_REGION` folds and shows in the Outline.** TIA SCL's
  regions group statements: each region is a fold range and an Outline
  entry (nested regions under theirs, under their POU), and `REGION` /
  `END_REGION` are highlighted. The Outline needs `naut` 0.16.0 or
  later. (#202)

- **FBD networks.** A `.fbd` body can be divided into numbered networks
  with titles, the way TIA Portal and CODESYS lay out an FBD block: a
  `NETWORK 'title'` line starts one, and networks execute in order. The
  diagram draws each as a numbered band with its title, its notes and its
  logic, and every statement carries a badge with its execution order. Click
  a band's header and **+ add** inserts into that network; ▲ ▼ move it, +
  adds one after it, ✕ removes its `NETWORK` line, double-click renames;
  the palette has a *network* entry. A file without `NETWORK` lines is one
  network, as before. Needs `naut` 0.16.0 or later. (#207)

- **EN/ENO on every FBD block** (IEC execution control): wire `EN` and the
  block runs only while it is TRUE — a function's result is not written, a
  function block's outputs hold — and `ENO` reports that it ran without an
  error (`DIV`/`MOD`: a zero divisor). The pins draw when bound; the small
  **EN** toggle on a block shows them as open pins to wire. ST takes the
  same `EN := …` / `ENO => …` formal arguments. Needs `naut` 0.16.0 or
  later. (#206)

- **The FBD palette's function field offers the project's own FUNCTIONs**
  by their declared names, with their inputs and return type, beside the
  standard functions; a user FUNCTION block draws its declared pin names.
  (#204)

- **Find All References from a diagram element.** Select a ladder contact,
  coil or block, an FBD variable chip, FB instance or FB pin, or an SFC
  step or action association and press **Shift+F12**, or right-click it →
  *Find All References*. The References view opens on that name: every
  program that reads or writes it, on the diagram files' own lines, plus
  its declaration in `nautilus.yaml` or a tag file. Studio 5000's
  Ctrl+E cross-reference, in all three diagram editors. (#218)

- **Tag descriptions on diagram elements.** A tag's `desc` (from
  `nautilus.yaml` or a tag file), or the trailing comment on a variable's
  VAR line (`Run : BOOL; (* motor running *)`), now shows in the element's
  tooltip in the ladder, FBD and SFC editors, and as a second line under
  each ladder contact and coil, the way Studio 5000 draws it. The new
  setting `nautilus.diagram.showDescriptions` (default on) controls the
  ladder's second line; tooltips always carry the description. Editing a
  tag file now refreshes hover and these descriptions without a restart.
  Comes from `naut lsp` (the new `nautilus/descriptions` request), so it
  needs `naut` 0.16.0 or later. (#216)

- **Ladder: edge contacts, from the palette, a key or a retag.** The
  palette has rising- and falling-edge contacts (`⊣P⊢`, `⊣N⊢`, the Logix
  ONS habit); `P` cycles a selected contact NO → P → N → NC; and
  double-clicking a contact and typing `+Tag`, `-Tag` or `/Tag` sets its
  form with the tag (a bare tag keeps it). Needs `naut` 0.16.0 or
  later. (#213)

- **Ladder: copy and paste a whole rung.** With a rung's name selected,
  Ctrl+C (or ⧉) copies the rung and Ctrl+V (or ⎘) pastes it below the
  selected rung, named on from the original (`m1` → `m2`), its block
  instances renamed the same way and its comment kept. ⧉ and ✂ are
  disabled while nothing copyable is selected. Needs `naut` 0.16.0 or
  later. (#217)

- **Ladder: a FUNCTION_BLOCK's pins from the diagram.** Inside a
  `FUNCTION_BLOCK`, the amber declare offer makes a name a pin
  (`VAR_INPUT` for one the rungs read, `VAR_OUTPUT` for one a coil writes)
  or a local, and the variables panel groups declarations by POU, declares
  pins (`in` → `out` → `in/out` → `local`) and renames a declaration on a
  double-click, together with its references and, for a pin, the calls'
  named bindings in that file. Needs `naut` 0.16.0 or later. (#214)

- **Forcing.** *Force…* holds a tag — or one member of a struct tag — at a
  value against the field and the logic until it is removed: a forced input
  beats the driver every scan, a forced output beats the logic. From the
  editor's context menu, a live pill's hover, or the lock on a Live Values
  row; *Remove Force* and *Remove All Forces* undo it. Forced values are
  marked with an amber **F** on the inline pills, in the Live Values panel
  (a *Forces* group first), and on the FBD, ladder and SFC diagrams, and a
  status-bar item reads **N forces active** until the last is removed (click
  it to list and remove). Force and Remove All ask first while
  `nautilus.confirmControllerWrites` is on. Needs `naut` 0.16.0 or later
  (the controller's force table). (#211)

- **SFC online commands.** Right-click a step in a live SFC diagram for
  *Set Active Step* (jump the chart there once, Codesys's *set step*), or a
  transition for *Fire Transition* (take it once, if its source steps are
  active); both are in the Command Palette too, picking from the running
  charts. Needs `naut` 0.16.0 or later. (#192)

- **SFC: timed qualifiers, IEC associations, step supervision** (naut).
  `L`, `D`, `SD`, `DS`, `SL` now compile with the standard's semantics
  (`D Detergent(T#3S);` was an error), the IEC textual form
  `Detergent(D, T#3S);` is read as the same association, and a step can
  carry a maximum time, `STEP Fill (MAXTIME := T#60S, ERROR := FillOverrun):`,
  setting `Fill.ERR` and a tag an alarm binds to. The `.sfc` grammar
  highlights the IEC-form qualifier, `MAXTIME`/`ERROR` and `Step.ERR`.

- **Create Project… asks for the program language.** After a Minimal or
  SDK template the command offers Structured Text, Ladder, Function Block
  Diagram or Sequential Function Chart and passes `naut new --language`, so
  a ladder programmer's first project opens as `program.ld` without a
  terminal. The Get Started walkthrough's step is the same command (#221).

- **SFC: the keyboard walks the chart.** The arrow keys move the selection
  along the flow: ↓ from a step to its first transition (highest priority)
  and on to its target, ↑ back, ← → to the neighbouring step or alternative
  branch, → from a step into its actions. Enter edits the selection in place
  (a step's name, a transition's condition, an action's body, a note), F2
  renames, Del deletes. (#76)

- **SFC: transition names on the chart.** A named transition shows its name
  above its condition; the add forms (+ step chained, + transition, + alt
  branch) take one, and F2 or a double-click on the name renames it
  (`naut sfc edit` op `renameTransition`). (#76)

- **SFC: reorder alternative branches.** Branches out of one step carry
  their priority number (file order); ◀ priority / priority ▶ in the
  palette, or Alt+← / Alt+→, move the selected one earlier or later
  (op `moveTransition`), so an abort drawn last can be given priority. (#181)

- **SFC: a new action's body from the chart.** Double-clicking an
  association whose target is not an ACTION or a declared variable yet opens
  the ST-body editor; saving it writes `ACTION <name>`. Rows for such a
  target are marked, and a double-click on the qualifier column edits the
  association line. (#182)

- **SFC vars panel: constants and initial values.** The section toggle
  cycles ext / local / const (`VAR CONSTANT`), an init field takes the value
  (`TIME` `:= T#60S`), and a declare the CLI refuses keeps the typed name.
  Constants list with a `const` badge. Needs `naut` 0.16.0 or later.
  (#180)

- **Signature help: a call's parameters while you type it.** Typing `(`
  after a function or a function block instance opens the parameter-hints
  widget with the callee's signature, and `,` moves the highlight on —
  `LIMIT(MN : ANY_NUM, IN : ANY_NUM, MX : ANY_NUM) : ANY_NUM` for a builtin
  or a conversion, `Scale(Raw : INT, Span : REAL) : REAL` for your own
  FUNCTION, and for a block (`settle(IN := …`) its inputs with their types
  and its outputs after `=>`, the highlight on the pin being bound (`PT :=`).
  Works while the line is still unfinished, in nested calls, for blocks
  declared in a project library, and on a netlist line of a `.fbd` (the
  operator blocks `ADD`, `GT`, `AND`, … included). Comes from `naut lsp`,
  so it needs `naut` 0.16.0 or later.

- **Find all references** (Shift+F12 / *Go to References* / *Find All
  References*) on any name in `.st`, `.fbd`, `.ld` and `.sfc`. A tag lists
  every program that binds it in `VAR_EXTERNAL` — diagram programs on the
  diagram file's own lines — plus where `nautilus.yaml` or a tag file names
  it (its declaration, `dt-tag`, `tag-meta`, `tag-classes`); a local lists
  only its own POU; a member (`t1.Q`) lists that instance's `Q`, including
  `t1(Q => …)`, never another timer's. Works mid-edit, while the buffer does
  not parse. Comes from `naut lsp`, so it needs `naut` 0.16.0 or later.

- **Outline view, breadcrumbs and Go to Symbol in Editor for `.st`, `.fbd`,
  `.ld` and `.sfc`.** They were empty. Each POU (PROGRAM, FUNCTION_BLOCK,
  FUNCTION) and TYPE now lists its VAR sections and their declarations as
  `name : type`, and a STRUCT lists its fields. A diagram file then lists its
  body: one entry per FBD netlist statement, named by what it assigns or
  calls (`t1 : TON(...)` is t1, `Run := latch` is Run), one per ladder RUNG
  with its name and comment, and the SFC steps (the initial step marked),
  transitions (`Fill → Hold`) and actions. A half-typed line does not empty
  the outline. Comes from `naut lsp` (`textDocument/documentSymbol`). An
  older `naut` leaves the outline empty, as before.

- **Ladder: the assignment element `{ y := expr }`.** A rung can make an
  assignment where it has power — `Run { Hours := Hours + ScanH }` — and
  pass the power on unchanged; several go in one element with `;`. The
  ladder editor draws it as a box with its text, the palette has a
  `{ := }` button, and double-clicking edits it with tag completion.
  Needs `naut` 0.16.0 or later to compile.

- **Live values on bits of a word.** A contact or coil on `Status.3` (bit
  access, new in the language) shows that bit's live state, read out of
  the word the runtime streams.

- **`nautilus.yaml`: `dialect:`, a tag's `alias:`, and `target: logix`**
  in the schema, with completion and hover. `dialect: logix` adds blocks
  with Allen-Bradley semantics (`TONR`); `alias:` is a tag's vendor-side
  binding (`Local:1:I.Data.3`); `target: logix` names the Logix controller
  a project is deployed to (experimental — the *Authoring for Logix*
  guide).

### Fixed

- **An error in a library file is reported once, on its own line** —
  in `naut check` and in the Problems panel — instead of again at 1:1 on
  every file that composes the library. (#199)

- **Identifiers are case-insensitive** (IEC 61131-3, as in TIA Portal,
  Codesys and Studio 5000). `Level`, `LEVEL` and `level` are one name — a
  variable, tag, POU, type, FB instance or pin, struct member, SFC step or
  action. A project FUNCTION is reached from FBD however it is spelled (the
  block keeps the spelling it was given, instead of being upper-cased), and
  `startedge(CLK := Start)` reaches `startEdge`. Everything shows the name as
  declared. Two declarations differing only in case in one scope are now a
  duplicate-declaration error naming both. Needs `naut` 0.16.0 or
  later. (#197)

- **The FB picker leaves an input with a declared default unbound.** It
  wrote every input as `_`, and `_` is an error, so `doseA : Dosing(...)`
  was red until even `NoFlowTime` (declared `:= T#5S`) was wired or
  deleted. An input with an initial value now arrives unbound — it keeps
  that value, like an unconnected FB input in TIA — and only inputs without
  one (and in-outs) arrive as open `_` pins. (#205)

- **The `(* @layout *)` block stays out of the logic.** It was written where
  the body ended at the first drag, so statements added later landed after
  it and it read as part of a network. It now lives right after `END_FBD`,
  and a file with one mid-body moves it there on the next layout write.
  (#208)

- **A blank `.fbd`/`.ld`/`.sfc` seeds the POU name `naut new` would**:
  `main.fbd` becomes `PROGRAM Main`, not `PROGRAM main`. (#209)

- **Find All References from another file now finds a program that defines
  a FUNCTION_BLOCK ahead of its PROGRAM.** Such a file was not recognized
  as a program at all, so its reads and writes of a tag were missing from
  the list whenever the search started anywhere else. (Found by the X44
  smoke row.)

- **Ladder: an edge contact (`+Tag`, `-Tag`) is drawn.** The diagram
  dropped it and wired the block behind it straight to the rail, as if the
  call were unconditional. It now draws as a P or N contact, and with live
  values on it lights for the scan its one-shot fires. (#212)

- **Ladder: the declare offer types a name from its use.** A counter's
  `CV => M1_Starts` was offered as `VAR_EXTERNAL : REAL` because the
  manifest seed `init: 0` types the tag REAL; the offer now takes the pin's
  type (`INT`), a comparison's other operand, or BOOL for a contact, and
  its `VAR` choice uses the same type. (#219)

- **Ladder: the variables panel lists block instances and closes on
  Escape.** The instances rungs declare by their calls (`m1:MotorStarter(…)`,
  the AOI's backing tag) are listed read-only as `m1 : MotorStarter` with
  their rung. (#220)

- **SFC: "+ action" adds at the end.** Associations landed first, so a
  step's list read upside down against the order it was typed. (#186)

- **SFC: the action field no longer drops text it cannot read.**
  `D Detergent T#3S` (qualifier, name, time in columns) is now accepted;
  anything else stays in the field with the form it expects. (#183)

- **SFC: a join whose legs differ in length draws as a convergence** under
  both legs instead of a `↩` jump under one of them. (#187)

- **SFC: a new, empty `.sfc` is one warning, not an error.** The Problems
  view and `naut check` say to initialize it (`naut` 0.16.0 or later);
  `naut check` stays clean until a task names it. (#179)

- **The FB monitor CodeLens shows the real position.** It said "1 of 2"
  whichever instance was monitored; monitoring the second one now reads
  "2 of 2" (#146).

- **Restart Language Server no longer leaves another "nautilus Structured Text" output channel.** The extension owns one channel and every language client reuses it. (#137)
- **Live Values: the Connect button is an icon** (plug) instead of 185 px of text that squeezed the view title. (#138)
- **Ladder: dragging an element no longer text-selects the rung labels it passes over**, and nothing stays highlighted after the drop. (#131)

- **Pull Program from Controller no longer writes under unsaved edits.** With the program file open and dirty, the pull went to disk beneath the editor: the pulled change was nowhere on screen, and the next Ctrl+S wrote the stale buffer back over it without a prompt. The confirmation now names the file and says its unsaved edits will be lost (Overwrite / Show Diff / Cancel), and an open program file is replaced through its editor buffer and saved, so the editor, any diagram view and the file all show the pulled program. Show Diff puts the controller's program beside the live buffer and pulls nothing. (#140)

## [0.13.2] - 2026-10-04

### Added

- **A JSON Schema for `*.scene.json`**, the 3D HMI scene documents
  `@joyautomation/nautilus-hmi-3d` renders — completion and validation in
  the editor, matching `naut check`'s scene pass. Covers kinds as data
  (`model`, `drive`, `status`, `bounds`), the `environment` block and
  textured `plane` fixtures (`docs/design/spatial-hmi.md` §3c).

### Fixed

- **A diagnostic about a name squiggles that name.** An undeclared
  identifier, an unknown FB member or input (`settle.Qx`), an unknown
  function, or a mistyped operand used to be reported at the statement's
  first token, so `IF Heatr THEN` underlined `IF` and hovering `Heatr`
  showed nothing. The squiggle now covers the name itself, and `naut check`
  prints its column (`plant.st:28:4`, not `plant.st:28:1`). Diagrams still
  land on the rung or netlist line. Comes from `naut lsp`, so it needs
  `naut` 0.15.0 or later. (#141)

- **Testing view: a failing acceptance test shows the tag value that broke, inline on the assertion.** The inline message used to read only `step 3, t=0.300s of virtual time` and sat on the step's `- given:` line; it now leads with `PumpRun = false, want true`, puts the step, its line and the virtual time on the line below, and sits on the failing tag inside `expect:` (or the `always:` term, or the `alarms:` key). Needs `naut` 0.15.0 or later, which reports the assertion's line in `naut test -json` (`failure.line`, with the step's line now in `failure.stepLine`); an older CLI still gets the value-first message, anchored on the step. (#145)


## [0.13.1] - 2026-10-04

### Added

- **Manifest schema: `late-threshold`, `cpu` and `priority` per task.**
  How late a scan may start before the runtime counts it late; pin the
  task's thread to a core; run it under SCHED_FIFO. Hover text says what
  each needs from the kernel.

### Fixed

- **Component editor: dragging a port dot keeps the port's explicit exit direction.** The drag rebuilt the port from name and position only, so a `dir` set in the sidecar vanished on the first move. Found by the rig self-test's `component_move_port-dir` row. (#130)

- **Closing the Show Source text tab no longer loses the diagram's unsaved edits.** The diagram editor and the text view share one document, so VS Code asks Save / Don't Save when the text tab closes dirty — and *Don't Save* used to revert the file under a diagram that was still open. The extension now puts the diagram's edits back (status bar: "the diagram keeps its unsaved edits"); only the text view goes away. (#117)

- **`nautilus.fb.monitor` is now declared.** The CodeLens command was
  registered but missing from `contributes.commands`; it is declared and
  hidden from the command palette.

### Added

- **Test hooks for the VS Code rig.** With `NAUTILUS_TEST_STATE=<file>` set,
  the extension writes a JSON snapshot (CLI path and version, runtime URL,
  connection and sync state, open editors, status-bar items, last
  notification and error) on activation and on every change. Status-bar
  items carry stable names (`nautilus.live`, `nautilus.sync`) and a
  `[name]` tooltip prefix; the SFC delete-step confirm has `data-testid`s.
  Inert unless the variable is set.
- **Clips of the webview gesture harness.** With `GESTURE_CLIPS=<dir>` set,
  `npm run test:gestures` records every test's run (CDP screencast, then
  ffmpeg) as `<dir>/<suite>/NN-<test>.mp4`, with `index.html`/`index.md`
  listing each clip and its PASS/FAIL. CI uploads them as the
  `gesture-clips` artifact. Unset, nothing changes.

### Changed

- **Mimic and component editors carry testability attributes.** Equipment,
  pipes (and their vertex and segment handles), labels, ports, palette
  items and the ports panel rows now render `data-id` (equipment id, pipe
  id, label index, port name) and `data-kind`, so a test finds P101 by name
  instead of by its position in the file. No visible change.

### Changed

- **The webview gesture harness runs in CI** (`vscode-iec-gestures`), and its Ladder palette test now drives the `FB…` block picker it went stale against. Chrome's `--no-sandbox` is opt-in via `GESTURE_NO_SANDBOX=1`.

### Changed

- **Testability ids in the FBD, ladder and SFC editors.** Every clickable,
  draggable or selectable element (nodes, pins, edges, rungs, contacts,
  coils, FBs, steps, transitions, action rows, comments, palette and vars
  chips) now carries `data-id` (the model's identity) and `data-kind`, and
  pins carry `data-pin`, so UI tests no longer depend on CSS or DOM order.
  No behaviour change.

### Fixed

- **Live values on a Logix routine find program-scope tags.** A rung in
  `MainProgram` names its tag `Counts`, but `naut logix serve` serves it
  as `MainProgram_Counts`, so the ladder overlay showed nothing for any
  program tag. It now looks up the program's tag first and falls back to
  the controller tag, the order Logix itself uses. An indexed operand
  (`Recipe[2]`) resolves too, because Logix arrays always start at 0. A
  routine inside an Add-On Instruction shows no values: its operands are
  the parameters of whichever instance runs, and a controller tag that
  shares a name is not one of them. (Needs the matching `naut` CLI.)

## [0.13.0] - 2026-09-25

The pre-release line after the first stable release. Same contents as
[0.10.0]; pre-release builds from `main` carry new work under
`[Unreleased]` from here on. Requires naut 0.13.0 (0.13.1 recommended:
`naut run`/`naut build` fall back to the built-in dashboard when the
project's HMI is not built yet).

## [0.10.0] - 2026-09-25

The first stable release. There is no earlier stable version to compare
against: everything below shipped first as the three pre-releases
`0.11.0`, `0.11.1` and `0.11.2` (kept in full further down this file) and is
consolidated here for readers on the stable channel. Highlights: a Getting
Started walkthrough with one-click CLI install, diagram diffs between any
two git revisions, zoom/pan/copy/paste and a shortcut legend in every
diagram editor, undo and save from the previews, the ladder and FBD
palettes placing any function block (including your own and PID), new SFC
branching and joining gestures, project libraries in `lib/`, and dozens of
fixes across the Ladder, FBD, SFC and Mimic editors. Requires naut 0.13.0.

### Added

- **The ladder and FBD palettes place any function block, not just the
  built-ins.** The ladder's *FB…* action and FBD's *+ add → function
  block* open a picker listing the standard blocks (TON, TOF, TP, CTU,
  CTD, CTUD, R_TRIG, F_TRIG, SR, RS, and FBD's PID) plus every user
  `FUNCTION_BLOCK` in scope — the file's own and the project libraries'.
  A placed block arrives pre-wired per docs/functions.md, with an
  editable, auto-numbered instance name.
- **Rename a ladder or FBD instance from its header.** Double-clicking an
  FB's header renames it everywhere — its declaration and every reference
  in the file — as one edit.
- **Declare what a retag introduced.** A ladder rung that names an
  undeclared identifier offers an amber *declare …* action, filing it
  under `VAR_EXTERNAL` (for a manifest tag) or `VAR`, and now suggests the
  project's manifest tags too.
- **An FBD output reference can name its source**, so `SpeedRef :=
  lic.CV` is one gesture instead of a bare wire target.
- **SFC gains "+ join" alongside "+ parallel branch."** It converges
  several steps into one — the transition fires once every source step is
  active — mirroring the branch gesture that widens a transition's
  target.
- **A Getting Started walkthrough**, opened automatically the first time
  the extension activates in a non-nautilus workspace (or via *nautilus:
  Get Started*), takes you from installing `naut` through scaffolding a
  project (*nautilus: Create Project…*), opening a diagram, running the
  controller with live values, and running the acceptance tests.
- **Install or update the `naut` CLI in one click.** *nautilus: Install or
  Update the naut CLI* downloads the right build for your OS, verifies it
  against the release checksums, and installs it — no Go toolchain
  needed. The extension also logs the resolved CLI's version on startup
  and warns when it's older than required.
- **Diagram diffs between any two git revisions**, reachable from each
  diagram editor's title bar (*Diff vs HEAD*, *between git revisions…*,
  *vs Controller*) as well as the command palette. The newer side can be
  the working tree, re-diffing live as you edit. Works on Ladder, FBD,
  SFC, and on `.L5X` exports.
- **Zoom, pan and fit for every diagram editor.** Ctrl/Cmd+wheel or a
  trackpad pinch zooms around the pointer, Ctrl+= / Ctrl+- / Ctrl+0 zoom
  and fit, middle-drag pans; the zoom is remembered per panel.
- **Copy, cut and paste in every diagram editor** (FBD, Ladder, SFC,
  Mimic), including multi-select, duplicate, and cross-file paste through
  the system clipboard where the webview allows it.
- **A "?" button in every diagram editor** lists its gestures and
  keyboard shortcuts.
- **A new, empty `.fbd` / `.ld` / `.sfc` file opens as an empty diagram**
  with an *Empty file* banner instead of a parse error; the first edit
  writes a starter skeleton.
- **Ladder rungs can be deleted**, including a rung whose only element is
  its coil.
- **A ladder `.L5X` export shows itself as read-only** — a toolbar pill,
  palette and editors disabled — instead of every gesture ending in a
  "read-only" toast.

### Changed

- **Project libraries can live in `lib/`** (any depth), for online edits,
  *Open block source*, and live-value instance discovery, matching `naut`
  and the language server.
- **SFC step and branch gestures got faster.** *+ step* on a selected
  step chains a transition to it in one edit, so repeated clicks build a
  chain; *+ alt branch* now also works from a selected step, not only a
  transition; action and retag fields suggest the program's declared
  tags; a new step scrolls into view and is selected.
- **Diagrams follow light, dark and high-contrast themes** instead of
  fixed dark-theme colors, and the focused diagram surface shows the
  theme's focus border in high contrast.
- **Download and rollback ask before touching a running controller**,
  with a modal naming the controller URL, program, and current hash.
  Turn it off with `nautilus.confirmControllerWrites` when iterating
  against a local simulator.
- **The missing-CLI warning leads with *Install naut***, then *Locate
  naut…* and *Install steps* (*Copy go install* moved to the out-of-date
  warning). The Marketplace README was rewritten around a three-step
  start, one section per capability, and a settings/commands reference.

### Fixed

- **Deleting a rung's last coil when the rung calls a function block**
  removes it instead of refusing — the block is what drives the rung. A
  rung of bare contacts still turns its last coil into `( _ )`.
- **A ladder block can reuse an instance its header already declares**
  instead of refusing with "already declared."
- **The "declare …" offer covers block and function arguments**, not just
  contact/coil retags.
- **Ladder FB boxes no longer cut an argument list in half.** The box
  grows to fit the whole call, ending in `, …` when it still doesn't (the
  full call is in the tooltip).
- **Ladder operand labels stop truncating at 12 characters** — they now
  size to their label up to 20, with a tooltip for anything longer.
- **A ladder rung's block comment can span more than one line** without a
  hard parse error.
- **Ladder timers and counters get a free instance name** instead of
  colliding across sessions.
- **Ladder zoom keeps the left rail in view**, and the palette row stays
  opaque over scrolled rungs.
- **Ladder: Esc cancels an in-progress drag.**

- **Deleting a wired FBD block removes its wires cleanly**, instead of
  one "no connection" warning per wire.
- **Disconnecting two extensible inputs removes the ones you selected**,
  not the renumbered survivors.
- **Dragging an FBD block with arrow keys sticks**, instead of snapping
  back on the next render.
- **Deleting several FBD notes deletes the ones you selected**, in one
  edit, instead of the wrong set once positions renumber.
- **Every open FBD pin gets its own retag chip** instead of several pins
  sharing one.
- **Select-all copy → paste writes valid FBD** — a statement referenced
  twice used to be copied twice and garbled.
- **Select-all + Del deletes the whole selection**, including chips and
  inline blocks riding along with it.
- **The FBD "+ add" form's Esc always closes an open suggestion list
  first**, then the form, on every field.
- **FBD no longer goes permanently blank after a webview reload.**

- **"+ step" always makes the new step initial when the chart has none**,
  even after the original initial step was deleted.
- **"+ transition → other… (new step)" creates the step**, instead of
  leaving a red orphan chip.
- **A third parallel branch joins its convergence** instead of leaving a
  dead end.
- **Orphan chips and side-by-side action tables no longer overlap.**
- **The SFC variables panel works** — declaring or deleting a variable no
  longer fails with "unknown op."
- **Named actions are readable** on themes whose focus-border color
  clashes with body text.
- **Initialize writes a check-clean chart**, an unreachable step is a
  warning rather than an error, and the add-step/add-transition form's
  first field is focused with Enter/Esc wired up; its Ctrl+Z restores what
  you typed instead of undoing the whole document.
- **Del works right after a double-click edit.**

- **Mimic palette tiles show the whole component.** Each thumbnail used to
  collapse to a sliver at the top of its tile (a Tank ~26 px wide in an
  84 px box): the kit's `max-width: 100%` svgs sat in a shrink-to-fit
  wrapper. Thumbnails now render at their real width and scale to fit the
  tile, centered, so a tall Tank and a wide Gauge both fill it with the
  label right under them; a custom component refits when it resizes. The
  palette column also keeps its width when its scrollbar appears (arming
  *+ Pipe* no longer nudges the canvas).
- **A port-to-port pipe draws as an L, not a staircase.** The route
  suggestion (the draw gesture and *Re-route*) took the first clear shape,
  and for a pump outlet facing up into a tank nozzle facing left that was
  the horizontal-first L — a turn straight off the pump and another at the
  tank. It now takes the clear shape with the fewest bends, counting the
  turns off and onto the ports, so the pipe continues out of the pump and
  turns once.
- **Dragging equipment no longer selects its caption.** Moving a pump
  highlighted its "P-101" caption as selected text for the rest of the
  drag; canvas text is no longer selectable (it's edited in the inspector).
- **Bound labels show their live value in the mimic editor.** A label with
  a `bind` rendered its text only, so "LT-101" sat still on an otherwise
  live canvas. It now reads like the runtime `<Mimic>`'s readout — text,
  the value to `decimals` places, the unit — whenever the tag resolves to a
  number, and its text alone otherwise.
- **The mimic palette lists custom components with no port sidecar yet**,
  not only ones already placed; a sidecar is created on first "Edit
  Component Ports…," never automatically.
- **The pipe-drawing gesture writes a pipe again** — a clipboard-cloning
  error used to silently drop it with no toast.
- **Pipes route around their own equipment** instead of cutting back
  through it, and resolve ports against the actual drawn boxes.
- **Built-in Tank, Pump and Valve ports sit on the drawings** instead of
  floating beside them.
- **Port dots show while dragging a pipe end in Select**, not only while
  placing a new one.
- **The Component Editor no longer wipes a half-typed sidecar** when its
  JSON doesn't parse; the canvas locks and dims instead.
- **A mimic or component file that fails to parse says so**, with a
  *Reopen as Text Editor* button.
- **Renaming an equipment id keeps its pipes attached.**
- **The mimic editor respects `nautilus.liveValues.enabled`** instead of
  always polling.
- **"Edit Component Ports…" reaches a component before it has a
  sidecar**, and is lower-case in the command palette like every other
  nautilus command.

- **Undo, redo and save work from the diagram previews**, not only from
  the source text editor; a diff or an `.L5X` preview stays read-only.
- **Ctrl+Z inside a diagram's text field undoes the field**, not the
  whole document.
- **Previews keep working after the source's text tab is closed.**
- **The first model and live-values frame can't be lost on open** — the
  webview tells its host when it's ready, and the host replays the latest
  state.
- **Diagram diffs stay in diff mode while you click into the same file's
  text editor**, and leave it when the preview moves to another file.
- **Ladder and SFC previews keep selection, clipboard and scroll position
  across tab switches**, matching FBD's.
- **A hung CLI can't stall a diagram** — every short CLI call times out
  (15s; 5 minutes for an acceptance-test run).
- **Empty diagrams no longer crash** — an empty ladder body, an SFC with
  no steps, or deleting the last step or block.
- **A ladder or SFC file that fails to parse on first open shows its own
  toolbar**, not FBD's.
- **`_` placeholders explain themselves**: "unfilled placeholder `_`:
  connect this pin or name its variable."
- **Compact one-line variable sections list every declared variable**,
  and deleting one removes just that declaration.
- **Online edits compose ladder and FBD libraries, not only `.st`** — a
  program using a block from a library with no `PROGRAM` of its own now
  downloads correctly.
- **Download/Pull from a library file offers the programs that use it**
  instead of refusing outright, when a small number of candidates can be
  found.
- **`naut check` on an empty `.ld` file speaks ladder**, not FBD, in its
  error.
- **Quick-open no longer traps a retyped "Open as Diagram Editor" onto
  the wrong command** once the file is already open as that diagram.
- **The whole webview no longer scrolls 8px**, clipping the toolbar.
- **The CLI is found even when VS Code doesn't see your shell's PATH** —
  a bare `nautilus.cliPath` is now looked up on PATH and the common
  Go/user install locations.
- **The eip driver manifest's `host` field documents the `host:port`
  form.**
- **Getting Started steps render without stray backticks.**
- **`nautilus.token`'s description covers Set Live Value**, not only
  online-edit download/rollback.
- **"Update naut" wording corrected.**

## [0.11.2] - 2026-09-25

The dogfood release: everything found while building the new example plants
through the editors in the container rig. The ladder and FBD palettes place
any function block (PID and your own blocks) with a named instance, SFC
"+ step" chains and "+ join" makes a simultaneous convergence, project
libraries can live in `lib/`, online edits compose exactly what the runtime
runs (ladder and FBD libraries included), and the mimic's documented pipe
gesture writes a pipe again. Plus fifteen smaller fixes from the same pass.
Requires naut 0.13.0.

### Added

- **The ladder palette inserts any function block.** The fixed TON and CTU
  buttons are one *FB…* action: it opens a picker listing the standard
  blocks (TON, TOF, TP, CTU, CTD, CTUD, R_TRIG, F_TRIG, SR, RS) and every
  user `FUNCTION_BLOCK` the file can see — its own and the project
  libraries' (root and `lib/`, any language), the same prelude `naut check`
  composes. A user block arrives with its pins placed per docs/functions.md:
  the rung's power on the first free BOOL input, `_` placeholders on its
  non-BOOL inputs and in-outs to retag, and a hint listing the outputs to
  capture with `Pin => Tag`. Click (or drag onto a rung's `+`) to place;
  TON is still two clicks and Enter. Requires a `naut` whose `ld graph`
  sends the block catalog; with an older one the picker lists the standard
  blocks and a typed type name still inserts.
- **Name and rename a ladder FB instance.** The picker's instance field is
  prefilled with the next free name (`t2`, `m1`, …) and is editable; double-
  clicking an FB's header (its instance name or type) renames the instance —
  the rung's declaration, a `VAR` declaration of it if the POU has one, and
  every reference (`t1.Q`, `GE(t1.ET, …)`) in the owning POU, as one edit.
  New `naut ld edit` op: `renameInst`.
- **Declare what a retag introduced.** When a ladder rung names an
  identifier the program doesn't declare, the palette shows an amber
  *declare …* offer: a nautilus.yaml tag goes into `VAR_EXTERNAL` with its
  manifest type, anything else into `VAR`. Retag suggestions now include the
  project's manifest tags, not only the ones the file already declares.
  (`naut ld graph` sends the manifest's tags with the model inside a project.)

- **The FBD palette places any function block — PID and user blocks.**
  *+ add → function block* opens the same picker the ladder palette uses,
  fed the same catalog: the standard blocks (TON, TOF, TP, CTU, CTD, CTUD,
  R_TRIG, F_TRIG, SR, RS and **PID**) and every user `FUNCTION_BLOCK` in
  scope — the file's own and the project libraries' (root and `lib/`, any
  language). A block goes in as `inst : TYPE(pin := _, …)` with every input
  an open `_` pin, ready for the usual "drag a tag onto the pin" gesture,
  under an instance name prefilled with the next free one (`pid1`, `s1`, …)
  and editable; the hint lists the outputs it will offer (`lic.CV`,
  `lic.SAT_HI`, …). A library block now draws with all of its pins, read
  or not. The timer and counter templates stay as shortcuts. Requires a
  `naut` whose `fbd graph` sends the catalog (`fbTypes`); with an older one
  the picker lists the standard names and a typed type still inserts.
- **An FBD output reference can name its source.** The palette's *output
  reference* (and *coil*) source field completes FB outputs as well as
  tags, so `SpeedRef := lic.CV` is one gesture; left empty, it is the bare
  chip to drop a wire on, as before.
- **Rename an FBD instance from its header.** Double-clicking anywhere on
  an FB's header (instance name or type) renames the instance — its
  declaration and every `inst.pin` read in the file, as one edit — the way
  ladder's does; the body still opens the instance inspector.
- **SFC "+ join" makes a simultaneous convergence.** With a transition
  selected, *+ join* adds another step to its `FROM` — `FROM PostRun TO
  Idle` becomes `FROM (PostRun, Alternate) TO Idle`, which fires once every
  source is active — the mirror of *+ parallel branch*, which widens `TO`.
  The picker lists the steps not already sources. Whether the joined steps
  are legs of one divergence stays a `naut check` warning, not a refusal.
  New `naut sfc edit` op: `joinSimultaneousBranch`.

### Changed

- **Project libraries can live in `lib/`.** Online edits (download, diff,
  pull, rollback), *Open block source* from a diagram, and live-value
  instance discovery now read the project's library files from `lib/` (at any
  depth) as well as the project root, matching `naut` and the language
  server. A file opened from `lib/` resolves to its project's root, so an
  online edit started there still finds the programs. Requires a `naut`
  with `lib/` support.
- **SFC "+ step" chains.** With a step selected, *+ step* adds the new step
  under it together with `TRANSITION FROM <selected> TO <new>` (the form has
  a condition field, `TRUE` by default), in one edit and one undo. With
  nothing selected it still adds a free step. The new step is selected, so
  *+ step* again chains the next one. Requires a `naut` with the chained
  `addStep` op; an older one adds the step alone.
- **SFC "+ alt branch" works from a selected step.** It adds another
  transition out of that step (an alternative divergence); a selected
  transition still branches off its source. The button title and the "?"
  legend say so.
- **SFC action fields suggest tags.** *+ action* and editing an association
  offer the declared tags for the word after the qualifier (`N Pu` →
  `N PumpRun`), the list the ladder's retag uses.
- **The SFC chart reveals what you add.** A new step scrolls into view and
  is selected. The Ladder and SFC panes leave room under the chart for the
  zoom controls, so the lowest step or rung can be scrolled clear of them.

### Fixed

- **The mimic palette lists custom components that have no port sidecar
  yet.** A project's own `{Name}.svelte` (e.g. `hmi/src/lib/ToProcess.svelte`)
  showed up in the equipment palette only once it had a
  `{Name}.component.json` sidecar or was already placed in the open
  `*.mimic.json` — a bare component authored but never placed had no way
  into the canvas, and no way to reach "Edit Component Ports…" from the
  palette either. Every `.svelte` component discovered anywhere in the
  workspace now lists, sidecar or not, with the sidecar's ports when one
  exists and an empty port list otherwise (the same fallback the runtime
  `<Mimic>` uses for an unknown component); placing one never creates a
  sidecar on its own — "Edit Component Ports…" still does that, on first
  save. The discovery skips a SvelteKit project's own `+page.svelte`/
  `+layout.svelte`/`+error.svelte` and anything under `src/routes/` —
  those are framework structure, never equipment.
- **Delete a rung's last coil when the rung calls a block.** A rung that
  ends in a function block call is valid with no coil (the block is what it
  drives), so deleting its only coil — the `( _ )` a placed block arrives
  with, or a real one — removes it instead of refusing with "a rung needs a
  coil". A rung of bare contacts still turns its last coil into `( _ )`,
  and deleting that says to add a coil or a block, or delete the rung.
- **A ladder block can use an instance the header declares.** Inserting
  `m101:MotorStarter(...)` from the FB picker when the program's `VAR`
  already declares `m101 : MotorStarter;` (the lift station's
  permissives.ld) refused with "already declared"; the call now goes in and
  reuses that declaration. A declaration of another type is still refused,
  and the message names both types.
- **"declare …" covers block and function arguments.** The amber offer
  listed only names a contact or coil retag introduced; an undeclared name
  in a block call's or function contact's arguments — `Reset :=
  ResetFaults`, a `Run => MotorRun` target — is offered too.
- **One `_` chip per open FBD pin.** A block placed with open inputs (*+ add
  → function block*, PID's thirteen) drew every `_` from one shared chip;
  each open pin now has its own chip beside it, and retagging one fills
  that pin alone (it rewrote every pin the shared chip fed). The text is unchanged.
- **`naut check` on an empty `.ld` speaks ladder.** It reported the FBD
  hop's "source must contain an FBD ... END_FBD body"; it now says
  `ld: empty file — a ladder source must contain an LD ... END_LD body`
  (or, for a file with no `LD` block, `ld: source must contain an LD ...
  END_LD body`), after the file's name. From the next naut release.
- **A ladder rung's `(* … *)` header comment can span more than one line.**
  A single-line block comment right after `RUNG <name>` always worked; one
  wrapped onto a second (or third) line hit a hard parse error instead — the
  ladder preview and its structural edits picked up the unclosed comment as
  rung element text and choked on the stray `*`. The comment's full text now
  survives into the ladder diagram (`Rung.comment` in the graph JSON) exactly
  like a same-line comment already did, and a structural edit to another
  rung no longer disturbs it.
- **Online edits compose ladder and FBD libraries.** A program that uses a
  block from a PROGRAM-less `.ld` or `.fbd` library (a ladder
  `MotorStarter` in `motor.ld`, say) can now be downloaded: the prelude
  sent to the controller carries the library's blocks, transpiled, exactly
  as `naut run` composes them. Before, only `.st` libraries joined the
  prelude, so the controller refused the program ("unknown type"), and
  diff, pull, and the sync status compared against the wrong prelude. The
  extension no longer re-implements composition: download, diff, pull,
  rollback, the sync status, and *Open block source* all ask `naut compose`
  (which also decides PROGRAM-ness lexically, so a comment that wraps onto a
  line starting with "PROGRAM" no longer turns a library into a program).
  *Open block source* now finds blocks written in `.ld`/`.fbd` libraries,
  and live-value instance discovery reads `.ld` programs. A library that
  won't transpile, or a PROGRAM under `lib/`, is reported the way
  `naut check` reports it instead of being silently dropped. The sync status
  keeps polling the controller every 3 seconds but recomposes only when a
  project file (root, `lib/`, `nautilus.yaml`) or an unsaved buffer
  changed.
- **Requires naut 0.13.0** (released alongside; it adds
  `naut compose`); an older `naut` gets the *Update naut* prompt, and online
  edits say plainly that they need it.
- **The ladder palette row is opaque.** Scrolled rungs no longer show through
  its buttons.
- **Ladder zoom by keyboard or the zoom buttons keeps the left rail in
  view.** Ctrl+= / Ctrl+- anchor at the pane's left edge instead of its
  centre, and the diagram leaves room under its last rung for the zoom
  controls, so that rung's first elements can always be scrolled clear.

- **The mimic's documented pipe gesture writes a pipe again.** *+ Pipe*,
  click a port dot, click another, Enter (or double-click) wrote nothing: the
  op carried the port anchors as live Svelte state, which `postMessage`
  cannot clone, so it threw, no toast appeared, and the dashed draft stayed
  on the canvas even after switching back to *Select*. Every mimic op is now
  copied to plain data before it is posted. If a post still fails, the draft
  is dropped and a warning says why. Leaving *+ Pipe* also drops an
  unfinished draft.
- **Re-route and port-to-port pipes go around their own equipment.** A route
  used to ignore the two pieces of equipment it connects, so a pipe leaving
  a tank's side port could run back through the tank. Now it leaves the port
  outward (in the port's `dir`, or through the face it sits on) past the
  equipment's edge, then routes around everything, its own equipment
  included. *Re-route* also resolves ports against the boxes the canvas
  draws, not a 100 × 80 guess, as does *detach* in the inspector.
- **Built-in Tank, Pump and Valve ports sit on the drawings.** The default
  ports were on the box edges, so a first pipe started in mid-air: the
  tank's `left` floated beside the vessel and `right` sat on the level
  scale, and the pump's `out` was beside the casing, not on its discharge
  nozzle. They are now measured off each drawing (tank shell, pump suction
  stub and top nozzle, valve body ends), each with its exit `dir`. A mimic
  or component sidecar with explicit `ports` is unaffected.
- **Port dots show while you drag a pipe end in *Select*.** They used to
  appear only while *+ Pipe* was armed, so there was no way to see where an
  end could land.

- **SFC "+ transition → other… (new step)" creates the step.** It wrote
  `TO <name>` without a `STEP <name>`, which left a red orphan chip. Now the
  empty step lands after the source step in the same edit. The alt-branch
  form does the same. Requires a `naut` with the `newStep` edit op; an older
  one writes the transition alone, as before.
- **SFC orphan chips and side-by-side action tables no longer overlap.** A
  dangling transition's chip sat on its step's action table and covered
  *+ action*. It now sits right of the table. Columns are spaced for the
  widest action table, which also grows to fit a long target, so a table no
  longer runs into the step beside it.
- **`nautilus: Edit Component Ports…` reaches a custom component before it
  has a sidecar.** The picker used to list built-ins and only the custom
  components already discovered via a `*.component.json`; a `.svelte`
  component just authored, with no sidecar yet, wasn't reachable. It now
  also lists every `.svelte` component found in the workspace with no
  sidecar, and creates one next to it, prefilled with empty ports, the
  first time it's picked.
- **Ladder operand labels no longer truncate at 12 characters.** An
  ISA-style tag (`P101_Permissive`) was cut to a middle ellipsis around 12
  characters regardless of how much room the rung had. Contacts and coils
  now size themselves to their label up to 20 characters (with the rung's
  spacing growing to match); a label longer than that still gets the
  ellipsis, with the full name always in the element's tooltip.
- **Download/Pull from a library file offers the programs that use it,**
  instead of refusing outright. A library (`motor.ld`, `blocks.st`, …) has
  no program of its own to route by; the CLI's `naut compose --json` names
  the project's programs, and a text search for the library's own
  `FUNCTION_BLOCK`/`FUNCTION` names finds which of them actually
  instantiate it — one match downloads directly, more than one is a quick
  pick, and only a library with no consumer at all still refuses.
- **`Nautilus: Edit Component Ports…` is lower-case in the command
  palette**, like every other nautilus command.
- **The eip driver manifest schema's `host` field describes `host:port`.**
  The description still said "IP or hostname" after PR #38 added the
  `host:port` form (for `naut logix emulate` off the standard 44818, or a
  controller on a nonstandard port); it now says so.
- **The FBD "+ add" form's Esc is the same key everywhere.** Esc used to
  throw the whole form away from a plain field (the name) but only close
  the suggestion list from a suggesting one (function, inputs) — same key,
  two meanings depending on which field had focus. Esc now always closes an
  open suggestion list first; only once none is open does it close the
  form, on every field.
- **The whole webview no longer scrolls 8px once a chart overflows,**
  cutting the diagram toolbar's top edge off-screen. The browser's default
  `<body>` margin, left un-reset in the FBD/Ladder/SFC webview (unlike the
  mimic editor's), made the page a few pixels taller than the viewport;
  only the pane that wants to scroll does now.
- **Quick-open reopening a file as its diagram no longer traps a retyped
  command onto the wrong one.** `nautilus: Open as Diagram Editor` used to
  drop out of the command palette once a file was already open as that
  diagram, so retyping it let the palette's fuzzy match land on `Open …
  Diagram Preview` instead (which splits the editor area — a surprise).
  The command now stays in the palette and is a no-op with a status message
  when the active tab is already that exact diagram.
- **The SFC "+ step"/"+ parallel branch" name field's Ctrl+Z restores what
  was typed before the last edit**, instead of leaving whatever's currently
  there in place. The field was a controlled input rewriting its own
  `value` on every keystroke, which resets a browser's native undo/redo for
  that element; it's now seeded once at mount and left alone.

## [0.11.1] - 2026-09-25

The stable-readiness release: everything the first stable release (0.10.0)
will contain, published as a pre-release first. It adds one-click CLI install,
a Get Started walkthrough, zoom, copy/paste and a shortcut legend in every
diagram editor, and undo and save from the previews. It also fixes the audit's
blockers: empty files, deleting the wrong comments, rungs that couldn't be deleted,
L5X read-only, and component-editor data loss. Requires naut 0.12.0.

### Added

- **Walkthrough visuals.** The *Create a project*, *Open a diagram* and
  *Test it* steps now show what they do — the Create Project flow as a
  short GIF, the Demo's FBD with live values, and the Testing view with the
  suite passing — and *Run it*'s live-values image is re-shot at a legible
  size. New screenshots in `images/` for the README as well.
- **Getting Started walkthrough.** *nautilus: Get Started* (also opened
  automatically the first time the extension activates, if the workspace
  isn't already a nautilus project) walks through installing `naut`,
  scaffolding a project, opening a diagram, running the controller with
  live values, and running the acceptance tests — zero to a running
  controller in about five minutes, no Go toolchain.
- **`nautilus: Create Project…`** scaffolds a project without a terminal:
  picks a folder, a name, and a template, then runs `naut new --no-input`
  and offers to open the result. A thin wrapper around the CLI's own
  non-interactive path — no scaffolding logic lives in the extension.
- **Title-bar buttons for the diagram editors.** A `.fbd` / `.ld` / `.sfc` /
  `.L5X` text editor now has *Open as Diagram Editor* next to the preview
  button, which reopens the tab as the FBD / Ladder / SFC diagram editor
  (unsaved changes carry over). The diagram editors have *Diff vs HEAD* and
  *Show Source* (the text, beside), with *between git revisions…* and *vs
  Controller* under "…". The diffs used to be Command Palette only. Text is
  still the default editor for these files.
- **Zoom, pan and fit for Ladder and SFC.** Ctrl/Cmd+wheel or a trackpad
  pinch zooms around the pointer; Ctrl+= / Ctrl+- zoom and Ctrl+0 fits
  while the diagram has focus; middle-drag pans. The +/−/fit buttons sit
  bottom-left, where FBD's are (FBD gets the same keys). The zoom is kept
  per panel — it survives a tab switch or reload and is never written to
  the file. A chart that doesn't fit is fitted on first open (down to 50%;
  the fit button goes further); a ladder fits its widest rung to the pane
  width. Dragging, drop targets, the connect rubber band and in-place
  editors all track the zoom.
- **Install the CLI in one click.** *nautilus: Install or Update the naut
  CLI* downloads the latest `naut` release for your OS and CPU from GitHub,
  verifies it against the release's `checksums.txt`, installs it into the
  extension's own storage, and restarts the language server on it. No Go
  toolchain needed; run it again to update. It goes through VS Code's proxy
  support (`http.proxy`, `HTTPS_PROXY`). The resolver looks there after PATH,
  so a `naut` you built or installed yourself still wins; an explicit
  `nautilus.cliPath` wins over both.
- **CLI version check.** On startup the extension logs which `naut` it
  resolved and its version to the **nautilus** output channel, and warns
  when it's older than the extension needs (0.12.0), with *Update naut* and
  *Don't show again for this version*. Local development builds are assumed
  current. *nautilus: Show CLI Info* shows the same on demand.

- **A new, empty `.fbd` / `.ld` / `.sfc` opens as an empty diagram.** A
  0-byte file used to be a parse error with nothing to click. It now opens
  with the palette and an *Empty file* banner; the first edit (or the
  banner's *initialize*) writes a `PROGRAM <file name>` skeleton plus that
  edit, in one step. (Needs the matching `naut` CLI.)
- **Ladder: rungs can be deleted.** Click a rung's name to select the rung;
  Del or the palette's ✕ deletes it. Deleting a rung's only coil used to
  answer "delete the rung itself" with no way to do that from the diagram.
- **Ladder: an `.L5X` export says it is read-only.** The toolbar shows a
  *read-only · Logix export* pill and the palette, insert points and
  double-click editors are gone, instead of every gesture ending in a
  "read-only" toast.

- **Copy, cut and paste in every diagram editor.**
  - *FBD*: Ctrl+X joins Ctrl+C/V. A cut's paste brings back the blocks with
    their names and wiring, and a paste works in another `.fbd` too.
    Ctrl+A selects everything.
  - *SFC*: Ctrl/Shift-click selects several steps, Ctrl+A selects all.
    Ctrl+C/X/V (and ✂ ⧉ ⎘ buttons) copy steps with their actions and the
    transitions between them; a paste lands to the right of the chart under
    the first free names (Fill → Fill2). Deleting several steps is one edit.
  - *Mimic*: Ctrl-click selects several instances, Ctrl+A selects all.
    Ctrl+C/X/V and Ctrl+D (duplicate) copy equipment with its props,
    bindings and port overrides, plus the pipes running between copied
    instances, re-anchored to the copies. Arrows and Del act on the whole
    selection.
  - The clipboard is the system clipboard where the webview allows it, so a
    copy pastes into another panel of the same kind (Ladder too). Clipboard
    keys inside a text field are left to the field. (FBD cut/cross-file
    paste and the SFC ops need the matching `naut` CLI.)
- **A "?" button in every diagram editor** (FBD, Ladder, SFC, Mimic,
  Component) lists its gestures and keys. The toolbar hint is generated from
  the same list and shows its full text as a tooltip when the pane cuts it
  off.

### Changed

- **README rewritten for the stable release.** The Marketplace page now
  leads with a three-step start, then one short section per capability
  (diagrams, visual diff, live values and online edit, mimic editor,
  testing, L5X, language features), a settings and commands reference,
  troubleshooting, and the release channels. Contributor material moved to
  `CONTRIBUTING.md`.
- **Requires naut 0.12.0**; older CLIs get the *Update naut* prompt.
  Blank-file init, batched delete, select-all paste, SFC var/step ops, and
  the duplicate-instance check all need it.
- **Diagrams follow light, dark and high-contrast themes.** Ladder diff
  colours (added cyan, changed amber) come from theme tokens with light
  variants instead of fixed dark-theme hex; FBD's MiniMap and zoom controls
  take the editor's panel colours (xyflow's colour mode now follows the
  VS Code theme, live), so they are no longer washed out on dark themes; a
  ladder function-block heading uses the link colour token. In high
  contrast, the focused diagram surface shows the theme's focus border.
- **The missing-CLI warning leads with *Install naut*.** It now offers
  *Install naut*, *Locate naut…*, and *Install steps*; *Copy go install*
  moved to the out-of-date warning, for a `naut` that came from `go
  install`. A Flatpak VS Code is offered the install too, which puts a copy
  inside the sandbox.

### Fixed

- **Preview undo-then-save no longer races.** Pressing Ctrl+Z then Ctrl+S
  quickly in an FBD/Ladder/SFC preview (with the source text tab closed)
  could save before the undo landed: `executeCommand("undo")` resolves once
  the command is dispatched, not once this extension's copy of the document
  has synced with the edit, and the save queued right behind it read the
  pre-undo text — then the edit applied moments later and left the document
  dirty again. Undo/redo now wait for that sync before the next queued key
  can run.
- **FBD diagram no longer goes permanently blank when restored.** After
  *Developer: Reload Webviews* (FBD editor and FBD preview) or *Reload
  Window* (FBD editor), re-showing the saved diagram touched state declared
  further down the webview's script; the ReferenceError aborted the mount
  before it told the host it was ready, so nothing was ever re-sent. Ladder,
  SFC and the mimic editors were unaffected; all of them now have a
  restore-from-saved-state regression test.
- **Previews keep working after the source's text tab is closed.** Undo,
  redo, save and every edit in the FBD / Ladder / SFC preview looked up the
  source among the documents VS Code had open — which drops a file once its
  last editor closes — so they silently did nothing. The preview now
  re-opens the document (without showing it) when it needs it.
- **Ladder FB boxes cut their arguments at an argument boundary.** A TON's
  `PT := T#5S, ET => HiSecs` drew as `PT := T#5S…T => HiSecs` — a
  middle cut that spliced half of `ET` onto the first argument. The box now
  fits the whole argument list, and a list too long for it ends in `, …`
  (the full call is in the tooltip).
- **SFC: "+ step" makes the step initial when the chart has none.** It
  checked for an EMPTY chart, so a chart whose initial step had been
  deleted got another non-initial step and still didn't check. Now the new
  step takes INITIAL_STEP whenever no step has it.
- **"Update naut" wording.** The follow-up now reads "… was found on PATH
  or in a well-known directory" instead of "… is found on PATH or a
  well-known directory".
- **Ladder diff: the "was …" label no longer collides with a comment note.**
  A changed rung's italic "was …" label, drawn under the changed element,
  could overrun the rung's own box — most visibly under a changed function
  block — and land on top of a free-standing comment note (or the next
  rung) that followed. The rung now reserves room for the label so the
  note or next rung moves down instead.
- **Getting Started walkthrough steps render without stray backticks.**
  VS Code doesn't render Markdown inline code in a walkthrough step's plain
  description, so `naut new`, `program.fbd` and the like showed their
  literal backticks. The step descriptions are now plain text/quotes; the
  step titles and linked commands are unaffected.
- **`nautilus.token`'s description now covers Set Live Value.** It said the
  token was only needed for online-edit download/rollback, but *Set Live
  Value* also sends it as a bearer token — the description now says so.
- **Undo, redo and save work from the diagram previews.** In the FBD /
  Ladder / SFC preview panels, Ctrl/Cmd+Z, Ctrl/Cmd+Shift+Z / Ctrl+Y and
  Ctrl/Cmd+S did nothing, because the preview isn't an editor over the
  file. They now undo, redo and save the source text and the diagram
  re-renders from it. In a diff they don't undo (the diff is a read-only
  review), and an L5X diagram, which is read-only, doesn't either.
- **Ctrl+Z in a diagram's text field undoes the field.** In the diagram
  editors, Ctrl+Z in a text field that doesn't handle its own keys (the SFC
  add-step / add-transition form, the retarget fields) undid the whole
  document; every text field in a diagram now undoes its own typing.
- **SFC: the variables panel works.** Declaring or deleting a variable from
  the SFC diagram's vars panel failed with "unknown op"; `naut sfc edit` now
  has `declareVar` / `deleteVar` (same payloads as Ladder's). (Needs the
  matching `naut` CLI.)
- **Compact variable headers list every variable.** A one-line section
  (`VAR A : BOOL; B : BOOL; END_VAR`) or several declarations on one line
  showed only the first in the FBD and SFC vars panels. Deleting one of them
  (FBD, Ladder, SFC) now removes just that declaration; Ladder used to refuse.
- **Diagrams: the first model and live values can't be lost on open.** The
  FBD / Ladder / SFC hosts posted the model — and the live-values stream's
  first frame — right after setting the webview's HTML, before its script
  was listening, so the diagram could open empty or the live pill never
  appear. The webview now says *ready* when it mounts; until then the host
  holds its messages, then replays the latest model/diff, error,
  diagnostics, controller-sync state and live frame. A reloaded webview
  says ready again and gets the current state the same way (the mimic
  editor's handshake, now for every diagram).
- **A hung CLI can't stall a diagram.** Every short CLI call (diagram graph
  and edit, version) now times out after 15 seconds, and an acceptance-test
  run after 5 minutes; the ladder and SFC edit queues previously waited
  forever.
- **The Component Editor no longer wipes a half-typed sidecar.** Dragging
  a port while the side-by-side `*.component.json` didn't parse replaced
  the whole file with just `{ports}`. The edit is now refused with a
  warning, and while the JSON is broken the canvas is dimmed and locked.
  The mimic editor's shared-ports edits (the `p` ports mode) read the
  sidecar's open buffer, unsaved edits included, instead of the disk
  copy, and refuse an unparseable sidecar in the same way.
- **A mimic that doesn't parse says so, with a way out.** Opening an
  invalid `*.mimic.json` (or `*.component.json`) used to show the error
  above a "waiting for document…" that never went away. It now shows the
  error with a **Reopen as Text Editor** button. A parse error mid-edit
  dims and locks the last good canvas, so a stray drag can't queue up a
  toast for every refused op.
- **Renaming a mimic equipment id keeps its pipes attached.** Pipes
  anchored to the old id (`from.equip` / `to.equip`) move to the new id
  in the same edit.
- **Diagram diffs stay put when you click into the file.** The FBD
  preview left diff mode as soon as you focused the same file's text
  editor. The Ladder and SFC previews kept the old base when you switched
  files, so file B was overlaid on file A's HEAD. All three now keep the
  diff (HEAD, controller or between revisions) while the preview shows
  the same file, and leave diff mode when it moves to another.
- **Ladder and SFC previews keep their state across tab switches.**
  Selection, clipboard and scroll position survive, as they already did
  in the FBD preview.
- **The mimic editor respects `nautilus.liveValues.enabled`.** It polled
  `/api/state` every 2 s regardless of the setting. Now it polls only while
  live values are on, and its live pill toggles them, like the pill on the
  FBD, Ladder and SFC diagrams: ● live / ◌ offline / ○ live off.
- **FBD: deleting several notes deletes the ones you selected.** Selecting
  notes A and B of A/B/C and pressing Del removed A and C: each note was
  deleted by position, one after another, so the second delete landed on
  the renumbered list. The selection is now deleted in one edit, and pinned
  positions of the notes after it stay with their notes.
- **FBD: deleting a wired block no longer raises a "no connection into …"
  warning per wire.** The wires go with the block.
- **FBD: disconnecting two inputs of one block removes those two.**
  Extensible inputs renumber when one is removed (`IN2` becomes `IN1`); the
  disconnects now run from the highest pin down.
- **FBD: moving blocks with the arrow keys sticks.** The move is saved to
  the layout once the key presses stop, like a mouse drag; before, the
  next re-render snapped the blocks back.
- **Empty diagrams no longer crash.** An empty `LD` body, an `SFC` with no
  steps, or deleting the last step or block left the view blank or broken
  (no palette, no *+ rung*; *+ step* threw). The CLI now always sends
  empty lists, and the view copes with an older CLI that doesn't.
- **A ladder or SFC file that fails to parse on first open shows its own
  toolbar**, not the FBD editor's *+ add* and hints.
- **Ladder: palette timers and counters get a free name.** *TON* and *CTU*
  numbered from `t1`/`c1` every session, so a second session wrote a
  duplicate `t1:TON` that doesn't compile. They now take the first name no
  rung or variable uses, and `naut ld edit` refuses a duplicate instance.
- **Ladder: Esc cancels a drag** in progress.
- **SFC: the add form takes the keyboard.** Its first field is focused,
  Enter adds, Esc closes. A chart's first step is added as the
  `INITIAL_STEP`.
- **SFC: Del works right after a double-click edit.** Closing the in-place
  editor now returns focus to the chart (the same fix applies to the
  ladder view).
- **FBD: select-all copy → paste writes valid FBD.** Pasting a selection
  that reached one statement twice — a coil plus its inline block, which
  select-all and a rubber-band always do — cut each outside reference twice
  and garbled the copy (`MUL(Ki, e, ScanDtS)` became `MUL(_, _0.0)`, which
  `naut check` rejects). Each statement is now copied once. Needs the
  matching `naut` CLI.
- **FBD: select-all + Del deletes.** A selection holding input/constant
  chips or inline blocks alongside the statements was refused whole
  ("is not deletable"); those now ride along with the statements they
  belong to. Needs the matching `naut` CLI.
- **SFC: *Initialize* writes a chart `naut check` accepts.** The seeded
  chart now has an `INITIAL_STEP Start`, like the FBD and Ladder skeletons
  are check-clean; *+ step* on it adds an ordinary step. *+ step* or a paste
  on a blank file makes that (entry) step the initial one, and pasting
  after a select-all cut restores an initial step instead of leaving the
  chart without one. Needs the matching `naut` CLI.
- **SFC: an unreachable step is a warning, not an error.** A step just
  added or pasted is unreachable until its first transition lands; it no
  longer fails `naut check` (it never activates, and the chart compiles and
  runs as wired). Needs the matching `naut` CLI.
- **`_` placeholders say what they are.** An open FBD pin or a fresh ladder
  rung's `( _ )` reported `undeclared identifier "_"`; it now reads
  "unfilled placeholder `_`: connect this pin or name its variable". Still
  an error — the rung writes nowhere until named. Needs the matching `naut`
  CLI.

## [0.11.0] - 2026-09-24

### Added

- **Diagram diffs between any two git revisions.** `nautilus: Diff Ladder
  Diagram (between git revisions…)`, and the same for FBD and SFC, list
  every commit that touched the file (newest first, following renames),
  ask for an older and a newer side, and overlay the two as rungs, blocks
  and wires, or chart, with the same added / removed / changed marking
  the HEAD and controller diffs use. The newer side may be the working
  tree, in which case the overlay keeps re-diffing as you edit; with two
  commits chosen both sides are frozen. `src/gitHistory.ts` (log + show,
  parser unit-tested), `src/revisionPick.ts` (the two quick picks).
- **The ladder revision diff works on `.L5X` too.** `Diff Ladder Diagram
  (between git revisions…)` is offered on a Logix export and graphs each
  side through `naut logix graph`, so a rung changed between two commits
  reads as a changed rung rather than as a wall of XML.

### Changed

- **Two release channels.** This build is the start of the `0.11.x`
  pre-release line. Every version before it (`0.9.x`) was also a
  pre-release; there has not been a stable release yet.
  - **Pre-release** (odd minor, `0.11.x`): built from `main` and published
    on every version bump, as today. Choose *Switch to Pre-Release Version*
    on the extension page to get these.
  - **Stable** (even minor, starting with `0.10.0`): a pre-release that has
    run for a few days without a follow-up fix is promoted as-is and
    published from a `vscode-v<version>` git tag. Its CHANGELOG entry
    summarizes the pre-releases it contains.

  The version jumps from `0.9.31` to `0.11.0` so the pre-release line sits
  above the first stable release.

- **Download and rollback ask before they touch a running controller.**
  *Download Program to Controller* and *Rollback Controller Program* now
  show a modal confirmation naming the controller URL, the program
  file/POU, and (for download) the controller's current program hash,
  before pushing an online edit or undoing one -- an explicit "are you
  sure" before an online change to what may be a live process. The
  post-conflict *Force download* prompt is unchanged (it was already a
  confirmation) but is now just as explicit about the target. Turn this
  off with the new `nautilus.confirmControllerWrites` setting (default
  on) if you're iterating against a local simulator.

### Fixed

- **The CLI is found when VS Code doesn't see your shell's PATH.** VS Code
  started from a desktop launcher or dock never reads `~/.bashrc` or
  `~/.zshrc`, so a `go install`ed `naut` that answers in a terminal was
  invisible to the extension: no diagnostics, and every diagram said the CLI
  was missing. A bare `nautilus.cliPath` is now looked up on PATH and then in
  `$GOBIN`, `$GOPATH/bin`, `~/go/bin`, `~/.local/bin`, `/usr/local/bin`,
  `/opt/homebrew/bin`, and `%LOCALAPPDATA%\nautilus` on Windows. Changing
  the setting restarts the language server.
- **A missing CLI says what to do.** The warning offers *Locate naut…*
  (pick the binary; saved to your user settings), *Install steps*, and
  *Copy go install*, and the **nautilus** output channel lists every
  directory searched. A Flatpak VS Code, whose sandbox can't run host
  programs at all, is recognised and told so instead. The ladder and SFC
  editors now report a missing CLI like the FBD editor does.

## [0.9.31] - 2026-09-23

### Changed

- **The CLI is now `naut`.** `nautilus.cliPath` defaults to `naut`, and so do
  the in-code fallbacks every preview and the language server use. Without
  this the extension would have shelled out to `nautilus`, which on a Linux
  desktop is GNOME's file manager -- the language server would not start and
  a diagram preview would try to open a window.

  The setting is still `nautilus.cliPath` and the extension is still the
  nautilus extension; only the command changed. If you pinned the setting to
  an absolute path, nothing changes for you.

## [0.9.30] - 2026-09-23

### Fixed

- **SFC: a third parallel branch joins the convergence.** *+ parallel
  branch* on a transition that already splits into `(Heat, Mix)` widened
  the split but not the matching join, leaving the new step a dead end
  (`naut sfc check` warned). The join now waits for it too, and the
  edit is minimal: the new step lands beside its siblings, and only the
  step-sets change, so the transition's comment and alignment survive.
  (Needs the matching `naut` CLI.)
- **SFC: alternative exits from one step no longer draw on top of each
  other.** `Fill -> Aborted` and `Fill -> (Heat, Mix)` put their bars at the
  same height, with one condition label over the other's bar. They are now
  staggered in priority order, the higher-priority branch on top.
- **SFC: named actions are readable.** Action-block references (`HeatCtrl`,
  `CountBatch`) used the theme's focus-border colour as text colour, which
  some themes (Night Owl) set to near the background. They use the link
  colour now.
- **SFC: the loop-back glyph clears a step's action rows** instead of
  overlapping *+ action* on a step with three or more actions.
- **SFC visual diff: a change inside an ACTION body shows.** The action
  had no box of its own, so `T#3S -> T#5S` inside `Stir` marked nothing; the
  rows that run it are now marked changed.

## [0.9.29] - 2026-09-23

### Fixed

- **The ladder commands now appear for `.L5X` files.** `Open Ladder Diagram
  Preview` and `Diff Ladder Diagram (vs git HEAD)` were gated to
  `resourceLangId == iec-ld`, so on a Logix export neither showed in the
  command palette: the diagram was reachable only through *Reopen Editor
  With...*, and the revision diff was not reachable at all. Both now accept
  `logix-l5x` as well.

  `Diff Ladder Diagram (vs Controller)` stays gated -- for a Logix project
  the controller comparison is `naut logix drift`.

## [0.9.28] - 2026-09-23

### Added

- **Rockwell `.L5X` exports open as ladder.** Point the ladder view at a
  Logix export and it renders, with no Rockwell software, no licence and no
  Windows -- the file is parsed, not executed. `Reopen Editor With...` ->
  nautilus Ladder Diagram, or the `nautilus: Open Ladder Diagram Preview`
  command.
- **The ladder diff against git HEAD works on `.L5X` too**, so a changed
  rung reads as a changed rung rather than as a wall of XML. (Its command
  was hidden from the palette on a `.L5X` until 0.9.29.)

### Fixed

- Editing is refused on a `.L5X` rather than silently doing nothing: the
  export is generated, and the controller is the source of truth.

### Note

The 0.9.27 published to the Marketplace does **not** contain any of the
above. It was added to the repository without a version bump, so
publish.yml never shipped it -- see the release note in that commit.

## [0.9.27] - 2026-09-13

### Added

- **Manifest schema** learns `drivers:` — a list of field drivers on one
  scan, each entry the same shape as `driver:` plus an optional `name`
  (default: the type, deduped as `eip-2`). `driver:` stays for the single
  case; setting both is an error the loader reports.

## [0.9.26] - 2026-09-13

### Added

- **Manifest schema** learns the `modbus` driver type: `driver: {type:
  modbus}` completes and validates, with `manifest:` required (the
  imported `modbus_manifest.yaml` of sources and register bindings,
  generated by `naut modbus import`) and `scan-rate:`,
  `scan-classes:` and `tag-classes:` now documented for `modbus` as well
  as `eip`.

## [0.9.20] - 2026-08-21

### Changed

- **Controller diffs are editable on the workspace side** wherever that
  side is one real file, like any working-tree diff. The program diff now
  shows the controller's program body against the actual program file when
  the libraries match (falling back to the read-only composed view when
  they don't), and the library diff targets the actual `.st` file when the
  project has exactly one library (several libraries compose into one
  prelude, which stays read-only).

## [0.9.19] - 2026-08-21

### Fixed

- **Diffing from a library file no longer shows an empty workspace side.**
  In a multi-program project, "Diff Program Against Controller" from a
  library (e.g. `blocks.st`) used to error ("multiple program files") and
  then diff the controller against an empty document — as if the workspace
  program didn't exist. Libraries join every task's composition identically,
  so the command now diffs the shared library text against every task on
  the controller, no task choice needed. If tasks disagree about the
  libraries (a field online-edit rewrote one task's copy), that divergence
  is surfaced as a warning plus one diff per distinct copy.
- **The status bar no longer claims "program differs" just because the
  project has several program files.** With a library file active it now
  checks every task's composition (and that every workspace program has a
  task running it) before deciding sync/edit/differs.
- `.sfc` files now participate in composition (program detection, download,
  pull) like the other three languages — previously the fourth language was
  missing from the project scan.
- Rollback from a library file in a multi-program project now errors
  instead of silently rolling back the main task.

## [0.9.18] - 2026-08-17

### Added

- **Manifest schema** learns the new sections: `retain:` (retained
  operator state), `redundancy:` (Lease leader election), and
  `server.historian` (history proxy target) — completion and validation
  for the redundancy/historian features shipping in nautilus 0.6.

## [0.9.17] - 2026-08-16

### Added

- **Acceptance tests in the Test Explorer.** `*_test.yaml` suites appear in
  VS Code's Test Explorer and run through `naut test` — per-test results,
  failure messages on the failing step, and a gutter run button
  (`src/acceptanceTests.ts`).
- **JSON schemas** for `nautilus.yaml`, tag files, and `*_test.yaml` —
  completion and validation in any YAML editor that honors schema
  associations.
- **ST inside test expectations is highlighted** via an injection grammar,
  and the extension now wins the `.st` file association.
- Manifest-aware language features (hover shows a tag's unit and
  description, tag completion in expectations, unknown-tag squiggles in key
  position) ship with the `naut` CLI ≥ 0.5.0 — update it to light
  them up.

## [0.9.16] - 2026-07-27

### Changed

- Marketplace publisher is now **joyauto** (extension ID `joyauto.vscode-iec`).
  The previous `joyautomation` publisher record was defective on the
  Marketplace side; installs from the old ID were never possible.

## [0.9.15] - 2026-07-25

### Fixed
- **Shift-clicking a pipe vertex to multi-select could make an already
  highlighted node's dot visually disappear, with no data change.** Root
  cause confirmed in the gesture harness with `getComputedStyle`/
  `getBoundingClientRect` assertions (not just class-presence checks): a
  shift-click landing on a pipe's TERMINAL/anchor handle instead of an
  interior vertex — an easy miss, since the terminal handle is a larger
  target sitting right next to the interior ones being multi-selected — fell
  through `vtxDown`'s terminal branch, which (unlike every other selection
  handler 0.9.14 fixed) never got the "Shift-miss is a no-op" guard. It
  unconditionally overwrote the whole node multi-selection with a plain
  end-of-pipe selection, and since a terminal handle's own dot had no
  selected-state visual at all, every previously highlighted node's `.sel`
  style vanished in the same frame — no CSS bug, no data mutation, just a
  clobbered selection with nothing left to show it (`EditorCanvas.svelte`).
- **A pipe's terminal/anchor handle, once legitimately selected, never
  showed any visual of its own.** `kind:'end'` selections (arrow-key nudge,
  the always-live anchor click target) rendered identically whether selected
  or not — found while sweeping every other selected-state visual moved
  across 0.9.12–0.9.14's handle-layer refactors. Added the same `.sel`
  treatment interior vertices already have, for both a plain terminal point
  and the anchor ring + center dot.
- **Ports-edit dots never visibly reacted to being selected** (panel row ↔
  canvas dot, 0.9.13). Every dot's BASE style already used the selection
  colors, so the `sel` class toggle — correctly wired — painted no
  difference; the standalone `*.component.json` ports editor had the right
  pattern (a further, more opaque style on `.sel`) and this extension's own
  canvas editor didn't. Fixed to match.

### Added
- **Visual (not just class-presence) regression coverage for the mimic
  editor's selected-state handles.** The gesture harness's `Editor` gained
  `visualState(selector)` — computed style + rendered bounding box for every
  matching element — plus shared assertions (`assertVisuallyDistinctSelection`
  / `isVisiblyRendered`) that a `.sel` class must actually paint something
  visible and different from the unselected baseline, not just be present in
  the DOM. Covers pipe vertices, terminal/anchor handles, and ports-edit
  dots.

## [0.9.14] - 2026-07-25

### Fixed
- **Shift-clicking pipe vertices to multi-select, then Delete, could silently
  do nothing.** Reproduced in the gesture harness: `ed.selection` is only
  Shift-aware in the vtx handle's own pointerdown handler — every OTHER
  selection-setting pointerdown (a shift-click that misses a vertex handle —
  small targets — and lands on empty canvas, the pipe's own stroke, a
  midpoint square, an equipment box, or a label) unconditionally overwrote
  or nulled the selection, discarding an entire in-progress node
  multi-selection with no visual feedback. By the time Delete was pressed
  there was nothing left selected. Fixed: Shift is now a no-op everywhere
  except the vertex toggle it's meant for (`EditorCanvas.svelte`). Also
  hardened the vertex handle's double-click-to-delete gesture to ignore a
  held Shift, so a fast same-vertex re-click can't slip a point deletion in
  behind the multi-select's back.
- **A pipe node multi-selection had no mouse-only way to delete it.** The
  properties panel now shows a "Delete N points" button for a `nodes`
  selection instead of only documenting the Delete/Backspace shortcut.
- **A ports-edit dot sitting on its equipment's own edge could lose a
  dead-center click to the box underneath it.** Same z-order class as
  0.9.11's pipe-anchor fix: the dots moved into their own layer, painted
  after the equipment boxes, so they win hit-testing outright rather than
  needing a proximity workaround.

## [0.9.13] - 2026-07-25

### Added
- **Arrow-key nudge for the ports editor.** With ports-edit mode active and a
  port selected (a panel row or a canvas dot), arrow keys now nudge that
  port instead of hitting the generic equipment-nudge branch and dragging
  the whole instance — the surprise this fixes. Step: 1 canvas pixel
  converted to the equipment box's fraction space per press, Shift = one
  grid step, mirroring the equipment/pipe-end nudge conventions exactly
  (`nudgePort`, `webview-ui/src/mimic/portsGestures.ts`). Arrow keys are
  swallowed (not forwarded to the equipment) while ports-edit is active and
  no port is selected. The ports-mode hint bar now mentions the shortcut.

## [0.9.12] - 2026-07-25

### Fixed
- **Enter completed a pipe but dropped its connection to the port under the
  cursor.** The draw-completion rule only treated the live rubber-band
  segment as an implicit final click when the already-clicked draft *didn't*
  meet the point floor — so for any pipe with a corner (click a port, click a
  bend, then Enter while resting on the destination port) the hovered port
  was silently discarded and the pipe landed short of it, while a plain
  floating pipe finished fine. The rubber-band end is now committed onto a
  hovered destination port even when the clicked draft already meets the
  floor; pure cursor drift over empty canvas is still ignored
  (`resolveDraftFinish`, `webview-ui/src/mimic/pipeDraft.ts`).
- **The live pipe-drag preview didn't show what releasing would create.**
  While dragging a pipe's terminal onto a port, the preview drew a plain line
  to the cursor (keeping the dragged end's stale point and omitting the port
  stub / orthogonal corner), then snapped to a different, stubbed route on
  release. The draw-mode rubber band had the same split — it showed the
  segment to a hovered port that finishing then dropped. Both are gone: the
  drag preview now feeds the SAME `{points, from, to}` the drop commits
  through the SAME `routedPoints()` pipeline the finished pipe renders with
  (port-snap tracked live on the drag), and the draw preview renders the
  shared `draftSpec` the finish commits — one geometry path, no parallel
  preview math (`EditorCanvas.svelte`).

### Added
- **Browser gesture harness** (`webview-ui/gesture-harness/`,
  `npm run test:gestures`) — drives the production mimic bundle in headless
  Chrome with real pointer/keyboard input to catch focus, hit-testing and
  preview-vs-commit bugs the pure-logic tests can't see. Not part of CI (needs
  a browser). The two fixes above ship with regression cases in it.

## [0.9.11] - 2026-07-25

### Fixed
- **Enter wouldn't complete a pipe draw whose end was a port anchor.**
  The draw-mode completion guard was a raw `draft.length >= 2` — the
  number of EXPLICIT clicks placed — which happens to total 2 in every
  case except one: a port already shows its anchor preview before it's
  clicked, so "click port A, then Enter while resting on port B" (no
  second click) is the natural gesture for a zero-interior,
  both-ends-anchored pipe, and it silently did nothing. Completion
  (`resolveDraftFinish`, `webview-ui/src/mimic/pipeDraft.ts`) now treats
  the live rubber-band segment as an implicit final click ONLY when the
  clicked draft alone doesn't already meet the anchor-aware point floor —
  an ordinary multi-click floating pipe finishes exactly as clicked,
  unperturbed by wherever the cursor has since wandered. Covers Enter and
  double-click (both call the same completion path).
- **Clicking a pipe's anchored end selected the equipment underneath
  instead.** An anchored end renders exactly on its equipment's port,
  which sits on that equipment's own box — the box, later in paint order,
  won every hit-test there, and (a second, compounding bug) a
  not-yet-selected pipe had no vertex handle to click in the first place
  (handles only rendered for the ALREADY-selected pipe). Fixed two ways:
  an anchored end now has priority over equipment for the very first
  click, at the pointer-capture phase, using the same proximity check the
  pipe-drawing snap already uses (no dependency on paint order); and once
  a pipe IS selected, its vertex/midpoint handles render in their own
  layer painted after the equipment boxes, so an anchor handle is both
  visible and clickable on top of them, not hidden underneath. An
  anchored end's handle is now a **ring** (fill: none, thicker stroke,
  small center dot) rather than a filled dot, so it reads as "pinned to
  something" rather than "a point". Clicking it addresses that specific
  end (a new `Selection` kind, `'end'` — the properties panel treats it
  identically to a plain pipe selection); Arrow keys now nudge it,
  detaching it first if it's anchored (a nudge is never a silent dead
  end, the same convention drag-to-detach already uses).

### Added
- **Route suggestion.** A pure, deterministic autorouter
  (`webview-ui/src/mimic/autoroute.ts`) that generates an orthogonal
  path's interior vertices between two points (each optionally exiting in
  a `PortDir`, honoring the same `PORT_STUB` stub the runtime draws) while
  avoiding a list of obstacle rectangles — equipment boxes, margin
  included by the caller. Tries the straight/L/Z canonical shapes first
  (fewest corners), then hugging each obstacle's four edges, then a
  coarse visibility-graph search minimizing corner count (0-1 BFS over
  the rails formed by the two endpoints' and every obstacle's edges), and
  finally the plain L regardless of collision as an absolute last resort
  — it never throws and never returns nothing. Wired into the
  **port-to-port pipe draw**: completing a draw with BOTH ends anchored
  and ZERO interior clicks (click port A, click port B — or A, then Enter
  over B) now auto-inserts a suggested route into the `addPipe` op and
  defaults that pipe's `routing` to `orthogonal`. It's a one-shot
  GENERATOR, not live state — the inserted vertices are ordinary,
  editable points from then on. A **Re-route** button in the props panel
  (shown for any pipe with at least one anchored end) replaces the
  interior points with a fresh suggestion via a normal, undoable
  `setPipePoints`.

## [0.9.10] - 2026-07-25

### Added
- **Pipe port anchors.** A `MimicPipe` end can now name a specific
  equipment port instead of a stored `[x, y]` — `from`/`to`:
  `{equip, port}`. The anchored end's position is DERIVED (the port's
  resolved absolute position, re-computed every render) rather than
  stored, so it can never go stale: moving the equipment moves the pipe
  end with it automatically, no extra edit needed. In the mimic editor,
  starting or ending a `+ Pipe` draw on a port dot records an anchor
  instead of a raw point (with hover feedback on the dot); dragging an
  existing pipe's terminal vertex onto a port attaches it, off a port
  detaches it (materializing a concrete point at the drop position);
  PropsPanel shows each end's state with a × to detach or
  equipment/port dropdowns to attach. Deleting equipment that has
  anchored pipes materializes those anchors into concrete points as
  part of the same delete — no dangling refs left behind by the editor.
  An anchor that doesn't resolve (unknown equipment/port, e.g. a
  hand-written doc) still renders — flagged, fixable in PropsPanel —
  never refused. `hmi/src/lib/mimic.ts` gained the shared resolution
  (`resolvePipeEndpoints`, `makeGetPort`, `portAbsolute`) both the
  mimic editor and the runtime `<Mimic>` call, so an anchored pipe
  renders identically in both.
- **Port exit directions.** A `MimicPort` can carry an explicit
  `dir: 'left' | 'right' | 'up' | 'down'` — the direction a pipe leaves
  it. Left absent, it's INFERRED from the port's edge position (a port
  sitting exactly on one edge infers that edge's direction; a corner or
  interior port infers none). An anchored pipe end honors its port's
  effective direction with a short straight stub (12 canvas units)
  before any corner, so a pump's discharge port on its right edge
  produces a horizontal exit even when routed `orthogonal`. PortsPanel
  (the mimic editor's ports-mode side list, and the standalone
  `*.component.json` editor) gained a per-port direction selector
  (auto/left/right/up/down — "auto" shows what inference resolves to,
  so you always know whether you're looking at a default or an
  override); port dots in both editors now draw a small direction tick.
- The **heated-tank demo** (`examples/hmi-demo`) now shows both
  features: the city-feed pipe's end is anchored to P-101's inlet, one
  E-101 coolant pipe end is anchored to its port (E-101, a custom
  component, gained an embedded instance-level `ports` override so the
  anchor resolves identically in the editor and at runtime — see
  `resolveRuntimePorts()`'s doc comment on why a *.component.json
  sidecar alone isn't enough for that), and P-101's discharge pipe
  exits **horizontally** before its 90° turn into the tank, driven by
  its `out` port's inferred `dir` — the effect is identical whether
  you're looking at the mimic editor or the shipped app.

## [0.9.9] - 2026-07-25

### Added
- **Full SFC comment parity with FBD/Ladder.** A "+ comment" toolbar
  button adds a note (placeholder text, dblclick to write it — the
  `addComment` op appends it just above `END_SFC`, the same placement
  `insertStatement` uses for FBD's `// text` comment fragment); Del now
  goes through a dedicated `deleteComment` op (`setComment` with empty
  text still deletes too, unchanged); and — new — a comment can be
  **dragged to pin its layout position**, exactly like a step, addressed
  as `cm:<index>` in the `(* @layout *)` block, the same `cm:N` scheme
  `lang/fbd` uses for its own diagram notes. `naut sfc edit` gained
  `addComment`/`deleteComment` alongside the existing `setComment`
  (`lang/sfc/edit.go`), with parity tests covering add/delete/roundtrip
  and untouched-region invariance.
- **Visual diff for `.sfc` charts** — the SFC equivalent of FBD/Ladder's
  diagram diff, same commands and UX: `nautilus: Diff SFC Diagram (vs
  git HEAD)` and `(vs Controller)`, plus the sync pill's "≠ controller"
  click-through. Added/removed/changed steps, transitions, action
  associations, and comments overlay with the shared
  added/removed/changed palette and legend; a removed element is spliced
  back into the chart (ghosted, dashed) so a reviewer sees what left as
  well as what arrived. The base/head merge (`diffSfc`, `sfc.ts`) is pure
  and unit-tested; rendering is read-only, matching FBD/Ladder's diff mode.

### Fixed
- **Stray blank line after add-then-delete.** Adding a step, transition,
  or comment inserts a leading blank separator line (matching the file's
  own hand-written style); deleting only ever removed the block's own
  lines, so an add immediately undone by a delete — or deleting one
  element out of a blank-separated list — left a stray or doubled blank
  line behind. Delete now consumes that same separator back
  (`lang/sfc/edit.go`'s `blockDeleteEdit`), so add+delete round-trips are
  byte-identical.

### Changed
- The extension's `npm test` now also runs the webview-ui pure-logic test
  suites (`sfc.test.ts`, the mimic `ports`/`portsGestures`/`routing`
  tests) via `node --experimental-strip-types --test`, previously only
  run by hand — CI now fails if one breaks.

## [0.9.8] - 2026-07-24

### Added
- **SFC drag-to-connect.** A small connect handle appears on hover at the
  bottom edge of a step box (distinct from a body-drag, which still pins
  layout, mirroring the FBD/mimic-editor split between wiring and moving);
  dragging it onto another step adds a transition between them (condition
  `TRUE`, selected as soon as the model round-trips so it's immediately
  editable) with a live rubber-band line and a green highlight on the step
  under the pointer. Esc cancels mid-drag.
- **Orphaned transitions are now visible and fixable from the diagram.**
  A transition whose FROM or TO references an unknown step name (typically
  left behind by deleting a step) used to be silently skipped by the
  diagram's layout pass — present in the model, invisible on the canvas,
  unselectable, undeletable graphically. It now renders as a red dashed
  "problem" chip — `FROM ? → TO ?` with the actual (possibly-unknown)
  names and condition — anchored beside its surviving endpoint when it has
  one, else collected into a strip along the bottom edge. The chip is
  selectable, Del-deletable, dblclick-editable (condition), and carries a
  ⚙ retarget control: a popover with a dropdown of existing steps (plus an
  "other…" free-text escape hatch) to re-point FROM and/or TO, backed by a
  new `setTransitionEnds` structural edit op (`naut sfc edit`/
  `lang/sfc`), never stricter than the text format itself.
- **Delete-step cascade offer.** Deleting a step with attached transitions
  now opens an in-canvas popover — "step only (flag N)" (the default,
  preserving the breadcrumb philosophy: nothing cascades silently) or
  "step + N transitions" — instead of either silently leaving dangling
  refs with no explicit choice, or a native `confirm()` dialog.
- **Target pickers.** The "+ transition" and "+ alt branch" popovers' "to
  step" field is now a dropdown of existing steps with an "other…"
  free-text fallback for naming a not-yet-existing step, instead of a bare
  text box.
- **Comments are now visible and editable in the SFC diagram.** A `//`
  comment run renders as a dashed note box in a strip along the top edge
  (steps shift down to make room); click to select, dblclick to edit
  (empty text deletes), Del to delete — the existing `setComment` op,
  simply never wired into the canvas before this release. (Creating a
  brand-new comment graphically isn't wired yet — still a text-only move.)

## [0.9.7] - 2026-07-24

### Added
- **SFC (Sequential Function Chart) graphical editor** — the fourth
  graphical language, alongside FBD, Ladder and the mimic editor, following
  the same architecture: `.sfc` text stays canonical, `naut sfc graph`
  projects the render model, and every gesture is a structural op resolved
  by `naut sfc edit` into minimal text edits.
  - New `iec-sfc` language (syntax highlighting, language-configuration),
    `nautilus.sfcDiagram` custom editor ("Open With → SFC Diagram"), and
    `nautilus: Open SFC Diagram Preview` command/editor-title button,
    alongside FBD/Ladder's.
  - Classic SFC visual grammar: steps as boxes (double border = initial
    step) with their action associations tabled beside the box; transitions
    as bars across the flow line (single = normal/alternative, double =
    simultaneous divergence/convergence) with the condition beside the bar;
    a transition that loops back to an earlier step (an abort, a return to
    an idle step) renders as a compact "↩" jump glyph instead of stretching
    a line back up the chart. Layout is a pure, deterministic function of
    chart topology — steps rank by BFS distance from the initial step
    (first discovery wins) and column by a post-order tree layout over that
    same discovery order — with FBD's `(* @layout *)` pin block reused
    verbatim as the optional per-step manual-position escape hatch.
  - Gestures: add a step (toolbar, optionally after the selection); add a
    transition from a selected step; branch an alternative or simultaneous
    path off a selected transition; rename a step; edit a transition's
    condition; add/edit/delete a step's action associations inline in its
    table; edit a body action's ST source (the associations that reference
    an `ACTION` block render underlined); drag a step to pin its layout,
    "auto layout" to clear every pin; select + Del to delete a step,
    transition, or association. Every gesture posts through the identical
    op-queue/WorkspaceEdit pipeline FBD and Ladder use, so undo is text
    undo.
  - Live step highlighting: the ACTIVE step outlines and its name
    highlights, reading the retained `_S_<Step>_X` slot the SFC transpiler
    already emits per step — no new controller API, the same live-values
    stream that drives inline `.st` pills.
  - Non-modal diagnostics: a "N problems" toolbar pill plus a badge on the
    offending step or transition, never blocking a save — a structurally
    incomplete chart (a new step with no transitions yet) is a diagnostic
    breadcrumb, exactly like typing the same hole directly into the text.
  - No visual diff yet for `.sfc` (FBD and Ladder both have vs-HEAD/
    vs-Controller diffing) — text diff and `naut sfc check` cover chart
    review in this release.

## [0.9.6] - 2026-07-24

### Added
- **Optional snap-to-grid.** A "Snap: On/Off" toggle in the mimic editor's
  toolbar controls whether dragging equipment, labels and pipe vertices
  snaps to the grid; off gives free-pixel placement. Persisted as
  `nautilus.mimic.snapToGrid` (workspace-scoped when a folder is open, same
  convention as the live-values toggle), so it survives editor reloads and
  is also settable from Settings directly. Shift-arrow nudging always steps
  by the grid regardless of the toggle.
- **Orthogonal pipe routing.** Each pipe can opt into `"routing":
  "orthogonal"` (a new `PropsPanel` control, direct/orthogonal) to route
  every segment through a single 90° corner instead of a straight diagonal
  — the corner continues the incoming leg's direction first so a chain of
  corners reads as one clean Z rather than zigzagging. `routing` is a
  document property (defaults to `"direct"`/absent, today's behavior), not
  an editor preference, so the VS Code editor and the runtime `<Mimic>`
  component always draw a pipe identically; flow-dash animation follows
  whichever path is actually drawn. Node dots/hit-targets stay at the
  pipe's real points either way.

### Fixed
- **Multi-node pipe-vertex delete.** Deleting a shift-click node
  multi-selection (or a double-clicked single vertex) down to fewer than 2
  remaining points now consistently removes the whole pipe instead of
  either silently refusing (vertex double-click at the 2-point floor used
  to no-op) or leaving an inconsistent gap between the two delete paths.
  The keyboard multi-node delete also now holds its post-delete shape via
  the same optimistic "settle" render every other pipe-mutating gesture
  uses (vertex drag, single-vertex delete, equipment move), instead of
  rendering the pipe's pre-delete points until the doc round-trips back —
  removing the one structural gap where a slow round-trip could make a
  just-deleted node look like it was still there.

## [0.9.5] - 2026-07-23

### Added
- **Override a built-in's ports.** Run **"Nautilus: Edit Component Ports…"**
  from the Command Palette to pick any component — a kit built-in (Tank,
  Pump, Valve, Gauge, Sparkline) or one of the project's own custom
  components — and edit its connection points graphically in the Component
  Editor. Picking a built-in for the first time creates its
  `{Name}.component.json` sidecar prefilled with that built-in's current
  default ports; the sidecar mechanism, precedence (instance → sidecar →
  built-in default), and live-updating watcher are unchanged — a built-in's
  name is just a component name like any other now.
- **Custom components in the mimic editor palette.** Any component the
  project defines — via a `*.component.json` sidecar and/or already placed
  somewhere in the open doc — now gets its own section in the equipment
  palette (below a divider, under the built-ins), previewed with its real
  compiled island where one's available (a dashed placeholder chip
  otherwise), clickable/draggable onto the canvas exactly like a built-in.

### Changed
- The Component Editor's preview already tried the real built-in
  renderer before falling back to a user island / placeholder chip
  (`ComponentApp.svelte`) — this release makes that resolution order
  reachable for built-in-named sidecars end-to-end (host-side discovery
  was already name-agnostic; the fix was making the palette and the new
  command actually offer that path).

### Fixed
- **Canvas clipping.** The mimic editor canvas didn't clip its own rect —
  pipe geometry sitting past the canvas bounds (a doc hand-edited or
  resized to be smaller than its content) could paint outside the visible
  frame instead of being cropped to it. Both the editor canvas and the
  shipped runtime `<Mimic>` component now clip to the canvas rect (with a
  few px of margin so a port dot or selection halo legitimately sitting
  right on the edge isn't sliced in half) — a render-only fix; out-of-bounds
  geometry is still never dropped from the document itself.

## [0.9.4] - 2026-07-23

### Changed
- **Ports are named.** A connection point is now `{ "name": "tubeIn", "x":
  0, "y": 0.5 }` instead of a bare `[x, y]` pair — everywhere ports appear:
  `{Component}.component.json` sidecars, an equipment instance's `ports`
  override, the built-in registry defaults (Tank: top/left/right/bottom;
  Pump/Valve: in/out), and both editors' gestures and rendering. Names are
  unique within a component's port list; a duplicate name is rejected the
  same way any other malformed sidecar entry is (strict parse throws).
  Hovering any port dot — in the Component Editor or the mimic editor's
  ports mode ('p') alike — now shows a tooltip with its name and fraction.
  A graphically added port auto-names itself `p1`, `p2`, … (first free).
  `examples/hmi-demo`'s `HeatExchanger.component.json` is migrated with
  meaningful names (`tubeIn`/`tubeOut`/`shellIn`/`shellOut`). The name
  exists so a pipe end can anchor to a specific port explicitly (e.g.
  `E101.tubeOut`) — not implemented yet.
- **Component Editor: a ports side panel**, styled after the mimic editor's
  properties panel — one row per port (name field, x/y readout, delete),
  plus an "Add port" button that places a new one at the first free
  quarter-position slot on the outline. Clicking a row selects the matching
  dot on the canvas and vice versa; renaming commits through the same
  whole-document op path as every other gesture, so it's undoable.
- **Fixed:** in the Component Editor, port dots rendered inset from the
  dashed placeholder outline on its bottom and right edges only (top/left
  were fine). Root cause: the placeholder's CSS sized itself at
  `width/height: 100%` of its measured box but then added its own padding
  and border on top (`box-sizing: content-box`, the default) — normal block
  layout anchors an element's top-left corner flush with its container, so
  that extra size could only show up by pushing the bottom and right edges
  outward, past where the dots (computed from the pre-inflation box) were
  placed. Switched the placeholder to `box-sizing: border-box` so it always
  matches its measured box exactly. A second, subtler mismatch affected
  REAL content (built-in and custom components alike, in both editors): a
  bare `<svg>` root is inline by default, reserving a few px of descender
  space below it inside its measuring wrapper, so bottom-edge ports floated
  slightly below the actual shape — fixed by rendering every component root
  as `display: block`.

## [0.9.3] - 2026-07-23

### Added
- **User-authored Svelte components now render for real** inside the mimic
  editor and the Component Editor — not just built-ins. Referencing a
  non-built-in component (`HeatExchanger`, say) finds its `{Name}.svelte` in
  the workspace and compiles it into a self-contained bundle using **your
  own project's toolchain** (its `svelte/compiler`, its `node_modules` —
  resolved per file, so bare imports like `@joyautomation/nautilus-hmi`
  come from wherever the component actually lives), with esbuild (now a
  bundled dependency) doing the bundling. The result mounts as an isolated
  island wherever the canvas would otherwise have shown the dashed
  "unknown component" chip — live tag bindings flow into it exactly like a
  built-in, and the Component Editor now measures the REAL component for
  its box instead of a fixed placeholder size (fixing wrong-aspect-ratio
  placeholders for custom components). Falls back to the chip, with the
  compile failure as its tooltip, if the source can't be found or doesn't
  compile — a broken custom component never breaks the editor.
- Compiling is workspace-trust-gated (it runs your project's own code) and
  declared as `limited` support in untrusted workspaces — built-ins and
  chips work fully either way, and trusting the workspace later builds
  whatever was already referenced.
- Editing a custom component's `.svelte` file live-rebuilds and reloads the
  mimic/Component Editor showing it, the same way editing the `.mimic.json`
  text does.

## [0.9.2] - 2026-07-23

### Changed
- **Component metadata moved to per-component sidecar files.** The single
  project-wide `mimic.components.json` manifest is gone; a component's
  metadata now lives in a file named `{ComponentName}.component.json` found
  ANYWHERE in the workspace (component names are already unique in the
  registry, so this is name-keyed, not path-keyed). Today the only key is
  `ports` (connection points) — the shape is deliberately general, a
  per-component metadata file rather than a ports-only one, so it's the
  growth point for default props/bind hints/palette metadata later. The
  mimic editor's ports mode ('p' on a selected equipment instance) is
  unchanged to use — it edits an existing sidecar if one exists, else
  creates one next to `{ComponentName}.svelte` if the workspace has one,
  else next to the `.mimic.json` being edited. Two sidecars for the same
  component name resolve deterministically (shortest path wins, with a
  console warning naming both). This is also now how you override a
  **built-in** kit component's ports project-locally (a `Tank.component.json`
  beats the registry default).

### Added
- **Component Editor for `*.component.json`**: opening a sidecar directly
  (not just via the mimic editor's ports mode) now shows the component —
  rendered for real if it's a kit built-in, a proportioned placeholder
  outline labeled with its name otherwise — centered with its ports as
  draggable dots. Drag a dot to move it, double-click a dot to remove it,
  double-click the outline to add one (snapped to the nearest edge and the
  quarter grid), with live fraction coordinates next to the dragged dot.
  Same gesture math as the mimic editor's ports mode (shared, not
  duplicated), same whole-document-WorkspaceEdit-per-edit shape, so text
  undo covers the session.

## [0.9.1] - 2026-07-22

### Added
- **Connection points**: components declare ports (Tank top/sides/bottom,
  Pump and Valve inlet/outlet). Port dots light up while drawing pipes or
  dragging vertices and endpoints snap to them — and a pipe end landing
  on a component now **rides along when the component moves**, with the
  neighboring vertex adjusted to keep the run orthogonal. Attachment is
  inferred from geometry, so `.mimic.json` keeps plain `[x, y]` points
  and the runtime `<Mimic>` needs nothing new. A move plus its attached
  pipe ends commits atomically as one undo step.

### Fixed
- Dragged equipment/vertices/labels no longer flash back to their old
  position for an instant on release: the editor holds the committed
  position until the document confirms it, and the host now pushes the
  updated document immediately after applying an op.
- The editor no longer sticks on "waiting for document…": the webview
  announces readiness and the host replies with the current document
  (the one-shot post could race the webview's mount and be dropped).
- 0.9.0's vsix was packaged without its runtime dependencies, which
  broke extension activation entirely (`Cannot find module
  'vscode-languageclient'`). Packaged with dependencies again.

## [0.9.0] - 2026-07-21

### Added
- **Graphical HMI mimic editor**: `*.mimic.json` P&ID documents (the
  `@joyautomation/nautilus-hmi` `<Mimic>` format) now open as a visual
  editor by default — the JSON stays canonical and is one
  "Open With → Text Editor" away. WYSIWYG canvas rendered with the real
  kit components (Tank, Pump, Valve, Gauge, Sparkline): drag equipment
  on a snap grid, draw orthogonal pipe runs (Shift for free angles),
  drag/insert/remove pipe vertices, place labels, and edit ids, sizes,
  static props, and tag bindings in the props panel. Every gesture is a
  structural op resolved in pure TypeScript against the current buffer
  and applied as one text edit — undo/redo is VS Code's text undo, and
  hand-editing the JSON side by side updates the canvas live.
- **Live mimic preview while editing**: when a controller is reachable
  (`nautilus.runtimeUrl`), the editor polls `GET /api/state` — bound
  equipment animates with the real process on the canvas, and tag names
  autocomplete in the binding editor ("!" prefix negates a boolean).

## [0.8.36] - 2026-07-16

### Added
- **File icons for the IEC languages**: `.st` (ST monogram, blue),
  `.fbd` (block with pins, violet), `.ld` (rung with contact and coil,
  green) — light and dark variants, shown in tabs, quick open, and the
  explorer whenever your file icon theme doesn't claim the extension
  (the built-in themes don't; a theme with its own mapping wins by
  design).

## [0.8.35] - 2026-07-16

### Added
- **`pin => target` output bindings** (with the updated `naut` CLI):
  the IEC standard's formal-call output capture now parses in FBD and
  ladder — `t2:TON(PT := T#5S, ET => Elapsed)` stores the elapsed time
  into a variable at the call site, the one way ladder writes a non-BOOL.
  ST always had it; the diagram shows the bound pin on the output side.
- **B wraps the selection in a branch** (ladder): select any series
  element, press B, and it becomes leg one of a parallel branch with an
  open `_` leg — the classic "add an OR path around this contact"
  gesture, nestable.
- `naut new --language st|fbd|ld` scaffolds a project whose program
  is written in that language, with a matching driver stub and acceptance
  test; the interactive prompt asks too.

## [0.8.34] - 2026-07-16

### Added
- **Function-name suggestions on function contacts.** The double-click
  call editor now offers the transpiler's function vocabulary (GT/GE/…,
  SEL/MUX, ABS/SQRT, string ops) as an intellisense dropdown that
  completes JUST the name and keeps your arguments — free text still
  wins (user-defined FUNCTIONs the panel can't know about type through),
  and a name the compiler doesn't recognize is a rung diagnostic, not a
  silent pass.

## [0.8.33] - 2026-07-16

### Fixed
- **Function contacts aren't stuck as GT.** The palette's FN( ) button
  inserts `GT(_, 0.0)` as a placeholder, but double-click previously only
  edited the arguments — the function name was untouchable graphically.
  Double-click now edits the whole call: type `LE(TempC, 10.0)`,
  `EQ(Step, 3)`, any function (with the updated `naut` CLI); bare
  args without a name keep the current function.

## [0.8.32] - 2026-07-16

### Changed
- **Ladder diff marks are unmissable now.** Every added/changed/removed
  element gets a dashed outline box; a changed element shows **was <old>**
  right under its operand (the retag's previous tag, a block's previous
  args), and a removed element is labeled struck-through. The ladder diff
  drops the git colors for its own palette — cyan added, amber changed,
  red removed — because green means POWER in a ladder and the theme's
  git-modified blue was invisible; the toolbar legend follows.

## [0.8.31] - 2026-07-16

### Changed
- **Diffs stay live while you edit.** Both diagram diffs (FBD and ladder)
  now re-overlay the current text onto the frozen base after every edit —
  keep working and watch the added/removed/changed marks track your
  changes (previously the ladder diff dropped back to the plain view on
  the first edit, and the FBD diff froze and ignored edits). A mid-edit
  parse error shows as a banner and the next edit re-diffs. The toolbar
  gains **✕ exit diff** to return to the live editable view; reopening
  the preview or switching files also exits.

## [0.8.30] - 2026-07-16

### Changed
- **Ladder diff goes element-level.** A rung marked "changed" now shows
  WHAT changed inside it: added contacts/coils/blocks in green, removed
  ones ghosted in place, and edits (a retag, new args, NO↔NC) as a
  single amber element whose tooltip says what it was before. Branches
  diff leg by leg. Live power colors stay out of diff views.

## [0.8.29] - 2026-07-16

### Added
- **Divergence from the live program is visible in the diagrams.** The
  status-bar poll's verdict now streams into every FBD/ladder surface: a
  toolbar pill shows **≠ controller** (or **online edit** when the
  controller matches the workspace but not what it booted with) — click
  it for a visual diff against live. The status bar item itself now also
  works when a diagram custom editor has focus (it previously hid unless
  a text editor was visible, and couldn't resolve the program file).
- **Ladder visual diff** — "nautilus: Diff Ladder Diagram (vs Controller)"
  and "(vs git HEAD)": rung-granular overlay in the ladder preview —
  added/changed rungs get status colors, removed rungs splice back in
  ghosted where they lived. Editing the file drops back to the live view.
- **Every language now diffs against live**: ST text diff (existing), FBD
  diagram diff (now POU-targeted on multi-task controllers instead of
  always fetching the main program), ladder diagram diff (new), and the
  text diff names `.ld` virtual documents correctly (ladder highlighting
  instead of ST; `pull` previews too).

## [0.8.28] - 2026-07-15

### Added
- **The ladder editor shares the FBD variables panel** (with the updated
  `naut` CLI): the toolbar's `vars` button now works on .ld files —
  every header declaration with live values, unused/no-tag badges, × to
  delete, and the footer row to declare (ext/local toggle, type
  suggestions). Backed by new `declareVar`/`deleteVar` ladder ops that
  edit the ST header (compact one-line headers refuse whole-line deletes).
- **Tag suggestions in ladder retag dropdowns**: double-clicking a
  contact/coil now offers the header's declared variables, same as FBD —
  the suggestion list is fed from the ladder header (it was empty
  before). Unused-variable badges reflect actual rung references.

## [0.8.27] - 2026-07-15

### Fixed
- **Right rail no longer clipped.** Full-pane width was measured off the
  document, which overshoots by the scroll container's own vertical
  scrollbar. The ladder now measures its actual scroll container (and
  re-lays out when the scrollbar comes and goes).

## [0.8.26] - 2026-07-15

### Changed
- **The ladder spans the full editor pane**, PLC-IDE style: rails
  stretch to the view width, coils hug the right rail, and conditions
  build from the left. Rungs re-lay out live as the pane resizes; a pane
  narrower than the widest rung falls back to horizontal scroll.

## [0.8.25] - 2026-07-15

### Fixed
- **Ladder Delete / Ctrl+X / N / M — the actual root cause.** The
  selection lives in Svelte 5 `$state`, so its `path` array is a
  reactive Proxy — and proxies can't cross `postMessage` (structured
  clone throws `DataCloneError`), killing the key handler between the
  gesture and the op with no visible error. Copy/paste dodged it by
  accident (`.slice()` returns a plain array), which is why they worked
  while delete didn't. Every ladder op is now snapshotted to plain JSON
  before posting, and a posting failure logs to the "nautilus ladder"
  output channel instead of dying silently.

## [0.8.24] - 2026-07-15

### Changed
- **Deleting a rung's last coil no longer refuses** (with the updated
  `naut` CLI). The rung grammar needs one coil, so the old behavior
  rejected the delete with a toast — easy to miss and it read as "delete
  is broken". Now the last coil becomes the `( _ )` placeholder (the
  never-block rule: gestures always land, diagnostics guide). Deleting
  the placeholder itself still points you at deleting the rung.
- **"nautilus ladder" output channel**: every ladder gesture, op, and
  CLI answer is logged (View → Output → nautilus ladder) so a
  does-nothing edit can be diagnosed from the log instead of guessed at.

## [0.8.23] - 2026-07-15

### Added
- **Ladder edit buttons**: ✂ cut, ⧉ copy, ⎘ paste, ✕ delete in the
  palette bar, live with the selection — every clipboard/delete action
  now has a mouse path that can't be intercepted by the editor shell.

### Fixed
- **Delete and Ctrl+X in the ladder.** The key handler skipped any event
  something else had already preventDefault-ed — and VS Code's webview
  plumbing does exactly that to some editing keys (Delete, Ctrl+X) while
  letting Ctrl+C/V through, which is why copy/paste worked but delete and
  cut didn't. Keys are now captured ahead of the host page (capture
  phase) and deduped internally instead of trusting `defaultPrevented`.

## [0.8.22] - 2026-07-15

### Added
- **Ladder copy / cut / paste** (with the updated `naut` CLI).
  Ctrl+C copies the selected element, Ctrl+X cuts it, Ctrl+V pastes after
  the selection (or at the end of the last rung) — coils paste into the
  coil zone. Branches paste with their legs intact, and a pasted block's
  instance name is uniquified against the whole program (a paste
  duplicates state, it never aliases the original timer/counter).

### Fixed
- **Ladder keyboard shortcuts actually fire.** Del/N/M listened on
  `window`, but a webview only delivers keys while something in its
  document holds focus — and clicking SVG focuses nothing. The ladder
  surface is now focusable, takes focus when you click an element, and
  listens for keys directly.

## [0.8.21] - 2026-07-15

### Fixed
- **Ladder selection now sticks.** Clicking an element selected it on
  pointerdown, but the follow-up click bubbled to the ladder background
  and immediately cleared the selection — so Delete/N/M never had
  anything to act on. Nodes now swallow that click.

## [0.8.20] - 2026-07-15

### Added
- **Comments in the ladder diagram**, matching the FBD editor (with the
  updated `naut` CLI). Full-line `//` comment runs render as dashed
  note blocks between rungs — double-click to edit (multiline, Ctrl+Enter
  saves), empty text deletes, and the palette's `//` button adds one after
  the selected rung. A rung header's `(* … *)` comment now renders beside
  the rung name; double-click it to edit, or double-click the faint
  `(* … *)` ghost on a rung that has none to add one.

## [0.8.19] - 2026-07-15

### Added
- **Ladder palette + drag & drop** (with the updated `naut` CLI).
  A sticky instruction palette above the ladder — NO/NC contacts,
  comparison, TON/CTU blocks, branch, plain/S/R coils, + rung. Click
  appends at the selection; **drag onto any ⊕ hotspot** to place
  exactly (hotspots light up during the drag, drops snap to the
  nearest target). **Existing elements drag to move** — reorder within
  a rung, into a branch leg, across rungs; coils reorder in the coil
  zone. Moves are a single structural op with same-series index fixup,
  and every touched rung is re-parse-gated.
- **Compile errors show in the ladder** — rungs with diagnostics get a
  red name and a "!" badge carrying the compiler's message (same text
  as the editor squiggle), and the toolbar problems pill counts them.

### Fixed
- **Selection, delete, and double-click gestures now register
  reliably** — node listeners are attached directly instead of through
  Svelte's delegated events, which drop click/dblclick on SVG inside
  webviews (the same fix the FBD editor needed).

## [0.8.18] - 2026-07-15

### Added
- **Ladder editing** (with the updated `naut` CLI) — the ladder view
  is now a graphical editor, FBD-style: gestures become structural ops
  (`naut ld edit`), which rewrite the affected rung's text
  canonically; the header line and its comment survive, and every edit
  is gated on the result re-parsing. Gestures: click selects · Del
  deletes (the last coil refuses — delete the rung) · N toggles NO/NC ·
  M cycles coil mode (plain → S → R) · double-click retags a
  contact/coil (tag picker), edits a function/block's arguments, or
  renames a rung · hover ⊕ hotspots insert an open `_` contact between
  elements, a coil in the coil zone, or a new branch leg · "+ rung"
  appends a rung. Works in both the preview panel and the "Open With →
  Ladder Diagram" editor; text remains the source of truth.

## [0.8.17] - 2026-07-15

### Added
- **"Open With → Ladder Diagram"** — the ladder as a real custom editor
  over the `.ld` document, matching the FBD editor: right-click the file
  (or the editor tab) → Open With → Ladder Diagram, side-by-side with
  the text if you like. The view is a faithful projection with live
  power flow; text remains the default editor and the source of truth.

## [0.8.16] - 2026-07-15

### Changed
- **Ladder rendering rebuilt on a real layout engine** (ported from the
  tentacle-plc ladder editor's RSLogix-style auto-layout). A pure layout
  pass computes absolute SVG geometry — no more CSS-flexbox drift:
  uniform contact/coil widths on a strict grid, branch legs stacked from
  the rung centerline with explicit branch rails and short legs
  right-padded to meet them, coils right-aligned against the right power
  rail in every rung, continuous rails down the diagram, operand labels
  and live values in reserved space below each symbol (no more
  collisions), and broken through-wires so contacts read as real
  interruptions. Power flow paints per-segment, including branch rails
  and the stretch wire to the coil zone.

## [0.8.15] - 2026-07-15

### Added
- **Ladder Diagram (LD) — the third IEC language** (with the updated
  `naut` CLI). `.ld` files hold nautilus's textual rung format —
  series contacts AND, `[ a | b ]` branches OR, `/x` NC, `( x )` /
  `( S x )` / `( R x )` coils, `FN(args)` comparison contacts,
  `inst:TON(…)` blocks in-rung — compiling through the FBD netlist, so
  the whole function vocabulary, user FUNCTION_BLOCKs, and arrays come
  along. The extension registers the language with highlighting;
  compile diagnostics land on the offending RUNG; live values, online
  edits (download/diff/pull/rollback by POU name), and multi-task
  projects all treat `.ld` as a first-class program.
- **Ladder preview with live power flow** ("nautilus: Open Ladder
  Diagram Preview" on any `.ld` file). Rungs render IEC-style between
  the power rails — layout is canonical, straight from the source —
  and with live values on, power paints the rung: energized wires and
  closed contacts green, open contacts dimmed, in-rung blocks lit by
  their streamed Q pin, comparisons evaluated against live tags.
  Read-only for now: edit the text, the ladder follows.

## [0.8.14] - 2026-07-15

### Added
- **Function-block instance monitoring** — the traditional PLC-IDE
  "open the instance" experience, in both surfaces:
  - **In the text editor**, a FUNCTION_BLOCK body's live pills now read
    from a *monitored called instance*: bare `prev` shows `r1.prev`. A
    CodeLens over each block header shows which instance is monitored
    and switches between declared instances (found by scanning the
    project's sources); a type with exactly one instance monitors it
    automatically — zero clicks for the common case.
  - **In the diagram**, double-click a function block's body to open
    the instance inspector: inputs, outputs, and internal state for
    THAT instance, ticking live, with "open source" jumping to the
    `FUNCTION_BLOCK` in the project's `.st` libraries. Double-click
    the instance NAME to rename, as before.

## [0.8.13] - 2026-07-15

### Added
- **Live-value pills on indexed chips.** `TempHist[2]`, `m[1][2]`, and
  `tbl[i].val` chips now show live values: the diagram parses each
  array's declared lower bound from the header (`ARRAY[1..4]` stores
  element `[1]` at position 0) and resolves the element from the
  streamed value — variable indexes follow their own live value. When
  bounds are unknown the pill stays hidden rather than risk showing the
  wrong element. With the updated runtime, the live stream now carries
  every task's retained locals (not just the main program's), so a
  reports-task shift register ticks in its diagram.

## [0.8.12] - 2026-07-15

### Added
- **Arrays in FBD** (in the `naut` CLI — update it alongside the
  extension). Element reads (`Levels[2]`, `m[1][2]`, `tbl[i].vals`)
  render as chips and element/member writes (`Levels[4] := …`,
  `M.Cmd := …`) as coils; everything transpiles verbatim to ST, which
  already had arrays. Double-click retarget accepts accessor text
  (validated by the real parser, so an edit can never break the next
  parse); reading the exact element a coil writes draws feedback like
  a plain seal-in. Computed indexes go through a named wire (the
  netlist keeps arithmetic in blocks). Copying an element-target coil
  is skipped — a `_copy` rename of `Levels[2]` wouldn't parse.
- **Online edits for every task program** (with the updated `naut`
  runtime). A multi-task controller's programs are addressed by POU
  name: Download routes by the active file's `PROGRAM <Name>`, and
  Diff / Pull / Rollback / the sync status bar all target the program
  the active file names instead of assuming the main task. A workspace
  can now hold one program file per task — open the one you mean.
- The status-bar sync poll no longer raises error toasts in workspaces
  it can't compose (e.g. a library file active among several program
  files); commands still explain when invoked directly.

## [0.8.11] - 2026-07-14

### Added
- **The rest of the IEC 61131-3 standard-function library** (in the
  `naut` CLI/runtime — update it alongside the extension). SEL and
  MUX now execute (previously they rendered in the diagram but failed to
  compile); new: SHL/SHR/ROL/ROR, EXPT, TRUNC, ASIN/ACOS/ATAN/ATAN2,
  and the character-string functions LEN, CONCAT, LEFT, RIGHT, MID,
  FIND, INSERT, DELETE, REPLACE, plus BOOL↔REAL and *_TO_STRING /
  STRING_TO_* conversions. The diagram knows them all: standard formal
  pin names (SHL's IN/N, MID's IN/L/P, …), arity-aware disconnect,
  CONCAT gets the extensible "+" pin, and the function field completes
  against the full set.

## [0.8.10] - 2026-07-14

### Added
- **"No tag on controller" warnings.** With live values streaming, a
  declared `VAR_EXTERNAL` that doesn't exist in the controller's tag
  store is flagged where it matters: an amber **no tag** badge in the
  vars panel, and an amber border on any chip that READS it — because
  a read of a never-written tag faults the scan at runtime, while a
  write (coil) creates the tag on its own. The tooltip says how to fix
  it: seed it in the runtime, drive it from a driver or the HMI, or
  write it from logic first. Warnings disappear when live values are
  off or stale (no controller to compare against).

## [0.8.9] - 2026-07-14

### Added
- **Declare variables straight from the vars panel.** A footer row in
  the panel takes section (ext/local toggle), name, and type (with the
  type dropdown) — Enter or "+" declares without a round-trip through
  the "+ add" palette. Only the variable list scrolls now, so the
  footer stays put and its dropdown isn't clipped.

## [0.8.8] - 2026-07-14

### Added
- **Retarget a variable chip in place** (needs the updated `naut`
  CLI). Double-clicking any variable input chip — including the `_`
  open pins a paste or disconnect leaves — opens the tag picker: choose
  a declared tag (searchable dropdown) or type a new name, and every
  read that chip feeds rewrites in place, negation bubbles intact.
  Typing `Name : TYPE` declares the new tag and wires it in one
  gesture, which replaces the old dblclick-to-declare flow on
  undeclared chips (it now lives in the same editor instead of a
  separate type-only prompt).

## [0.8.7] - 2026-07-14

### Changed
- **Copy/paste severs wiring, keeps configuration** (in the `naut`
  CLI — update it alongside the extension). Pasting a copied element no
  longer clones its tag/wire connections: references outside the copied
  selection open as `_` pins with the usual diagnostic breadcrumbs,
  so a pasted block can't silently read the original's tags (two alarms
  quietly watching one sensor). Literals stay — `LT(TempC, 62)` pastes
  as `LT(_, 62)`, a TON keeps its `PT := T#10S`. References BETWEEN
  copied statements still follow the `_copy` renames, so a multi-select
  copy of a seal-in latch remains a self-consistent loop.

### Fixed
- **No more double scrollbars under palette dropdowns.** The palette
  card no longer scrolls (its own overflow was capturing the suggest
  dropdown, nesting a second scrollbar inside the card's); dropdowns
  now overflow the card freely. The vars panel keeps its scrollbar —
  it's the one with genuinely long content.

## [0.8.6] - 2026-07-14

### Changed
- **Suggest fields are now browsable comboboxes.** Focusing or clicking
  a completing field (palette function/type/tag fields, on-canvas
  editors) opens the full vocabulary in a scrollable list — previously
  the list only appeared once typed text matched, so a field prefilled
  with a valid value (e.g. function "AND") showed nothing and the
  options were undiscoverable. Typing switches the list to filtering,
  ArrowDown reopens a dismissed list, and the highlighted row scrolls
  into view. Free text still always wins.

## [0.8.5] - 2026-07-14

### Fixed
- **Toolbar buttons no longer wrap in narrow panes.** "live", "vars",
  and "+ add" keep their labels on one line; the gesture hint truncates
  with an ellipsis instead of squeezing the controls.

## [0.8.4] - 2026-07-14

### Changed
- **Unwiring a coil reverts to floating references.** Deleting the wire
  into an output no longer leaves `X := _` with error chips — the
  statement is removed and both endpoints become ghost (dashed) chips at
  their existing positions, the exact inverse of wiring a ghost output.
  A bare variable source becomes a ghost input the same way; named wires
  and FB instances keep their own statements untouched. The webview now
  sends the endpoints' live positions with the disconnect so even
  never-dragged nodes stay where they were.

### Fixed
- **Deleting or editing a trailing comment no longer eats `END_FBD`.**
  A comment run that touched `END_FBD` (exactly where "+ add" inserts
  new notes) was scanned with an end-of-file span, so deleting or
  rewriting it removed `END_FBD`/`END_PROGRAM` and broke the program.
  Regression-tested.

## [0.8.3] - 2026-07-13

### Changed
- **Webview style system consolidated** (no intended visual changes).
  A single `theme.css` now defines every VS Code theme variable we use as
  a semantic `--nx-*` token — components no longer restate raw
  `--vscode-*` vars, so fallback values can't drift (they already had:
  three different border alphas, two input border radii). Shared chrome
  became shared code: `.nx-input` (all text fields), `.nx-pill` (live
  value pills, previously duplicated in the diagram and vars panel),
  a `Popover` component (palette + vars panel card), and a `FloatEditor`
  component extracted from App that owns all in-place edit mechanics.
  The comment line-height now has one source of truth shared by layout
  math, note rendering, and the comment editor.

## [0.8.2] - 2026-07-13

### Added
- **Tag completion (intellisense-style) in the diagram.** Name-like text
  fields now suggest as you type — free text with suggestions, never a
  gate: an unknown name still lands and becomes a diagnostic to follow.
  - Palette fields complete against declared variables (with their types
    shown), the function field against the known operator/function set,
    the timer type against standard FB types, and variable declarations
    against the elementary types. The `inputs` field completes each
    comma-separated argument independently.
  - On-canvas editors join in: retyping a constant suggests declared
    tags (swap a literal for a tag in place), and declare-in-place
    suggests types.
  - Keys: ↑/↓ highlight, Tab accepts (first item if none highlighted),
    Enter accepts only a highlighted item — otherwise it saves as
    before; Escape dismisses the list first, then cancels the edit.

## [0.8.1] - 2026-07-13

### Fixed
- **Multi-line comment editing.** Double-clicking a comment now opens a
  real multi-line textarea — Enter makes a new line like anywhere else,
  Ctrl+Enter (or clicking away) saves, Escape cancels — instead of a
  one-line input that crammed every line into a single `\n`-escaped
  string, where in practice only the first line was visible/editable.
  Clearing the text and pressing Ctrl+Enter now actually deletes the
  comment, as the tooltip always promised.

## [0.8.0] - 2026-07-12

### Added
- **Comments in the diagram.** Full-line `//` comment runs render as
  italic notes above the network they precede. Double-click edits (use
  `\n` for multi-line; empty text deletes), Del deletes, and the "+ add"
  palette inserts new ones.
- **Delete variables.** Each row in the vars panel gets an × — the
  declaration is removed even if still referenced (the references become
  ordinary diagnostics that lead you to the fix).
- **Copy & paste.** Ctrl+C captures the selected blocks/coils/instances,
  Ctrl+V pastes copies with fresh `_copy` names; references between the
  copied statements follow the renames (a copied seal-in latch stays a
  self-consistent loop).
- **Bare input/output references.** The palette can drop a lone variable
  chip (dashed "ghost") onto the canvas — it lives in the `(* @layout *)`
  block until you wire it, at which point it becomes real netlist text
  (an output reference writes its coil statement on first connection).

### Changed
- **Edits are never blocked by semantics.** Validation only guards
  parseability now: disconnecting a fixed-arity/min-arity pin or a coil
  source leaves a `_` placeholder (position preserved, undeclared-`_`
  diagnostic marks the open pin); deleting a wire or FB instance that is
  still referenced is allowed — the dangling reads become diagnostics,
  exactly as if you had typed it in text. Compilation/push to the runtime
  remains the gate.

## [0.7.5] - 2026-07-12

### Added
- **Variables panel.** A "vars" toolbar button lists every header
  declaration — name, type, initializer, section badge (ext/local/in/out)
  — including ones the logic doesn't reference yet (which the diagram
  itself intentionally doesn't draw); those are marked *unused*. Live
  values appear next to each variable, on the same stream/toggle as the
  node pills. Backed by a new `vars` list in the `naut fbd graph`
  render model.

## [0.7.4] - 2026-07-12

### Added
- **Live-values toggle in the diagram.** The diagram toolbar shows the
  stream state as a pill — green "live", amber "offline" (enabled but no
  frames), grey "live off" — and clicking it runs the same
  `nautilus.liveValues.toggle` command as the status bar item. The status
  bar item itself now stays visible while a diagram is open, not just a
  text editor.

### Fixed
- 0.7.3 was packaged without its runtime dependencies
  (`vscode-languageclient`), which crashed the whole extension on
  activation.

## [0.7.3] - 2026-07-12

### Added
- **Live values in the diagram.** The FBD editor and preview now show the
  same live controller values as the text editor's inline pills: variable
  chips and coils get a green value pill, and FB instances show each
  output pin's value (a1.Q, a1.ET) as an inline tag on its wire. Fed by
  the same SSE stream as the text decorations, so it honors
  `nautilus.liveValues.enabled` (and the status-bar toggle), greys out
  when frames stop arriving, and hides in diff mode. A diagram-only
  session keeps the stream alive — no text editor needs to be visible.

## [0.7.2] - 2026-07-12

### Added
- **Declare variables from the diagram.** The "+ add" palette gains
  "variable (external tag)" and "local variable (retained)" — a
  declareVar op inserts `name : TYPE;` into the right VAR_EXTERNAL/VAR
  section (creating the section above FBD if missing), with duplicate and
  collision checks. And the quick path: an UNDECLARED variable chip (it
  already wears the error badge) can be double-clicked — type its type,
  Enter, and the declaration lands in VAR_EXTERNAL. Add a block from the
  palette, double-click its red inputs, and the program compiles.

## [0.7.1] - 2026-07-12

### Added
- **Diagnostics in the diagram.** Anything that squiggles in the text now
  marks the diagram too: the offending element gets a red border, glow,
  and "!" badge, its tooltip carries the compiler's exact message, and
  the toolbar shows an "N problems" pill (hover for the full list).
  Every model node carries its source line, so the join uses the same
  line-mapped diagnostics the language server produces.

## [0.7.0] - 2026-07-12

### Added
- **Disconnect wires**: click a wire to select it (it highlights), press
  Delete. Semantics follow the text form — an FB pin drops its named
  argument, an extensible operator input (AND/OR/ADD/MUL/…) is removed as
  long as the block keeps its minimum inputs, and fixed-arity inputs (SUB,
  GT, LIMIT…) or a coil's source refuse with guidance, since the text form
  can't leave them dangling.
- **Add inputs to extensible blocks**: AND/OR/XOR/ADD/MUL/MIN/MAX/MUX show
  a dashed "+" pin below their inputs — drop any wire on it to append an
  input (`OR(a, b)` → `OR(a, b, c)`). The pin exists because it's wired:
  no dangling placeholder state, ever. Fixed-arity blocks refuse
  ("GT takes exactly 2 inputs").

## [0.6.5] - 2026-07-12

### Fixed
- Multi-select drags persist reliably: phantom selection-group entries are
  now dropped at every layer (webview, extension, and the Go op itself
  skips unknown ids within a batch instead of rejecting it wholesale), so
  the real nodes always pin. Requires the matching nautilus CLI build.

## [0.6.4] - 2026-07-12

### Fixed
- Multi-select drags no longer fail with "unknown node" — selection drags
  hand the handler synthetic group entries alongside the real nodes; pins
  now apply only to nodes that exist in the model.
- Selection is visible on every cue at once: the selected element itself
  recolors (focus-colored border + background tint) in addition to the
  wrapper outline/glow, and the toolbar shows an "N selected" pill.

## [0.6.3] - 2026-07-12

### Fixed
- **Multi-select drag moves the whole selection.** Drag-stop posted one
  setLayout op per node; each op resolved against the text before the
  previous one landed, so they overwrote each other's layout entries and
  everything but one node snapped back. A multi-node drag is now ONE
  batched op (one text edit), and the extension serializes all ops so
  rapid gestures can never race each other again.
- **Selection is unmissable** — selected nodes get a bright focus outline
  and glow, single node included.

## [0.6.2] - 2026-07-12

### Fixed
- Feedback lanes route around nodes instead of through them: the lane's
  horizontal run drops just below whatever it would actually cross —
  consulting live node positions, so it reroutes as you drag — while
  staying tight to its own logic rather than clearing the whole sheet.

## [0.6.1] - 2026-07-12

### Fixed
- Feedback lanes (the dashed seal-in wires) now follow node drags. Their
  paths were precomputed at layout time; they now derive from the live
  endpoints like every other wire, tracking during the drag and settling
  wherever the nodes land — an edge that becomes forward or backward after
  rearranging switches shape automatically.

## [0.6.0] - 2026-07-12

### Changed
- **The FBD diagram is rebuilt on Svelte Flow** (xyflow) — the hand-rolled
  SVG renderer is gone. Same banded auto-layout and Go-owned edit ops, now
  with a real editor's interaction model: node selection (click, shift for
  multi, marquee), a minimap, zoom controls, keyboard navigation, and
  native drag-to-connect with a live connection preview.

### Added
- **Wire by dragging pin → pin**: drag from any output handle to an input
  handle to rewire it — including pins that aren't wired yet (dropping on
  an unwired FB input adds the named argument to the call).
- **Delete from the diagram**: select nodes and press Delete/Backspace.
  Reference-protected as always — deleting a wire that still feeds inputs
  explains itself instead of breaking the program.
- **Manual layout, optional and per-node**: drag a node and its position
  pins into a `(* @layout *)` comment in the `.fbd` source, keyed by the
  node's stable id — invisible to the compiler, versioned like any text.
  Everything without a pinned position keeps auto-layout; renames carry
  pins along, deletes clean them up; an "auto layout" button clears all
  pins. Hand-placed where it matters, automatic everywhere else.

## [0.5.1] - 2026-07-12

### Changed
- **"+ add" stays in the diagram.** The palette no longer drops a snippet
  into the text editor (which yanked focus out of the diagram flow):
  template fields are filled in the palette itself, and Insert posts an
  `insertStatement` op — Go validates the fragment (it must parse, and new
  names must not collide) before anything touches the file, then the new
  block appears in the diagram. Works identically in the "Open With → FBD
  Diagram" editor, where no text editor need exist at all.

## [0.5.0] - 2026-07-12

### Changed
- **All diagram edits are structural operations now.** A gesture no longer
  computes text spans in the webview: it posts an op addressed by stable
  render-model ids (`setLiteral`, `toggleNot`, `rewire`, `rename`,
  `deleteNode`) to `naut fbd edit`, which resolves it against a fresh
  parse of the current buffer and returns minimal text edits. Rejected ops
  explain themselves ("wire seal feeds 2 inputs — rewire them first",
  "the name hot is already in use"). This is the foundation for
  full-editor parity — new edits are one AST operation in Go, not span
  plumbing across three layers.

### Added
- **Rename from the diagram**: double-click a function-block instance or a
  named wire's block to rename it — every reference updates (declaration,
  calls, pin reads, wire fan-out), with identifier validation and collision
  checks.
- **"Open With → FBD Diagram"** (CustomTextEditor): the diagram as a real
  editor over the `.fbd` document, tied to its lifecycle — undo, dirty
  state, and revert belong to the text document. Plain text remains the
  default editor; right-click a `.fbd` file → Open With to choose.
- `naut fbd edit` CLI: `{"source", "op"}` in, `{"edits"}` out — the
  same op service, scriptable.

## [0.4.5] - 2026-07-12

### Fixed
- **Rewire drag works under a real mouse.** The drag depended on pointer
  capture delivering moves to an invisible 7 px circle; it now tracks the
  pointer at the window level (no capture at all) and drops snap to the
  nearest input pin geometrically, so releasing near a pin is enough.
- Draggable outputs are visible now: every referenceable output pin shows
  a small blue dot — the drag starts there (the circle at the input end of
  a wire is the NOT toggle, not a drag handle).

## [0.4.4] - 2026-07-12

### Fixed
- The "+ add" palette opened the program in a NEW tab inside the preview's
  editor group, covering the diagram. The snippet now inserts into the
  editor group where the file is already open (or the first group), so the
  preview stays visible beside the text while the tabstops are filled.

## [0.4.3] - 2026-07-12

### Fixed
- **Diagram edit gestures actually work now.** The pan handler captured the
  pointer on every press, which retargeted the derived double-click/click
  events to the canvas — so "double-click to edit" and pin clicks never
  reached their targets in a real session. Panning now captures only after
  the pointer moves, and interactive elements opt out entirely.

### Added
- **Rewire connections by dragging.** Drag any referenceable output — a
  variable or constant chip, a named wire's block output, an FB output pin
  (`a1.Q`), or a coil — onto an input pin: the target argument's text is
  replaced with a reference to the source (span-verified before applying,
  like every diagram edit). Blocks without a wire name aren't draggable —
  name the wire first.
- **Insert instructions from the diagram.** The preview toolbar's "+ add"
  palette drops a template — block→wire, coil, TON timer, CTU counter —
  just above `END_FBD` as a snippet with live tabstops: focus lands in the
  text editor on the placeholders while the diagram re-renders as you type.

## [0.4.2] - 2026-07-11

### Added
- **Inline live values for program locals.** Retained `VAR` variables — a PI
  integral, latches, and FB instances — now stream in every frame alongside
  the tags, so `integral` gets a value pill just like `TempC`, and FB pins
  resolve through member access: hovering `a1.Q` or `a1.ET` shows the live
  timer state. (Requires a controller built from this commit; locals ride
  the frame's new `locals` field.)

## [0.4.1] - 2026-07-11

### Added
- **First graphical edits in the FBD preview.** The diagram is no longer
  read-only: double-click a constant chip to retype its value (setpoints,
  timer presets, thresholds), and click an input pin to toggle its `NOT`.
  Every gesture becomes a span-anchored text edit in the `.fbd` buffer —
  verified against the source before applying, round-tripped through the
  normal re-render — so the text stays the single source of truth and undo
  is just the editor's undo. Editing is disabled in diff views.

## [0.4.0] - 2026-07-11

### Added
- **Online edits for `.fbd` programs.** The nautilus runtime now accepts and
  serves Function Block Diagram source as the program of record, so the
  whole online-edit loop speaks `.fbd` end to end: "Download Program to
  Controller" composes a `.fbd` program file with its `.st` libraries,
  "Diff Program with Controller" shows a syntax-highlighted `.fbd` text
  diff, "Pull Program from Controller" writes a field edit back to the
  `.fbd` file, and the sync status bar watches `.fbd` editors too.
- **`nautilus: Diff FBD Diagram (vs Controller)`** — the graphical diff
  against what the controller is *running*: added / removed / changed
  blocks and wires between the live program and your working tree. Pairs
  with the git-HEAD diagram diff for the full review story: text or
  wiring, against git or against the plant floor.

## [0.3.9] - 2026-07-11

### Changed
- **FBD preview layout is now network-banded**, the way FBD editors draw
  sheets: each connected logic cone renders as its own horizontal band,
  variable boxes repeat per network instead of one far-left column, input
  chips sit adjacent to their consumers, reading another network's coil
  shows a variable box (only an in-network seal-in draws as a feedback
  wire, routed in lanes under its own band), coils right-align per band,
  and row ordering uses iterated pin-aware barycenter sweeps (chips align
  to the exact pin they feed) to cut wire crossings.

## [0.3.8] - 2026-07-11

### Added
- **Inline live tag values in `.fbd` files** — the identifier scanner is
  syntax-agnostic and FBD netlists reference the same runtime tags, so
  `.fbd` editors now get the same live value pills as `.st`.

## [0.3.7] - 2026-07-11

### Added
- **Function Block Diagram (`.fbd`) language support**: syntax highlighting
  (reusing the ST grammar plus `FBD`/`END_FBD`), and live LSP diagnostics —
  the netlist is transpiled to ST by the same `lang/fbd` compiler the runtime
  uses, and error positions map back to the exact `.fbd` source line.
- **FBD Diagram Preview** (`nautilus: Open FBD Diagram Preview`, editor-title
  button): a live, read-only diagram of the open `.fbd` file — operator and
  FB blocks with pins, input/coil variable chips, wire fan-out with signal
  labels, IEC negation circles, and seal-in feedback routed below the logic.
  Layout is derived from topology (no coordinates in the file); the panel
  re-renders as you type (150 ms debounce), pans/zooms with mouse or
  keyboard, follows the active `.fbd` editor, and matches the editor theme.
  Rendering consumes `naut fbd graph` JSON, so the FBD parser exists only
  in Go.
- **FBD visual diff** (`nautilus: Diff FBD Diagram (vs git HEAD)`): overlays
  the committed and working-tree diagrams and colors nodes and wires
  added / removed / changed using the git decoration theme colors. Matching
  uses stable structural node ids, so renaming a signal or reordering
  statements diffs precisely.

## [0.3.0] - 2026-07-09

First public release. (0.1.x–0.2.x were internal and never published.)

### Added
- **Syntax highlighting** for IEC 61131-3 Structured Text (`.st`): comments,
  strings, numeric / based / time / typed literals, control-flow and `VAR`
  keywords, elementary types, operators, and the nautilus built-in functions
  and function blocks. Keyword and type lists are derived directly from the
  nautilus Go compiler, so they match what it actually accepts.
- **Language server** (`naut lsp`) reusing the real `lang/st` compiler:
  - Diagnostics as you type — parse and typed lowering errors with precise
    line/column squiggles.
  - Go-to-definition (POU-scoped), hover with declared types, and completion
    of in-scope variables, keywords, elementary types, and builtins.
- **Inline live tag values** — when a nautilus controller is running, live
  values render as pills next to the matching identifiers, streamed over SSE
  and greying out when the stream goes stale. A status-bar item shows the
  connection state and toggles the feature.
- **Settings**: `nautilus.cliPath`, `nautilus.runtimeUrl`,
  `nautilus.liveValues.enabled`.
- **Commands**: "Toggle Inline Live Tag Values" and "Restart Language Server".
