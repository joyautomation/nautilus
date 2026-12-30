### Changed

- The mimic editor offers the Valve's `fault` to bind, and its Style section lists the Valve's options.
- The mimic editor offers a `Motor` in its palette, with its bindings and Style options.
- With a naut newer than 0.24.1, live values show the tags that a download or an online edit to a
  Logix controller adds, by themselves: `naut logix serve` no longer has to be restarted.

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
