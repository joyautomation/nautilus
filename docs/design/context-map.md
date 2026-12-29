# Design brief: the context map

Status: **proposal.** §1 and §2 describe the tree as it is at `4b61bca` and
are checked by `internal/contextmap` (`go test ./internal/contextmap/`).
§3 is a classification James has to make; the one here is a draft to
overrule. §4 is a glossary that grows when a PR adds a noun. §5 says what
we are deliberately not adopting.

## 0. Why this exists

Nautilus is built mostly by agents working from briefs, often several PRs in
parallel. Each one sees a slice. The failure that mode invites is not a bad
algorithm; it is two packages inventing different words for one thing, or a
vendor's spelling leaking across a seam because nobody said the seam was
there. The repo has resisted that well so far because the package graph is
clean and the design briefs argue names before code lands. But the rules
were implicit, so every brief had to re-derive them.

Domain-driven design's *strategic* half is a vocabulary for exactly this:
**bounded contexts** (a word means one thing inside a boundary), a **context
map** (which context is upstream of which, and where translation happens),
**anti-corruption layers** (a seam that keeps a foreign model's names out),
a **shared kernel** (one small model two contexts agree to share), and the
**core / supporting / generic** split (where to spend, where to wrap). This
brief adopts those five words and nothing else, because those five are the
ones that change what a brief says and what a reviewer checks. The tactical
half of DDD (aggregates, repositories, application services, CQRS) is for
business software with rich mutable records; a compiler plus a scan loop
plus protocol codecs gets nothing from it (§5).

Much of nautilus's language is not ours to invent. IEC 61131-3 names task,
program, function block, retain. ISA-18.2 names alarm states, ack, shelve,
journal. Sparkplug names node, device, metric, birth. The work is not to
discover a language with domain experts; it is to keep the standards'
language intact and to say precisely where a vendor's or a protocol's
dialect is allowed to exist.

## 1. The contexts

One row per bounded context. *Language* is the handful of nouns that mean
something specific inside it. *Upstream of* is who consumes its model.
*Translation* is where another model is turned into this one, or this one
into another's.

| Context | Packages | Language | Upstream of | Translation |
|---|---|---|---|---|
| **Languages** | `lang/st` `lang/ld` `lang/fbd` `lang/sfc` `lang/ir` `lang/fbcatalog` `lang/stgen` `internal/stproject` | IEC 61131-3: POU, program, function block, task, retain, rung, network, step, transition. `lang/ir` is the substrate every other context shares for types and values. | Runtime, Authoring, Logix target, every codegen | `lang/l5x` turns a Logix export into ladder, FBD and ST (an importer, see Logix target; FBD is drawn, never executed) |
| **Runtime** | `runtime` `io` `retain` `leader` | scan, task, tag store, quality, generation, lateness, force, retained, coordinator, elector. `io.Driver` is the published seam; `io.Quality` the one quality enum; `leader.Elector` the one interface both electors (the Kubernetes Lease and the quorum pair) meet. | Operator surface, Sparkplug edge, Verification, Logix facade | Manifest tags become `runtime.TagDef` in `internal/project` |
| **Field drivers** | `modbus/…` `eip/…` (`cip`, `logix`, `codegen`) `optommp/…` `plcnext/…` `profinet/…` `sparkplug/host/…` `replay` `siemens/live` (and the pending `opcua` client) | each protocol's own: register, coil, holding; CIP path, symbol, UDT; AR, IOCR, IOPS, station name; metric, NBIRTH; Web API symbol, datatype (`siemens/live`, which imports only `io` and `siemens/webapi`). | nothing above the seam | **Anti-corruption layer.** The protocol's names stop at the package. What crosses is `io.Driver` upward and `internal/tagfile.Tag` into the tag file. |
| **IT drivers** | `hw` `snmp/…` `redfish/…` `prom/…` | source, scan class, the shared UDT set (SwitchPort, PSU, …), counter→rate. `hw` is to these what `runtime` is to the languages. | nothing above the seam | Same ACL rule as field drivers; `hw` owns the shared UDTs so a port is one struct whether it came from IF-MIB or REST |
| **Sparkplug edge** | `sparkplug` `sparkplug/spb` | node, device, metric, birth, rebirth, NCMD, RBE. | Sparkplug host (payload codec) | The one adapter that imports `runtime` directly: it publishes a runtime's store, so it is downstream of Runtime, not a driver |
| **Alarms** | `alarm` `alarm/escalate` `alarm/oncall` `alarm/channel` `alarm/channel/send` `alarm/pgjournal` `alarm/rationalize` `alarm/acklink` | ISA-18.2: definition, rule, active, unacked, shelved, journal, notifier; escalation policy, level, step, roster, on call, channel, contact; ack link, link id, spent, reply code, inbound, provider signature (#715); consequence, response, rationalization, master, flood, chattering, bad actor, stale (#715). | Operator surface | Imports only `lang/ir` and `retain`; the manifest hands it a tag store. It does not import `runtime`, and that is the point. `alarm/escalate` reads the engine's records and is gated by the write gate the manifest hands it. `alarm/oncall` keeps the contacts and channel secrets on the box; `alarm/channel/send` turns a principal into an address there and sends (email, SMS, voice, webhook) |
| **Operator surface** | `server` `oplog` `hist` `notes` `checkout` `camera` `internal/webpush`, `audit` and `auth` ([identity-audit.md](identity-audit.md)) | tag API, snapshot, SSE stream, write, program history, operator intent, sink; principal, role, area, permission, elevation, session, audit entry, chain; push subscription, VAPID key, push service (#722); note, revision, target, addendum, retraction, shift log (#720); camera, snapshot, live viewer (#724). | HMI 2D, HMI 3D, external clients | Serves Runtime and Alarms; knows no protocol |
| **Manifest** | `internal/project` `internal/dialect` `cmd/naut` | `nautilus.yaml` nouns: tags, tasks, drivers, alarms, scene, dialect. | nothing; it is the composition root | Every context's manifest form lives here (`project.TagConfig` ↔ `runtime.TagDef`). It is the only package allowed to import everything |
| **Verification** | `acceptance` `lang/conformance` `internal/vcs` | suite, case, expect, virtual time, corpus. | CLI, Authoring | Composes whatever it tests; held to no import rule |
| **Authoring** | `internal/lsp` `tools/vscode-iec` | diagnostics, hover, completion, diagram editor, live values, component preview, kind editor. | the person | Reads the Manifest and Languages; the only non-CLI importer of `internal/project` |
| **Logix target** | `logix/writer` `logix/importer` `logix/pragma` `logix/fbdmap` `logix/stmap` `logix/diff` `logix/deploy` `logix/logixd` `logix/facade` `lang/l5x` `eip/logixserver` | Rockwell's: L5X, controller, routine, rung, AOI, alias tag, download. | nothing | **Anti-corruption layer, both directions.** Writer and importer are the only places vendor spellings may appear (see *Language stays vendor-neutral*). `logix/fbdmap` is the one FBD instruction table both of them read, and `logix/stmap` the one table of ST string instructions, so a mapping changes in both directions at once. `logix/diff` compares two parsed L5X documents (an upload and what the writer would send) and imports only `lang/l5x` and the standard library: no writer, no importer, so it judges the Logix side as Logix has it. `logix/importer` may import `logix/diff` (never the other way): its self-check asks diff's rung comparison whether each rung it carried comes back from the writer as the controller has it. `logix/facade` is an application layer for `naut logix serve`, so it may import Runtime and Operator surface |
| **CODESYS interop** | `lang/plcopen` `codesys/importer` ([codesys-interop.md](codesys-interop.md)) | PLCopen TC6 XML: project, POU, `localId`/`refLocalId` graph, `addData`, resource, task, GVL. CODESYS's own `addData` extensions (method, property, interface). | nothing | **Anti-corruption layer, in direction (a writer comes later).** `lang/plcopen` is a leaf over the standard library and keeps unknown `addData` verbatim; `codesys/importer` is the only place CODESYS spellings may appear. A CODESYS runtime target is deferred |
| **Siemens target** | `siemens/station` `siemens/tiad` `siemens/webapi` `siemens/writer` `siemens/scl` `siemens/importer` `siemens/facade` ([siemens-ide.md](siemens-ide.md)) | Siemens': OB, FB, DB, SCL, tag table, station, GSDML device, download, online compare. | Field drivers (`siemens/live` reads the CPU through `siemens/webapi`) | **Anti-corruption layer, both directions**, like the Logix target. Writer, SCL reader, agent client and importer are the only places Siemens spellings may appear. `siemens/scl` reads a block as TIA exports it (SimaticML) or as SCL source into statements and declarations, still in Siemens' words, and says whether two blocks are equal; it imports only the standard library, so it judges the Siemens side as TIA has it. `siemens/importer` turns what changed on the CPU back into the project's ST and proves it by writing it again; it imports the reader and the ST lexer, and is handed the writer. `siemens/facade` is an application layer for `naut siemens serve` and may import Runtime and Operator surface; it reads the CPU through the field driver `siemens/live`, the live data path a nautilus program's `type: siemens` driver also uses (#1500) |
| **HMI 2D** | `hmi` (npm) | mimic, component, port, catalog, realtime, trend, quality, alarms view. | the operator | Consumes Operator surface over HTTP/SSE; no Go |
| **HMI 3D** | `hmi-3d` (npm) `internal/scene` | scene, kind, node, pipe, port, look, assembly. `internal/scene` is the offline half (`naut check`, `naut scene init`). | the operator, Authoring | Consumes Operator surface. **Open edge:** argonaut's `parts` format is a second model of the same things; §2.4 |
| **Plant model** | `internal/plant` ([plant-model.md](plant-model.md)) | plant, area, equipment, asset type, asset alarm (`alarms:` on a type, which the manifest turns into one rule per equipment), class, flow, nozzle. `plant.yaml` is the one list of what is in the plant and what feeds what; mimics and 3D scenes draw it and reference its ids. | Manifest (`internal/project` reads `plant:` and checks it against tags, devices and alarms), HMI 2D and 3D (a drawing names a plant id), CLI (`naut hmi build` generates asset pages from it), playground (`cmd/naut-wasm` hands the same pages to the screen builder) | **Published language** (`internal/plant`, a leaf like `devprofile`: the file format and its own rules). Equipment classes follow DEXPI's names where an obvious match exists and connections run equipment to equipment through a named nozzle, so a future DEXPI importer is a mapping (nothing is imported today). The manifest resolves a row's `tag`/`device` against the tags and device rows; the leaf knows neither. `internal/assetpages` turns a plant, the device rows and the I/O list's signals (all passed in, never the manifest or the list) into the HMI's asset and area descriptors, for the CLI and the playground alike; equipment with only signals gets a page of readings |
| **Symbol style** | `internal/hmistyle` `internal/eqtemplate` | style option, style value, `style.yaml`, scope (global, asset type, equipment), option list (`options:` in `{Name}.component.json`), control kind (`slider`, `colour`, `switch`, `choice`), role, state colour; equipment template. A style value is what a project set for one thing a symbol lets it change; an update never writes the file. | CLI (`naut check`, `naut hmi build`); the manifest holds only the path (`style:`); HMI 2D resolves the values | **Published language** (`internal/hmistyle`, a leaf like `internal/plant`: the format of `style.yaml` and of an option list, and its own rules; standard library and YAML only, so it knows no plant, mimic or HMI. The caller hands it the plant ids, asset types and components). Only the CLI imports it: the playground never links it, and precedence is resolved once, in the kit (`hmi/src/lib/style.ts`), never in Go. `internal/eqtemplate` is the shipped equipment templates `naut equipment add` copies in (embedded files and nothing of ours); only the CLI imports it |
| **Tag file** | `internal/tagfile` | one row: name, role, type, init, unit, desc, alias. | every codegen, `lang/l5x`, `codesys/importer` | **Shared kernel.** The one format every importer renders and the manifest reads |
| **Device library** | `devprofile` `devbind` | device profile, point, doc (provenance), simulator source, built-in profile, vendored profile; device (a `devices:` row), device type, command tag, member. A profile's point rows reuse the driver manifests' column names. | Manifest, Languages (`internal/stproject` composes the device types), Virtual devices, CLI | **Published language** (`devprofile`, a leaf: one file per device type). `devbind` derives what a row means (the type, the tags, the drivers' manifests) and adapts a driver so a device arrives as one struct; the drivers themselves never learn of it |
| **Struct wiring** | `wiring` `wirebind` ([one-struct-model.md](one-struct-model.md)) | wiring, instance, member kind (from, to, memory, expr, both), source, fill, param, read-back. A wiring says where each member of a plain IEC `TYPE` comes from; an instance is a tag of the type. | Manifest, Device library (`devbind` produces wiring), Languages (the expression compile), CLI | **Published language** (`wiring`, a leaf: the file format, kinds, params and its checks; imports only `lang/ir` and `lang/st`, and learns drivers and types through hooks the manifest hands it). `wirebind` resolves the instances (params, overrides, kinds) and derives each driver's manifest, naming each binding by the member's full path, the key the runtime delivers and pushes, so the drivers never learn of it (Modbus from slice 5) |
| **I/O list** | `internal/iolist` `iobind` ([io-list.md](io-list.md)) | I/O list, module, signal, I/O channel, group, spare, networked device, row bound elsewhere, bindings off, fail-state. `io.yaml` is the one table of field signals: what each is and where it lands. | Manifest (`internal/project` reads `io-list:`, resolves the rows against the plant, tags, devices and wiring, and runs the IO0xx rules), CLI (`naut io render`) | **Published language** (`internal/iolist`, a leaf like `internal/plant`: the format and its own rules; standard library and YAML only, so it knows no plant, tag or driver). `iobind` derives what a list means from resolved inputs it is handed (rows, declared tag names, driver names, `bind`), never the manifest: the tag declarations with no build tag (the playground derives the bench's tags under js), and each driver's manifest additions `!js`, through `wirebind`'s merge, so the drivers never learn of the list |
| **Requirements** | `internal/reqs` ([requirements.md](requirements.md)) | requirement, ID, leaf, parent, cite, covered, verification method (test, fat), dropped. `requirements.yaml` is the one list of what the system must do, numbered as the narrative numbers it; a test cites a requirement by starting its name with the ID. | Manifest (`internal/project` reads `requirements:` and validates `check.disable`'s REQ IDs against `reqs.Rules`; it resolves nothing), CLI (`naut check` hands it the plant ids, tags, alarms and every suite's tests, and runs REQ001..REQ008), tools/agents-eval (scores by `reqs.Cited`) | **Published language** (`internal/reqs`, a leaf like `internal/plant`: the format, the ID grammar, the tree and its own rules; standard library and YAML only, so it knows no plant, tag, alarm or test runner). The names it checks against are resolved by the caller and handed in (`reqs.Env`). `acceptance` gains nothing: the CLI reads the suites through its exported API. The runtime never reads the file, and `naut build` leaves it out like the suites |
| **Rendered documents** | `internal/docs` ([docs.md](docs.md)) | document, I/O list document, functional spec, FAT procedure (#1705 part 5). A document is a function of the plant model, the I/O list, the requirements file and the values they name; it is never a source. | CLI (`naut docs`) | **Downstream of three published languages.** It imports `internal/plant`, `internal/iolist` and `internal/reqs` and nothing else; the CLI reads the manifest and the tags and alarms and hands them in. Only the CLI imports it, and the playground never links it |
| **IO-Link** | `iolink/iodd` `iolink` (planned, [iolink.md](iolink.md)) | IODD, port, port device, process data in and out, record item, identity, ISDU, variable. | Device library (`devbind` reads a master's `ports:`), CLI | **Published language** (`iolink/iodd`, a leaf like `devprofile`: the IODD model and the process data codec). `iolink` derives a port device's type and tags from its IODD and the master profile's `iolink:` block, and adapts the master's driver so a port arrives decoded and identity-checked; the IODD's names stop there |
| **Virtual devices** | `virtdev` | instance, simulator, process model, plant, wire face, in-process face. | CLI, Verification | Serves a device's store through the protocol packages' servers (`modbus/slave`, `opcua/server`); hosts its simulators and process model in a plant `runtime`. A test-time context: only the CLI and Verification import it, and it imports no manifest |
| **Problem reports** | `internal/report` | report, field, scrubber, placeholder, declared name, allowed value (#1600). | CLI (`naut report`) | **Leaf, standard library only.** The CLI hands it the names a report takes out (the manifest's, the host's, the user's); it learns no manifest, store or driver. It cannot reach the network or start a program: a report is sent only by the person who reads it. Never linked by the playground |

Two packages are substrates rather than contexts and import nothing of
ours: `lang/ir` (types and values) and `io` (the driver seam and `Quality`).
`hist`, `oplog`, `audit` (the runtime audit journal, #709) and `auth` (who may do what, #708) are seams in the same sense.
`quorum` (the vote protocol of a redundant pair and its witness,
[redundancy.md](redundancy.md) §3) is one too: voter, candidate, lease, term,
incarnation, adoption. Its core is sans-IO; `quorum/node` drives it over
the peer listener, the state file and the clock, and `quorum/sim` over a
simulated world. The subtree imports only itself; `leader` adapts it to
`leader.Elector`, and the CLI runs `naut witness` on it. They are what DDD calls a
*published language*: small, stable, and the price of changing one is paid
by every context.

## 2. The map rules

These are the rules `internal/contextmap` enforces. A PR that needs to
break one changes this section first and says why.

### 2.1 Direction

- Substrates (`io`, `lang/ir`, `hist`, `oplog`, `audit`, `auth`) import no other nautilus
  package, except that `auth` may import `internal/securefile` (the private
  files a controller keeps in its state directory: atomic 0600 writes, the
  owner kept under sudo, mode, owner and symlink checks, the lock; stdlib
  only, shared with `alarm/oncall` so the checks have one copy). `audit`
  imports only the standard library, not even a third-party
  module. `auth/users` (the users file on the box: argon2id password hashes
  and personal access tokens, #708) imports only the standard library,
  `internal/securefile` and
  `golang.org/x/crypto` (with the `golang.org/x/sys/cpu` it needs), the one
  module the maintainer approved for it. `auth/oidc` (sign-in at an OpenID
  Connect provider, #708 PR 6) imports only the standard library,
  `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2` and the
  `github.com/go-jose/go-jose/v4` go-oidc needs, and only the CLI imports
  it: `naut run` hands it to the server through a seam interface
  (`internal/oidcseam`, stdlib only, imported only by `server` and the
  CLI; internal so it is not stable Go API while #708 is open), so the
  server, the runtime, `acceptance`, the languages and the wasm build
  never link those modules. `internal/auditpg` (the audit journal's
  Postgres copy, #709 PR 9) imports only `audit` and `github.com/lib/pq`,
  and only the CLI imports it: the tailer that reads the journal's files,
  checks their chain and decides what is copied stays in `audit`, so the
  adapter only stores rows, and the server never links a database driver
  for it. `retain` imports only `internal/k8sapi`. `quorum` and its subtree
  import only each other, and only `leader`, the CLI and Verification import
  them: nothing else learns the vote protocol.
- `internal/walkroot` (walks a project directory that is itself a link, which
  `filepath.WalkDir` does not enter) imports only the standard library, so
  every context that walks a project may use it.
- `internal/fence` (how a write leaves in time on a redundant pair,
  redundancy design §3.4) imports only `io`, so every field and IT driver
  may use it without learning the vote protocol: the pair's gate reaches a
  driver only as `io.SendGate`.
- `internal/report` (the problem report `naut report` builds, #1600)
  imports only the standard library, and not `net`, `net/http`,
  `crypto/tls` or `os/exec`: a controller never calls out, so a report
  is built here and sent only by the person who reads it. Only the CLI
  imports it, and the playground never links it.
- `internal/floatip` (the pair's floating address, #716) imports no other
  nautilus package, and only the manifest (`internal/project`, to check
  `redundancy.floating-ip`) and the CLI import it: it is given the write gate
  as a func and knows no election.
- Languages import only each other and the tag-file shared kernel.
- Runtime imports only Languages, `io`, `retain`, `internal/stproject` and `internal/fence`
  (its READ/WRITE channels' sends run on a fenced context, redundancy design §3.4; fence
  imports only `io`).
  It never knows a driver, the server, alarms or the manifest.
- `internal/stproject` composes a file's prelude from the profiles alone
  (`devprofile`); the full device types, IO-Link port types included, need
  `devbind` and the IODD reader, which the runtime must not link. So
  `stproject.DeviceTypes` is a seam: a func the manifest
  (`internal/project`, `!js`) sets at init, and stproject falls back to the
  profiles when it is unset (the playground) or answers no.
- Alarms import only `lang/ir`, `retain` and each other. `alarm/escalate`
  (escalation policies, on-call rosters and the dispatcher, #715) imports
  only `alarm`: it learns who leads only through the gate function the
  manifest hands it (the same lease check as the write gate), never from
  `leader` or `runtime`. `alarm/oncall` (the contacts and secrets files on
  the box) imports only `internal/securefile`: addresses and credentials
  never learn about alarms. `alarm/channel` (the channels' manifest form,
  their secret names and the inbound signature check) and
  `alarm/channel/send` (the senders: SMTP, the SMS and voice provider, the
  webhook) import only `alarm`, `alarm/escalate`, `alarm/oncall` and each
  other: the manifest composes them, and they know no server, runtime or
  auth. `alarm/pgjournal` (the journal in Postgres) imports only `alarm`.
  The manifest never imports the senders or the Postgres journal: `cmd/naut`
  registers them with it, so the playground's wasm links neither `net/smtp`
  nor `database/sql`. `alarm/rationalize` (the master alarm
  database and the ISA-18.2 performance reports, #715) imports only `alarm`:
  it reads definitions and journal events it is handed, offline.
  `alarm/acklink` (the signed, single-use acknowledgement links a page
  carries, #715) imports only the standard library: it mints and checks a
  token under a key it is handed and knows no principal's permissions, no
  engine and no server, which decide what a checked link may do.
- `internal/pairkey` (keys a redundant pair's members share, derived from
  the peer token, #715) imports only the standard library: one HKDF per
  purpose, so no two uses ever share a key.
- `internal/peertls` (a redundant pair's peer TLS, #710) imports only the
  standard library and `internal/pairkey`: each box's own key, its
  certificate signed with the key derived from the peer token, the pins of
  the other members' keys, and both ends' TLS configurations and the
  per-request check. `cmd/naut` hands them to `quorum/node` and `oplog` as
  standard-library types (a handshake function, a `tls.Config`, a request
  context value set through `node.WithPeer`), since both are substrates
  that import neither.
- `notes` (operator notes and the shift log, #720) imports only the standard
  library and `oplog` (for the one entry the log carries): a note is a
  revision chain kept in a file, or, on a pair, an index of the log's note
  entries. It knows no principal's permissions, no alarm, no tag and no
  server: the server decides who may write what before a revision exists.
- `checkout` (the I/O checkout sheet and its runs, #719) imports only the
  standard library and `internal/securefile` (the signing key's mode check):
  a sheet of points, an append-only, hash-chained file of results, and the
  record the controller signs when a run is sealed. It knows no permission, tag
  store, alarm or server: `server` decides who may record, force or seal before
  an entry exists, and `cmd/naut` tells it what the controller is connected to.
- `camera` (the plant's cameras, #724) imports only the standard library: a
  manifest row bound to an asset, a still fetched with the camera's
  credentials, a motion-JPEG relay and the cap on live viewers. It knows no
  plant, permission, alarm or server: `server` decides who may view and
  journals a live view, the manifest checks the asset, and `cmd/naut` hands it
  the secrets. Its fetch, relay and drawing files are `!js`: the playground's
  wasm carries the row type only, and draws its own virtual camera in the kit.
- `internal/webpush` (Web Push: RFC 8291 payload encryption, VAPID, the
  sealed subscription registry and the sender that dials only what its
  endpoint policy allows, #722) imports only the standard library. It
  knows no principal, session, alarm or store: `server` hands it a
  principal as a string and keeps its rows in `retain`, and the manifest
  composes it with the alarm channels through a function.
- Field and IT drivers and `sparkplug/host` never import `runtime`,
  `server`, `alarm`, `acceptance`, `internal/project`, `internal/lsp` or
  the CLI.
- The Siemens target's `siemens/station`, `siemens/tiad`, `siemens/webapi`,
  `siemens/writer` and `siemens/importer` keep the same distance. Only `siemens/facade`
  composes the runtime side.
- `siemens/scl` (the SCL reader) imports only the standard library: never the
  writer, whose output it is compared with, nor the languages. `siemens/facade`,
  `siemens/importer` and the CLI may import it.
- `siemens/importer` (the CPU's change back into ST) imports only `siemens/scl`
  and `lang/st`: the CLI hands it the writer as a function, so what proves a
  pull is the writer a deploy uses, and no import ties the two.
- `logix/diff` imports only `lang/l5x`: never the writer or the importer, so
  it judges the Logix side as Logix has it. The importer may import it, for
  its self-check.
- `lang/plcopen` (the PLCopen TC6 reader) imports only the standard library;
  `codesys/importer` is an anti-corruption layer and keeps the Siemens
  target's distance: it never imports `runtime`, `server`, `alarm`,
  `acceptance`, `internal/project`, `internal/lsp` or the CLI.
- `siemens/live` (the Web API's values codec and poller, #1500) imports only
  `io` and `siemens/webapi`: a field driver, which `siemens/facade` composes.
- The operator surface never imports a protocol package, the Logix or
  Siemens target, or the manifest.
- `devprofile` imports no other nautilus package: the profile format is
  read by the manifest, virtual devices and the CLI, and depends on none
  of them.
- `wiring` imports only `lang/ir` and `lang/st`: the format is read by the
  manifest, the device library and the CLI, and depends on none of them.
  `wirebind` keeps `devbind`'s distance, and may import the drivers'
  manifest packages and `hw`. Field and IT drivers never import `wiring` or
  `wirebind`; `devbind` may import both; the operator surface imports neither
  (the Runtime carries what it needs, one `runtime.InstanceDef` per instance).
- `devbind` never imports `runtime`, `server`, `alarm`, `acceptance`,
  `internal/project`, `virtdev` or the CLI: the manifest composes it.
  Field drivers never import `devbind`, `devprofile` or `iolink`.
- `iolink/iodd` (the IODD model and process data codec) imports no other
  nautilus package. `iolink` keeps devbind's distance: no `runtime`,
  `server`, `alarm`, `acceptance`, `internal/project`, `internal/lsp`,
  `virtdev` or the CLI. `devbind` may import either.
- `internal/docs` (the rendered documents, #1705 part 5) imports only
  `internal/plant`, `internal/iolist` and `internal/reqs`, and only the CLI
  imports it: a controller and the playground never render a document.
- `internal/xlsxtab` (one worksheet of text cells as an .xlsx, for `naut io
  export` and `import`) imports the standard library only, and only the CLI
  imports it: the playground never links it (`wasmForbidden`).
- `internal/hmistyle` (the `style.yaml` and option-list formats and their
  rules) imports no other nautilus package, and only the CLI imports it: the
  manifest holds only the file's path, the HMI build is handed its JSON, and
  the playground never links it (`wasmForbidden`). `internal/eqtemplate` (the
  shipped equipment templates, planned) is likewise the CLI's alone.
- `internal/iolist` (the I/O list format and its own rules) imports no other
  nautilus package. `iobind` keeps `devbind`'s distance: no `runtime`,
  `server`, `alarm`, `acceptance`, `internal/project`, `internal/lsp`,
  `virtdev` or the CLI; it may import `internal/iolist`, `lang/ir`, the
  drivers' manifest packages (in its `!js` half) and `wirebind`. Field drivers
  and the operator surface never import either.
- `internal/assetpages` (the plant's asset pages) is handed a plant, the
  device rows and the I/O list's signals as its own `assetpages.Signal`
  rows: it never imports `internal/project`, `internal/iolist`, `iobind`,
  `runtime`, `server` or the CLI.
- `internal/reqs` (the requirements format and its own rules) imports no
  other nautilus package. The manifest imports it only for its rule table
  (`check.disable`), so the playground carries the table and the ID
  grammar, not the trace.
- `virtdev` is imported only by the CLI and Verification: virtual
  devices are a test and commissioning context, never part of a running
  controller.
- `internal/project` is imported only by the CLI and the LSP. Nothing
  imports the CLI.
- A driver's test fake (`optommp/optommptest`, `plcnext/plcnexttest`)
  and `internal/testmqtt` are imported only by test files: nothing shipped
  carries a fake device or broker. Each package checks this itself
  (`TestOnlyTestsImport…`, by `go list` over the module), not
  `internal/contextmap`.

Verification packages, `examples/`, `testdata/` and `tools/` compose freely
and are excluded from the check. Test files may import anything.

One exception for what users copy: `examples/` and the `naut new` templates
(`cmd/naut/templates`) import only the stable Go API, `io`, `runtime`,
`server` and `acceptance` (CONTRIBUTING.md, "Go API"), so no scaffold
teaches a dependency on an internal package
(`TestSDKSourcesImportOnlyTheStableAPI`).

### 2.2 Anti-corruption layers

A driver or writer package owns its protocol's names and nothing above it
sees them. Concretely: no `cip.*`, Modbus function code, OID, Redfish
resource path or L5X element name appears in `runtime`, `server`, `alarm`,
`internal/project` or the HMIs. What crosses the boundary is the published
language: `io.Driver`, `io.Quality`, `lang/ir` values, `internal/tagfile.Tag`.

The vendor-neutral rule already in force (nautilus features feel
IEC-standard; vendor spellings only in writers and importers; a `dialect`
block only when no standard equivalent exists) is this rule applied to the
Languages context. The `dialect:` field in the manifest is a context-map
entry: it names which ACL a project's sources will pass through.

### 2.3 Duplication is allowed; coupling is not

Two contexts may each have a type for the same idea. §4 lists the cases.
The fix for a duplicate is never an import from one context into another
that today do not depend on each other. If a type genuinely belongs to
both, it moves into a substrate or the shared kernel, and that is a
deliberate, reviewed change to the published language.

### 2.4 Open edge: the 3D formats

`hmi-3d` and `internal/scene` carry one model of a scene (`*.scene.json`,
`*.kind.json`). The argonaut repo carries another (`parts`). Spatial HMI
§3g and the kind-editor work have both noted they must converge. In map
terms the decision is which is upstream and where the translator lives.
Proposal: `hmi-3d` is upstream, since it is the published npm package and
has the editor; argonaut conforms, with a one-way converter in argonaut.
This is James's call and is listed here so no PR decides it by accident.

## 3. Subdomains: where to spend

DDD's one budgeting tool. **Core** is where nautilus must be better than
anything else and where tokens go first. **Supporting** is needed, ours,
and good enough is good enough. **Generic** is solved elsewhere: wrap a
library, own the ACL and the codegen, do not own the protocol.

Draft classification, for James to overrule:

| Subdomain | Contexts | Why here |
|---|---|---|
| **Core** | Languages, Runtime, Manifest, Verification, Authoring | "SCADA, built like software" lives in exactly these: IEC sources as code, a deterministic scan loop, a manifest that is the product, tests in virtual time, and the editor experience. Nobody else ships this combination |
| **Core by decision** | Logix target | A business choice, not a technical one: AB development authored only in nautilus, Studio 5000 as headless middleware. Worth owning the writer, the importer, the CIP stack and the emulator because that is the wedge |
| **Supporting** | Alarms, Operator surface, Sparkplug edge, HMI 2D, HMI 3D | Every SCADA needs them and ours should be good, but they follow standards (ISA-18.2, Sparkplug) and a customer would not pick nautilus for them alone. The 3D editor is the exception that may move up if the AI-generate, human-tweak thesis becomes the pitch |
| **Generic** | Field drivers (Modbus wire, OPC UA via gopcua, the pending client), IT drivers (gosnmp, Redfish), `spb` | The protocol is the library's job. Ours is the seam, the codegen, the tag file, the quality rules. `eip/cip` is the exception: already built, pure Go, and load-bearing for the Logix target, so it stays, but it grows only as the target needs |

What this changes in practice: a brief for generic work says "wrap, do not
reimplement" up front; a brief for core work gets the audit pass (the
runtime-claims lesson) and the rig check; a supporting feature gets built
to the standard and stops.

## 4. Glossary: words that mean different things by context

Legitimate per-context meanings, so nobody "deduplicates" them:

| Word | Context → meaning |
|---|---|
| **Tag** | Runtime: a cell in the store (`TagDef`, `Tags`, `TagMeta`). Manifest: its YAML form (`TagConfig`). Tag file: one generated row (`tagfile.Tag`). Field/IT drivers: a binding from a tag to an address (`TagBinding`, `snmp.Tag`, `redfish.Tag`, `prom.Tag`, `replay.Tag`). Logix: a controller symbol (`l5x.Tag`, `cip.TagSegment`). Logix emulator: the served surface (`TagSpec`, `TagSurfaceSpec`, `TagConfig`, `TagStore`) |
| **Node** | ST and SFC: an AST node. FBD: a netlist node. Sparkplug edge: this edge node. Sparkplug host: its view of a remote edge node. Oplog: one replica. Scene: one placed thing |
| **Device** | Sparkplug edge: a device under this node. Sparkplug host: a device under a remote node. Modbus codegen: a device *type* in the committed device map (`DeviceMap`, `DeviceType`), which is a kind of hardware, not an instance. Drivers call a polled instance a **source**. Device library: a device *type* is a **device profile** (`devprofile.Profile`); a project's instance of one is a **device**. IO-Link: a **port device** is the IO-Link device on a master's port, typed by its IODD (iolink.md). Virtual devices: an instance (`virtdev.Instance`), one per `devices:` row plus each device of its own in `virtual-devices.yaml`. Siemens target: a PROFINET IO device placed in a CPU's station spec (`tiad.Device`), always with an explicit name of station. Note `devices.yaml` is the Modbus device map, not a list of devices |
| **Profile** | Device library: a device type (`devprofile.Profile`). SNMP: a walk-to-UDT expansion in Go (`snmp/profiles`, `naut snmp import --profile`). HMI 3D: a chassis profile. Say "device profile" when more than one is in play |
| **Program** | IEC: a POU scheduled by a task, everywhere in nautilus. Logix: a container of routines. The writer translates; "program" never means the Logix thing outside `logix/` |
| **Quality** | One meaning, `io.Quality`, in every context. Keep it that way |
| **Component** | HMI 2D: a mimic symbol (`*.component.json` + `.svelte`). HMI 3D uses **kind** (`*.kind.json`) for the same role on purpose, so the two are never confused |
| **Scene** | HMI 3D only. The 2D equivalent is **mimic** |
| **Instance** | IEC: a function block instance. Virtual devices: a simulated device (`virtdev.Instance`). Struct wiring: a tag of a wired type (`wiring.Instance`) |
| **Parameter** | The parameters workflow (`naut params`): a scalar setpoint with a literal `init:`, tuned live. Struct wiring and device profiles: a `{name}` an instance gives and a wiring substitutes into addresses (`params:`) |
| **Source** | Field and IT drivers: one polled endpoint (`Source`, `SourceConfig`, `SourceHealth`). Struct wiring: a named connection in a wiring (`wiring.Source`), which a driver makes one or more polled endpoints of. Languages: a file of IEC text. Say "IEC source" when both are in play |
| **Module** | Go: a Go module (`go.mod`). PLCnext and EPIC manifests: an I/O card in a slot. I/O list: anything a row is wired to, a card, a rack or a networked device (`iolist.Module`); its id is also its driver source's id |
| **Signal** | I/O list: one row, `<equipment>.<name>` (`iolist.Signal`). Not a term anywhere else; a signal's tag is what a program reads |
| **Requirement** | Requirements: one numbered statement in `requirements.yaml` (`reqs.Req`), `R<n>` or `R<n>.<m>`. A **leaf** has no live children; a **parent** is the heading of its children. Not a term anywhere else |
| **Template** | Manifest and asset types: a `{tag}` string. Sparkplug: a UDT definition. CLI: the files `naut new` writes. Symbol style: always **equipment template**, the parts `naut equipment add` copies into a project (planned) |
| **Style option / style value** | An option is one thing a symbol lets a project change (`options:` in its `*.component.json`); a value is what the project set, in `style.yaml`. Not a **parameter** (a live setpoint) and not a **look** (ISA-101 or realistic) |
| **Cite** | Requirements: a test cites a requirement when its name starts with the ID (`R4.1 low suction trips`). A requirement is **covered** when a test that is not skipped cites it (a leaf), or when every child is covered (a parent). Its **verification method** is `test` (the default) or `fat` (checked by hand at FAT) |
| **Channel** | Manifest: a communication channel the programs' READ and WRITE blocks name by ID (`channels:`, IEC 61131-5), one peer reached by one protocol. I/O list: a numbered point on a module (`RIO.AI0`). Say "I/O channel" when both are in play |

Known duplicates, kept on purpose under §2.3:

- `alarm.TagInfo` and `internal/scene.TagInfo` both describe a declared tag
  and its UDT. Alarms and Scene do not depend on each other and should not
  start to for a four-field struct. If a third copy appears, that is the
  signal to move it into `lang/ir`.
- `runtime.TagMeta` and `modbus/codegen.TagMeta` both carry desc and unit.
  Same reasoning; the codegen one also carries `Init` and is heading for
  the tag file, not the runtime.

A PR that adds a noun to a context's public API adds a row here if the word
already has a meaning elsewhere in this table. That is the whole process.

## 5. Not adopted

- **Aggregates, repositories, application services, domain events as a
  pattern, CQRS, event sourcing.** The runtime is a scan loop over a tag
  store; the compiler is a compiler; the drivers are codecs. None of these
  has the invariant-protecting-mutable-entity shape the patterns exist for.
  Two places have the shape by nature and already have it in code: the
  alarm engine is a state machine with a journal, and the oplog is a
  replicated log of operator intent. They do not need renaming.
- **A domain layer directory, hexagonal folder layout, or any restructuring.**
  The packages already are the contexts. Moving files to match a textbook
  would cost a week and buy nothing the test in §2 does not already give.
- **Event storming, modeling workshops, a glossary tool.** The design briefs
  are the modeling sessions. §4 is the glossary. They are in git.

## 6. Using the map in a brief

A brief for a new piece of work names its context, its upstream, and the
seam it crosses, in one line near the top. For example:

> OPC UA server: Operator surface, downstream of Runtime and Alarms; gopcua's
> names stop at `opcua/`; generic, so wrap, do not reimplement.

> Kind editor: Authoring over HMI 3D; reads `*.kind.json` through
> `internal/scene`; core-adjacent, gets a rig check.

That line is what lets an agent that sees one slice behave as if it saw the
whole, and it is what a reviewer checks first.
