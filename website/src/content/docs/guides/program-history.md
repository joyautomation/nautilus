---
title: Program history
description: The running controller serves its own commit history. Review every change as a diff, and warm-swap back to any revision.
---

A traditional PLC keeps no record of where its logic came from. A nautilus
controller does: `GET /api/program/history` serves every commit that touched
the project (author, date, subject, and the full diff) from the controller
itself. This is the mirror of the commit-to-running-controller pipeline:
running controller back to commits.

```bash
curl localhost:8080/api/program/history
```

```json
{
  "built": "d1d29dc3…",          // HEAD when this artifact was built
  "editable": true,
  "commits": [
    { "sha": "d1d29dc3…", "author": "…", "date": "…",
      "subject": "the settle test stays and watches…",
      "diff": "diff --git a/program.fbd b/program.fbd\n…",
      "activatable": true },
    …
  ],
  "programs": [                   // the running layer, per task
    { "task": "main", "pou": "Main", "hash": "1aa388c81e2d", "dirty": false },
    …
  ]
}
```

`built` is the commit the deployed baseline corresponds to; the `programs`
list is the live layer on top of it, so one read shows both what CI shipped
and whether online edits have drifted from it — the drift a traditional PLC
makes invisible. A build from an uncommitted tree is flagged
(`builtDirty: true`) rather than passed off as clean lineage.

## Where the history comes from

The history is captured **where git exists** and travels with the artifact:

- **`naut build`** snapshots the project's git history into the emitted
  binary (you'll see `— N commits of program history embedded` on the build
  line). A deployed controller, even a distroless container on an air-gapped
  plant network with no git binary, no `.git` dir, and no route out, serves
  history from the data it carries.
- **`naut run`** in a checkout captures live from the repo on first
  request.

Either way the endpoint never fails for lack of provenance: outside a repo
it serves an empty history. Snapshots are stored git-style — files dedupe on
git's own blob ids — so fifty commits of a project cost kilobytes, not
megabytes (`unzip -p <binary> .history` shows exactly what shipped).

### What git runs

A repository's own git configuration can name commands for git to run. Naut
runs git with those off, so reading the history of a project somebody sent
you runs nothing that came with it:

- No file system monitor, text converter or signature check runs, and none of
  the repository's hooks, in its hooks directory or its configuration. A diff
  shows the stored text.
- A content filter (`filter.<name>.clean` or `.process`) that only the
  repository defines does not run, so a file that goes through it can read
  as changed. One in your own global git configuration does run, Git LFS as
  `git lfs install` sets it up included, unless the repository adds LFS
  extensions.
- In a partial clone, a missing object is fetched as usual, unless the
  repository names its own transport command (`core.sshCommand`, a
  credential helper, `remote.<name>.uploadpack`, `protocol.*`) or the remote
  is a local path. Then there is no history, and naut says why.
- If the git configuration cannot be read, there is no history either, and
  naut says what failed.

Your global and system git configuration applies as always: your identity,
`safe.directory`, your signing program. Naut needs git 2.26 or newer.
[Saving a change as a commit](/guides/http-api/#saving-a-change) follows the
same rules, but there the repository's commit hooks do run, and its transport
commands stay on for them.

## Activating a revision

Any captured commit can be **run**:

```bash
curl -X POST localhost:8080/api/program/activate -d '{"sha":"d1dfc2b"}'
```

Activation rebuilds every task's program source as it was at that commit —
libraries composed ahead, exactly as boot composes them — and warm-swaps
each one. It is an [online edit](/guides/online-edits/) in every way that
matters:

- **Gated the same** — `online-edits: true` plus the write token if one is
  set.
- **State survives** — retained variables (PID integrals, timers, counters)
  migrate by name and type; what can't carry over is reported per task in
  `resets`.
- **All or nothing** — every source compiles before any swap happens, so a
  controller is never left running half of two revisions. A commit that no
  longer compiles is rejected whole.
- **One step** — the programs go in together, checked as they will run
  together. So a commit may move a
  [global block instance's](/guides/tag-model/#a-global-block-instance)
  call from one program to another, or change the block it holds in every
  program that binds it. An instance whose block's layout changed restarts
  at its declaration and is named in `instanceResets`. `"dryRun": true`
  answers what the activation would do (its `resets` and
  `instanceResets`, or its refusal) and changes nothing.
- **Undoable** — each program keeps its one-step rollback, and activating
  `built` returns to exactly what CI shipped. After an activation that
  restarted a global instance as an edited block, roll back by activating
  the previous commit: a program's own rollback would bring back the old
  layout under it, and is refused.
- **Same restart rule** — like any online edit: without a
  [retain store](/guides/redundancy/#retained-state) a restart boots the
  binary's embedded programs; with one, a restart of the same build keeps
  the activated revision and a deploy of a different build replaces it.
  Making a revert permanent means deploying it.

After an activation the history reports `active: <sha>`; a hand edit or
rollback clears the claim, since the running source then matches no one
commit.

## What activation cannot do

Time travel covers **logic only**: the task programs, and the libraries
(the `.st`, `.ld` and `.fbd` files in the project root and under `lib/`).
Everything else (the manifest with its tasks, scan rates and server
settings, tag files, alarms, drivers, devices, wiring, the I/O list, the
plant, mimics and scenes, the HMI) is left as the running manifest booted
it. So a commit that changes any other file is **refused whole**, with a
`409` that names each file (`activate/not-logic`): applied, its programs
would run against tags, alarms and drivers it does not expect. Deploy that
commit's image instead. Docs (`*.md`) are passed over, and so are the
files naut writes in a project itself, where the manifest puts them: the
retained values (`retain.file`, and the `.tmp` file a save writes first),
the audit journal's files in `audit.path`, and the OPC UA certificate
stores (`opcua.pki`, a client driver's `pki-dir`) unless git tracks them.
`naut run` resolves those paths against its working directory, so they
count only where they fall inside the project. A file with such a name
anywhere else is the project's, and is compared, and so is any file git
tracks, wherever it is.

The comparison is with what the controller **booted from**: for a built
controller, the commit it was built from; under `naut run`, the checkout as
it was at start (the files git tracks, and untracked ones it does not
ignore). Editing the working tree afterwards changes nothing. When the
commit HEAD was at is not in the history (a merge, or a commit that only
changed another directory of the repository), the newest commit that
changed the project stands in for it: it holds the project as HEAD does. A
controller built from a tree with uncommitted changes is compared with its
archive's own files. What the build leaves out (suites, the requirements,
the virtual devices, `vendor/`) is compared as the commit has it, and a
file deleted before the build did not boot, so a commit that has it
refuses. Files of a built HMI (the `server.hmi` directory) that the
controller booted with, that git did not track and that no commit holds,
do not count.

A library's file-level `VAR_GLOBAL` block is a tag declaration inside a
logic file: the controller makes those tags when it loads. So a commit
that adds such a global, drops one, or changes its type or `RETAIN` is
refused too, naming the library file. Moving a global to another library
file, a `VAR_GLOBAL CONSTANT`, and any other edit of the file activate.

Also refused:

- **While a live I/O change is in effect** (`activate/io-live`): a device
  or driver applied over [`/api/io`](/guides/http-api/#live-io-configuration),
  or kept from before a restart, so what runs is no commit's I/O. Revert it,
  or deploy.
- **A commit whose tasks differ** (`activate/topology`): it adds, renames or
  drops a task.
- **A program that reads a tag that does not exist** (`422`): a name it
  reads before writing it that the store holds no value for and no other
  program writes, whether or not a tag file declares it (an output with no
  type and no `init:` holds none). Only a driver's input is let through, as
  the driver delivers it. It would fault every scan with `undefined tag`. A
  hand edit (`PUT /api/program`) is refused the same way.

That's the same two-plane rule online edits follow — logic changes live,
infrastructure ships through [CD](/guides/deployment/).
