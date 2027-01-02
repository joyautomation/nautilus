# Changelog — @joyautomation/nautilus-hmi

## 0.13.0 — 2027-01-01 (minor: additive, no breaking changes)

### Added

- **Readings and commands show a quality that is not Good**: the panel's and
  the asset page's live values, `LoopFaceplate`'s bars and mode buttons, and
  `CommandButton` (new `quality` prop) carry the same badge the setpoint
  fields do. Nothing is disabled.
- **Setpoint fields show a quality that is not Good**: `WriteNumber`,
  `WriteToggle` and `SetpointGroup` badge a field the way a readout is badged
  (an unconfirmed Sparkplug write is `STALE`, a tag never reported `BAD`). The
  field stays editable. `EquipmentPanel`, `AssetPage`, `LoopFaceplate` and
  `Mimic` pass the frame's quality down, and the kit exports `QualityBadge`.

### Upgrading

- A page of your own that uses `EquipmentPanel`, `AssetPage`, `LoopFaceplate`
  or `SetpointGroup` passes `quality={rt.frame?.quality}` to show the badges.

## 0.12.0 — 2026-12-31 (minor: additive; a loop faceplate and a setpoint with no `scale` now refuse values outside their limits)

### Fixed

- **A project's copy of `<SetpointGroup>` or of a `<Tank>` with `marks` reads the tags** (`naut hmi copy`): `<Mimic>` hands the live tags to any piece with `items` or `marks`, not only to the two kit names.
- **The equipment panel shows struct members** (`P101.Auto`, `P101.SpeedSP`): the `<Mimic>` click panel and `<SetpointGroup>` looked them up as flat tag names, so a pump's Auto toggle was drawn faded with a dash (hard to read in the light theme, which `naut check` reported) and a member setpoint showed no value.
- **`<ScanDiagnostics>` fits a phone**: a project with many tasks no longer widens the page past the screen; the task table scrolls in its own box.
- **A loop faceplate wrote a setpoint or output outside its limits**: a typed number past them is now refused and nothing is written. The guard is on only when the panel names the limits and their tags read: `lo` and `hi` for the setpoint, `outLo` and `outHi` for the manual output. A new Loop asset type names all four; in an existing project, naming them in `asset-types/Loop.asset.yaml` turns the guard on.
- **A setpoint without `scale` wrote a value outside its `min` and `max`**: `<SetpointGroup>`, an asset page and the equipment panel now refuse it and write nothing, as they do for a scaled one.

### Added

- **`<Valve>` takes `fault` and `options`** (`open-as`, `body`, `outline-width`, `show-position`): a fault colours the body, and it draws as before without either. `naut equipment add Valve` is the template that uses them.
- **`<Motor>`**, an electric motor on a drive (`running`, `speedPct`, `fault`; style options `running-as`, `body`, `outline-width`, `show-speed`), for `<Mimic>` too. `naut equipment add Motor` is the template that uses it.
- **Style options**: `setStyle()`, `resolveOptions()` and `globalCss()` read a project's `style.yaml`. `<Pump>` takes an `options` prop (`running-as`, `body`, `outline-width`, `spin`) and draws as before without one; `<Mimic>` hands each piece the values for its `plant:`. The spacing tokens are now multiples of `--space-unit`, with the same values.
- **A camera that the controller lists as off says so**: with `off` in `GET /api/cameras` (`naut run --sim-only`) the camera panel shows the controller's `reason` in place of a picture and asks for none. `Camera` has `off` and `reason`.
- **`TagMeta.instance`** (#1458): the `GET /api/meta` entry of an instance (a tag of a wired type) says what each member entry is (`kind`, `readback`, `event`), so a screen can put a command beside its read-back. Types only (`InstanceMeta`, `InstanceMemberMeta`); nothing in the kit reads it yet.
- **`NautilusFrame.stuck`** (#2098): the controller's tasks that are not scanning now (`task`, `sinceMs`, `late`, `localsMs`), so a screen can show their values as old. 
- **A hung task no longer looks live** (#2098): `<StuckBanner frame={rt.frame} />` says which task is not completing its scan and since when, and goes when the frame stops listing it. Put it at the top of your page; the screens `naut` builds for a project without its own already have it. For a task's locals, `rt.localStatus(task)` gives `ValueText` the `STALE` badge and the values' age (also `localStatus`, `stuckLines`, `clockTime`). The frame does not say which task a local or tag belongs to, so you name the task, and tags are not greyed.
- **`<Loop>`** and **`<LoopFaceplate>`**: a control loop's instrument bubble (`pv`, `sp`, `outPct`, `mode`, `fault`; style options `body`, `outline-width`, `show-setpoint`) and its faceplate, value, setpoint and output with the manual/auto/cascade switch. An equipment panel with `loop` (and `naut equipment add Loop`) draws the faceplate in the click panel and on the asset page.
- **`<Conveyor>`**, a belt conveyor (`running`, `fault`, `dir`; style options `running-as`, `body`, `outline-width`, `show-direction`; ports `in` and `out`), for `<Mimic>` too. `naut equipment add Conveyor` is the template that uses it.
- **A contactor-started motor, `naut equipment add Motor --kind dol`**: `<Motor>` draws no speed when `speedPct` is not bound, and style values follow a kind to its base (`bases` in `StyleData`): `types: Motor` reaches a `DOLMotor` too, under `types: DOLMotor`. `optionSources()` says `base` for a value from there.
- A `PeristalticPump` symbol: a roller head on the `Pump` symbol's box, nozzles and options.
- **Readings and setpoints take `scale`**, the tag's value per shown unit: an asset page, the equipment panel and `<SetpointGroup>` show the value divided by it and write what is typed times it (`scale: 1000` shows a TIME in seconds). A scaled setpoint refuses a value outside its `min` and `max`. `naut equipment add Valve` and `Motor` use it to show and change `TravelTime` and `StartTime`, from 0.5 s to 600 s. The kit also exports `scaled` and `unscaled`.
- **`naut equipment add Pump --kind peristaltic`, `vfd` and `pd` show and change `StartTime`** on their screens, in seconds, from 0.5 s to 600 s, as `Valve` and `Motor` do. `StartTime` also times a loss of run feedback while running, so raising it delays that trip too.
- **`Conveyor`'s screen shows `StartTime`** in seconds. It is read-only there: it is also the belt-stall trip delay.
- **`<Tank>` takes `highHigh`, `high`, `low`, `lowLow`** (alarm levels in %, each an alarm mark; a `marks` list replaces them) **and `options`** (`body`, `outline-width`, `show-scale`). It draws as before without them. `naut equipment add Tank` is the template that uses them.

### Upgrading

- **A project that already has a Valve or Motor keeps its `asset-types/` files**, so its screens don't change: add the `TravelTime` or `StartTime` rows by hand to get them.
- **An app must be on this kit version to use `scale`.** An older one ignores it: it shows a TIME in milliseconds and writes what is typed as milliseconds (10 typed means 10 ms).
- **A project that already has one of these keeps its `asset-types/` file**, so its screens don't change: add the `StartTime` rows by hand to get them.

## 0.11.0 — 2026-11-27 (minor: additive, one type widening: `Quality` gains `'substituted'`; state colours change a little for contrast; sign-in needs one line in your root layout, below)

### Fixed

- **State colours hold AA contrast as text** (#927): light-theme `--good`, `--warn` and `--serious` are darker and dark-theme `--crit` is lighter, so every state token clears 4.5:1 on `--bg`, `--surface` and `--surface-2` in both themes (as the operator-screens guide says). `palette.test.ts` now fails on any state pair under the bar.

### Added

- **`<Mimic>` shows per-tag quality, and the default shell shows a dead field device** (#1056): a `quality` prop
  (the frame's `quality` map); a label or piece of equipment reading a bad, not-connected or stale tag wears a
  `BAD` / `STALE` badge (a tag with no entry draws as before). New exports `tagQuality`, `worstStatus`,
  `driversDown`. The shell's browser-link pill now reads *Controller linked* / *Controller offline*, with a red
  *N devices down* pill beside it and a banner on the mimic page when a driver is in error.
- **A mimic's `bind` reaches a struct member, and a bind that matches no tag says so** (#717): `resolveBindings`
  resolves a dotted path (`CONV.Run`) through the frame's nested struct, after a flat key of that name, so a device
  tag's members bind like any tag. A `bind` that resolves to nothing was silent (the component kept its default);
  `<Mimic>` now shows a status banner naming each one (worded "not in the live frame", since a `?tags=` subscription can leave a tag out on purpose) (`data-unresolved` on the root), once a frame has arrived. New
  export `unresolvedBindings`.
- **Live video from an RTSP camera plays in the panel** (#724 slice 3b, kit side): a camera the controller marks
  `hls` shows a muted `<video>` instead of the motion-JPEG `<img>`, started only by "Watch live" and stopped by Stop,
  a hidden tab, leaving the page and any error (the viewer cap, the 15-minute limit and a camera that did not open
  show the controller's words). The player is the kit's own (about 200 lines, Media Source Extensions; Safari and
  iOS play HLS natively): no hls.js, so the playground's wasm does not grow. The measured bitrate is shown, or
  "bitrate not measured" where the browser plays the stream itself. `Camera.hls`; new exports: `playHls`,
  `parsePlaylist`, `codecFromInit`, `nextSegments`, `bufferTrim`, `liveSeek`, `BitrateMeter`, `LIVE_LIMIT`,
  `CameraClient.hlsUrl`.

- **A picture is kept when an alarm activates** (#724 slice 2, kit side): `<AlarmJournal>` shows a small thumbnail (a
  link to the full picture, up to 3 cameras then "+N") on each `Activated` row that has one. Pictures are asked for
  lazily, three requests at a time; a controller that keeps none (404) is asked once and the journal looks as
  before, and a person without the `camera` permission sees one line, not one per row. `AlarmJournal` takes
  `snapshotClient` (null: no request); `AlarmEvent.occurrence`. New exports: `SnapshotClient`, `parseSnaps`,
  `thumbSplit`, `NO_SNAP_VIEW`.

- **`<CameraPanel {asset}/>`: the controller's built-in cameras on an asset page** (#724 slice 1, kit side): a refreshing still
  by default, live video only after "Watch live", with the measured bitrate and a Stop button; live stops when the
  tab is hidden, on a stream error and when the page goes away. A failure shows the controller's own message (the
  viewer cap, a camera that did not answer). With no cameras for the asset nothing is drawn. `AssetPage` takes
  `cameraClient` (null: no request). New exports: `CameraPanel`, `CameraClient`, `formatBps`, `camerasFor`,
  `watchingText`, `cameraNext`.

- **`<CheckoutPage {force}/>` and `<CheckoutBanner {frame}/>`** (#719 slice 3): the I/O checkout, as the kit shows
  it: progress by area and device, Pass/Fail/Note per point, a forced output with typed confirmation, and a banner on
  every screen while a checkout force stands (the controller's countdown; "state unknown" on a quiet stream, never
  "released" from a client timer). New exports: `CheckoutPage`, `CheckoutBanner`, `CheckoutClient`, `forceValue`,
  `countdown`, `canIn` and friends; `NautilusFrame.checkoutForce`. The built-in app has them only when the project has
  a `checkout:` section.

- **`<AreaPage {area} {assets}/>`** (#714 slice 3): an area of the plant model, its equipment each with the alarms
  standing on it (out of service counted apart) and a link to its process scheme. New exports: `AreaPage`,
  `areaRows`, `AreaDescriptor`, `AreaRow`. The built-in app has `/areas/<id>`, and `naut hmi scheme` writes the
  schemes it links to.

- **The plant model feeds the asset pages** (#714 slice 2): `plant.yaml` (areas, equipment with a tag or a
  `devices:` row and an asset type, flows) names every piece of the plant once, and `naut hmi build` writes an
  asset page for each, grouped by area on `/assets`. A mimic's equipment may carry `plant: <id>` (the drawing
  keeps the layout, the plant the identity) and then makes no page of its own. `AssetDescriptor` gains `area`;
  new `assetGroups`; an asset's alarms match its id too; `MimicEquipment` gains `plant`.

- **`<AssetPage {asset}/>`: one page for one piece of equipment** (#714): live values with a trend of the
  chosen ones, settings and commands (greyed by the signed-in role), the equipment's alarms (by their
  `equipment:` key) with an out-of-service badge and their history, the equipment's notes, the audit of
  writes to its tags, and an optional camera URL. An `AssetDescriptor` is the equipment's `MimicPanel` plus
  `trend`, `equipment`, `camera` and `notes`. New exports: `AssetPage`, `assetTitle`, `assetTags`,
  `assetAlarms`, `assetSlug`, `indexAssets`, `assetFromEquipment`, `trendTags`, `writableTags`, `tagValue`
  (a struct member by path: `CONV.Speed`), `hasTag`. The built-in app gets `/assets` and `/assets/<id>` for each
  mimic equipment that has a `panel`, and for each `devices:` row (its readings, commands and setpoints
  from the profile's points).

- **Equipment out of service in the HMI** (#616, #715 PR 5): `<OutOfServicePanel/>` lists the windows
  standing, soonest to end first (why, who, until, time left), with "Return to service" and "Take out of
  service" (equipment, up to 7 days, a one-line reason; the controller asks for the password). A suppressed
  alarm in `<AlarmTable/>` carries `<OutOfServiceBadge/>`: the kind of suppression, why, and for out of
  service who and until. `AlarmClient` gains `outOfService`, `suppressed`, `refreshOutOfService()`,
  `takeOutOfService()` and `returnToService()`, and asks for suppressed alarms (`?suppressed=1`, which an
  older controller ignores). `AlarmClient.active` no longer includes suppressed alarms. The built-in HMI's
  alarms page has both.

- **`<AlarmJournal/>` shows paging rows** (#616, #715): each notification an escalation sent, or tried to
  send, is its own row kind ("Paged, level 2", "sent to bob by sms", "nobody on call (joined late)"),
  filterable (Paged in the event filter) and hidden until the Paging box is ticked, so a screen that never
  paged looks as before. A host fetches them with `alarms.journal(from, to, { kinds: journalKinds(true) })`;
  the controller leaves them out of an unnamed query. New exports: `journalKinds`, `visibleKind`,
  `pagingEvent`, `pagingOutcome`, `STATE_KINDS`; `AlarmEventKind` gains `'notify'`.

- **`<NotesPanel/>`, `<ShiftLog/>` and `NotesClient`** (#720): operator notes about a tag, an asset, an
  alarm (and its occurrence), an area or the plant. Write a note, mark a handover, edit or retract your
  own within the hour, add an addendum to anyone's; the shift log groups by day with handovers on top. A
  note is never overwritten or deleted: "edited" notes show their history. What a person types is kept as
  a draft per person and target, and a write the controller did not keep (no majority on a pair, an
  unconfirmed proposal, a lost race) says why and leaves the text, never "failed" for an outcome that is
  unknown. Signing out, or someone else signing in, takes away the previous person's drafts (shared
  kiosks). Notes of a replaced log history are shown apart and read-only. The built-in HMI has a Log page.

- **`<PushCard/>` and `PushClient`** (#722): notifications and install for this device. Turn on
  asks the browser's permission (it must be a tap, and only after the controller has said it can
  page: a controller with no push never causes a prompt), subscribes, and hands the controller the
  subscription, which belongs to the signed-in person. It says why it cannot instead of showing a
  dead button: plain http ("install needs https"), an iPhone not yet on the Home Screen, a browser
  with no push, signed out, a controller with no push, a blocked permission. The controller never
  returns an endpoint or a key, so the list of other devices names a push service's host only. A
  subscription the controller refuses is dropped from the browser again. The built-in HMI shows it
  on Diagnostics. Pure parts (`pushState`, `readPushEnv`, `enablePush`, `disablePush`,
  `keyBytes`, `endpointId`) are exported.

### Changed

- **`<AuditTable/>` reads at a glance** (#709): the Change column says the substitute actions in a
  few words (`95 until 14:05:00 (live 40)`, `95 → live 40`, `95 by akhan until … → live 41`) and an
  acknowledge-all as the alarms it took (`acknowledged HiTemp, LoFlow`); other objects are
  flattened and clipped, and the whole before/after is under an expandable "raw" on the cell
  (`changeRaw`). Below 640 px of its own width the table stacks, one labelled card per entry,
  instead of scrolling sideways. The user filter takes the bare name the Who column shows
  (`alice`) as well as `user:alice`. `changeText` takes an optional clock formatter.

### Added

- **`<ParameterList/>` cannot overwrite a value edited while its confirm was open** (#718): "Use repo value" sends the values its dry run saw as `expectFrom`; a value that moved makes the controller refuse the set (409, nothing written) and the list says to read again.
- **`<ParameterList/>`** (#718): the setpoint parameters (`GET /api/parameters`) as a table of the
  plant's value, the manifest's `init:`, the range and a drift badge (`in step`, `plant ahead`,
  `committed`, `repo ahead`, `conflict`), with who last edited it, a filter for only where plant and
  repo differ, and the write-back mode. For a repo-ahead or conflict row, "Use repo value" asks the
  controller what would change (a dry run through `POST /api/parameters/import`), confirms it, and
  applies all or nothing; an operator's edit (plant ahead) is never reverted from here. Stacks to
  cards below 640 px. `ParametersClient` and the pure helpers are exported.
- **Modbus points in `<ConfigEditor/>`** (#711): each Modbus driver's manifest file shows its
  sources and points as tables. A point's table, address and scan class and a source's host, port
  and unit id are editable, because a live apply may change those and nothing else; format, scale,
  direction and adding or removing points are shown, not edited. A scan class the driver does not
  declare under `scan-classes:` is named before staging, with the declared ones offered. Pure side
  in `config/modbus.ts`.
- **Commit and patch in `<ConfigReview/>`** (#711): once a change is applied, a Commit button
  (optional message) saves it as a git commit via `POST /api/config/commit`, and Download patch
  fetches `GET /api/config/patch` for controllers that run from a build rather than a checkout; a
  refusal shows the server's text, which names the other way. `ReviewClient.commit()` / `.patch()`.
- **Option lists in `<SchemaForm/>`** (#711): a string field the controller sent `x-options` /
  `x-options-builtin` for (a device's `profile`) is a text input with a suggestion
  list (`Field.options`); built-in profiles that need `naut devices add` say so. Not an enum: any
  text is still accepted and the loader says what is wrong with it.
- **`<ConfigReview/>`** (#711 slice 3), inside `<ConfigEditor/>` (own client `review`): the diff of
  the edited files (`unifiedDiff`, `diffFiles`: the shape of `naut pull --io --dry-run`, pure
  TypeScript), then Stage, Validate (checks, probes, changes, what the first scan will command) and
  Apply with an optional revert-if-silent duration on #706's `/api/io/staged` routes
  (`ReviewClient`). Apply is only enabled on a valid candidate, an edit after staging makes the
  candidate stale, and every refusal says what to do. Seen in a browser against a running controller.
- **`@joyautomation/nautilus-hmi/config`** (#711 slice 2): the configuration screens' kit, in its own
  entry because it carries the `yaml` parser (an HMI that imports only the root never bundles it;
  a test walks the root's import graph to keep that true). `<ConfigEditor/>` reads the controller's
  manifest (`GET /api/config/files`) and schema (`GET /api/config/schema`), shows each driver and
  `devices:` row as a `<SchemaForm/>` and reports the overlay of changed files through
  `onoverlay` (`{files, changed}`); it stages and applies nothing. Edits are text patches
  (`patch`, `renderScalar`): a changed value replaces only its own text, a same-value edit changes
  no byte, and comments, order and flow style survive. Strings the loaders could read as something
  else (`on`, `yes`, `0x10`, `1e3`) are written quoted. The schema walker (`sectionField`,
  `validate`) supports exactly the keywords the drivers and devices sections use and shows
  anything else as raw text, never dropped. `ConfigClient` names the fix for each refusal (sign in,
  the write permission, online edits off, a standby). Editing `driver:` (one) is supported; adding
  a second driver to it asks for a `drivers:` list first.
- **`createAuth`, `AuthClient`, `AuthSession`** (#708): the kit's side of sign-in. Mounted once
  beside `<ConfirmDialog/>`, it installs its fetch for every kit client: a `401` with
  `elevate: true` asks for the password, proves it (`POST /api/elevate`) and repeats the request
  once, byte for byte (one prompt for concurrent refusals; cancel returns the refusal); any other
  `401`, or a dropped stream, is judged by a fresh `/api/me`, and a sign-in that has ended goes
  to `/signin?next=`; a standby's `503` sends the page to the `leader` it names (http(s) only, no
  https→http, a 30 s loop guard kept in `sessionStorage` and no follow without it, never the
  `Location` header). Does nothing without `auth:`. The
  pure rules (`leaderTarget`, `needsPassword`, `refusalMessage`, …) are exported and tested.
- **Role-aware controls** (#708 PR 7b): `WriteNumber`, `WriteToggle`, `CommandButton`, `AckButton`,
  `AlarmTable`, `SubstitutesPanel`, `PortParameters` and `NumberField` (given its new `tag`) grey
  themselves out, with the reason, when
  the signed-in role does not hold the permission for that tag (`deniedFor`, `can`). Area patterns
  come from `/api/me`'s new `areas` and are matched as the controller matches them (`areaMatch`, a
  port of Go's `path.Match`, tested against the controller's own table). `PortParameters` shows a
  lock while a write would ask for the password. A convenience only: the controller decides.
- **Acknowledgements recorded as the signed-in user** (#708 PR 7b): the ack and shelve dialogs drop
  the operator-name field and say whose record it is (`recordedAs`). The controller decides it: a
  request acting as a user is recorded under that user, whatever `by` it sends.
- **`AccountChip`, `ReferralBanner`** (#708 PR 7b): who is signed in, the password window, Sign out
  (through the referral rules on a standby) or Sign in; a standby's unfollowed referral with the
  leader's link. `AuthClient.can`, `.user`, `.signOut`, `currentAuth()`, `passwordState`.
- **`AuditTable`, `AuditClient`** (#709, #708 PR 7b): the audit journal (`GET /api/audit`), filtered
  by user, action, target, result and time; says when the list was cut, and tells a role without
  `audit` so rather than showing an empty table.
- **`askPassword`, and a password mode in `<ConfirmDialog/>`** (#708): the elevation prompt.
  Resolves to what was typed, or null; with no dialog mounted it resolves null at once (never a
  plain-text browser prompt).
- **`kitFetch`, `setKitFetch`**: the fetch every kit client uses unless handed one; `createAuth`
  installs itself there.

- **`PortParameters`, `PortParamClient`** (#705): the parameters of the device
  on an IO-Link port, over `/api/iolink/{port}/params`: what the device's
  IODD says each is (access, allowed range, named values), what it holds,
  and a confirmed write. A read says which device answered (the identity is
  shown, and a value from a device that is not the one expected is marked);
  a refused write changed nothing and says why; a write whose outcome is
  uncertain (the device on the port changed during it, a 5xx, a lost
  connection) is neither a failure nor a success: the panel says the outcome
  is not known and reads the parameter back. Needs a mounted
  `<ConfirmDialog/>`.

- **`SubstitutesPanel`, `SubstituteClient`** (#707): list, start, stop and
  acknowledge substitute values over `/api/substitutes`. The client sends a
  fresh `requestId` per action and reuses it on retry, treats a 503 "outcome
  unknown" as neither success nor failure (it re-reads and says the change
  may still take effect), never retries a 409 blind, and shows a
  `kept: false` warning. Needs a mounted `<ConfirmDialog/>`.
- **`DriverStatus.differs`** (#706): a driver that runs an I/O configuration
  applied live, not the manifest's, carries `differs`, and `DriverStatusCard`
  badges it.

### Changed

- **Refusals read as the controller's reason** (#708): `writeTag`, `AlarmClient` and
  `SubstituteClient` show a refusal's JSON `error`, not the JSON, and `writeTag` no longer says
  "this controller requires an auth token" for every 401/403 (under `auth:` it is "sign in",
  "confirm your password" or the role). `SubstituteClient` classes a 401/403 as `forbidden`
  even when no outcome header came with it (it is a refusal, never "outcome unknown"). A 401/403
  on a RETRY of an unknown start refuses that retry only: `SubstituteSession` keeps the pending
  "may still take effect" entry and returns the refusal's reason.

- **`Quality` gains `'substituted'`** (#707): a value an operator put in
  place of a bad sensor's, which the logic runs on. A new `ValueStatus`
  `substituted` draws it in `--q-substituted` with the badge `SUBST`,
  degraded and, unlike stale and bad, still commandable (the badge is the
  cue); precedence is notPublished > bad >
  substituted > simulated > stale > good. `StateChip` and `EquipmentCard`
  (a dotted border) know it. A `switch` over `Quality` in your own code
  needs the new case.

### Fixed

- **`Modal` (so `<ConfirmDialog/>`) no longer cancels a question that opens right after another** (#708):
  a native `close` event from the first close arrived while the second was on screen and was
  taken as the user closing it. Seen as a password re-prompt (after a wrong password) cancelling
  itself; a confirm asked straight after another could do the same. A close event that finds the
  dialog open again is now ignored (`dialog.ts`).

- **An unknown quality token is drawn as bad, never good.** `valueStatus`
  used to fall through to `good` for a token it did not know, so a newer
  controller's quality reached the screen as trustworthy and commandable.

### Upgrading

- **Sign-in (#708) needs one line in the root layout**, beside `<ConfirmDialog/>`:
  `const auth = createAuth();` then `auth.start()` in `onMount` (and `auth.stop()` on destroy).
  Without it the kit behaves exactly as before: an elevated action is refused with the
  controller's "sign in again" message, a sign-out mid-shift is not noticed until a reload, and a
  standby's referral is not followed. `<ConfirmDialog/>` must be mounted for the password prompt.

## 0.10.0 — 2026-11-18 (minor: no breaking API changes; visual defaults change: grey liquid, single-line ISA-101 pipes, a darker light-theme `--s1`)

### Added

- **A demoted task says so** (#836). The scan diagnostics show
  `DEMOTED (overrun)` or `DEMOTED (CPU limit)` for a task whose real-time
  priority the runtime withdrew mid-run, instead of `REFUSED`, which now
  means only a request the OS turned down at start (`schedVerdict`,
  `SchedStats.demoted` and `guard`).

- **Sense lines and state words on a mimic's labels** (James's review of
  the hand-built lift station, 11-15). A label's `at` names the point its
  reading belongs to, and a dashed sense line joins them. A label's
  `state` shows a state in words as a status chip, the first whose `when`
  tag is true (`labelState(label, tags)`), so a pump says Running, Stopped
  or Fault beside its symbol as well as on it. A bound label of a STRING
  tag shows the text, and `values` gives words for the values a tag takes
  (a step's name, a state code). A pit's `hatchAt` moves its access hatch
  off a riser's line.
- **A tank's pump ranges** (James's round-2 review, 11-15). A `Tank`'s
  `ranges` draw a pump's start and stop as one bracket from on to off,
  each end with its value, beside the scale; ranges that overlap stand in
  columns of their own, so a lead and a lag pump's levels never crowd. An
  alarm mark is also a dotted line across the vessel at its level.
- **`ReadoutRow`** (James, 11-16): a reading as a two-cell row, its name
  in a shaded cell, then the value, unit, sparkline and state in words
  (`<ReadoutRow name="Level" value={62} unit="%" history={buf}
  state={{ text: 'Normal' }} />`). Rows of one width stack as a table.
  Its outline is half way from the ground to `--edge`, stronger than a
  panel's `--border`, so the row holds its shape on the drawing.
- **A label's `as`** (James, 11-16): `chip` (default), `text` (bare text
  with a halo of the background colour, legible over a liquid or a pipe)
  or `row` (a `ReadoutRow`; it may carry both `bind` and `state`), and its
  `width`. `align: "center"` makes `x` its middle. The lift station's pumps say On/Off,
  speed and Lead/Lag this way, stacked and centred over each pump, On
  and Off in plain ink.
- **A tank's range brackets** carry their name above the bracket and
  "On 60" / "Off 30" at its ends, and stand as close to the scale as they
  can:
  one only clears the brackets it overlaps and those of their lines level
  with it, not the widest line on the tank.

### Changed (11-16)

- **The bar at 16 px.** naut's default bar (title, description, screens),
  `StatusPill`, the compact `AlarmBanner` and a `md` `Button` are 16 px
  (`sm` 14 px); the bar's Ack all is `md`.
- **The alarm banner says what it counts**: "2 unacked" in the bar too,
  and "No active alarms" (no bare 0, no "clear") when there are none.

### Changed

- **Readout and state labels' names in `--ink-2`**, not `--muted`: plain
  text, well past AA on the readout's chip.

- **Colour only for state and alarms.** A `Tank`'s liquid is a neutral
  grey (a project can still set `--fluid`); its new `alarm` turns it the
  alarm colour while a condition holds (too hot, out of spec). An alarm
  mark is grey with a hollow arrow until the level reaches it (`alarm`:
  `true`, `"high"` or `"low"`). Sparklines on a mimic's readouts and in
  `EquipmentPanel` draw in ink grey, not the accent blue.
- **Text as the web asks of it:** `naut check` flags text drawn under 12 px
  (was 9), on the page and in every panel; `EquipmentPanel` reads at 16 px
  and is 360 px wide. The selection glow is blue again: blue is the kit's
  highlight and focus colour.
- **Status chips read at arm's length:** `StatusPill` is 13 px, not 12. The
  light theme's `--s1` is a step darker (#2768c0), so white text on it (a
  selected tab, an Auto button) passes 4.5:1.

- **Level marks on a `Tank`.** `marks` puts an arrow and its value at each
  level that matters (a pump's start and stop from a setpoint tag, a high
  alarm at a fixed value) against the vessel, on its left or, with
  `marksSide: "right"`, past its scale, as the lift station's LevelMarks
  does beside its wet well. They draw outside the tank's box, so the
  vessel keeps its size and its place on its pipes; labels too close are
  nudged apart. `<Mimic>` hands a tank with marks the live tags, and
  `naut check` checks each mark's tag.

- **Panels: what a click on a mimic's equipment opens.** A piece of
  equipment's `panel` lists its live readings, setpoints, commands and
  switches (or names another piece whose panel it opens), and the new
  `EquipmentPanel` shows it beside the drawing, as the lift station's
  hand-built panel does. `panelFor(doc, id)` resolves one. `<Mimic>`
  takes `clickable` (which equipment a click goes to; the rest let a
  click through to what's under them, all but their own controls) and
  `trends` (a sparkline of its last few minutes in every bound label;
  `"trend"`, `"min"` and `"max"` on a label). A doc's `description` is a
  line on what it shows. `sampleTag` / `tagHistory` keep the series, once
  a second per tag, across page changes.

- **A setpoint field with no `decimals` shows its value as it is** (up to
  four places): a gain of 4.25 reads 4.25 and 0.07 reads 0.07, where they
  were rounded to one place (screen evals, arm N: Kp, Ki and Kd in a panel
  that gave no `decimals` read 4.3, 0.1 and 0.3).

### Changed

- **Pipes on an ISA-101 screen are single lines.** `<Mimic>` draws a pipe
  as one 4 px line when its look is `isa101` (the default), as a P&ID
  draws a process line, the flow dashes on it; the walled tube stays for
  `look="realistic"` and for a `<Pipe>` drawn on its own. Five headers
  under a row of filters read as five lines, not a band of tubes. Tee
  dots are 10 px on a line.

### Added

- **The screen routes a pipe itself.** A mimic pipe with `"routing":
  "auto"` names what it connects, a port at each end or another pipe it
  tees into (`"to": {"pipe": "AIR_HDR"}`), and `<Mimic>` draws the line:
  square, clear of equipment and labels by 10 units, with as few bends
  and crossings as it can, never along another pipe, its tees dotted.
  Points on it are waypoints. The router is `routePipes()` (route.ts),
  and `autoRoutes()` routes a document's pipes for both renderers, so the
  VS Code editor draws them the same. `naut check` checks the ends, and
  reports a routed pipe with no clear way (drawn straight across).

- **A pipe through a label is reported.** `<Mimic>` marks each pipe's
  line (`data-pipe`), and `naut check`'s render pass reports a tag or a
  reading on the drawing with a pipe running through it, where the line
  shows (a pipe under an instrument's bubble is hidden by it, and isn't
  reported). `naut check` also reports a key a kit component doesn't
  take: a binding to a prop it doesn't have (`running` on a `Valve`), a
  prop put beside `props` instead of in it (`"openPct": 50`). Both
  showed nothing, without a word (screen evals, arm J).

- **`SetpointGroup`.** A built-in mimic component: a titled group of
  setpoint fields that reads and writes the tags its `items` name and is
  as tall as its fields, so no field spills out of its box. `naut check`
  checks the items' tags; the editor's palette has it. (Screen evals, the
  batch skid: every setpoint shown and writable in 11 of 12 runs that had
  it, 4 of 6 without.)

### Fixed

- **`Histogram`: the last tick no longer prints over the unit.** A tick
  label that would reach the unit at the right end of the axis is left
  out (`28` over `ms` in the lift station's scan time distribution, found
  by `naut check`'s new text-over-text warning).

### Added

- **`OffPage`: a P&ID's off-page connector.** A built-in mimic component:
  the arrow a line runs into where the drawing stops showing it, named
  for where it goes (`label: "TO FILTER GALLERY"`, `dir`: the way it
  points), for a line that goes on to another screen. Ports `top`,
  `left`, `right`, `bottom`.

- **What an operator scrolls to reach, reported.** `naut check`'s render
  warns of controls and text that sit mostly below the bottom of a
  1920×1080 window, or are hidden in a box that scrolls or clips (a
  setpoint panel spilling out of its box on a mimic counts), naming
  them. `/components` is exempt. The text-over-text check also counts
  what's in a field, so a label drawn over a setpoint box is reported.

- **Text drawn over text, reported.** `naut check`'s render warns of a
  label drawn over another (a tag over the next valve's state, one
  connector's name over the next), naming the pairs. An `OffPage` with no
  `width` is as wide as its label.

- **Pipes that can't be traced, reported.** `<Mimic>` lists a pipe that
  passes under three or more others (`CROSSED_MANY`) on its root
  (`data-crossed`), and `naut check`'s render warns of it with what to do:
  headers on the side their lines leave from, nearest first in the order
  the drops reach them, every drop still run to its header.

- **Tees dotted, crossings gapped.** Where a pipe ends on another run (or
  turns onto it), `<Mimic>` and the mimic editor draw a dot on the run, as
  a schematic marks a connection; where two pipes cross without joining,
  the under pipe now stops 6 px clear of the over pipe's walls (masked,
  not redrawn, so the over pipe has no seams). At the size an operator
  sees a screen, a tee and a crossing had looked alike: a line meeting a
  line. `pipeTees(paths)` finds them; two pipes meeting end to end (an
  elbow) get no dot.

- **`/components`: every component in every state.** naut's screens get a
  page that draws each of the project's own components in each of the
  `examples` its `{Name}.component.json` gives (name → props), at the box
  a screen gives it, and `naut check` renders it, so a state that throws or
  reads badly shows before the plant reaches it. A screen component with
  no examples is a `naut check` warning. The mimic editor's preview pane
  now reads a `preview` written flat (the props themselves, as the guide
  showed it) and falls back to the first example.

- **`--muted` text reaches AA contrast.** `#898781` → `#8d8b85` (dark) and
  `#74726a` → `#68665e` (light): 4.6:1 on `--surface-2`, the lowest ground,
  where it was 4.4:1 and 3.9:1. The palette test now holds every text
  token (`--ink`, `--ink-2`, `--muted`) to 4.5:1 on every ground, as
  `naut check` holds a screen's text.

- **Crossings drawn as crossings.** Where two pipes cross without either
  ending there, `<Mimic>` (and the mimic editor) breaks the steeper one
  either side of the flatter one, as P&ID drafting does, instead of
  letting the layered walls merge them into what reads as a tee. Headers
  with drops crossing under them no longer turn into a grid of boxes.
  `pipeCrossings(paths)` finds them. A plain label now has a patch of the
  bore colour behind its text, so a line under it breaks for it.

- **`<Mimic fit="contain">`: the whole drawing at once.** Scaled to fit
  its container's width and the height from its top to the container's
  bottom, and centred across, so an overview never runs off the bottom of
  the window. naut's own pages for `*.mimic.json` use it. The default,
  `fit="width"`, is unchanged. The root carries `data-scale` and
  `data-canvas`, which `naut check` reads to say when a drawing runs off
  the bottom of a 1920×1080 window or is drawn too small to read.

- **Units: what repeats, written once.** A mimic's `units` draws its
  equipment, pipes and labels once per value of `each`, `{n}` filled in
  and each copy moved by `step`. `<Mimic>` draws them out with
  `expandUnits(doc)`, which naut's build and `naut check` match (a shared
  fixture, `testdata/mimic-units`); the mimic editor shows the copies
  outlined and locked.

- **`brokenPipes(pipes, getPort)`** lists the pipes that draw nothing and
  why: an anchored end whose equipment or port isn't there
  (`"F1_INF.a"`), or ends and points that all land on one spot.
  `<Mimic>` puts the list on its root as `data-broken-pipes` (JSON) when
  there are any, which `naut check` reads when it renders a screen.

### Fixed

- **ScanDiagnostics before the first scan.** A frame from a runtime that
  hasn't scanned yet (or a standby replica, which doesn't) used to carry
  `recent: null`, and the panel threw. The runtime now sends `[]`, and the
  panel reads a missing history as empty either way.

- **A pipe with no points no longer blanks the screen.** A pipe anchored
  at both ends (`from` and `to`) with no bends may leave `points` out, as a
  scene's pipe may; `<Mimic>` reads it as `[]`. One such pipe used to throw
  and leave the whole screen blank.

- **A project component fills its box.** `<Mimic>` gives equipment placed
  from `registry` a box of the document's `width` and `height`, so a
  component drawn at `width: 100%; height: 100%` (an `<svg>` with a
  `viewBox`) fills it instead of collapsing to the browser's default
  300 × 150. Built-ins size themselves from those props, as before.

### Added

- **Operable mimics.** `<Mimic write={client.writeTag}>` hands every piece
  of equipment a `write(name, value)` prop, so a screen's controls command
  the plant; without it they say the screen is read-only. `CommandButton`
  and `WriteToggle` are mimic built-ins (no ports), placed by name like
  `Tank`.

- **`Tank` shapes.** `shape` says what kind of tank it is: a closed
  `vessel` (the default, as before), an `open` basin with no roof, or a
  below-grade `pit` (a wet well or sump: square concrete walls, a cover
  slab with an access hatch at grade, and hatched ground beside and below
  it). A pit reserves a band for its ground, so the scale and the label
  sit outside it; `tankGeometry` and `builtinParts` take the shape too, so
  ports on the vessel land on its walls. In a mimic: `"props": { "shape":
  "pit" }`. `TankShape` is exported.
- **`Mimic` `selected`.** The id of the equipment to mark as selected
  (its faceplate open, say): it keeps a soft glow, the 2D counterpart of
  the 3D view's selection cage. Clickable equipment gets `aria-pressed`.

### Changed

- **Clickable mimic equipment glows instead of drawing a box.** Hover
  brightens the drawing and fades in a glow that follows its own shape
  (a drop shadow), where the 2px outline traced its whole box and
  snapped on and off. Keyboard focus and the selected equipment keep a
  softer glow. No transition under `prefers-reduced-motion`.
- **`AlarmTable` stacks wherever its columns don't fit.** It switched to
  one card per alarm below 640px of its own width, but its columns need
  1052px, so between the two it scrolled sideways (in a side panel, say).
  It now stacks below 1080px.

## 0.9.0 — 2026-11-05 (minor; one breaking change, below)

### Added

- **Mimic equipment resizes and lays itself out.** `MimicEquipment.height`
  sits beside `width`; a built-in laid out to width × height grows its
  body (the vessel, the valve body, the motor can) while text, scales and
  actuators keep their size. At its own proportions a component still
  scales exactly as before. `tracks()` and `fitBox()` (a CSS-grid-style
  track split and the size/scale rule) are exported for your own
  components, and `tankGeometry` / `valveGeometry` / `pumpGeometry` /
  `builtinParts` for code that needs the built-ins' layout without a DOM.
- **Ports anchored to a part of the drawing.** A port may name a `part`
  (an element its component marks `data-part="body"`); its `x`/`y` are
  then fractions of that part, so it stays on the valve body or the vessel
  wall at any size. `partRect()` measures a part off the DOM; both
  renderers use it. The built-ins' default ports are part-anchored now:
  Tank on its `vessel`, Valve on its `body` (which runs the full width, so
  the ports are on the body's ends), Pump on its `suction` and `discharge`
  nozzles.
- **Looks.** `MimicDoc.look` (`isa101`, the default, or `realistic`; a
  `look` prop on `<Mimic>` overrides it) is passed to every component as
  its `look` prop. ISA-101 is flat grey with state shown by fill (an open
  valve or a running pump is solid); realistic is shaded steel and liquid
  with coloured indicators.
- **`--edge`, an outline token, and the equipment uses it.** Tank,
  Pump and Pipe outlined their walls with `--axis`, a chart-axis grey at
  about 1.5:1 on the dark card, so a stopped pump all but vanished.
  `--edge` holds at least 3:1 on `--surface`, `--bg` and `--surface-2` in
  both themes (a test checks it). A host that themed `--axis` to restyle
  outlines should theme `--edge` instead; `--pipe-wall` / `--pipe-dead`
  still override the pipe.
- **`palette.css`**: the colour tokens on their own (`theme.css` imports
  it), and `data-theme` now works on any element, so a subtree can show
  the other theme. The bare-`:root` dark set is under `:where()`, so a
  host's own `:root` overrides win regardless of import order.
- **`<Heater>`**: an immersion element that glows with `powerPct`,
  convection bubbles rising off it. Place it over a Tank.

### Changed (breaking)

- **`<Tank>` is a plain vessel.** `tempC` and `heaterPct` are gone (the
  liquid no longer takes a temperature colour and the coil is the
  separate `<Heater>`). A doc that bound them: bind the heater tag to a
  Heater instance over the tank, and show the temperature in a label.

## 0.8.0 — 2026-10-15 (minor: additive, no breaking changes)

### Added

- **`<AlarmSign>`: one shape per priority, drawn.** Critical is an octagon,
  high a triangle, medium a diamond, low a circle and diagnostic a square,
  each with a mark inside (`!!`, `!`, `!`, `i`, `?`) and the priority's
  colour, so a level reads by shape before colour. It is the 3D package's
  sign moved into the kit, so the banner, the alarm table, the 3D markers
  and an app's own lists draw the same thing. `hollow` outlines it for an
  alarm back to normal and waiting for acknowledgement; `ink` (the mark and
  outline, default `var(--surface)`) keeps it legible in either theme.
  `PRIORITY_SIGN` and the `PrioritySign` type come with it. Neither ISA-18.2
  nor ISA-101 prescribes the shapes, only that colour never carries
  priority alone.
- **Two icons:** `equals` and `arrows-right-left`, from Heroicons like the
  rest.

### Changed

- **`<AlarmBanner>` and `<AlarmTable>` draw `<AlarmSign>`** instead of a
  text glyph. High and medium were both `▲`, told apart by colour alone.
- **`PRIORITY_META.glyph` matches the signs** (`⬣ ▲ ◆ ● ■`) and is for
  plain text only (a CSV, a notification).

## 0.7.1 — 2026-10-14 (patch)

### Fixed

- **Anchored pipe ends land where the mimic editor draws them.** `<Mimic>`
  measures each equipment's box to place its ports, and a bare inline
  `<svg>` leaves a few pixels of descender space under it, so the measured
  box was taller than the drawing and every anchored end sat a little low:
  a jog into a pump's inlet, a tilt out of a valve, where the editor drew a
  straight run. Equipment SVGs now render `display: block` inside `<Mimic>`,
  the rule the editor already had.

### Changed

- **Doc comments use generic example names.** The examples in `tags.ts`,
  `confirm.ts` and the other modules' comments now use synthetic tag names
  (`ZONE15_FIT_001`) and a generic operator (`operator1`). No code change.

## 0.7.0 — 2026-10-04 (minor: additive, no breaking changes)

### Added

- **Scan lateness and task placement on `ScanDiagnostics`.** `ScanStats`
  and each `TaskStats` carry a `lateness` block (late/overrun/missed
  counters, p50/p99/p99.9/max, a log-spaced histogram) and a `sched` block
  (requested CPUs and SCHED_FIFO priority, whether the OS granted them).
  The panel shows late-scan, p99 and max tiles, a lateness histogram, and
  late/p99/max columns plus placement (`cpu 2 · fifo 50`, flagged REFUSED)
  on the tasks table. New `Lateness` and `SchedStats` types.

### Fixed

- **`BUILTIN_PORTS` for `Tank`, `Pump` and `Valve` sit on the drawings.** The
  defaults were box-edge cardinals, so a pipe anchored to one began beside
  the equipment: off the tank's shell, on its level scale, beside the pump's
  casing. They are now measured off each SVG (the tank shell, the pump's
  suction stub and top discharge nozzle, the valve body's ends) and carry an
  explicit `dir`, since `inferPortDir()` only reads directions off exact box
  edges. An instance with its own `ports` renders as before.

## 0.6.0 — 2026-09-10 (minor: additive, no breaking changes)

Everything below came out of the Riverbend WTP recreation (`riverbend/wtp/host/hmi`), which ported an
Ignition Perspective application onto this kit and kept a running list of what it had to build
locally. These are those items, generalised — the app now imports them and its local copies are
gone. Nothing here changes an existing component's default rendering.

### Added — porting a legacy HMI

- **`CoordinateCanvas`** (+ `./canvas.ts`: `CanvasSpec`, `CanvasNode`, `CanvasRegistry`,
  `CONTAINER_TYPES`, `inlineStyle`, `flexStyle`, `walkSpec`). A fixed coordinate plane scaled to
  the viewport, with a component **registry** (and/or a `leaf` snippet) injected by the host app.
  The single most reusable thing for anyone porting an Ignition, FactoryTalk or WinCC project:
  every legacy screen is a fixed plane of absolutely-placed symbols that must keep its aspect
  ratio. Hooks for live `visible` / `style` / `href` bindings keep the transcriber out of the kit.
- **`EquipSymbol`** — a raster symbol with SCADA state chrome: run tint, simulate/comm-fail
  outline, fault bell, A/M · R/L chips, and `contain`-fit sizing when both `width` and `height`
  are given (legacy symbol PNGs have wildly different aspect ratios; sizing off `width` alone
  renders half of them four times too tall).
- **`ScaleBar`** — the moving analog indicator: a value against a scale cut into coloured alarm
  bands, vertical or horizontal. A disabled limit is `null` rather than a separate enable flag, so
  a UDT's per-limit enable maps straight onto the prop.
- **`StatusRow`** (+ `RowState`) — one device per line: mode chips, name, value snippet, on a
  background carrying `'on' | 'off' | 'fault' | 'unknown'`. `unknown` never collapses into `off`.
- **`LevelTank`** — a level-only vessel: range, band marks, an overflow mark, percentage and
  volume labels. The kit's `Tank` remains the heated-vessel twin (`tempC` / `heaterPct`), unchanged.
- **Schematic glyphs** `TankGlyph`, `PumpGlyph`, `ValveGlyph`, `FlowLink` — bare SVG `<g>`
  primitives for a network view you lay out yourself. `FlowLink` draws its marching dashes only
  when `flowing`, so a still line means still water.

### Added — the component catalog

A storybook for a plant, kept inside the plant. Every deployment ends up wanting a `/components`
route — a page that shows what each symbol looks like in every state the process can put it in —
and every deployment writes the same two screens to get it. The **registry** stays in the app
(its symbols, its process systems, its equipment families are none of the kit's business); the
kit ships the shape and the two screens that render any registry of that shape.

- **`./catalog.ts`** — `Story` (`slug`, `title`, `blurb`, `component?`, `variants?`, `note?`,
  `tags?`), `Variant` (`name`, `props`, `note?`), `StoryGroup` (`id`, `title`, `blurb?`,
  `stories`), plus the pure helpers the screens run on: `isPreviewable`, `previewVariant`,
  `findStory`, `neighbors`, `allStories`, `storyCount`, `filterGroups`, `formatProps`.
- **`CatalogIndex`** — the grouped grid: every story as a card carrying a **live** preview of its
  first variant, sectioned by group, with an optional filter box. The card renders the component,
  not a screenshot; a screenshot goes stale the moment someone changes a fill, and a catalog that
  lies about the current look is worse than no catalog.
- **`CatalogEntry`** — one story: group eyebrow, title, blurb, every variant on its own stage with
  its note, and a collapsed `props` readout. The readout is the part that earns the page — a
  picture tells you the component exists, the props tell you how to get that picture in your own
  screen, which is the question anyone opening a catalog actually has.
- **`Story.component` is optional, and that is the design.** A variant must render from STATIC
  PROPS ALONE: a catalog that needs a live subscription to draw a card is blank exactly when
  someone is looking at it — during a comms failure. Real HMI code is full of components that read
  their own data (a tag path, a store, a fetch), and those cannot honour it. So a story with no
  component renders as a **live-only card** carrying `note`: still named, still grouped, still
  searchable, saying *why* it has no preview. That is information; a broken box is not, and
  dropping it from the list is worse than either.
- **`formatProps`** is not `JSON.stringify`. Story props carry event handlers, components and
  500-point trend arrays: functions become `ƒ()`, long arrays elide to `[…N items]`, long strings
  truncate, cycles are named (an ancestor stack, so a value referenced twice as a *sibling* is
  still rendered rather than falsely reported as circular), and a value that refuses to serialise
  degrades to a comment. The readout is documentation, and documentation must not be the thing
  that takes a screen down.

### Added — writing back

- **`WriteNumber`**, **`WriteToggle`**, **`CommandButton`** — a labelled setpoint field, a
  lamp/switch and a momentary pushbutton, all API-agnostic: each takes `write(name, value)`
  resolving to `null` on success or the controller's refusal reason (the shape
  `RealtimeClient.writeTag` already returns). Refusals render on the control; `readonly` +
  `readonlyReason` covers a point the runtime will not accept.

### Added — trends and tags

- **`useTrend(client, tag, opts)`** (`./trend.svelte.ts`) — one tag's trend, live off the SSE
  stream and backfilled from `GET /api/history` on mount and on every stream reopen. Buffers are
  shared and refcounted per (client, tag, window).
- **`fetchHistory`**, **`historyAvailable`**, **`mergeHistory`** (`./history.ts`) — the historian
  query, a `/history/span` probe so "no historian configured" is reported as data rather than as a
  failed query, and the splice that lets the live buffer win over bucket-averaged history.
- **`tagAt`**, **`numAt`**, **`boolAt`**, **`hasTagAt`**, **`numericLeaves`** (`./tags.ts`) —
  dotted struct-path resolution against a frame's tag map, and an enumeration of every finite
  number a runtime is currently publishing. Build a tag picker from `numericLeaves` and it can
  never offer a tag that resolves to nothing.

### Added — the frame floor: non-tag blocks sent only when they change

Tag filters and tag deltas both shrink the same part of the frame, and on the WTP host they ran
into what was left: every frame carried **~17.9 kB that had nothing to do with tags** — ~12.8 kB
of driver status (55 Sparkplug device rows plus the host's per-node roster in `extra`), ~5 kB of
scan diagnostics, and the alarm counts — re-sent four times a second whether or not anything in
them had moved. A client subscribed to *no tags at all* still pulled **4.35 MB a minute**. The
controller now gates those blocks by the same rule as the tags (absent means unchanged) and the
kit merges them: **4.3 MB/min → 0.15 MB/min**, ~28× less, measured over a minute of a 250 ms
stream with a resync every 30 s (`go test ./server/ -run XXX -bench FrameFloor`).

- **`mergeDelta` retains the non-tag blocks** — `scan`, `drivers` and `alarms` are put back on
  every published frame from the last one seen, so `frame.drivers` and friends are complete
  whether or not this frame carried them, and no component learns the difference. A `full` frame
  replaces the retained set rather than merging into it, so a driver removed from the controller
  disappears on the next resync. `quality` is deliberately *not* retained: absent already means
  "every tag is good", and a field cannot mean both that and "unchanged".
- **`DeltaState.blocks`** — the retained set, for anyone driving the merge themselves.
- **`RealtimeClient` asks for it** (`?blocks=delta`, sent whenever `delta` is on). Opt-in on the
  wire, separately from deltas, for the same reason deltas are: an HMI built against the older
  protocol merges tags but not blocks, so gating them for it would blank its driver panel between
  changes — the same failure wearing the same disguise. Asking an older controller is harmless:
  it ignores the parameter and keeps sending every block, which merges to the same thing.
- **`DriverMetric.atMs` and `DriverStatus.asOfMs`** — a freshness readout now travels as the
  MOMENT rather than a pre-rendered age, because a rendered age changes on every build and would
  have put 13 kB on the wire four times a second. `DriverStatusCard` renders `atMs` against the
  status's own `asOfMs` (when the server observed it), *not* against the clock — a block sent 20 s
  ago must still say "last publish 0.2s", not creep upward and snap back on every resync. Uptime
  still runs off `sinceMs` and the live clock, which is an absolute start time and grows honestly.
  `text` is still sent, so a card written before `atMs` renders as it always did.
- **`ControllerMeta.blockDeltas`** — the capability flag for `?blocks=delta`.

**Upgrading:** a kit older than this against a controller with the gate is unaffected — the
controller only gates for clients that ask. Apps that parse the SSE stream themselves (rather than
through `RealtimeClient`) and send `?blocks=delta` must merge the blocks the way `mergeDelta`
does, or a driver panel will blink out between changes.

### Added — subscriptions: deltas, filters, data quality

The two things that separate a demo HMI from one a plant runs on: how much a client has to pull to
draw a screen, and whether it can tell a live number from an old one. Both land in the controller
(`server`/`runtime`/`io`) and both are surfaced here. Measured on the WTP host: `/api/state` was
571 KB and one SSE client pulled ~2 MB per ten seconds, which is fine for one wall screen and
hopeless for tablets.

- **`RealtimeOptions.delta`** (default **`true`**) — ask the controller for delta frames. After the
  first full snapshot only changed tags cross the wire, and the client merges them, so
  `frame.tags` is always complete and nothing downstream changes. **~17× less on the wire** at 10k
  tags / 5% churn (280 kB → 17 kB per client per tick); ~51× at 1% churn. A controller that
  predates deltas sends frames with no `seq` and is passed through untouched, so turning it on is
  never a compatibility risk.
- **`RealtimeOptions.tags`** — glob patterns (`['RTU9_*', '*_LIT_*']`) narrowing the subscription
  server-side, applied to the first frame too. Composes with `delta`, and each is useful alone:
  filters help most when a screen is small, deltas when the plant is quiet.
- **`RealtimeClient.quality(tag)`** / **`.isGood(tag)`**, and **`Quality`**
  (`'good' | 'stale' | 'bad' | 'notConnected'`) — per-tag data quality as the controller reports
  it. This is the axis the kit could not see: `tags.ts` detects a tag's *absence* (a screen bound
  to an unpublished point shows "—", never a confident zero), but a tag that was published and had
  merely gone stale was indistinguishable from a live one — finite number, resolving binding,
  gauge rendered at full confidence. Apps were left inferring "comms bad" from magic values.
  `quality()` resolves a dotted member path to its root tag: a UDT arrives from its source whole.
  **Check `ControllerMeta.quality` before drawing a badge** — an empty quality map looks exactly
  like a healthy plant, and on a controller that cannot report quality a green badge is a lie.
- **`RealtimeClient.seq` / `.resyncs`** — the current connection's frame counter and the number of
  gap-triggered reconnects (normally zero for a session's life; a climbing number is a transport
  problem, not a tuning knob).
- **`mergeDelta` / `emptyDelta` / `DeltaState`** (`./delta.ts`) — the merge rules as a pure,
  dependency-free function, extracted because this is the one piece of the kit that can silently
  mislead an operator: a merge bug does not throw or blank a screen, it freezes one number at
  whatever it last was on a page that otherwise looks alive.
- **`NautilusFrame.quality` / `.seq` / `.full`** and **`ControllerMeta.quality` / `.deltas`** —
  the wire shapes, all optional and all absent on older controllers.
- **`packTagPatterns(names, {max})`**, **`mergeTagPatterns`**, **`tagPatternMatches`**,
  **`tagInPatterns`**, **`MAX_TAG_PATTERNS`**, **`NO_TAGS`** (`./tags.ts`) — turning "this screen
  draws these tags" into the handful of globs one subscription accepts. `RealtimeOptions.tags`
  takes patterns and the controller caps them at 40 per connection; a real screen routinely names
  more than that (the Riverbend `/system` schematic binds **217** top-level tags), so something has
  to pack the list — and the one property that must never be traded away is that the result is a
  **superset** of what was asked for. A pattern set that drops a tag does not error: it leaves one
  live instrument reading "—" forever, on a screen that otherwise looks healthy. Every merge
  widens, greedily and cheapest-first, preferring `?` (bounded: one character's worth of siblings
  per position) over `*` (unbounded: `RTU32_*` is 514 tags on that host). Measured: those 217 tags
  pack into 40 patterns matching **200** of the controller's 10,236 — 187 asked for, 13 swept up.
  A prefix-only packer matches 7,593. Tested at every cap down to one pattern.
  `NO_TAGS` is how a client says *no tags at all*, which `tags: []` cannot: `[]` has always meant
  everything. It is worth having — the frame's alarm summary, driver status and scan diagnostics
  are never filtered, so a screen that draws no tags can still be live. (They are now sent only
  when they change; the merge keeps them complete. See the frame-floor section above.)
- **`RealtimeClient.bytesReceived` / `.frames`** — payload characters and frames received since the
  client was created, across reconnects (unlike `seq`, which is the connection's counter). They
  exist to be measured: "filtering the subscription made this screen cheaper" is a claim about
  bytes, and the alternative is reading a browser network panel by hand, which cannot separate two
  streams on one page and cannot be asserted on at all.
- **`RealtimeClient.tagFilter`** — the patterns this client subscribed to, `[]` for unfiltered.
  Fixed at construction, because the controller applies `?tags=` per connection: changing a
  subscription means opening a new client, and this is what a diagnostics panel prints.
- **`FrameSource<T>`** — the half of `RealtimeClient` that `useTrend` and `AlarmClient` actually
  use (`frame`, `onFrame`, `onOpen`), now an interface those two accept instead of the class.
  `RealtimeClient` satisfies it structurally, so every existing caller is unaffected. It exists so
  an app can put its OWN object in front of the client: the Riverbend HMI swaps the underlying
  connection whenever the open screen changes what it needs, and hands the kit a stable facade
  that forwards to whichever connection is live — trend buffers are keyed on that identity, and a
  callback bound to a replaced client simply stops being called.

### Added — the house style, and the token layer it needed

`theme.css` grows from a palette into the full house token layer, surveyed off `@joyautomation/salt`
and the two web properties that already use it. **Every existing token name still resolves** — see
the mapping table below — so nothing that consumes 0.5.0 breaks.

- **Type**: `--font` is now Space Grotesk, `--mono` is IBM Plex Mono, and `--font-display`
  (Righteous) joins them for a header wordmark — **chrome only, never a process value**. The size
  scale is unchanged. Three weight tokens name the house half-steps that carry as much of the
  hierarchy as size does: `--weight-control` 550 · `--weight-numeric` 650 · `--weight-eyebrow` 700.
- **Space**: `--space-unit` (salt's `0.325rem`) and `--space-1 … --space-8` on it — the layer the
  kit was missing, and the reason literal px kept reappearing in component styles.
- **Radii**: `--radius-sm` (6px, controls and chips) and `--radius-pill` join `--radius` (10px,
  unchanged, panels and faceplates).
- **Depth**: `--elevation-float`, the ONE elevation, for things that actually float. Plus
  `--tint-strength` / `--wash-strength` so a tint is the same tint everywhere, `--overlay` for the
  ground a modal is seen against, and `--transition` / `--transition-slow` (0.12/0.15s).
- **Utility classes**: `.eyebrow` (the house micro-label, now a class instead of a copied five-line
  rule), `.readout` (mono · tabular · 650), `.float`, `.inset`, `.tint`.
- **Meaning-carrying colour, named.** The fifteen literals a legacy port keeps because they record
  a *fact* rather than a taste are re-expressed as roles on the reserved safety palette:
  `--q-good`, `--q-stale`, `--q-bad`, **`--q-notpublished`** (the source's 3.5px magenta comm-fail
  border — *this point is not being published*), **`--q-simulated`** (its 3px orange outline), and
  the equipment-state family `--eq-state-run` / `-stop` / `-fault` / `-unknown` / `-run-wash`
  (`unknown` deliberately not collapsing into `stop`). One line each restores the literal magenta
  and orange for a site whose operators are trained on them.
- **`./fonts.css`** — a new export that self-hosts the three faces through `@fontsource`
  (`@fontsource-variable/space-grotesk`, `@fontsource/ibm-plex-mono`, `@fontsource/righteous`,
  now dependencies). Deliberately **separate from `theme.css`**, which only names the families with
  full fallback stacks: an app with its own typography pays nothing, and an app that wants the house
  faces gets them from its own bundle. **Never a Google Fonts `<link>`** — an HMI runs on an
  isolated OT network as often as not.

#### Token mapping — 0.5.0 → 0.6.0

Nothing was renamed or removed; two families changed *value* and everything else is additive.

| 0.5.0 | 0.6.0 | note |
| --- | --- | --- |
| `--font` `system-ui, …` | `'Space Grotesk', system-ui, …` | same name, house face first, same fallbacks |
| `--mono` `ui-monospace, …` | `'IBM Plex Mono', ui-monospace, …` | same name, house face first |
| `--accent` `#3987e5`/`#2a6fc9` | `#06b6d4` (dark) / `#0e7490` (light) | the house cyan brand |
| `--primary-bg/-border/-hover` | cyan steps `#155e75`/`#0e7490`/`#0891b2` (dark), `#0e7490`/`#22a3bd`/`#155e75` (light) | follow `--accent` |
| `--radius` 10px | unchanged | |
| `--font-2xs … --font-lg` | unchanged | |
| `--bg --surface --surface-2 --border --ink --ink-2 --muted --grid --axis --hover` | unchanged | the kit's light/dark sets are adopted verbatim |
| `--s1 --s2 --s3 --s5`, `--good --warn --serious --crit` | unchanged | safety colours stay reserved |
| literal `6px`/`8px` radii inside components | `var(--radius-sm)` | same rendering |
| literal `4/8/10/14px` gaps and padding | `var(--space-1 … --space-3)` | ±0.4px where the scale lands nearby |
| `button` / `.btn` base rule | `--radius-sm`, `--space-2 var(--space-3)` padding, `:active { translateY(1px) }` | the house button idiom; ~3px taller, 6px corners |
| `.card` base rule | padding `var(--space-3)` (15.6px, was 16px) | |
| — | `--font-display`, `--weight-*`, `--space-*`, `--radius-sm`, `--radius-pill`, `--elevation-float`, `--tint-strength`, `--wash-strength`, `--overlay`, `--transition*`, `--q-*`, `--eq-state-*` | new |

### Added — the faceplate standard, cards, and confirmation

- **`FaceplateShell`** — one faceplate layout for every equipment family: header (label · tag path ·
  quality chip · `SIM` chip · close) → state strip → hero → tabs → footer action row. A plant has
  four or five families and no more; it does not have one faceplate per device, which is how a
  project ends up with six hand-written valve popups that drift apart. **Two hosts from one prop**:
  `as="modal"` is a native `<dialog>` (focus trap, top layer, Escape); `as="page"` lays the same
  regions out as a route, for the small-screen rule where tapping a card navigates instead of
  opening a popup; `as="auto"` (default) picks by viewport width against `breakpoint` (900px).
  Supplying the `sim` snippet appends a standard **Sim** tab — per-equipment `SIMULATE`/`SIMVALUE`
  is a production feature of the controller, not a demo affordance. The `footer` snippet receives
  **`writable`**, which is quality-gated but *sim-permitted*: stale, bad and unpublished disable a
  control; simulated leaves it enabled and raises a persistent
  `SIMULATED — not commanding the plant` banner instead. `Faceplate` is unchanged and remains the
  bare chrome underneath.
- **`EquipmentCard`** — what a schematic becomes when the screen is too narrow to hold it: symbol
  slot (or an `EquipSymbol` from `src`), an eyebrow description with the alarm bell at its right,
  one to three quality-aware values, a state-chip row, an optional sparkline, and **the whole card
  as one tap target**. **Quality drives the border** — solid `--q-notpublished`, dashed
  `--q-simulated` — the legacy magenta/orange convention, tokenised, so a card can never show a
  confident number for a point the runtime is not publishing.
- **`ValueText`** — the quality-aware value primitive, and now the only place in the kit that
  renders a number an operator reads. Takes the value plus the two facts about it and draws the
  indication once: `notPublished > bad > simulated > stale > good`. The value is **never blanked**
  for stale or bad — it is what the plant last was, and the number plus its age beats a dash. Only
  an unpublished point loses its number.
- **`StateChip`** — the house state chip (`--font-2xs`, pill radius, `1px var(--space-1)`, colour
  from the safety set), taking either a `StatusKind` or a `ValueStatus`, so a quality chip and a
  state chip are one component. Denser than `StatusPill`, which is unchanged.
- **`ConfirmDialog`** + **`confirm()`** — one dialog, mounted once next to `<Toast/>`, for every
  irreversible or plant-affecting action. Promise-based on purpose: `if (await confirm({…}))` at
  the call site cannot forget to ask, which a per-call-site `open` boolean plus a callback very much
  can. Requests **queue**, each keeping its own promise, so an operator who triggers two confirmable
  actions before answering either loses neither. Escape and the backdrop cancel; **the confirm
  button is never the focused default**. `operator: true` shows the editable name field, prefilled
  from `localStorage` — the last point before an unauthenticated, permanent record is written.
  Called with no host mounted it warns once and falls through to `window.confirm` rather than
  returning a promise that never settles.
- **`AckButton`** (+ `worstFirst`, `ackLine`) and **`AlarmTable.confirmAck`** — ack routed through
  the dialog with the alarms enumerated worst first. **Both paths confirm**: Ack All *and* a single
  row, because there is no role gate to slow an accidental click and the record cannot be undone.
  `confirmAck` defaults to `false`, so nothing changes for an existing caller.
- **`./quality.ts`** — `valueStatus`, `isWritable`, `formatValue`, `formatAge`, `STATUS_META`. The
  precedence order and the never-a-confident-zero rule as pure functions, so they are testable and
  so an app can gate its own controls on exactly what the kit draws.
- **`./confirm.ts`** — `createConfirmQueue`, `splitItems`, `getOperator`, `setOperator`. The whole
  decidable half of the dialog, runes-free and unit-tested.

### Added — Sparkline & TrendChart (wave-5 fidelity backlog)

- **`Sparkline`** gained **`compact`** — tighter insets and a thinner stroke for dense contexts
  (e.g. `EquipmentCard`'s sparkline slot) rather than a stat tile. `yMin`/`yMax` (a fixed scale that
  does not jump as new samples stream in) were already there; what was missing was **safety on an
  empty or single-point series**. An empty series now falls back to a `[0, 1]` domain instead of
  propagating `Infinity`/`NaN` (it always did draw nothing for one, since a line needs two points),
  and a **single-point series now draws a dot** — centered in static mode, positioned at the
  leading scroll edge in scrolling mode — rather than rendering nothing. The geometry (domain,
  insets, path-building) moved into a new pure module, **`./sparkline.ts`**
  (`sparklineDomain`, `sparklineMetrics`, `sparklineGeometry`), so "never a NaN in the path" is
  something a spec pins down directly rather than something to trust from reading a `$derived`
  chain. Default rendering (non-compact, 2+ points) is byte-for-byte unchanged.
- **`TrendChart`** gained **`yLabel`** (an explicit axis-label override — needed when pens carry
  mixed units, or whenever a report chart must always carry the correct engineering-unit label
  regardless of which pens happen to be visible; `percent` mode's "% of range" still always wins)
  and a **chart-level threshold**: `TrendThreshold.penId` is now optional — omit it for a threshold
  drawn across the whole chart against the shared y-domain rather than one pen's own range. Only
  meaningful in `axisMode="shared"`; a chart-level threshold is silently not drawn in `percent`
  mode, which has no single engineering-units axis for it to sit on. The gating rule and the label
  fallback moved into a new pure module, **`./trendchart.ts`** (`isThresholdActive`,
  `resolveYLabel`). Every existing `TrendThreshold` (which always set `penId`) keeps behaving
  exactly as before.

### Added — testing

- **`npm test`** — the kit now has a test rig: `tests/harness.ts`, a small stand-in for vitest
  (a strict subset of its API) bundled with esbuild and run on node, so the kit's pure logic can be
  tested without acquiring a test-runner dependency. **86 specs** across six files: the delta
  merge (15), the quality precedence and value formatting rules (17), the confirm queue's promise
  flow (13), tag-pattern packing (19), `Sparkline` geometry (14), and `TrendChart`'s threshold/label
  rules (8). If the kit ever does adopt vitest, each spec changes one import line.
- The pattern-packing specs run against a **real 217-tag fleet subscription** rather than toy
  input, because the property they protect — the packed set still matches every tag asked for —
  only breaks at scale: with a handful of names nothing is ever merged.
- The harness accepts **async specs** (anything microtask-only), and reports an async spec that
  never settled as a failure rather than letting it vanish into a green run.

### Added — mimic: import passes, layered pipes, dead runs

- **`attachPipeEnds()`** and **`connectPorts()`** (`./mimic`) — the two passes an imported P&ID
  needs before it is a network: snap every free pipe end to the nearest resolved port and
  straighten the adjacent vertex, then branch every unpiped directional port to the nearest run
  (ray-first, distinct targets per equipment). 14 specs.
- **Layered pipe painting.** A pipe is a wall stroke with a background-coloured bore over it, and
  rendered one pipe at a time every tee was broken: the later pipe's bore cut a slot across the
  earlier pipe's wall. `Pipe` gains `layer` (`'wall' | 'bore' | 'flow'`; unset = all three, so
  standalone use is unchanged) and `Mimic` paints the network in three passes — every wall, then
  every bore, then every flow overlay — so walls union into one casing and bores into one
  continuous waterway. The editor canvas paints the same three passes.
- **`Pipe` `dead`** — a run whose meter the runtime does not publish is a third state, not a
  slower "not flowing": the wall goes dashed and dim (`--pipe-dead`, falling back to `--axis`),
  the bore steps back, and no flow is claimed whatever `flowing`/`rate` say. Wall and bore colours
  are tokenised (`--pipe-wall`, `--pipe-bore`).
- **`BUILTIN_PORTS` gains `LevelTank`** (the four cardinals, matching `Tank`), so a reservoir
  placed through the `registry` with no instance `ports` anchors correctly.

### Added — mobile

- **`Drawer`** — a native `<dialog>` side or bottom sheet.
- **`--tap`** (44px) and `@media (pointer: coarse)` hit areas on every control; `AlarmBanner`
  compact mode; `Mimic`/`CoordinateCanvas` `minScale` (floor the scale, then scroll or pinch);
  container-query card layouts for `AlarmTable`, `AlarmJournal` and `EquipmentCard`;
  `DriverStatusCard` wraps; `Tooltip` has a touch path; `dvh` pairs and a symbol `max-width` so
  nothing overflows a phone.

### Changed

- **`EquipSymbol` running state is now an image tint by default** (`runStyle="tint"`): the same
  `src`, masked to its own opaque pixels and painted `--eq-run-tint`, so the metal shading still
  reads through — the legacy idiom (Ignition tints the picture itself). The flat wash box the kit
  drew before read as a green rectangle in the field; `runStyle="wash"` keeps it for a port not
  ready to switch.

- **`theme.svelte.ts`** — `theme.init()` now defaults to **dark** rather than system. An HMI's
  design case is an ops room at 03:00, and a control screen that comes up white because the
  workstation happens to be set to a light desktop theme is the wrong default for the room it lives
  in. A saved choice always wins, and `theme.init('system')` restores the old behaviour in one
  argument. `ThemeSwitch` is unchanged and now shows Dark selected on a first visit.
- **`AlarmTable`** and **`AlarmBanner`** — token swap only, no layout change: literal px gaps,
  padding and radii become `--space-*` / `--radius-sm` / `--radius`, hard-coded mix percentages
  become `--tint-strength`, and `font-weight: 650` becomes `--weight-numeric`. `AlarmTable` also
  gains `confirmAck` (above).
- **`Gauge`** gained `sweep` (degrees of scale, default 240 — unchanged) and `gap` (its
  complement, for the 360° donut idiom), plus `thickness`. The drawing box grows downward as the
  arc closes and the end labels move off the seam past 300°. **The default rendering is byte-for-byte
  what it was**: `sweep = 240` still yields the same 170×130 viewBox.
- **`RealtimeClient.onOpen`** now accepts multiple subscribers and returns an unsubscribe
  function (it previously kept a single callback, which `useTrend` would have clobbered). Existing
  single-callback callers are unaffected.
- **`theme.css`** defines `.blinking` (an unscoped attention-flash rule, with a reduced-motion
  outline fallback) and the legacy-port token families documented in the README's Theming section.

### Docs

- README: a **Subscriptions: deltas and data quality** section and a **Testing** section.
- A new controller guide, [Streaming and data quality](https://nautilus.joyautomation.com/guides/streaming/),
  covering the frame protocol, the measured delta ratios, the tag-filter globs, and the quality
  model end to end.
- README: a **Porting a legacy HMI** section, a **Writing back** section, a
  **Trends over history** section, the legacy-port token families under
  Theming, and every new component in the props table.
- README: a **Faceplates, cards and confirmation** section, and a rewritten **Theming**
  section covering the two layers, the space/radius/depth families, the meaning-carrying quality
  tokens, the dark default, the pre-paint stamp, and `fonts.css`.
- `examples/hmi-demo` gained a **`/legacy`** route exercising all of the
  above against a synthetic sine wave — it needs no controller running. It now also covers the five
  `ValueText` quality states, a four-card `EquipmentCard` grid, a `FaceplateShell` with hero, tabs,
  Sim tab and a quality-gated footer, and both confirm paths; `<ConfirmDialog/>` is mounted in its
  layout and `app.html` carries the pre-paint theme stamp.

### Fixed

- **`CatalogIndex` card is a `div` with a stretched link, not an anchor.** A component library is
  full of components that render their own `<a>` or `<button>`; interactive content nested inside
  an anchor is invalid HTML, the parser splits it, and Svelte gives up hydrating the whole route
  (`HierarchyRequestError`). The title carries the link and an `::after` overlay stretches its hit
  area over the card, so it is still one tap target.

- `EquipSymbol`: contain-fit now clamps height as well as width — a grid with no declared rows made the image's percentage `max-height` circular (resolved as `none`), so wide symbols given both `width` and `height` spilled vertically.

- **`EquipSymbol` rendered no picture at all when both `width` and `height` were given and it sat
  next to anything else** — a chip column, a card's value stack, any flex row. A symbol file that
  carries only a `viewBox` (no width/height attributes) contributes a min-content width of **zero**
  to a flex row, so the wrapper collapsed and the `contain`-fit path the 0.6.0 notes describe drew
  nothing. The wrapper now gets a real `width × height` box with the picture `contain`-fit inside
  it. The `width`-only path is untouched. This is why the demo's own symbols were invisible.
- `TankGlyph` takes its liquid colour from the `fill` **attribute** and no longer sets `fill` on
  it from CSS. In the app this glyph came from, a `.glyph rect { fill: … }` rule was silently
  overriding the band colour every caller passed, so the level bar rendered in the surface colour.
