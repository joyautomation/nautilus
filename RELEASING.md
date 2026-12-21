# Releasing nautilus

Three artifacts, four version lines (the extension has two channels), one
rule: **the repo is the source of truth, and a registry may never run ahead
of it.** CI's `version-sync` job enforces the rule on every push; the
publish workflows make registries catch up.

| Artifact | Version lives in | Ships when | Where |
|---|---|---|---|
| CLI + Go libraries | git tag `v*` | you push the tag | GitHub Release: GoReleaser binaries, `logixd.zip` + `install-logixd.ps1` |
| VS Code extension — **pre-release** (odd minor, `0.11.x`) | `tools/vscode-iec/package.json` on main | a version bump lands on main (`publish.yml`) | Marketplace + Open VSX, pre-release channel |
| VS Code extension — **stable** (even minor, `0.10.x`) | git tag `vscode-v<X.Y.Z>` | you push the tag (`vscode-stable.yml`) | Marketplace + Open VSX, stable channel; GitHub Release with the VSIX |
| `@joyautomation/nautilus-hmi` | `hmi/package.json` | a version bump lands on main | npm |

There are no manual `vsce publish` or `npm publish` runs anymore — publishing
by hand puts the registry ahead of the repo, which is exactly the drift the
guard rails exist to prevent.

## Ship the HMI kit, or an extension pre-release

Bump the `version` in the package's `package.json` (extension: update its
CHANGELOG too) in the same PR as the change, and merge. On the push to main,
`publish.yml` compares each package's repo version against its registry:

- versions equal → nothing to do (the workflow is idempotent on every push),
- repo ahead → publish,
- registry ahead → fail loudly: someone published out of band.

For the extension, main **is the pre-release channel**: every bump on main
is published with `--pre-release`, to both the Marketplace and Open VSX, from
one VSIX.

Extension PRs usually **don't bump**. Several are often open at once, and
when each one claims the next patch they collide (0.9.28, 0.9.31 and 0.9.32
were each claimed twice). A PR adds its notes under `## [Unreleased]` at the
top of the CHANGELOG instead. To ship, a release PR, which can be a one-line
change, renames `[Unreleased]` to `[0.11.N] - <date>` and bumps the patch
(`0.11.3` → `0.11.4`). A single urgent fix can still bump in its own PR. CI checks this: a PR that
changes what ships in the extension needs a version bump or a line added to the
CHANGELOG (`.github/scripts/ext-bump-guard.sh`).

## Extension channels

VS Code's convention, which we follow: **stable = even minor, pre-release =
odd minor, one above it.** Users on the stable channel get the highest stable
version; users who choose *Switch to Pre-Release Version* get the highest
version of either kind, so the pre-release line must always sit above stable.

| | Stable | Pre-release |
|---|---|---|
| minor | even (`0.10`, `0.12`, …) | odd (`0.11`, `0.13`, …) |
| source of truth | the `vscode-v<X.Y.Z>` tag | `tools/vscode-iec/package.json` on main |
| workflow | `vscode-stable.yml` | `publish.yml` |

The stable version is **never committed**: `vscode-stable.yml` stamps the
tag's version into package.json (`npm version --no-git-tag-version`) on the
tagged commit and builds from there, the way `v*` tags version the CLI. The
tagged commit itself carries a pre-release version from main — that is the
exact code being promoted.

### Promote to stable

1. **Pick the pre-release.** One that has been out for a few days with no
   follow-up fix. Note its commit on main (the one that bumped to it).
2. **CLI first.** If that build needs a newer `naut` (the CHANGELOG says
   "needs the matching `naut` CLI"), make sure that CLI version is already
   released — its `v*` tag pushed and the GitHub Release out.
3. **Stable CHANGELOG entry.** Add `## [0.X.0] - <date>` (X even) at the
   top of `tools/vscode-iec/CHANGELOG.md`, summarizing everything in the
   pre-releases it contains since the last stable. The tagged commit must
   contain it: the workflow publishes that section as the GitHub Release
   notes (and the Marketplace shows the file), and fails if it is missing.
   - Land it on main as a CHANGELOG-only PR (no version bump needed; nothing
     publishes). If no extension code landed between the chosen pre-release
     and this PR, the merge commit is the same code — tag it.
   - If extension code *has* landed since, branch from the chosen commit,
     commit the entry there, and tag that commit (also cherry-pick the entry
     to main).
4. **Tag and push:**
   ```sh
   git tag vscode-v0.10.0 <commit>
   git push origin vscode-v0.10.0
   ```
5. **Bump main to the next odd minor** (`0.11.x` → `0.13.0` after stable
   `0.12.0`; after the first stable, `0.10.0`, main is already on `0.11.x`
   and just continues). Pre-release must stay above stable, and
   `publish.yml` refuses to publish a pre-release below the highest stable.

**Stable hotfix:** branch from the tag (`git switch -c hotfix-0.10
vscode-v0.10.0`), fix, add a `## [0.10.1]` CHANGELOG entry, tag
`vscode-v0.10.1` on the fix, push the tag. main is unaffected; land the fix
on main separately as a normal pre-release bump. CI skips the pre-release
checks for PRs into a branch other than main.

## Cut a CLI release

```sh
git tag v0.3.2
git push origin v0.3.2
```

That triggers `release.yml`: GoReleaser builds cross-platform CLI binaries
onto a GitHub Release (the tag versions the CLI via ldflags), and attaches
`logixd.zip` (`tools/logixd` with a `VERSION` file) and
`install-logixd.ps1`, the one-command installer the Logix guide points at.
logixd is source on purpose: it links the Logix Designer SDK's client, which
only the SDK install provides. The tag
versions the **Go module and CLI only**; it does not touch the extension or
HMI versions. (`release.yml` ignores `vscode-v*` tags, which GitHub's `v*`
filter would otherwise match.)

Each GitHub Release carries only its own artifact. A CLI release has no
VSIX: one built at a `v*` tag is main's package.json at that moment, which
can predate the extension's release PR and so name the wrong version. For an
offline install, take the VSIX from the latest `vscode-v*` release (stable).
In the CLI release notes, name the extension versions that go with it.

Minor release, docs: the site describes `main`, so a feature merged after the
last release carries a version mark (a `:::note[Not in a release yet]` block, or an
inline `(v0.24)` / `(v0.24 and later)`). In the release PR, grep the docs for
`Not in a release yet` and for the new minor's `v0.NN` marks
(`grep -rn 'Not in a release yet\|v0\.24' website/src/content/docs`), and
delete or reword each one. Write every new mark in one of those two forms so
the grep finds it.

Before the tag, if `quorum.releasedWire` (`quorum/wirepin_test.go`) is not
`quorum.WireVersion`, set it to that version in the release commit: the
release then ships the vote protocol, and every later version must read its
frames, so a redundant pair's rolling upgrade keeps a leader and pages
nobody (design, "Wire"; #1436).

publish.yml pins to the bump (#1578): GitHub keeps one pending run per
concurrency group, so a version bump's run can be replaced by a later push's.
Each publish job therefore checks out the commit that set the version it is
publishing (`.github/scripts/bump-commit.sh`, table-tested) before it
builds, so what reaches npm, the Marketplace and Open VSX under a version is
always the tree that version was bumped in, whichever run survives. A
package.json edit that keeps the version (a dependency bump) after the bump
commit is NOT in that version's published package: it ships with the next bump.
Runtime image (#1581): `release.yml`'s `image` job publishes
`ghcr.io/joyautomation/naut` (linux/amd64 and linux/arm64) on every `v*`
tag, built from the Release's own archives (`packaging/image/`), smoke-tested
on both arches before the push. A stable tag pushes `vX.Y.Z`, plus `X.Y` when it is the highest patch of its
minor and `latest` when it is the highest stable tag (v0.23.2 cut after
v0.24.0 leaves `latest` on 0.24.x; the job fetches every tag to know); a prerelease pushes only its own tag (`packaging/image/tags.sh`,
table-tested). After tagging: the job is green, then
`docker buildx imagetools inspect ghcr.io/joyautomation/naut:vX.Y.Z` shows
both platforms. The first push to a new package is private until its
visibility is set to public once (GitHub: Packages, naut, Package settings),
and linked to the repo through the `image.source` label. The base image is
pinned by digest in `packaging/image/Dockerfile`; bump it on purpose. CI
runs the same build without the push (the `image` job in `ci.yml`) only when
`packaging/image/`, `release.yml`, `.goreleaser.yaml` or `ci.yml` change.
A failed image job after a good Release: re-run it; it is idempotent.

Patch releases (v0.23.1, 2026-11-30): cut from the minor's tag, not from
main. Push the tag's commit as `release/v0.23.x`, cherry-pick (`-x`) only
the named fixes on a branch off it, and open a draft PR into
`release/v0.23.x` so CI (`ci-ok`) runs there (the ruleset covers the
default branch only, and CI runs on pull requests and main). Tag the
branch head on the lead's OK of that exact sha, close the PR unmerged, keep
the branch. v0.23.1 left the vote protocol's wire version at 9, so a pair
of v0.23.0 and v0.23.1 controllers upgrades one at a time.

#1013: under the Kubernetes Lease a live I/O apply is refused at validate
(`leaseModeRefusesKeep` in `internal/project/iokeep.go`), because a
replica on v0.22.0 or older drops what a live apply keeps, and a
Lease-mode replica cannot ask the others. Through every release of the
first minor series after v0.22.0 (v0.23.x, if that is next), leave it as
it is, and in that series' first release write its version here (first
release that keeps a live apply: v0.23.0). In the next minor
release (v0.24.0 then), in the release commit:

- set `leaseModeRefusesKeep` to `false` and update its comment, or remove
  it with `leaseModeKeepRefusal` and its case in `keptProblems`;
- change `TestIOKeptRefusesLeaseMode` to expect the apply to validate;
- in `guides/http-api.md`, replace the bullet "Not under the Kubernetes
  Lease, for now" with one that says an upgrade straight from v0.22.0 or
  older must deploy I/O changes, not apply them, until every replica runs
  the new build (keep the pair's bullet, "Not while a pair runs mixed
  versions");
- in `guides/live-io-configuration.md`, the same for its Lease-mode
  sentence;
- in `docs/design/redundancy.md`, the sentence naming
  `leaseModeRefusesKeep`;
- and remove this paragraph.

#1455: the first release that compacts a pair's operator-intent log
(`compactRules` in `cmd/naut/pairrun.go`, set for the pair's log and the
witness's). Before its tag:

- [ ] **The compaction bench on a real Verdin**, only with the bench
  owner's OK: not on the real-time core, nothing pinned to its cores,
  nothing else running on the bench. Build it with `GOOS=linux
  GOARCH=arm64 go test -c -tags oplogbench -o /tmp/oplog-bench.test
  ./oplog` and copy it over. Run it on one core that is not the real-time
  one, with its files on the eMMC, not a tmpfs:
  `TMPDIR=<a directory on the eMMC> taskset -c <core> env GOMAXPROCS=1
  GODEBUG=gctrace=1 OPLOG_BENCH_QUIET=130s OPLOG_BENCH_COMPACT=216000
  ./oplog-bench.test -test.run '^TestOplogCompactBench$' -test.v
  -test.timeout 2h`. Put its table on #1455. A write wait over 150 ms,
  or a tick outside GC more than 5 ms later while compacting than in the
  quiet window, holds the release.
- [ ] **Record GC tick lateness on the real Verdin (quiet):** in the same
  run's table, the quiet side of the "the same, all ticks" column (ticks
  inside GC cycles included). Over 20 ms: open an issue before the tag.
- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **The operator-intent log compacts itself** (#1455). Once all three
    members run this release, the leader drops the log entries that no
    longer decide anything (ended substitutes, cleared acknowledgements,
    undone shelves, signed-out sessions). It keeps everything in force,
    every note and checkout run, and the last 7 days. The first compaction
    waits 7 days: the 7 days count from the first time all three members
    run this release. A revert and a later re-upgrade do not restart them.
    `naut redundancy status` says "compacted through seq N" once a log
    is compacted.
  - **Upgrade the witness too.** A member on an older release holds
    compaction back. Once the log is big enough to compact and has
    waited 7 days, the leader raises `oplog-compaction-blocked` naming it:
    14 days after the upgrade at the earliest.
  - **No downgrade past compaction.** Once its log is compacted, a
    controller on an older release refuses to start ("compacted log:
    update naut, or export notes and start a new log"), and a witness on
    one answers 503 for the pair's log. The fix is to put this release
    back. Going further back needs a new operator-intent log on all three
    members, so the pair loses its acknowledgements, shelves, substitutes,
    sessions, notes and checkout runs. Run `naut notes export` first; the
    checkout runs have no export. The guide's "No downgrade past
    compaction" has the details.

After that release, remove this paragraph.

#1661: the first release with global block instances (#1668, a tag of a
block type, IEC `VAR_GLOBAL` of a block type, called by one program).
Before its tag:

- [ ] **The zero-alloc release gate (#1661):** the caller publishes a deep
  copy of each global instance on every scan that changes it. Either the
  zero-alloc publish has landed, or it is measured harmless on the Verdin
  emulation (tick lateness and GC cycles with 60 busy instances) and the
  numbers are on #1661.
- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **A block declared in a GVL is a global instance** (#1660, #1668).
    `VAR_GLOBAL T1 : TON; END_VAR` was one instance that every program
    stepped and wrote unsynchronised. It is now called by one program
    only. The others read its inputs and outputs and write its inputs;
    its outputs and internals (`T1.Q`, `T1.ET`) change only when the
    program that calls it runs. A project where two programs call it, or
    where a program that does not call it writes an output, no longer
    loads: `naut check` names both programs.
  - **A pair carries a global instance, and retain keeps one** (#1661).
    A hot takeover goes on with it, its timer moved to the new leader's
    clock. A cold takeover, a start included, resets it with the
    programs' frames. A retained one is then restored, as a `VAR RETAIN`
    local instance is (a TON, TOF, TP or PID starts over). A rolling
    upgrade's takeover is cold, as every takeover between two builds is.

After that release, remove this paragraph.

#1688: the first release where a multi-name declaration shares its
initializer. Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **`a, b : T := v` now starts `b` at `v` too, per IEC 61131-3**
    (#1688). Before, only `a` started at `v` and `b` at its type's zero.
    The FB palette already read it the IEC way, and so do the Logix
    writers. No example or doc in the repo declares one.

After that release, remove this paragraph.

The release whose conversions into REAL round to 32 bits (task
logix-real-compare). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **An integer or TIME converted into REAL now rounds to a 32-bit float**
    (`DINT_TO_REAL(16777217)` is 16777216, as on every 32-bit-REAL
    controller). Before, the result stayed exact up to 2^53. REAL values
    that are not converted (arithmetic, tags) are unchanged. A program that
    leaned on exact integers past 2^24 in a REAL should use LREAL.

After that release, remove this paragraph.

The first release whose Logix import records the programs
(`target.logix.programs`). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **Import a Logix project with several routines again.** An earlier
    import holds no record of its programs.

After that release, remove this paragraph.

The first release where `EXIT;` outside every loop is a compile error
(task check-exit-outside-loop). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **`EXIT;` and `CONTINUE;` outside a FOR, WHILE or REPEAT are now
    errors.** They used to compile, and at run time a stray one ended the
    block's whole scan (`RETURN` does exactly that, so use it if that is
    what you meant). Logix refused it at import. Remove it or put it inside a loop. No
    example or doc in the repo has one.

The first release whose Logix import names the instruction a box was and the
bit a type's BOOL is (task logix-def-source-faults). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **A new import of a Logix project writes back a lone `CPT`, a `CLR`, a
    `NEG`, a `MOD` and a type's hidden bit hosts as the controller has
    them.** They used to go back as `ADD` (or `SUB`, `MUL`, `DIV`, `MOVE`,
    `ABS`), `MOVE`, `CPT`, and plain `BOOL` members. A project imported
    before is written as it was; import again to get this. The types-only
    import (`naut logix import` without `--project`) states the bit hosts
    too, so after running it again the next write sends them.
  - **After a new import, a block with a local tag of a source-protected
    type is no longer written or downloaded without that tag**: the write
    is refused by name. Routines still go online, with `--onto` and by the
    download of a project that records its programs.

After that release, remove this paragraph.

The first release that judges a Logix name as the controller has it (task
logix-def-source-faults). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **A long tag name in a Logix program of several routines is no longer
    refused.** The import names such a tag `<Program>_<Tag>`, and that name
    was held to Logix's 40 characters; now the controller's own name is.
  - **A name that is an IEC keyword (`Retain`, `Type`, `Constant`) goes
    back to Logix as the controller has it.** The import puts a `_` after
    it (`Retain_`). A tag, program or member named that way was refused,
    and a data type or block went as `Retain_`; both now go as `Retain`.
    There is no switch: Logix takes no name that ends in `_`, so no
    controller holds one nautilus sent.
  - **Two tags that are one on the controller (`retain_` beside a
    hand-written `retain`) are refused** by `naut check --target logix`
    and by every write. So is an ST routine that names a tag called like
    a word of Logix's structured text (`if_`, `to_`).
  - **A type or block the controller would call like one of Logix's own is
    refused**: `Bool_`, `Int_`, `Dint_`, `Real_`, `Lreal_`, `String_`,
    `For_`. It went out with the underscore. A function block diagram that
    names a tag called like one of Logix's operators or literals (`and_`,
    `mod_`, `true_`) is refused too, as ladder and structured text
    already were.
  - **A write names the tags it leaves out** (`logix/tag-not-written`, a
    warning `check: disable:` can silence): tags no program names whose
    type or name Logix does not take. They were left out in silence.
    A tag left out only for a keyword in its name or its type's is
    written now, so it can be refused for a fault of its own, such as a
    string that does not start empty.
  - **Import a project again before its first whole write if one of its
    blocks is called like a keyword** (`Return_`). The project does not
    hold what the controller has in the hidden locals of such a block's
    instances, and its whole write was refused until now. In the file
    `naut logix write` makes, and in a download with `--reset-values`,
    those locals start at the block's defaults. Any other download keeps
    the controller's values of the tags it already has.

After that release, remove this paragraph.

The first release that writes an ST routine as its own text (tasks
logix-st-comments, logix-diff-st-parens). Before its tag:

- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **A structured text routine goes to the controller with its comments,
    blank lines and parentheses as written**, not rebuilt from the parse
    tree. An untouched Studio routine now compares as the same. Comments
    that start `@allow` or `@logix` are not sent.
  - **An older `logix-base.json` is read as no base** (its format is
    `1.1`, now `1.1.st2`): its project fingerprints are of the old text, so
    it could not tell who changed a routine. `naut logix write --onto`
    names the reason; import the project again, or run
    `naut logix base --accept PROGRAM/ROUTINE --from <a fresh upload>` per
    routine (it drops the old entries of ST routines and keeps the rest of
    the file; the ladder entries are refused until one accept). That accept
    takes the project's present text of the routine as unchanged, so a
    routine nobody edited is left alone and a Studio edit stays; a project
    edit made before the upgrade is not seen and needs `--overwrite`. A
    project with no `.st` file keeps its base. Until then a routine that
    differs is refused, never sent.
  - **The text of an ST routine is checked before it is written.** A
    statement whose own text does not read as the tree's tokens (a nested
    comment is one comment now, with its inner delimiters broken up) goes
    from the tree; a routine that cannot go as text goes without comments,
    with the warning `logix/st-source`.

After that release, remove this paragraph.

#1936: the first release where an outside write that lands during a scan
stands. Before its tag (v0.23.4 carries the same lines, without the one on
`to:` and `both:` members, which v0.23 does not have):

- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **A client's write that lands while a scan runs now stands** (#1936).
    A write over the API, OPC UA or Sparkplug was answered "done" and then
    overwritten by the scan it landed in, if the program assigns that tag:
    a setpoint the program clamps in place, a totalizer's reset. It now
    stands, as if made just after that scan. A program that assigns the tag
    on every scan still replaces it on the next one. Between two tasks
    nothing changes: the last commit wins.
  - **A word the program and a client both write is shared.** A client
    sends the whole word, so a bit the program set during that scan is
    replaced too, as it always was between two scans. Give the client its
    own BOOL or member.
  - **An output goes to the field as the program set it.** When a client
    writes an output while the main task scans, that scan's push carries what
    the output would have had without the write. The client's value goes out
    on the next scan if the program leaves the output alone then, so a
    client's command on an output the program never assigns can take one scan
    longer. (v0.23.4 does this only for an output the scan assigns. Its notes
    say instead: "When a client writes an output during a scan that assigns
    it, the driver gets the program's value in that scan. The client's goes
    out on the next scan if the program leaves the output alone then. As
    before, a write that lands after the logic has ended and before the push
    goes to the field for that one scan.")
  - **The same for a struct instance's `to:` and `both:` members.**
  - **Go hosts:** `Tags.Set`, `SetReal`, `SetBool` and `SetPath` follow the
    same rule. `Tags.WriteGlobal` does not: it is the programs' side.

After that release, remove this paragraph.

#1893: the first release whose Logix download plan compares the modules'
configuration. Before its tag:

- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **A Logix download that would change a module's configuration is
    refused unless you pass `--change-modules`** (#1893). The plan now
    names every I/O module whose configuration (ConfigTag, RPI,
    connections) the download would replace with the project's. That
    covers a hand-made CompactLogix 5370 L1 project, sent at the
    embedded `Discrete_IO` module's defaults, going to a controller whose
    `Discrete_IO` is configured otherwise. Such a download went through
    before. Put the controller's configuration in `target.logix.hardware`
    (re-run `naut logix import` on a full export), or pass
    `--change-modules` when the project's configuration is the one you
    mean.
  - **Download plans made before the upgrade no longer match** (#1893).
    The token now covers each module's configuration and the new flag:
    make the plan again (`naut logix deploy --download` without `--yes`,
    or Download Project… in the editor) and confirm that one.
  - **A module's I/O data is the controller's** (#1893). `naut logix
    diff` no longer compares a module's input and output data (a running
    controller's live I/O used to make its modules read CHANGED), and a
    download keeps the controller's I/O image instead of sending the one
    a hardware file was exported with, `--reset-values` or not.

After that release, remove this paragraph.

logix-two-res-lost: A Logix import no longer carries a RES or a MOVE onto a preset that would come back with a rung lost, merged, doubled or moved: two RES on one counter or timer, one RES on two block rungs, a timer's RES after its TON (that routine is now not complete, with the reason), and two MOVEs onto one preset (now each a rung that sets the preset variable, written back as it was); a MOVE onto the preset of a plain timer or counter now also goes back as a MOVE. Remove this line after that release.

logix-indexed-ton-preset: A Logix import no longer carries a TON, TOF or CTU on an element of an array the routine runs at a computed index (`ts[i]`, or `ts[2]` beside a `ts[i]`) with no MOVE onto its `.PRE` right ahead of it, whose preset the write would have overwritten with a MOVE of its own: the rung is not imported, its reason naming the rung and that MOVE, and `naut logix write` no longer crashes on an Add-On Instruction that runs a block at a computed index. Remove this line after that release.

logix-ons-storage-name: A Logix import of an export the Logix writer made keeps the names of the storage bits of its edges (`rt_nested_Start`, `ft_edges_Remote`): the writer names them after the nautilus rung, which the import names `r<number>`, so they used to come back renamed; the rung header now names the export's rung part (`@logix edge-rung nested`). The import leaves the marker off where it would give two edges one bit, and `naut logix write`'s refusal of two edges on one storage bit names the marker when one is there (a copied rung keeps it). Remove this line after that release.

#1997: A Logix import counts a MOVE that a block rung took as its preset once, as carried: with two timers on one preset, the second kept as Logix text, it is no longer also listed as not imported and the count no longer reads one too low. Remove this line after that release.

#1998: `naut logix write` writes a BOOL assigned TRUE or FALSE in a ladder rung (a tag, a bit of a word, a structure member, an Add-On Instruction's parameter) as a latch or unlatch (OTL/OTU) that holds the target while the rung is false, where it used to write a MOVE the controller's build refuses for a member; a BOOL assigned from anything else is refused by name. Remove this line after that release.

logix-acd-download-plan: the first release where `naut logix download` of an
ACD needs its plan. Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line, first (before #1986's):**
  - **BREAKING: `naut logix download --yes --confirm NAME project.ACD` no longer
    downloads in one command.** Restore and commissioning scripts are affected:
    they now get the plan and the command that confirms it, nothing sent, exit
    status 1. It takes two commands:
    `naut logix download --project DIR project.ACD` prints what the controller
    would lose and a token, and
    `naut logix download --yes --program-mode --project DIR --confirm NAME --plan TOKEN project.ACD`
    sends it, within 15 minutes. It now refuses a safety controller or a safety
    project outright, and pending online edits unless you pass
    `--discard-edits`; `--replaces NAME` replaces a project of another name.
    What was on the controller is kept as an ACD, and the command says where
    (`--keep DIR` to choose). A download to a controller with no project has
    not been tried on a real one.

After that release, remove this paragraph.

#1986: the first release where a one-file Logix download confirmed by
flags needs its plan. Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **BREAKING: `naut logix deploy --download --yes --confirm NAME` without
    `--plan` no longer downloads** (#1986). Scripts and pipelines that download in
    one command are affected: they now get the plan and the command that
    confirms it, nothing sent, exit status 1. Run `naut logix deploy
    --download` first, read the plan, then run the command it ends with
    (`--confirm NAME --plan TOKEN`). VS Code's Download Project is unchanged.

After that release, remove this paragraph.

Lost timer and counter values (`naut logix import`): a TIMER or COUNTER carries its PRE where a TON, TOF or CTU runs it, so an element no call runs (one only read, one nothing names) lost its PRE, and a counter lost its ACC, without a word: a write gave the controller 0 and the diff said CHANGED. The import now notes each such tag once, naming the elements and values (`Ts (TIMER[2]): the export's PRE[1]=500 (no TON, TOF or CTU runs that element) is not carried, so a write gives the controller 0`), for program and controller tags and for an Add-On Instruction's locals (where each new instance starts with 0). A program's plain TIMER that no rung runs is the exception, in a ladder program only (an ST or FBD program keeps the note): it is now a tag of the project (`Main_Tp`, a TON with `init: { PT, ET }`, as a controller TON is), so its PRE and ACC are carried, the diff says SAME and a write gives them back, with no note (a COUNTER, or an array, is still noted). Otherwise nothing changes in what is written; a tag that loses nothing gets no note. Remove this paragraph after that release.

Program-scope structure tags with start values (a Logix program of one routine in a project of one program): the import makes a program's structure tag (and an array of structures) whose export value is not all at its type's start a tag of the project, `<Program>_<Tag>` in `tags/logix.yaml` with `logix: { program: <Program> }`, and records the program as `target.logix.program`, so its start values are carried, `naut logix diff` finds the untouched import SAME, and `naut logix write` and a deploy put the tag back in the program with its values. Before, the program declared it `VAR`, which starts at zero: the diff said CHANGED and a write zeroed it. A project imported before still has the `VAR`: import again (into a fresh directory if you edited the programs) to get the tag. A structure whose values are all at the start stays the program's `VAR`, and in a project of more than one program the structure still starts at zero, now said by name in the import's notes. A program's array tag of an elementary type (BOOL, SINT, INT, DINT, REAL, ...) with start values is carried the same way; an array of strings, of TIMERs, or of two dimensions stays the program's `VAR`; a program of one FBD routine carries them too (the FBD writer writes a program tag's start values as the ladder and ST writers do, so the diff finds the untouched import SAME and a write puts both back in the program with their values). Remove this paragraph after that release.

A rung that counts and ends in a ( RETURN ) with a reset pin (`A k:CTU(PV := 3, R := B) ( RETURN )`) is now written with the reset ahead of the rung that holds the TND (`CTU; RES; XIC(k.DN)TND`); it was written behind it, so once the counter was done the TND ended the routine before the RES and the controller never reset where nautilus did. The import reads that order as the reset pin and gives it back; a RES behind a rung that ends in a TND is no longer folded into the pin (it does not run on the controller once the counter is done) and is reported as not carried. Write the project again to get the new order. Remove this line after that release.

A program variable's description (a Logix tag's, a TIMER's, a COUNTER's, any local's) is its declaration's trailing comment, every line of it: `naut logix import` writes all of it (it wrote the first line), and `naut logix write` gives it back in a ladder, ST or FBD program, so the diff of an untouched import says SAME where it said EQUIVALENT-TEXT; editing or deleting the comment changes or removes the description in the write. A description a comment cannot hold (an unpaired `(*` or `*)`, a line with blanks at its ends, one starting with `@`) keeps its first line and is noted by tag name. A hand-written `.ld` or `.st` with a trailing comment on a declaration now gives that tag a description. The same holds for an Add-On Instruction's parameters and local tags (ladder and ST logic; an FBD body is imported with them, and written from the export's own definition as before). An Add-On Instruction that differs from the controller in a description alone is still named and never sent. Re-import to get the whole description. Remove this line after that release.

The plan of a download of the whole project now names every Add-On Instruction and every data type of the controller's that it takes away ("DROPPED from the controller by the download"): before it named the Add-On Instructions only, as a pile of their tags and routines, and never the data types; `naut logix diff` already named each. Remove this line after that release.

#1999: `naut logix write` gives a tag to every name in a ladder or diagram program's variable list (`VAR A, B : BOOL; END_VAR`, also over several lines, in a program, a block's parameters and locals); it used to write only the last one's tag and say nothing. Deleting one name of such a list in the editor removes only that name and keeps the declaration's type and initial value. Remove this line after that release.

An imported structured-text routine now spells a member named like an IEC keyword as its declaration is (`Constant.To` is `Constant_.To_`), where it used to leave it, so `naut check` failed; a word inside a comment or a string literal is no longer respelled, and `naut logix write` gives back the controller's text. Re-import to get it. Remove this line after that release.

A user-defined type with a member of a type nautilus cannot declare (an Add-On Instruction's, a source-protected one), and an Add-On Instruction with a local tag it left out (a CONTROL no rung names), now says so in the project (`@logix not-carried`), and every write that would send the type or block (`naut logix write`, a deploy, a download) is refused naming it, the member and its type; it used to be written one member short with exit 0. A write of routines only (`--onto`, an online edit) is not affected. A project imported by an earlier release has no note, so a write still sends the type or block short until it has one; a re-import overwrites edited programs, so import into a fresh directory and copy the `@logix not-carried` line over, or add `(* @logix not-carried: "Name : Type" *)` by hand directly above the STRUCT (or the block). Remove this line after that release.

A ladder or ST `out => tag` of a builtin's integer output with no declared width (LOCAL_TIME's YEAR, a counter's CV) into a SINT, USINT or INT now stores what `tag := fb.out` does, the value cut to the tag's width; it used to store it whole, a value the tag cannot hold. What check accepts is unchanged. Remove this line after that release.

#1894: the first release where a tag-value write to a running Logix
controller needs `target.logix.writes`. Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **BREAKING: tag-value writes to a running Logix controller need
    `target.logix.writes: allowed`** (#1894). A set-value through `naut
    logix serve` (VS Code's live values, the Live Values panel, a mimic,
    any client of its API) and `naut test --target logix` (each test
    writes its inputs' seeds and its given values) were open before. Now
    they go only where the project's `nautilus.yaml` says `writes:
    allowed`, to the controller at its `target.logix.host` (slot, port);
    otherwise they are refused, nothing sent (409 in the editor, exit 4
    from `naut test`). A `naut logix serve` without `--project` is
    read-only. The same key already gates online edits and mode changes
    (#1795).

After that release, remove this paragraph.

#2000: `naut logix write` copies a ladder `LOCAL_TIME` call's `PIN => tag` outputs right after its clock read (MOVE, and a DIV by 1000 for MILLISECOND), so a rung that is false leaves the tag alone; it used to write the clock read and drop the copy without a word. A target the data box `{ tag := out }` would refuse (a BOOL, a SINT or INT, a number or expression, MILLISECOND into a REAL), an output the instance has not, an input and an ST `lt(YEAR => D)` are refused by name. Remove this line after that release.

#2001: `naut logix write` and the variables panels read a declaration whole, up to its `;`, so a name, its colon, its type or a comma on another line is no longer dropped without a word; a panel deletes only a declaration it can cut on its own line and says why when it cannot. Remove this line after that release.

#1912: the first release where the Logix writer writes a mid-rung coil
and checks the right rail. Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **A ladder rung that ends in a contact or a compare, or whose branch
    at the right end has a leg that does, is refused for Logix
    (`logix/rail`)** (#1912). `A B`, `A c1:CTU(PV := 2) B` and
    `A [ B | t:TON(PT := T#1S) ]` were written before, and Logix
    Designer refused to build them (an input instruction at the right
    rail). End the rung or the leg with a coil, or drop the condition.
    In the same release a coil mid-rung or in a leg is written for Logix
    (it was refused).
  - **A timer in a branch leg ahead of the rung's last element now passes
    its done bit on for Logix** (#1912). In `A [ t:TON(PT := T#1S) | B ]
    { N := 3 }` the writer used to drop `XIC(t.DN)` from the leg, so on
    the controller the MOVE ran on A alone, not when the timer was done
    as nautilus runs it. Re-exporting such a rung changes its logic on
    the controller, to match nautilus.
  - **Two one-shots that would share one generated storage bit are
    refused for Logix (`logix/name`)** (#1912). The names are
    `rt_<rung>_<tag>` and could collide: rung `r` with `( P a_X )` and
    rung `r_a` with `( P X )`, or a tag named like a repeat (`X_2`).
    Before, both were written onto one bit and each saw the other's
    edge. Rename the rung or the tag.
  - **`naut logix import` keeps a coil mid-rung or in a branch leg where
    it is** (#1918). A Logix rung with a coil ahead of more logic, or a
    branch of output legs, used to become several nautilus rungs (`r3`,
    `r3b`, `r3c`); it is now one rung, as in Logix. Re-importing an
    export changes those `.ld` files, and some rungs kept as Logix text
    before (`split-prefix`) are now ladder. A rung that still splits
    around a timer, an Add-On Instruction call or an edge coil splits as
    before, and so does every rung with an OSR or OSF.
  - **`naut logix import` keeps an OSR or OSF's storage and output bits**
    (#1921). `XIC(Go)OSR(Store,Pulse)` used to fold into an edge contact
    `+Go` on the rungs that read `Pulse`, both tags dropped and a
    generated `rt_…` bit written back in their place. It is now the rung
    `Go ( P Pulse ) ( Store )` (OSF: `( N Pulse )`), the header naming
    the storage bit (`@logix OSR Store`), and it writes back as the same
    OSR. Re-importing an export changes those `.ld` files and their
    tags. Only the helper rung the writer names itself (`rt_…`, `…_Q`
    for that very edge, nothing else naming either bit) still folds. A
    one-shot whose storage bit another instruction writes (directly or
    through an alias), an Add-On Instruction parameter, or a bit a
    variable index picks keeps its Logix text. The writer refuses to
    fold a carried one-shot whose storage bit something else in the POU
    now writes, naming that write.

After that release, remove this paragraph.

`naut logix write` now refuses by name and source line the 25 words Logix refuses as the name of a tag, type, block, parameter or local (`if_`, `return_`, `and_`, … `mod_`), where it used to send them and let the controller's import fail without a line, a type called like one of Logix's own (`Timer` or `Counter` with members other than the import's stand-in, `Int`, `Real`, `Bool`, `String`, `Dint`, `Lreal`) and a block called like one of those, `Time`, `Sint`, `Lint`, `Uint` or an instruction the writer emits (`Xic`, `Ons`, `Move` …). A type's member may be any word: a member `Mod_` or `And_` is written as `Mod` and `And`, and a project imported from a controller with such a member now writes back the same (it used to be refused, and the type kept as the controller's). `TRUE` and `FALSE` stay refused for every name (Logix takes them as a name; nautilus does not, since `TRUE` is a literal here). A program's own tag called one of the 25 words is refused whenever the tag is written, however it is named. A hand-written project that named a tag, type, block, parameter or local like one of the 25 words is refused until it is renamed. Remove this line after that release.

#2024: the first release where `naut logix import` checks its own ladder: it writes each imported ladder routine and Add-On Instruction back through the Logix writer, up to three times, and compares every rung with the export's. A rung that does not come back as the controller has it (a one-shot at the rung's end, a renamed edge bit, XPY or SQR, a CMP of two types, a split past a one-shot) is now kept as its Logix text, or as a comment, where it used to come in as ladder that writes back changed; a routine the writer refuses comes in as not complete. Re-importing an export can change those `.ld` files. An import writes its ladder back once more, and once again after any rung it keeps (on the largest test export, under a second of about 50). Structured text and function block diagram routines are not checked. Remove this paragraph after that release.

An Add-On Instruction written in structured text goes to the controller as its own text, as a program's does since #1968: its comments, its layout and the parentheses its author wrote, where `naut logix write` gave it back as the tree's text (every operation in parentheses, no comments). `naut logix diff` of an untouched import now says SAME for the block's routine, where it said CHANGED (`ST has 6 tokens in the upload, 8 in the project`) or EQUIVALENT-TEXT (comments), but only when every statement can go as its own text. A statement the tree writes otherwise (a `NOT` beside an `AND` or `OR`, `MOD`, a unary minus beside an operator, a comparison beside a comparison, a block call the importer respelled) keeps the tree's parentheses, and a body with one still reads CHANGED, as before. The `ENO := TRUE;` an import puts ahead of a block that has an EnableOut is never sent. A controller that holds the text an older naut wrote for a block (parentheses round every operation) reads EQUIVALENT-TEXT for it, and a project imported by that naut is not refused for it: the plans take what it recorded as nobody's change. A block's text that no longer reads as the tree says (a control character in a comment, say) goes out as the tree's, with the `logix/st-source` warning, as a program's does. Remove this line after that release.

`logix-base.json` names the controller it was made from (`controller`, and `processorType` for the message): `naut logix import` and `naut logix base --accept` write them, and a plan (`write --onto`, an online edit, a download) refuses an upload of a controller of another name, saying which two; the processor type is never judged. A renamed controller: `naut logix base --controller CONTROLLER --from UPLOAD.L5X` (without `--accept` it restamps and changes nothing else; with `--accept` it does both). A one-routine project's preset record is stamped too, by every verified download or online edit, and an online edit that reads a record of another controller's name does not believe it: it judges as with no record (a preset the project and the controller differ on is refused) and says so in one line naming both; a verified download or online edit records the presets for the controller it reached. A base without the fields works as before, and takes them at the next `base --accept` (or the next verified download or online edit of a one-routine project, which does not name a record while an online edit keeps a tune in it: it is named when every entry was read from this controller, or by `naut logix base --controller`), which says so. An older naut that writes the file (a write, a send, a settle, `base --accept`) drops the name without a word, and the base is unchecked from then on. Remove this line after that release.

A rack point a ladder names directly (`Local:1:I.Data.4`) gets an alias tag in the tag file, named `Local_1_I_Data_4`. When the export has a controller tag of that name, `naut logix import` used to fail whole (`tag "Local_1_I_Data_4" generated twice`); a program tag of one routine's program that the routine names left that routine incomplete (`duplicate declaration`); other program tags and a block's locals imported as they do now. The alias now takes the first free name (`Local_1_I_Data_4_2`, `_3` ...) beside a controller tag, a name a program of several routines gives its tags (`<Program>_<Tag>`), or a tag of a one-routine program whose routine names the point; every name is chosen once for the whole export (rack points sorted by operand, a point whose plain name is free keeps it), so it is the same in any order of the rungs and in a one-routine import. One note names the rack point, the tag and the alias; the tag keeps its name. An alias tag of the export for the point named `Local_1_I_Data_4` or `Local_1_I_Data_4_n` (the one `naut logix write` adds) is the alias: its name, no note, no new tag, so the import of what naut wrote names the alias as before. A project imported before with the plain name and the controller gaining that tag later is renamed at the next import the same way. The untouched import reads as it does with no clash: the rung's rack point comes back as the alias tag's name (the diff says CHANGED for the routine and the alias tag, `write --onto` refuses nothing), as for any alias the import makes. Remove this line after that release.

#2028: `naut logix write --onto` of an untouched import is no longer refused for a module only the project holds at the import, such as the Local module the writer gives a project imported from an export with no modules: the import records it, and the write keeps it as the controller has it while neither side changes it. Any other item only the project holds (a type, an Add-On Instruction, a program) is refused, as before. A project imported before needs a fresh import for that. Remove this line after that release.

logix-keep-en-helper-name: A Logix import of an export the Logix writer made keeps the names of the enable helpers of its Add-On Instruction calls (`en_start_g`), as it does an edge's storage bits: the call rung's header names the export's rung part (`@logix en-rung start`), only where the writer would otherwise name the helper after the import's rung. An `en_` tag that anything else in its scope names (structured text, another rung or program, a diagram, an alias), that is declared otherwise than the writer declares it (a description, Read Only, Constant, a controller tag; its value at the upload does not matter) or whose rung has a comment no longer folds into its call: its coil rung stays and the call binds it by name, so the routine comes back as it was in one self-check (it used to come back renamed, or, with two such helpers in a routine, not complete). The self-check's split rule now takes S:V, S:Z, S:N, S:C and S:MINOR for the flags an instruction sets, and no longer S:FS: a split rung that reads the first-scan flag is complete again. A project whose import wrote `@logix edge-rung` or `@logix en-rung` needs this release or newer: an older naut refuses the rung with "is not key: value". Remove this line after that release.

logix-copy-read-same-rung: `naut logix write` refuses a ladder rung in two orders the controller runs otherwise than nautilus (rule `logix/rung-order`). First, a call's `Out => t` is copied on a rung after the rung, so an element later on the same rung that names t (a contact or compare, a box, another call's input, a branch or a coil after the call, the rung a TOF or CTU continues on; t by any road: a member, bit or element of it, the structure it sits in, an element at an index a tag gives, an alias) saw on the controller the value of the scan before, where nautilus sees the call's new one; and the copy itself took a store into the output it copies made later on the rung (`k.CV := 0`, `q.N := 0`). Another member, bit or literal element of the same structure, word or array is other storage and passes. Second, a preset, a TONR reset or an edge's one-shot the writer sets ahead of the rung read what the rung writes or copies ahead of its element before that write. A read, ahead of a block on its rung, of what such a rung sets is refused too, since logix-ctr-done-reset-scan (below). Such a project is refused at its next write, the rung named, until it is rewritten: read the block's own member there (`q.N`, `t.ET`), write it on a rung after this one, or move the read, or the write, to a rung of its own. A whole write, `write --onto`, an online edit and a one-routine write refuse it alike. A call's Output and InOut operands count as written, its Input operands as read. `naut logix import` no longer folds such a copy, preset or edge (a preset MOVE whose source the block's rung writes ahead of the block used to fold, and nautilus then read it after that write; so did a copy whose output the rung stores into after the call; so did an edge's one-shot on a tag the rung writes ahead of the edge's contact, which the self-check then kept as Logix text): each stays a rung of its own, a one-shot with both its bits, and the routine stays complete. A TONR reset whose contact the TON's rung writes ahead of the timer stays not complete, as before, now with that reason. Remove this line after the release.

logix-ctr-done-reset-scan: `naut logix write` refuses (rule `logix/rung-order`) three more rungs the controller would run in another order than nautilus. A counter whose reset reads what its own call writes (`R := k.Q`, `R := AND(k.Q, F)`), or a copy of the output of a call ahead of it on the rung (`q:Tally(Pass => B) k:CTU(R := B)`; the way out is `R := q.Pass`): the reset rung runs after the count and resets in that scan, where nautilus reads R at the call and resets a scan later. A read ahead of a block of what the rung set ahead of it writes: a preset (`GT(k.PV, 2) k:CTU(PV := D)`, `GT(t.PT, T#1s) t:TON(PT := TD)`) or a TONR's reset (`/t3.Q t3:TONR(..., Reset := B)`, `GT(t3.ET, ...)`): the controller reads the new preset or the reset timer, where nautilus reads them as they were before the call. The text names the rung, the read and the write; the way out is a rung before this one that reads the value into a tag this rung uses (`k.Q ( kq )`, then `R := kq`). A reset by another counter's done bit called ahead of it still passes. `naut logix import` no longer folds the mirror shapes: a counter's RES on its own done bit (`XIC(k.DN)RES(k)` right after the CTU) and a TONR reset whose TON rung reads the timer ahead of the TON are said, with what to do, and their routine is not complete; a preset MOVE whose block's rung reads the preset ahead of the block becomes a preset variable (`{ T1_PRE := i }`, `PT := TO_TIME(T1_PRE)`), complete and written back the same. Remove this line after the release.

logix-ctr-reset-scan-b: **Already-imported projects change on their next write: a counter's reset that was `RES(k)` is written as `CLR(k.ACC)OTU(k.DN)`, and `naut logix diff` shows the routine CHANGED there.** A project imported before this release has `R := B` on the CTU and no mark, so the writer writes its own form: write the project again and read the diff before the download. To keep RES, put `(* @logix reset: RES *)` on the counter's declaration; a new import puts it there for each counter it found reset with RES, with one note per routine naming them. Why: Logix RES clears the counter's count-up bit too, so an input still on at the reset counts once more on the next scan, where nautilus's R does not; CLR of the count and OTU of the done bit leave that bit as the count set it, which is what nautilus does. The reset rung also moves: right after the counter's rung, ahead of what continues it (`XIC(k.DN)…`), where it used to come after those rungs, so they read the counter as reset in the scan of the reset, as nautilus's call does. A reset by a held copy of a call ahead of the counter on its rung is refused (`logix/rung-order`, above); `R := k2.Q` of a counter called after it and `R := F` with `( F )` behind it now pass. `naut logix import` folds a reset only on the rung right after the CTU, in either form, a counter of an array too (where the writer's pair does not fold, or a RES of its declaration folds, the pair stays the logic it was, as before); a reset after the rungs that continue the counter is said, with what to do, and the routine is not complete; that is also what an earlier nautilus wrote, so a controller it downloaded imports not complete until this release has written and downloaded the project once. `@logix reset: RES` on a counter no rung resets warns (`logix/reset-unused`, which `@allow` silences); on another type it is refused. Remove this line after the release.

logix-timer-self-reset: `naut logix import` carries a timer that resets itself, `XIC(a)TON(t,?,?); XIC(t.DN)RES(t);` (the RES right after the TON's rung, by the timer's own done bit alone), as `a t:TONR(PT := …, Reset := t.Q)` with `(* @logix reset: after *)` on the timer's declaration, and `naut logix write` puts the RES back right after the TON's rung, so import then export changes nothing; it was a comment and the routine not complete before. It stays a comment, with the reason, when another bit or timer resets it, when the RES is not alone on its rung or right after the TON's, when a second RES or a write of the timer's done bit or time exists, or when any rung but the TON's own after the call reads the timer: this routine, another routine or program, or a source-protected one that may. A project written without the mark is written as before (the RES ahead of the TON). With the mark, a Reset other than `t.Q`, or a rung anywhere else reading the timer, is refused by `naut logix write` (`logix/reset-after`): move the read onto the TON's rung after it, or delete the mark. On the controller the done bit is on only between the TON and the RES; in nautilus it is on for one scan, which a tool outside the routine (an HMI, another task) reads (measured on a controller): the import says so, once per routine. A Logix-dialect TONR that resets itself (`Reset := t.Q`, also the RES-ahead form) now has the controller's period, one scan shorter than before, because the TONR starts again in the call that resets it, as a TON after a RES does: a simulation or test that counted its periods moves. `@logix reset: after` on a timer no rung resets warns (`logix/reset-unused`); on a counter it is refused, and `RES` on a timer likewise. Remove this line after the release.

logix-st-ctud-reset-recount: **A project a controller already holds changes on its next write: every ST call of a CTU that passes `R :=` is written with seven more lines (a second `CTUD(k)`, under an IF), so `naut logix diff` shows the routine CHANGED there; and a program that writes `k.CU := A;` outside a call of a counter that a call resets, or of a `VAR_EXTERNAL` counter, is now refused (`logix/fb-pin`), where it was written.** Write the project again and read the diff before the download (checked: against an upload of what the earlier writer wrote, the routine reads CHANGED, `ST has 35 tokens in the upload, 88 in the project`); for a refused program pass CU in the call (`k(CU := A, R := B, PV := 3)`). Why: a reset clears the Logix CTUD's edge memory, so a CU still on when the reset drops was counted again on the controller, where nautilus's CTU does not count it (Echo E3). On that scan the written call now counts once with Reset off and counts it back down with a rising CDEnable (Echo E5-E10), and the undo reads CUEnable as the last call's CU, which a write outside a call would break. Between the two calls an HMI, a MSG or another task can read ACC 1 (DN 1 with PV <= 1), and `k.CD` reads 1 until the next call with R. Remove this line after the release.

The release with #2042 (the left-out pins of an ST call of a TON, TOF or CTU).
Before its tag:

- [ ] **The release notes' "Upgrading" section carries these lines, in this order:**
  - **A timer or counter that never ran on the controller now runs after the next
    download. Look at what it drives before you confirm the download.** A pin an
    ST call leaves out (`t.IN := x; t(PT := T#1S);`, `c.CU := x; c(PV := 3);`) was
    written as 0 after the statement that set it (`t.TimerEnable := 0`,
    `c.CUEnable := 0`), so the Logix timer or counter never ran where nautilus's
    did. Now the pin keeps what the earlier statement put there. A left-out `R`
    of a CTU is no longer written as `c.Reset := 0` either, so a counter that an
    earlier call reset stays reset. An explicit `IN := FALSE` or `R := FALSE`
    still writes 0.
  - **A second call of one instance without IN no longer resets the timer on
    every scan.** `t(IN := x, PT := T#1S); t();` wrote `Reset := NOT (0)` for the
    second call; it now reads the member the first call set.
  - **`naut logix diff` shows the change** on an unchanged project as a CHANGED
    routine near `.TimerEnable := 0`, `.CUEnable := 0` or `.Reset := 0`: write the
    project again and read the diff before the download.
  - **The member keeps the last value written.** If the statement that set the
    pin is later taken out of the project, the controller may still hold 1 where
    nautilus starts at FALSE.
  - **`naut logix import` keeps an Add-On Instruction instance's stored value**
    for an input an ST call passes its own parameter for (it came back at the
    parameter's default), and a block's ST body gets its locals' stored values as
    a ladder body did. A TIME literal bound to a block's input in a ladder call is
    refused with a text that says what to write.
  - **A write can now refuse a project that wrote before: a ladder timer or
    counter called on two rungs with two presets.** Logix keeps one preset, so
    one rung ran on the other's (`T#60S` and `T#5S` both ran on 5000). A literal
    on one rung and a tag on the other counts as two. Give both calls one
    preset, or declare a timer or counter for each call. The same preset
    written two ways (`T#5S`, `T#5000MS`) still goes.

After that release, remove this paragraph.

logix-online-new-program-tag: an online edit of a recorded project (`naut logix
deploy --online`, the editor's online plan) can make a new program tag. It must be
a tag of the sent routine's own program, and the routine must name it. It goes
with its initial value. Only a type and routine language measured on a
controller qualifies (`onlineNewTags` in cmd/naut). In this release that is a
BOOL, SINT, INT, DINT, REAL, LREAL, TIMER or COUNTER of a ladder routine; a BOOL,
DINT or REAL of a structured text routine; and in a function block diagram a BOOL,
a REAL, and the tag of a timer, math, compare, select, one-shot, boolean, set or
reset block. Every other new tag still needs a download, as before.

Verify then compares the new tag's type. It compares the value too, unless a
routine writes the tag. A preset no logic writes, and a block's input no wire
drives, are compared all the same.

The plan's text and its refusals changed. A new tag the edit does not make is
listed under NOT sent with why. The refusal reads "not on the controller, and
this online edit does not make it". A new program tag named like a controller
tag is refused when something else of the program reads the controller's tag.
That is a routine not sent (by its text on the controller, whatever its file
declares), a routine naut cannot read, a MESSAGE's configuration, or the sent
routine itself. Controller tags, arrays, aliases, constants, data-type and
Add-On Instruction instances are never made online. A tag the edit made stays
on the controller when the edit is taken back in Studio. Nothing deletes one
online. Remove these three paragraphs after that release.

## Guard rails

The extension's channel logic lives in two scripts that every workflow
shares: `.github/scripts/vscode-registry-versions.mjs` reads the highest
pre-release and highest stable version on each registry (Marketplace:
`vsce show --json`, a version is a pre-release when its properties carry
`Microsoft.VisualStudio.Code.PreRelease = "true"`; Open VSX:
`/api/v2/-/query?includeAllVersions=true`, per-version `preRelease` — its
`latest` alias is *not* stable-only), and `.github/scripts/vscode-channel-guard.sh`
applies the rules below. Run the guard locally to see what CI would decide:
`.github/scripts/vscode-channel-guard.sh sync 0.11.0 0.0.0`.

- `version-sync` (in `ci.yml`) fails any push/PR where npm has a higher HMI
  version than `hmi/package.json`, or, per extension channel:
  - a registry's highest **pre-release** is above main's package.json, or
    main's package.json has an even minor;
  - a registry's highest **stable** is above the highest `vscode-v*` tag
    (no stable and no tags yet → passes).
- `publish.yml` re-checks before publishing a pre-release, and also refuses a
  version below the highest stable ("bump main to the next odd minor").
- `vscode-stable.yml` refuses a tag that is not `X.Y.Z`, has an odd minor, or
  is below the highest stable on either registry. A tag equal to a
  registry's stable means that registry already has it (a rerun after a
  failure) and it is skipped.
- A registry that cannot be read (the Marketplace gallery API times out for
  stretches) is a warning, not a failure; publishing then relies on
  `--skip-duplicate`. Open VSX publishes even when the Marketplace step
  failed; rerun the job to retry the Marketplace.
- Recovering from out-of-band drift: pre-release — bump main's package.json
  past the registry version and merge; stable — tag the version that was
  published (`vscode-v<that version>`) or publish past it from a new tag.

## Registry credentials (Settings → Secrets and variables → Actions)

- **VS Code Marketplace — Trusted Publishing (OIDC), no secret.** On
  marketplace.visualstudio.com/manage, publisher `joyauto` → **Trusted
  Publishing** holds two policies: repository owner `joyautomation`,
  repository `nautilus`, workflow **`publish.yml`** (pre-release) and
  **`vscode-stable.yml`** (stable), environment empty. The jobs have
  `id-token: write`, and `.github/scripts/vsce-publish.sh` runs
  `vsce publish --oidc`.
- **`VSCE_PAT`** (secret) — the Marketplace fallback while Trusted Publishing
  settles: vsce-publish.sh uses it, with a warning, only when the OIDC publish
  fails. Azure DevOps org `joyja0136` (the Microsoft Account context that owns
  `joyauto`), Personal Access Token scoped to that org with Marketplace →
  Manage, expires about 2027-10-29; `verify-pat.yml` checks it. Global PATs
  end on 2027-01-27 (Microsoft postponed it from 2026-12-01). Delete the
  secret once a pre-release and a stable have published over OIDC (#460).
- **`OVSX_PAT`** (secret) — Open VSX. Eclipse Foundation account + signed
  Publisher Agreement, `joyauto` namespace, access token.
- **npm — OIDC, no secret.** On npmjs.com, the package's Settings → Trusted
  Publisher must point at repo `joyautomation/nautilus`, workflow
  **`publish.yml`** (npm verifies the workflow *filename*; it was previously
  configured for `release.yml` — update it or CI publishes will be rejected).
  Repository **variable** `PUBLISH_HMI` = `true` arms the publish step.
- **`@joyautomation/nautilus-hmi-3d` (`hmi-3d/`), the same way, with its own
  variable `PUBLISH_HMI3D`.** Trusted publishing is set on the package's own
  npmjs.com page, which exists only once a version is published, so the
  FIRST version (0.1.0) is published by hand from the merged commit:
  `cd hmi-3d && npm ci && npm publish --access public` (prepublishOnly runs
  `npm run package`). Then on npmjs.com set its Trusted Publisher to repo
  `joyautomation/nautilus`, workflow `publish.yml`, and set
  `PUBLISH_HMI3D` = `true`. From then on a version bump on main ships it.

## Validating changes to the pipeline

`ci.yml` runs `goreleaser check` on every push/PR, so a broken
`.goreleaser.yaml` fails a normal CI run rather than a tagged release. To dry
-run a full build locally without publishing: `goreleaser release --snapshot
--clean`.

The first release whose Logix import keeps an ONS rung as Logix text when
anything else names its storage bit (task logix-ons-shared-bit). Before
its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **Import a Logix project with one-shots (ONS) again.** An earlier import
    turned an ONS into an edge even when another rung, routine, program,
    alias or a COP or MOVE over its word also used its storage bit, and
    the edge no longer held the one-shot off. `naut logix diff` against the
    controller's export shows such a rung as CHANGED.
  - **Importing again also keeps each ONS's storage bit** (task
    logix-ons-storage-carry). The rung's header names it,
    `(* @logix ONS Run=Os1 *)`, and the Logix writer writes the ONS on that
    bit, so a routine with one-shots no longer needs a new tag, which an
    online edit refuses. A project imported earlier reads as before, with
    generated storage tags, until it is imported again.
  - **A one-shot of a whole condition now runs in nautilus** (task
    logix-ons-fold-split): importing again turns a mid-rung ONS that drives
    anything but one OTE (a MOVE, a latch, a timer, a counter) from Logix
    text into an R_TRIG on the rung, where the writer gives the rung back
    exactly. A project imported earlier keeps the text until it is imported
    again. An older `naut` refuses a project imported by this one
    (`R_TRIG is not in the Logix v1 subset`), so update every machine that
    works on it first.
  - **What an import calls carried now passes `naut check`** (task
    logix-negative-constant): importing again carries a negative constant
    in a data box (`MOVE(-1,n)`) as a typed literal, `DINT#-1`, and keeps any
    rung nautilus cannot compile, such as a BOOL moved into a number, as its
    Logix text with the reason, where it used to break the whole program.

After that release, remove this paragraph.

The first release whose Logix writer keeps an input a ladder call leaves
out (#1977). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **An input a ladder call of a function block leaves out now keeps its
    value on a Logix controller**, as it does in nautilus. The rung used to
    pass a literal 0 there on every scan; it now passes the instance's own
    parameter (`Hold(h1,run,h1.Wait)`), so the next diff, online edit or
    download shows those rungs as changed. A controller that ran the old rung
    still holds the 0. `naut logix deploy --download` of a project's program
    puts the project's value in its place where the 0 is certain to be the
    old rung's (the call is the first thing on its rung, in a routine that
    runs whole on every scan), and its plan lists each such input and each it
    leaves. **Use
    that download as the first deploy after upgrading:** an online edit, and
    a download onto an imported project, write no such value, only name the
    inputs that keep the 0, and once an online edit has replaced the rung a
    later download keeps the 0 too. An instance inside another block's body
    (a local of that block) is not set, since naut cannot read it there. The
    plan of the first download over the old body names each such input; no
    later plan shows it while the value is still held, so note them before
    confirming. Set each in Studio, on the instance, or give the tag a new
    name, so that the whole instance starts at the project's values (the
    download removes the old tag). For a program's own instance, set single
    values with *Set Live Value…* in VS Code or
    a POST to `/api/tags`, on `naut logix serve --project .`, which names
    program Main's tag `h1` `Main_h1` (so `Main_h1.Wait`); a block's local is
    not reachable that way. Serve writes only to
    the project's own controller, `target.logix.host`, and only with
    `target.logix.writes: allowed`.

After that release, remove this paragraph.

The first release whose Logix ladder calls pass only the Required
parameters (task logix-required-false-ladder). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **Import a Logix project again if a ladder rung calls an Add-On
    Instruction with as many inputs that are not Required as outputs that
    are.** The import took that call's operands for the wrong parameters and
    said nothing, so `naut run`, tests and simulation computed with the wrong
    values. The controller was not affected: the rung was written back as it
    came. The writer now refuses such a project by name until it is imported
    again. Other calls of a block with an input that is not Required, or an
    output that is, came in as Logix text, which nautilus does not run;
    importing again brings them in as calls.
  - **A call of an Add-On Instruction with an FBD body now stays Logix text
    when it is behind a condition, or behind a call nautilus continues from.**
    It came in as a call that nautilus ran on every scan, where the controller
    skips it, or as one that did not compile.
  - **`naut check --target logix` refuses a ladder call you wrote that binds an
    input that is not Required**, or whose rung's power lands on one. It passed
    before, but no Logix build accepts the rung it wrote.

After that release, remove this paragraph.

The first release whose Logix copy rungs hold their target while the call is
skipped (task logix-copy-rung-false). Before its tag:

- [ ] **The release notes' "Upgrading" section carries these lines:**
  - **`Out => tag` on a ladder call behind a condition no longer writes its
    tag on a Logix controller while the condition is false**, when the block's
    `ENO` is marked `@logix enable-out: true`. nautilus always left the tag
    alone then; the controller copied the output on every scan, over
    anything else that wrote the tag. The copy rung now reads the call's
    `EnableIn`, so the next diff, online edit or download shows those rungs as
    changed. Every other copy rung keeps its text. An online edit takes the
    change in a program; inside another block's body it needs a download.
  - **A project imported from such a controller still has the old copies as
    rungs of their own** (`{ n := p1.Total }`), which run on every scan in
    nautilus too. Move them into the call as `Total => n` where the tag should
    hold instead.
  - **Two ladder rungs that used to be written are refused by name**, for a
    call with any `Out => tag` that Logix copies on a rung after the call (a
    Required output is stored by the call itself), and for any
    `=>` of a timer or counter. The copy runs after the whole rung, so:
    - the same instance called again later on the rung made the controller copy
      the last call's value. Give the second call its own instance or its own
      rung.
    - a `( RETURN )` at the rung's end skipped the copy. Put the `( RETURN )` on
      a rung of its own.
  - **A hand-written Logix rung that reads `inst.EnableIn` now imports as Logix
    text with a note.** Before, it came in as code that did not compile. A
    copy rung whose target the call's own rung reads later stays such text
    too, and nautilus does not run it.
  - **A one-routine project's `logix-base.json` is cleared of its timer and
    counter presets before a download or online edit sends anything.** It is
    written again only after the verify. Before, a crash or a kill of naut, or a failed write,
    between the send and the clear could leave a preset that an online edit
    then kept as "tuned on the controller" when nobody tuned it. A record that
    cannot be cleared stops the transfer, nothing sent. It goes back as it was
    only when the controller is certain to hold what it held (a refusal before a
    download began, or the editor's session reading the routine back unchanged);
    any other failed transfer leaves it cleared and says so, so a failed
    transfer can leave a changed `logix-base.json` to commit.


A Logix tag called `TRUE` or `FALSE` (any case) is read by Logix's structured text and FBD as the tag, where nautilus reads the literal. `naut logix import` now does not carry an ST routine, an FBD sheet, or an Add-On Instruction's ST or FBD body that names one by a bare name, an element or bit of it (`True[0]`, `True.3`) or a program's (`\Prog.True`); a member `x.True`, a string and a comment name nothing. It is incomplete, with a note naming the tag and saying to rename it in Logix and export again. A rung's `CPT` or `CMP` text that names a BOOL tag so called stays as its Logix text. A ladder rung that names the tag as an operand is kept as its Logix text (the import's self-check: the tag would come back as `True_`), so it goes back to the controller as it was, with nothing declared and nothing to rename; a rung that cannot be kept so, a tag no rung names and a block's local or parameter so called come in as `True_` or `False_`, with a note (once for each name) that `naut logix write` refuses that name until it is renamed. A BOOL's `1` and `0` an import spells `TRUE` and `FALSE` stay the literals beside such a tag (they came in as the tag). `naut logix write` no longer sends the word in three places, and refuses them by line instead: a compare against a BOOL literal (`EQ(b, TRUE)`, `NE(b, FALSE)`, either side, any case, a negated element too: it says to use a contact on the operand, negated for the other state, and for GT, LT and the rest only that a BOOL literal has no form), and a contact or a coil on the literal (`TRUE ( y )`, `/FALSE ( y )`, `b ( TRUE )`). A BOOL literal in an Add-On Instruction's call, a `MOVE` or an ST assignment still goes as 1 or 0.

After that release, remove this paragraph.

The first release whose Logix download carries alias tags (task
logix-download-alias). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **A Logix download of a project that records its programs now takes a
    routine that names an alias tag.** It was refused before. Each alias goes as
    the controller has it, and the plan says how many go along. A new alias goes
    too, when the tag or the module it names is on the controller or goes with it;
    a member, bit or point that does not exist is left to Logix's build, which
    fails on it, and nothing is sent. An alias that
    nobody measured (of a produced or consumed tag, a block instance, a MESSAGE,
    a program parameter, or with comments of its own on an I/O point) is still
    refused, by name.
  - **A Logix download of such a project with a new tag goes through.** On a
    38.11 controller it always ended at the read-back, nothing sent, because
    Logix writes `OpcUaAccess="None"` on the new tag.
  - **A verdict of `naut logix diff` changed: an alias tag's `DataExchangeId` that
    only the upload has reads EQUIVALENT-TEXT, no longer CHANGED**, so it alone
    makes the exit code 0 instead of 1. Logix gives an alias one when it imports
    it without. A write or download of the whole project gives the alias another
    one; import the controller again to record the one it has.
  - **It also takes a routine that names only the target of an alias with
    comments of its own** (on a bit or a member). Such a download used to end at
    the read-back, nothing sent, with "its Comments changed". One case stays
    refused: the alias belongs to another program. The download of a project with
    one FBD routine still ends at the read-back there.
  - **`naut logix write --onto` and such a download refuse a new program tag that
    has the name of a controller tag** while an alias or another routine of that
    program means the controller's. Logix looks in the program first, so they
    could have come to mean the new tag, without a word. Give the new tag another
    name.

After that release, remove this paragraph.

The first release that keeps a structure's values by name where its bits moved
(task logix-kept-values-bit-layout). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **A Logix download says when a type's bits sit in other places than on the
    controller**, after you edited a `@logix bit` number, or somebody changed
    the type in Studio since the import. It used to say "kept" and send the
    controller's packed data under the new layout, so the download failed, or a
    block's local could start with a value on the wrong bit. Now the plan says
    "kept by name", and each value goes to the member of that name. A block with
    such a type in a local keeps its parameters, and its locals start at the
    definition. A value that cannot go by name starts at the project's value,
    and the plan names the tag and says its running value is lost.
  - **A project imported before `@logix bit` existed** does not say where a
    type's BOOLs sit. You can tell by its `lib/logix_types.st`: types with
    BOOL members and no `@logix bit` anywhere. Its first download writes each
    such type on the controller over as plain BOOLs, and the plan names each
    type ("packed otherwise than on the controller"). What that does to the
    values:
    - A structure with such a type goes "by name" and keeps its values.
    - A block with such a type in a local keeps its parameters, and its locals
      start at the definition. The same goes for a source-protected block that
      uses such a type anywhere, since nautilus cannot see whether it stores
      one, where the export shows each of its parameters, of the same type, and
      no other;
      otherwise the instance starts at the project's value. It sends no locals
      then; that Logix starts those at the definition is not measured for a
      protected block.
    - **These lose their running values and start at the project's:** an array
      of such block instances, a structure with an Add-On Instruction in it,
      and a structure with a hidden member of its own, a TIME, or a member of
      type ALARM_DIGITAL, PIDE, MESSAGE or a module's.

    The plan lists each tag before you confirm. To avoid it, import the
    controller again from a fresh export, into a new folder, and carry your
    edits over: an import writes its files over the ones in its folder. The new
    import states the controller's layout, so all of these are kept, but for a
    type its report lists as `bit-host` (its bits are not as Studio lays them
    out). Without it this happens once: after that download the controller has
    the project's layout.
  - **A Logix download sees a changed preset in a nested block you also renamed.**
    It used to say "kept", and the instance went on with the old preset. Now its
    parameters are kept and its locals start at the definition, as for a nested
    block that kept its name.
  - **A source-protected routine is now recorded as `protected:` on its program
    in the manifest.** An import used to skip it without a word. A project
    imported from an export that has one cannot be read by an older naut, which
    stops at `field protected not found in type project.LogixProgram`: do not
    downgrade past it. Export without one: unchanged.
  - **A controller with source-protected code can be edited online and downloaded
    to again.** Logix encodes such code differently in every upload, and naut took
    that for a change: each online edit of a project with several routines ended in
    `OUTCOME UNKNOWN`, and its download was refused. Now the name, header and
    parameters of that code are compared, and the output says that the code itself
    was not.
  - **A MOVE onto a timer's preset imports as it was written (#2044).** `MOVE(n,t.PRE)`
    ahead of `TON(t)` used to make `n` a TIME: where `n` is a controller tag
    that failed `naut check` ("VAR_EXTERNAL n : TIME disagrees"), and in an
    Add-On Instruction the write refused it. Now only a program's own tag
    becomes a TIME; any other stays a DINT and the timer runs on `TO_TIME(n)`.
    A timer or counter whose own PRE in the export is not zero keeps that value (the
    MOVE stays a rung that writes the preset variable, which starts at the
    PRE); it used to come back as 0. A MOVE or a continuation rung with a
    comment keeps it on its own rung. A RES with a comment that folds into its
    call still loses the comment, and the import now says so in a note, with the
    rung's number, the instance and the comment's text, so you can put it back by
    hand.

After that release, remove this paragraph.

The first release whose logixd checks a download's plan (task
logix-acd-download-logixd). Before its tag:

- [ ] **The release notes' "Upgrading" section carries this line:**
  - **Update logixd to have it check a download right before the controller
    changes.** It compares the project's file and the controller with what the
    plan was made on, and refuses a difference. Nothing breaks if only one side
    is updated. This naut with an older logixd downloads as before, and the plan
    and the output say `NOT CHECKED by this logixd`, "it is older than this
    check; update it". An older naut with this logixd downloads as before too,
    unchecked. This logixd refuses to open a project file that another program
    holds open for writing: close it there first.

After that release, remove this paragraph.
