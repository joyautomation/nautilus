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

Bump the `version` in the package's `package.json` in the same PR as the
change (extension and HMI kit: join the changelog fragments there too, see
below), and merge. On the push to main,
`publish.yml` compares each package's repo version against its registry:

- versions equal → nothing to do (the workflow is idempotent on every push),
- repo ahead → publish,
- registry ahead → fail loudly: someone published out of band.

For the extension, main **is the pre-release channel**: every bump on main
is published with `--pre-release`, to both the Marketplace and Open VSX, from
one VSIX.

Extension PRs usually **don't bump**. Several are often open at once, and
when each one claims the next patch they collide (0.9.28, 0.9.31 and 0.9.32
were each claimed twice). A PR adds a changelog fragment instead (below). To
ship, a release PR bumps the patch (`0.11.3` → `0.11.4`) and joins the
fragments. A single urgent fix can still bump in its own PR; it joins them
too. CI checks this: a PR that changes what ships in the extension needs a
version bump or a fragment, and a bump may leave no fragment behind
(`.github/scripts/ext-bump-guard.sh`).

## Changelog fragments

`tools/vscode-iec` and `hmi` take one file per change,
`<package>/changes/<slug>.md` (format: the `README.md` there), so open PRs
don't conflict on `CHANGELOG.md`. In the release PR, after the version bump,
join them under the new version's heading and commit the result, the deleted
fragments included:

```sh
.github/scripts/changelog-join.mjs tools/vscode-iec '## [0.11.4] - 2027-01-15'
.github/scripts/changelog-join.mjs hmi '## 0.12.0 — 2027-01-15 (minor: additive, no breaking changes)'
```

A release preamble (the "Works with naut v0.24.x ..." paragraph) is not a
fragment: write it by hand under the new heading, above the first `###`,
after the join. Update the release branch from main right before merging it,
so a fragment merged meanwhile is joined too. The join refuses a version that
already has a section, and CI refuses an `Unreleased` section.

Otherwise don't add notes to `CHANGELOG.md` by hand. The stable and stable
hotfix entries below are the exceptions: they are written, not joined.
`hmi-3d` still edits its CHANGELOG directly.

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

#1709: the first release where a PID that is in AUTO on its first call
starts from CV_MAN, where its anti-windup steps onto the rail, and where
manual mode leaves no windup. The release notes' "Upgrading" section says
all three, separately:

- **A PID already in AUTO on its first call after a start now starts at
  `CV_MAN`** (#1709), as in a switch from manual to automatic. Before, it
  started at the proportional term alone. This changes what a loop in
  automatic does after a restart, a redeploy or a cold takeover. **Bind
  `CV_MAN` to a safe starting output in every PID that can start in AUTO.**
  Unbound it is 0, so such a loop now starts at 0 (or at `CV_MIN` when that
  is higher) and at a steady error takes up to about `1/KI` seconds to
  reach what the proportional term gave it at once before. A `CV_MAN`
  outside `CV_MIN`..`CV_MAX` starts the loop on the nearer limit. With
  `KI = 0` nothing changes: the loop still starts at the proportional term.
- **A PID now reaches `CV_MIN` and `CV_MAX` while the error asks for them**
  (#1709). Before, it dropped an integration step that would have crossed
  the limit, so `CV` could stop up to one step (`KP x KI x error x dt`)
  short of it and stay there. It now stops on the limit, and `SAT_HI` or
  `SAT_LO` is TRUE there. Loops with a slow scan and high gains see the
  difference most; an alarm on `SAT_HI` or `SAT_LO` can come on where it
  did not before. With `DT` unbound, one call after a long gap is one large
  step, which now goes to the limit where it was dropped before.
- **A loop switched from manual to automatic with `CV_MAN` outside
  `CV_MIN`..`CV_MAX` now leaves the limit as soon as the error asks for
  it** (#1709). Before, it first had to work off the difference between
  `CV_MAN` and the limit, with `CV` held on the limit all that time. This
  includes a loop that starts in manual with `CV_MAN` unbound (0) and
  `CV_MIN` above 0. While in manual, `CV` is the same as before; `I_TERM`
  now stops at the value that puts `CV` on the limit.

All three hold on a Siemens CPU once the project is deployed again. Remove this
paragraph after that release.

The first release where a rendered screen's warnings have their own IDs. The
release notes' "Upgrading" section says:

- **`naut check` no longer reports `hmi/render-warning`.** Each warning about
  how a screen looks now has a `render/...` ID (`render/sideways`,
  `render/contrast`, ...), in the text output and in `--json`. `check:
  disable: [hmi/render-warning]` still switches all of them off. Something
  that filters `--json` on the old ID should take the `render/` prefix.

Remove this paragraph after that release.

Patch releases (v0.23.1, 2026-11-30): cut from the minor's tag, not from
main. Push the tag's commit as `release/v0.23.x`, cherry-pick (`-x`) only
the named fixes on a branch off it, and open a draft PR into
`release/v0.23.x` so CI (`ci-ok`) runs there (the ruleset covers the
default branch only, and CI runs on pull requests and main). Tag the
branch head on the lead's OK of that exact sha, close the PR unmerged, keep
the branch. v0.23.1 left the vote protocol's wire version at 9, so a pair
of v0.23.0 and v0.23.1 controllers upgrades one at a time.

#2229: the first release that keeps a function block's own `VAR
RETAIN` in an instance declared without it. The release notes' "Upgrading"
section says:

- **A function block's `VAR RETAIN` variables now survive a restart,
  redeploy or failover in every instance a program declares**, not only one
  declared `VAR RETAIN`. Before, they started from their initial values. A
  retain file written by an earlier naut loads as it is, and these variables
  start from their initial values once. A block that counted on starting
  over should declare the variable `VAR`. `VAR_GLOBAL` instances are unchanged
  by this.
- **A `STRUCT` that holds a function block is now retained.** Before, nothing
  of it was: declared `VAR RETAIN` it now keeps every member, and otherwise
  what its blocks declare `VAR RETAIN`. A retained global instance keeps such a
  member too.
  Going back to an older naut: a retain file written by this one has an array
  of blocks that is under `VAR RETAIN` (or inside a retained instance) saved
  by subscript, which the older one refuses and reports (`retainErrors` and a
  refused row per array). Those arrays start from their initial values there,
  as they did before this release. A `VAR RETAIN` `STRUCT` holding a block is
  refused and reported the same way; what a plain one keeps is ignored there.
  Nothing else in the file is affected.

Remove this paragraph after that release.

#2218: the first release where tiad refuses a pinned CPU certificate it
compared with nothing. The release notes' "Upgrading" section says:

- **`naut siemens deploy` and `naut siemens show --online` refuse a
  `--trust-certificate` that was compared with nothing** (#2218). Before,
  when TIA Portal asked no certificate question, any value went through and
  the output listed it as trusted. Now the agent compares it with the
  certificate the TIA project holds for the CPU. A script that always
  passes the CPU's own certificate keeps working. One that passes an old
  value is refused at TIA's first check, before the load, with the
  project's certificate in the message: check that it is the CPU's and pass
  it, or leave the flag out. (If TIA asks no check at all, the load runs
  and the deploy ends as outcome unknown.) A hardware load can give the CPU
  a new certificate. If the agent trusted the old one since it started,
  restart the agent before pinning the new one; the message says so.
- **`naut siemens deploy --adopt upload` with `--trust-certificate` pins
  the upload too, and then makes no device pin**, so later calls need no
  `--attest-order` and `--attest-firmware`. A device pin that exists stays
  and is still checked. `--trust-certificate` together with
  `--trust-unverified-certificate` is refused.
- **Reinstall tiad with this release's `naut`.** `naut` refuses to send
  `--trust-certificate` to an older agent, which would not check it. An
  older `naut` with a new tiad reports such a refusal as an unknown
  outcome.

Remove this paragraph after that release.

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
