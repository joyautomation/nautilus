# Changelog — @joyautomation/nautilus-hmi-3d

## 0.4.3 — 2027-01-01

**Changed.** The range on `@joyautomation/nautilus-hmi` admits `^0.13.0`.

**Changed.** The notes in the chassis profiles (`profiles/`) are reworded to
the bare facts. No geometry or behaviour changes.

## 0.4.2 — 2026-12-31

**Changed.** The range on `@joyautomation/nautilus-hmi` admits `^0.12.0`.

**Fixed.** With no 3D view to show (no WebGL, or a scene with errors), the
`hud` content follows the message instead of being drawn over it, and the list
of errors is readable on a page with no kit theme.
**Fixed.** Where the browser can make no WebGL context, `SceneView` says so in
place of the view instead of throwing, so the rest of the page works (and
`naut check` reports it as `hmi/no-webgl`).
**Changed.** On a browser that paints WebGL on the CPU (SwiftShader, llvmpipe:
a headless check, a panel PC with no graphics driver), `SceneView` draws
without multisampling: a scene of a few hundred thousand triangles took
seconds a frame there. A real graphics card is untouched. **Added.**
`SceneView`'s `antialias` prop, true to keep smooth edges anyway (a capture).
**Fixed.** A view whose WebGL context was lost and restored (a driver reset, a
GPU switch) stayed blank, or lit wrong, until something on it changed: it now
draws again, with its generated environment and HDRI made again, when the
browser restores the context.

## 0.4.1 — 2026-11-27 (patch)

**Changed.** A part whose reading an operator has substituted (#707) is drawn
as `assumed`, never as healthy and never as stale: it is held, not the part's
own reading. `partState` takes the new flag, and the asset drawer says "held by
an operator; not the plant's reading". Its range on hmi now admits `^0.11.0`.

## 0.4.0 — 2026-11-18 (minor: a dark paper look; flowing pipes drawn as moving dashes)

**Added.** A dark paper look: under a dark theme (read off the theme's
`--bg`), `paper` is the same drawing inverted, a near-black sheet with dark
fills and light lines; under a light theme it is the paper it was.
`paperPalette(base, dark)` takes the choice, and `paletteFromTheme` reports
`dark`. The view follows a theme switched while it is up (it watches
`data-theme` on `<html>`), models included. The palette gains `flow` (the
colour of a flowing pipe's bands) and `grid` (the floor grid's lines, which were
fixed light greys).

**Changed.** A flowing pipe is a 3D dashed line in every look: bands of
the palette's `flow` colour around the pipe, over its fluid colour,
travelling along the run in the order of its points and following its
bends, in place of the bulges (lit, flat) and black chevrons (paper).

## 0.3.1 — 2026-11-05

**Changed.** Works with `@joyautomation/nautilus-hmi` 0.9 as well as 0.8
(the dependency is `^0.8.0 || ^0.9.0`). The tank in `TankPanel` no longer
passes `tempC`, which nautilus-hmi 0.9's `<Tank>` dropped (it is a plain
vessel now), so on 0.8 too the panel's liquid is no longer coloured by
temperature. (#466)

## 0.3.0 — 2026-10-21

**Added.** A kind in a file of its own (design §3g, slice 2). A `kinds`
entry may be the path of a `{Name}.kind.json` relative to the scene file
(`"pump": "hmi/src/lib/kinds/pump.kind.json"`), holding the same keys an
inline entry does — `type`, `members`, `model`, `bounds`, `labelAt`,
`status`, `drive` — so one pump is declared once and placed in every
scene, and has a file to open in the extension's kind editor. The app
hands SceneView the files through `modules`, the way it hands it
component files: `import.meta.glob(['$lib/**/*.svelte',
'$lib/**/*.kind.json'], { eager: true })`; `inlineKindFiles(doc,
modules)` is the pure step (exported), and its errors — a path no module
matches, a module that is not an object — list with the document's.
`validateScene` accepts a path entry as a kind the document brings;
`validateKind(obj)` checks one file on its own, with paths from its root
(a `component` or `assembly` is refused there — those stay inline, where
the scene can see them). `isKindPath`, `kindDefinedBy(...) === 'file'`
and the `SceneKindEntry` type go with it. A registry entry may be marked
`fallback: true` — an editor's stand-in box for a model that does not
load — and `registryFor` lays the model over it in every look; only a
real Svelte kind of the same name keeps its primitives in flat and paper.
`resolvePick` and `seeThrough` (pick.ts) are exported, so an editor
picking parts inside one model orders its hits the way the scene does,
and `Scene3D` takes `pick={false}` for a host that picks nothing at the
node level (no hover outline, no pointer cursor, no `onpick`).

**Added (slice 3, ports).** A kind declares **`ports`** in its own frame
(`"ports": { "discharge": { "at": [0, 0.43, -0.5], "dir": [0, 1, 0] } }`:
a point and the direction a pipe leaves it, default up), inline or in
its kind file; a registry entry may carry `ports` too. A pipe end may be
anchored instead of placed — `"from": { "node": "P101", "port":
"discharge" }`, `"to": …` — and `points` is then the run between the
ends (absent for a straight pipe port to port). The renderer resolves an
anchor through the node's `pos` / `rot` / `scale`, so a pipe follows its
node; `validateScene` holds an anchor to a node in its frame and a port
its kind has (when the kind's ports are known). `resolvePipePoints`,
`portInFrame`, `rotateXYZ`, `docPorts` and `routePorts` (an orthogonal
run between two ports: leave, rise to a header, run, drop) are exported.
A port's `at`, and a kind's `labelAt`, may be a **box point** instead of
metres — `{ "part": "Flange", "anchor": "top-front", "offset": [0, 0.01,
0] }` on a named part's box, or on the kind's bounds without `part`
(`"labelAt": "top"` as the bare word) — resolved once the model reports
its parts (`GltfNode` `onparts`, `SceneContext.partsOf`), so it survives
a re-export; `resolvePoint`, `resolvePort`, `anchorPoint`,
`anchorNormal`, `isAnchorWord`, `isBoxPoint` and `ANCHOR_WORDS` are
exported. A `tint` or `emissive` drive may be a **ramp** — `{ "bind":
"TempC", "ramp": [[20, "fluid"], [90, "critical"]] }` — the colour
interpolated between the two stops around the value and clamped beyond
the ends (`rampAt`); palette slots and CSS colours mix alike.

**Added (blink, pulse, ports on the built-ins, ModelNode).** A boolean
drive (`tint`, `emissive`, `visible`) may carry **`blink`**, a rate in
Hz: while the bool holds the effect alternates with its off state (the
tint's `off`, no glow, hidden), half the period each way; `evalDrives`
hands the component the on state with `blink: { hz, off }` and
`GltfNode` keeps the clock, repainting only when the phase changes
(`blinkOn` is exported, pure). A seventh channel, **`pulse`** (`{ "bind":
"Alarm", "hz": 1, "amount": 0.1 }`): the mesh breathes — its scale
swings 1 ± amount about its own at `hz` while the bool holds, back to
the model's own when it drops (`pulseAt` exported; `DRIVE_CHANNELS`
grows by one, and `validateDrives` refuses `blink` with a `ramp`, a rate
≤ 0, an amount outside (0, 1]). The **built-in kinds have ports**:
tank `inlet` / `outlet`, pump `suction` / `discharge`, valve `in` /
`out`, in `BUILTIN_CONTRACT` (so `builtinRegistry` carries them),
`models/kinds.json` and `internal/scene`'s `Builtin`, held together by
the contract tests. **`<ModelNode data={{ model, drive }} …/>`** is
exported: a model with drives for a component of your own — what the
kind editor's "Eject to component" writes — which dynamic-imports
`GltfNode`, so the glTF loader stays a chunk.

**Changed.** `model` must end in `.glb` or `.gltf` in `validateScene` as
it already had to for `naut check` and the schema. The **lit look without
an HDRI** now lights PBR materials from three's generated RoomEnvironment
(no asset), so a metal model is no longer near-black until a document
names an `environment`. On **paper**, `running` keeps its colour: a tint
drive that names it, or a running built-in pump, reads as a state on the
page the way an alarm does (steel, shell and fluid stay near-white).

## 0.2.3 — 2026-10-28

**Changed.** The `supermicro-sys-112b-wr` profile is measured, not
estimated. A second unit was photographed on the bench, and the front
and rear faces were rectified to true scale. The open chassis was shot
straight down and corrected for each part's height.

The positions the September profile had furthest out:
- Bay columns sit on an 80.75 mm pitch, not 77 mm, so the fifth column
  was 17 mm off. Rows are centred 11 and 28.5 mm up, and the carriers
  are 76 × 17 mm and end at the backplane, 122 mm in.
- The fixed front cover is 123 mm deep, not 150.
- The low-profile card's SFPs moved about 25 mm and the full-height
  card's about 22 mm. LAN1, LAN2 and the BMC port moved by a few
  millimetres.
- The DIMMA1–D1 bank sits 16 mm further out from the CPU. The CPU, the
  DIMMs and the fan wall are 20–30 mm further forward.
- The PSUs are 325 mm long, not 290. The power distribution cage and
  the backplane moved to match.

The rear now cuts eight openings instead of seven: LAN2 had been merged
into slot 3's opening because the card was drawn over it. The racked AR
codes (`blanks-left`, `blanks-right`) are two bay pitches apart, 161.5 mm
instead of 154. The bench code moved 5 mm back so it stays on the
front cover.

## 0.2.2 — 2026-10-20

**Added.** `PlacedNode.object`: a placed node announces its root group
along with its id, tag, kind and label, so a tool outside the package can
attach a gizmo to it — the scene editor in the VS Code extension moves a
node with three's TransformControls on that group and writes the result
back to the document as `pos` and `rot`. Everything the drawer read is
unchanged.

**Changed.** A click resolves across every node under the pointer, not
only the nearest hit: the frontmost node with an opaque surface is picked
(a built-in tank's shell, which still raycasts, is looked through the way
a model's glass is since 0.2.1), and a click on the node already selected
goes one deeper, so clicking the same spot again cycles through the nodes
stacked there (`resolvePick`, `seeThrough`). A node's label picks it too,
which reaches a node whose model is entirely behind another's.

## 0.2.1 — 2026-10-20

**Changed.** In the lit and flat looks, flow is a train of bulges in the
pipe's own colour — a slug travelling the line, crossing the bends, the
way argonaut's site pipes show it — instead of the chevrons 0.2.0 rode
in every look; on paper, where a bulge on a white pipe is nothing, the
chevrons stay as the ink. `arrows: false` still goes without.

**Changed.** A data kind (a `kinds` entry with a `model`) now draws in
every look. The flat and paper looks left model kinds to the Svelte kind
of the same name, so a scene whose kinds are all glTF under their own
names — `examples/lift-station` — was labels over nothing once the look
button was pressed. `GltfNode` now reads the view: flat wears the model's
colours with no metalness and no maps (the built-ins' values), paper a
near-white fill (the palette's fluid grey where the model is translucent)
for `PaperOutlines` to ink, and a drive's tint or emissive goes on top of
either. A model kind under a built-in's name still yields to the built-in
in those looks, which is the before/after the flat look exists for;
`registryFor` takes the look as a fourth argument to say so.

**Fixed.** A data kind's translucent meshes (a well's water, a sight
glass) took the click: the pick stops at the nearest hit, so every click
on a pump standing in the well selected the well. A mesh whose material
is transparent with opacity below 1 now takes no clicks — the eye looks
through it, and so does the pick. The selection cage took the click too:
once a well was selected, its box surrounded the pumps in it and every
click on a pump re-selected the well. It no longer raycasts.

**Added.** Escape deselects: the selection cage goes and the drawer
closes; a bound `selected` reads `null`.

**Fixed.** The drawer of a flat-tag node (a `bind` map, no `tag`) showed
its quality and nothing else. It now lists every bound ref under its
member name, with the tag it reads, and its quality is the worst of
those tags'.

**Fixed.** A node's label read its status off the struct tag alone. A
flat-tag project (`"bind": { "level": "LIT101_Level" }` on a `tank` with
no `tag`, the arrangement the README describes) drew the fluid at the
bound level and labelled it `0.0 %`; a data kind's `{Level:1} %` read `—`.
A kind's `status` — the built-ins', a data kind's template, a component's
`kind` export — now receives the node's resolved `bind` map as a third
argument, the same overrides the geometry reads, so the label and the
model agree. The first flat-tag scene is `examples/lift-station`.

**Changed.** The kit dependency is `@joyautomation/nautilus-hmi` ^0.8.0
(the `AlarmSign` the lift station's mimic uses), the version an app that
links both packages already has, so TypeScript sees one copy of the
kit's classes (a `#private` field is only equal to itself when both
copies are the same version). `examples/well-site/hmi` moves with it.

## 0.2.0 — 2026-10-16

**Added.** The paper look (`look: "paper"` in the document, or
`<SceneView look="paper">`; design §3f): the scene as an isometric line
drawing — near-white fills, every edge inked, a paper backdrop — where
the only colour is an alarm, drawn as a soft glow
instead of the wireframe cage, and flow is the chevrons moving. The lines
are `PaperOutlines`, an edge pass over every mesh in the scene that a kind
opts a mesh out of with `userData={{ ink: false }}`; the colours are
`paperPalette(theme)`, laid over the theme's so the priority colours come
through untouched. `SceneDoc.look` is the document's choice, and the
`look` prop now overrides it rather than defaulting to `lit`.

**Added.** `camera.projection: "orthographic"` with `camera.width` (the
metres across the view): no vanishing point, so a position on a 45°
azimuth and a 35.26° elevation is the isometric drawing. The perspective
camera and its `fov` are unchanged and remain the default.

**Changed.** Labels are lettering, not cards, in every look: the title
and the status as text with a tight halo in the backdrop's colour (the
paper, or the theme's surface), no box and no border, so the drawing
shows between the letters. They are sized in metres of the scene and
clamped to 10–14 px, so on a phone they shrink with the drawing instead
of covering it, and in perspective the far labels are the small ones.

**Added.** Pipes carry chevrons along the run while it flows, in the order
of the run's points, so direction reads even where colour cannot; a pipe
sets `arrows: false` to go without. In the lit and flat looks they ride
the pipe in the shell grey; on paper they are the ink.

**Changed.** The flat look's pipes and bends have more facets in the paper
look so the edge pass draws a pipe as its silhouette.

`naut check` and the extension's schema know `look`, `camera.projection`,
`camera.width` and `pipes[].arrows`.

## 0.1.4 — 2026-10-15

**Fixed.** The VLAN view held one ERPS state for the whole site: a failed
link in one ring opened every ring's protection link. Each ring's RPL is
now blocked or open by its own ring alone (`ringsOf`): the ring links joined
through shared switches, or the new `TopoLink.ring` name where two rings
share a switch. `TopoLink.rpl` is now typed. (#153)

**Fixed.** A fan or PSU whose RPM or OutputW is not published read `0 rpm`
or `0 W`; it now reads `no data`. A reported 0 still reads 0. (#153)

**Fixed.** `PartModel` kept the previous model's materials and named meshes
when `src` changed (LEDs, accents and ports of the old model were still
driven, and its materials never freed), and rebuilt every material's shader
on each prop change; it now releases them on a new model and sets
`needsUpdate` only when the blending changes. `GltfNode` cloned a mesh's
material from what it wore at the time, which under bad quality was the
stale grey, so the part stayed grey once good again; it now clones the
model's own material, and releases its clones when the model changes. (#153)

## 0.1.3 — 2026-10-05

**Added.** `TopoLink.expect: 'up' | 'down'`. A link declared down (a
service port left open for a visitor's laptop) is consistent while it has
no link ("down, as declared") and contradicted the moment an end has link
("something is plugged in"); unreported stays unverified. The VLAN view
counts a declared-down link as carrying only while it is contradicted, so
neither its far end nor a ring's protection link is misread. (#228)

## 0.1.2 — 2026-10-05

**Fixed.** The rack's frame: the top beam was drawn inside the unit space,
over the top unit's holes, and the bottom beam on the floor below where the
units start. The beams now sit just below the first unit and just above the
last, the posts stand below the bottom beam as feet, and the mounting rails
span exactly the units. Devices, holes and cables do not move. (#226)

## 0.1.1 — 2026-10-04

**Fixed.** The SYS-112B-FWT profile's ports face the front: the chassis has
every port on its front face, but they were drawn facing the rear, so cables
left through the back of the rack. (#159)

## 0.1.0 — 2026-10-04

The first release. Design: `docs/design/spatial-hmi.md`.

**Scenes.** `SceneView` renders a `*.scene.json` (nodes bound to struct
tags, pipes, fixtures, a grid, a camera) with the built-in `tank`, `pump`
and `valve` kinds and a registry the app extends. Bindings use the mimic's
grammar plus dotted paths. It has click-to-inspect with the kit's 2D
faceplates in a drawer, alarm halos by priority, quality greying, theme
colours from the kit's tokens, and a `perf` HUD for fps and tag-change →
pixel latency. The scene file's `kinds` block is the kind ↔ UDT contract
that `naut check` and `naut scene init` work from.

**Kinds as data.** A `kinds` entry with a `model` is a glTF kind: named
meshes driven from the node's struct by a fixed vocabulary (`spin`, `turn`,
`scale`, `tint`, `emissive`, `visible`), a `status` template and
`bounds: "auto"`. The built-ins ship as models (`models/`, from a Blender
script) and as `models/kinds.json`. Without a model, or when one fails to
load, the Svelte kind of that name renders. An `environment` block (HDRI, a
sharper `backdrop`, `sky`/`ground` projection, `intensity`, `fog`,
`shadows`) and PBR maps on a `plane` fixture make the surroundings real,
while the process state keeps its greys. `SceneView look="flat"` is the
asset-free look. The glTF and HDRI loaders are dynamic imports.

**Components define, documents place.** `<Node>` and `<Pipe>` let an app
build kinds as Svelte components, with component kinds and assemblies.

**Hardware (`./hardware`).** Servers and switches drawn from chassis
profiles (`./profiles/*`: Supermicro SYS-112B-WR and SYS-112B-FWT, FS
S3900-24T4S-R), with `validateProfile` and `resolveParts`. The rest:
- **The rack:** EIA-310 rails and ears, and slide rails.
- **Cables** between exact ports, checked against a declared topology:
  confirmed / consistent / contradicted / down / unverified, with reasons.
- **The mesh view.**
- **VLANs,** declared and checked per link, shown as a floor per VLAN with
  islands where a trunk is pruned.
- **Overlays:** heat, interfaces, free, identify, cables, VLANs and traffic
  (load in bands of line rate, drops as the evidence of saturation).
- **Alarm signs** on the device and the part.
- **The focus fade.**

The view of a device that is offline (`{node}__Online` false) shows none of
its last-held values as live.
