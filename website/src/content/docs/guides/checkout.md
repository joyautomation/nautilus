---
title: I/O checkout and commissioning sign-off
description: An optional sheet of a project's I/O points, a run that records each point's pass, fail or note with who and when and what the controller read, kept apart from the project and never rewritten.
---

Commissioning a site is checking every wire: this input changes when the
float is lifted, this output moves the valve. A checkout is the record of
doing that point by point. It is **optional**: a project with no `checkout:`
section has no checkout page, no routes and no prompts, and nothing about
forces or alarms changes.

This page describes the sheet, recording results, forcing an output, the
permissions, the Checkout page, the export, signing off, and the checkout on a
redundant pair.

## The sheet

`naut checkout init` writes `checkout.yaml` from the project: a row for each
scalar input and output tag, with what the project knows.

```yaml
title: plant I/O checkout
points:
  - id: XV101_Cmd
    tag: XV101_Cmd
    address: Local:1:O.Data.0   # the tag's alias, when it has one
    equipment: FT-201           # the equipment of an alarm on the tag
    area: rcv                   # the first auth area whose patterns match
    kind: DO                    # DI, DO, AI or AO
    method: force               # an input is observed, an output forced
    expect: valve opens within 5 s
```

With an [I/O list](/guides/io-list/), the list's rows come first, one point
per signal with what the list knows: the module and `at:` (and the alias),
the signal's equipment as its `plant-area` from `plant.yaml` and in `desc`,
and an analog's range in `expect` (low, mid and high). `equipment` stays the
equipment of an alarm on the tag, since that is what the force interlock
takes out of service. An output whose force would never reach the field (a
wiring `both:` member, an `event:` command) is observed, and `expect` says
why. The input and output tags the list does not declare follow, as without
a list.

Edit it by hand (the device and equipment the project cannot know, and what a
pass looks like) and commit it. Struct and array tags are not listed: add
their member rows (`P101.Speed`) yourself. Turn the checkout on in the
manifest:

```yaml
checkout: {}                  # or {file: checkout.yaml, signoff: two-person}
```

`naut check` holds the sheet to the project: a point names a tag the
project has, a point that is forced is an output the controller drives (a
declared output, a device's command, or a wiring `to:` member; a force of
a `both:` member is never sent, so init observes one),
and `signoff: single` is a warning.

Progress by area groups by `area` (the auth area) when any point has one,
and otherwise by `plant-area`. The CSV export has a column for each.

## Runs and results

A **run** is one pass over the sheet. One is open at a time; a run that was
started on the wrong sheet is abandoned (with a reason), and its results stay.

A **result** is a person's: pass, fail or note, with a note (a fail and a note
say why). The controller records what it read at the point's tag and its
quality when the result was recorded, so a result says what was seen and the
client cannot. A later result for a point supersedes an earlier one in the
view and leaves it in the file.

A **pass** is refused while a force or a substitute stands on the point's tag
(on the tag, its root or a member of it; the checkout's own force on the point it
is testing is the test, and does not count): a reading through an override says
nothing about the wiring. A fail or a note is recorded, with what stood on the
tag (`override`). Clear the force or the substitute and record the pass again.

A run marked **rehearsal** (against virtual devices) stays a rehearsal: it
cannot be changed into a live one, and a later step will refuse to seal it.

```
GET  /api/checkout                    the sheet, the open run, every run
GET  /api/checkout/runs/{id}          a run: the latest result for each point, progress by device and area
POST /api/checkout/runs               {rehearsal?}: begin a run
POST /api/checkout/runs/{id}/results  {point, outcome, note?}: record a result
POST /api/checkout/runs/{id}/abandon  {reason}: end a run without sealing it
```

The results are kept in `checkout.jsonl` in the controller's state directory,
one line per entry, fsynced, each chained by SHA-256 to the line before. A file
whose chain is broken (a line edited, or removed or moved from the middle) is
refused at start, never repaired. Lines removed from the end, or the whole file,
leave nothing to notice: the chain has no anchor outside the file yet, so
copy the file or export a run as part of signing it off (a later step). The checkout needs an `auth:` block with users (a result names
a person; a token names nobody) and a state directory, as notes do.

## Forcing an output

An output with `method: force` can be driven from a step. A force bypasses
the program's permissives, so this one is held to more than a plain force.
Nothing is forced unless all of these hold:

- the run is open and was begun against this sheet;
- the caller holds `checkout` **and** `force` in the point's area (a fresh
  password, for a browser sign-in);
- the caller typed the point's id as `confirm`;
- the point's **equipment is out of service** (the alarms' window: `naut alarms
  out-of-service <equipment>`), so its alarms are quiet and the plant can see
  it is being worked on. A point with no `equipment:`, or equipment the alarms
  do not know, cannot be forced from a checkout;
- nothing is forced at that address, in it or around it (a member of a struct
  tag, or the tag a member is in): a force someone else holds is never taken
  over; and no other checkout force stands (one at a time).

```
POST /api/checkout/runs/{id}/force          {point, value, seconds?, confirm}
POST /api/checkout/runs/{id}/force/release  {}
```

The force stands for `seconds` (30 by default, at most 300), counted by the
controller's own monotonic clock, and then **the controller lets it go
itself**: closing the browser, signing out or losing the link cannot leave an
output forced. It also ends when released, when its run is abandoned, **when
the equipment is back in service or its window runs out** (the interlock is
checked every second while a force stands; the record says `equipment back in
service`), when someone clears or replaces the force (`replaced`), and when
the controller restarts (a force does not survive one; the record says
`interrupted`). The force is the one the controller put there, told apart by
a number the force table gives it, never by its value: a force someone else set
or changed on the output meanwhile is not removed. While a checkout force
stands, every frame carries `checkoutForce` (the point, who, the milliseconds
left) so any screen can say an output is being driven.

A result recorded on a forced point carries what was forced, for how long it
was allowed, how it ended (`released`, `expired`, `run abandoned`,
`interrupted`, `replaced`) and the sequence number of the entry that began it,
so the sheet can be checked against the audit journal. The force, its release
and the controller's own expiry are audit entries.

## Who

| Permission | Held by | For |
|---|---|---|
| `checkout` | `engineer` | recording results, per area; beginning and abandoning a run needs it for the whole controller. Forcing an output in a checkout needs `force` too. |
| `signoff` | `supervisor` | sealing a run: a fresh password, and by default someone who recorded none of its results (`signoff: two-person`). `signoff: single` lets the recorder sign; `naut check` warns and the sealed record says so. |

Every begin, result and abandon is an audit entry, accepted or refused.

## The Checkout page

A project with a `checkout:` section gets a **Checkout** screen in the built-in
HMI (a project with none gets no screen, no route and no banner). It shows the
progress by area and by device, the points with their latest result (the
reading and quality are the controller's, written into the result), and
Pass, Fail and Note buttons where you hold `checkout` for the point's area.
A fail or a note asks why. An output the sheet forces has a **Force…** button:
the value (on or off, or a number), how long, the point's id typed to confirm,
then your password.

While a checkout force stands, every screen shows a banner with the point, who
forced it and the time left. The time is the controller's figure from the last
frame, counted down in the browser. It never says the output was released on
its own: at zero it says "ending now", and only a frame without the force says
there is none. If the stream goes quiet, the banner says whether the force
still stands is not known.

A person with `signoff` sees **Sign off…** on an open live run: a note, the
password, and the controller decides (see Signing off). The page shows the
signing key's fingerprint, and each run's report, CSV, JSON and sealed record.

A custom HMI app can mount `CheckoutPage` and `CheckoutBanner` from the kit
itself.

## Export

`GET /api/checkout/runs/{id}/export` gives a run as a file: `?format=json`
(the default) or `?format=csv`, for anyone who may read the run. It holds every
result, a fail before a pass included, by point in the sheet's order; the same
run gives the same bytes. The file says in its own content that it is
**unsealed** and, for a rehearsal run, that it can never be signed. A note that
a spreadsheet would read as a formula (it starts with `=`, `+`, `-` or `@`) gets
a leading apostrophe. The file is named `checkout-<run id>.json` or `.csv`.

```sh
curl -H "Authorization: Bearer $TOKEN" -o run.csv \
  "https://controller/api/checkout/runs/<run id>/export?format=csv"
```

The Checkout page has the same two links for the open run, and a list of the
runs so far with their files.

`GET /api/checkout/runs/{id}/report` is a printable page for a run: the points
with every result, who recorded, and for a sealed run who signed off, under
which rule, the controller's evidence about its devices and the key's
fingerprint. A run that is not sealed prints as **DRAFT, NOT SIGNED OFF**. A
sealed run's report is built from its sealed record, and is refused (500) if
that record no longer verifies, so a page that says SEALED is one whose
signature checked against the key the record carries (the page says when that is
not this controller's current key). The report loads nothing from anywhere and is served with a
content-security policy that allows no script.

## Signing off

A person with the `signoff` permission (the `supervisor` role) seals a run:

```
POST /api/checkout/runs/{id}/seal     {note?}: sign the run off
GET  /api/checkout/runs/{id}/sealed   the sealed record, as a file
```

Sealing asks for a fresh password, as any elevated action does, and the
controller decides every condition itself, under the lock that takes results.
It refuses when

- the run is a **rehearsal**, or the controller cannot say its devices are
  real. A run's rehearsal flag is the client's, so the controller works this out
  itself, from its manifest, **when the run begins** (a run begun against what
  it refuses can never be sealed, and says why) and **again at the seal** (the
  devices must be the same). It fails closed: no field driver configured (the
  in-memory loopback), **any** endpoint it can read that is a loopback, an
  address of the box itself or one of the project's own virtual devices (one
  simulator among real devices is enough), **any** driver whose endpoint it
  cannot read (a driver that keeps its hosts in a manifest file), or a point on
  a `devices:` row at such an address. Names are resolved: this box's own
  name, `localhost.localdomain` and a name that resolves to the box are
  loopbacks, and a name that does not resolve is unknown. A run recorded while
  other devices were connected (a simulator deployed for part of the run) is
  refused: each result carries a hash of the devices it was recorded against.
  A driver or device that does reach real field I/O this way (a local gateway,
  a driver whose hosts are in a manifest file) is named in the manifest with
  `checkout: {real-io: [gateway, plc1]}`: those names, and only those, are
  waived, `naut check` warns, and the sealed record lists them as attested. A
  project with no driver, or a `replay` driver alone, is still refused, and so
  is another simulator beside the named ones. The drivers and endpoints it saw
  (with any user name and password in a broker URL removed) are in the sealed
  record;
- the **sheet changed** since the run began (`checkout.yaml` was edited and
  deployed): a seal signs the results against one sheet, so abandon the run and
  begin again;
- a **checkout force** is standing or being started or ended, or any other
  force or substitute stands on a point's tag;
- a point has **no result yet**, or its latest result is a **fail** or only a
  **note** (a note is no verdict: record a pass once the point is checked; a
  later pass supersedes a fail or a note, and both stay in the file and in the
  record);
- under the default `signoff: two-person`, the signer **took part in the run**:
  began it, recorded a result or forced an output. `signoff: single` lets them;
  `naut check` warns, and the sealed record says "single-person sign-off". The
  rule compares names, whatever the sign-in kind: `user:bob` and `oidc:bob`
  are one person, so a local account and an OIDC identity of the same name
  cannot be the two people. Two people who share a name are refused too:
  someone with another name signs off. It cannot tell one human with two
  accounts of different names from two people, and OIDC names are often
  e-mail addresses: `user:bob` and `oidc:bob@corp.example` are two names.

A sealed run takes no more results, forces or abandon; a new run may begin. A
signed record left by a crash for a run the results file does not call sealed
is removed when the controller starts.

The sealed record is a file: the run's export (every result, with `sealed:
true`), a payload (who signed off and under which rule, who recorded, the
signer's note, the controller's evidence about its devices, where the seal sits
in the results file, and the hash of the export) and the controller's
signature over the payload, with the public key. The key is an Ed25519 key the
controller makes in its state directory (`checkout.key`, mode 0600; a key others
can read is refused) when the checkout first opens. If the key file is deleted
the controller makes a new one and says so at start; records sealed before
still verify against their own key, but a fingerprint you wrote down no longer
names the controller's key; `GET /api/checkout` shows its fingerprint, so write it
down from the controller ahead of time.

```sh
naut checkout verify checkout-<run id>-sealed.json \
  --chain /var/lib/nautilus/checkout.jsonl \
  --fingerprint <the key's fingerprint>
```

`verify` checks the signature, that the payload names the key the record
carries, and that the export is the one the payload hashes. With `--chain` it
also checks the results file's own chain, that the seal is in it where the
record says, and that the export holds exactly the results the file holds for
the run. With `--fingerprint` it checks the key is the one you recorded. With
`--audit` (the controller's audit journal, a `.jsonl` file or its directory, or
a copy kept off the box) it finds the accepted `checkout.seal` entry that
carries this record's hash, after checking the journal's own hash chain (a
line edited, removed or inserted fails it): the journal is a second,
hash-chained place the seal is written, and a site that copies it off the box
(`audit.copy`) has an anchor the state directory's owner cannot rewrite. A copy
that holds only the later files is checked from its first entry, and says so. A
directory is read for the journal's own files (`audit-YYYYMMDD[-N].jsonl`).
The chain shows the copy's lines were not edited since they were written, not
whose journal it is (anyone can write a chained file): the command prints the
copy's head (seq and hash) to compare with an anchor kept elsewhere
(`naut audit verify --anchor postgres`) or with the controller's own journal, and says
so under "not checked".

**What this is, and is not.** It is a tamper-evident record signed by the
controller: the signature proves the record came from that controller's key and
was not altered since. The people it names were identified by the controller's
sign-in (a user name and password, and a fresh password to sign off), not by a
personal certificate. It is **not** an electronic signature in a legal or
regulatory sense, and nothing here claims it satisfies one. Anyone who holds the
controller's state directory (the results file and the key) can forge both, so
keep a copy of the sealed record and the results file somewhere else when a run
is signed off: a copy made elsewhere is what makes an edit show. The seal's
hash is also written in the audit journal (the `checkout.seal` entry's `after`),
so a site that copies the audit journal off the box has an independent anchor
for `verify --audit`, which checks that journal's chain before it trusts the
entry.

## A redundant pair

On a redundant pair the checkout needs the same `checkout:` section and an
`auth:` block with users on both controllers (as notes do), and keeps its runs in
the replicated operator-intent log, not in a file. Every begin, result, force,
abandon and seal is an entry that both controllers apply, so both hold the same
runs and a person on either controller's screen records into one run. A write
with no majority is refused before anything is proposed and is never queued for
when a controller returns; a run begun on both controllers in the same moment is
resolved by the log's order (the second is refused). A write answered "outcome
unknown" may still be recorded: look at the run before doing it again.

A force is a controller's own output drive and never fails over. The controller
that runs the program ends any standing force it is not driving (the other
controller's, or a start whose answer was lost), a controller that loses the lead
lets its own force go at once, and a standby refuses to force. A controller's
shutdown lets a standing force go and records it as interrupted.

A seal is signed by the controller it is made on, with that controller's key, so a
pair has two fingerprints to record: `GET /api/checkout` shows both
(`keyFingerprints`, each announced through the log). Every controller checks a seal
when it applies it (the signature, the key, the hash, the run, the signer, the
two-person rule, and that no point's latest result is a fail or a note) and keeps
the record it rebuilt, so editing `checkout.yaml` later does not lose it; a
controller that replays the log after the sheet changed can rebuild an earlier
record only from the other controller's copy. `naut checkout verify --chain` takes
either controller's canonical results file (the same bytes on both).

A controller that reads a checkout entry from a newer build stops its checkout
only (the oplog, notes, alarms and substitutes go on) and raises the
`checkout-halted` condition, shown by `naut redundancy status`, with the fix:
bring it up to the build the other controller runs and restart it. Upgrade both
controllers together. A halt that no upgrade clears (an entry the log should
never have taken) is cleared by replacing the log's history (`naut redundancy
vouch`).

The log is never compacted, so what a checkout adds stays. A run of 3,000 points
with two passes each, a note on one in ten and a seal is about 1.8 MB of log
(about 300 bytes an entry, the seal's 1.3 KB), which a test measures and holds
under 4 MB.

## Limits

What a sign-off does not do, stated plainly:

- The controller works out whether real devices are behind the points from the
  manifest on disk (when a run begins, as each result is recorded, and at the
  seal), not from what its drivers actually dialled. Someone with the project
  directory or deploy rights can defeat it; the per-result hash catches a
  simulator deployed for part of a run.
- The two-person rule compares names: one person with two accounts of
  different names passes it (a local user and an OIDC identity of the same
  name do not).
- `naut check` does not warn up front when the devices look virtual or
  unreadable. The Checkout page shows why a run can never be signed off as soon
  as it begins, and the refusal names `checkout: real-io`.
- Whoever holds the controller's state directory (the results file and the key)
  can forge both; keep copies elsewhere.
