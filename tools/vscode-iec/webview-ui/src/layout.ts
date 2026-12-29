// Banded FBD layout — a TypeScript port of the geometry in media/fbd.js:
// networks (connected components) stack as horizontal bands; within a band,
// columns follow the Go model's layer indices and rows order by pin-aware
// barycenter sweeps. Positions feed Svelte Flow as computed (non-draggable)
// node coordinates; the model stays layout-free.

export type FbdNode = {
  id: string;
  kind: "input" | "block" | "fb" | "coil" | "comment";
  label: string;
  type?: string;
  wire?: string;
  inputs?: string[];
  outputs?: string[];
  layer: number;
  src?: unknown;
  line?: number;
  x?: number;
  y?: number;
  ghost?: boolean;
  /** The network this element belongs to (1-based; absent without NETWORK lines). */
  net?: number;
  /** A statement's execution order within its network (FB calls, coils). */
  exec?: number;
  /** EN/ENO pins drawn by the pin gesture but not bound in the text yet. */
  openEn?: boolean;
  openEno?: boolean;
  status?: 'added' | 'removed' | 'changed' | 'same';
};
/** One numbered network of the body (lang/fbd Model.Networks). */
export type FbdNetwork = { number: number; title?: string; line?: number; implicit?: boolean };
/** A network's band on the canvas: header + the region its logic occupies. */
/** A network's band: its frame, and `top`, where its content starts (the
 * origin a relative layout's positions count from). */
export type NetFrame = FbdNetwork & { id: string; x: number; y: number; w: number; h: number; top: number };
export type FbdEdge = {
  from: string;
  fromPin?: string;
  to: string;
  toPin?: string;
  wire?: string;
  negated?: boolean;
  feedback?: boolean;
  status?: 'added' | 'removed' | 'changed' | 'same';
};
import type { FbCatalogType } from './suggest';
import { backwardRoute } from './wireRoute.ts';

export type VarDecl = {
	name: string;
	type: string;
	init?: string;
	section: string;
	line: number;
	/** The FUNCTION_BLOCK that declares it (a ladder file's blocks); absent
	 * for the program's own. */
	pou?: string;
};
export type FbdModel = {
  name: string;
  nodes: FbdNode[];
  edges: FbdEdge[];
  vars?: VarDecl[];
  blank?: boolean;
  /** The palette's block catalog (lang/fbcatalog via `naut fbd graph`). */
  fbTypes?: FbCatalogType[];
  /** The project's FUNCTIONs (lang/fbcatalog), for the function field. */
  funcs?: FbCatalogType[];
  /** Numbered networks, when the body declares any (NETWORK lines). */
  networks?: FbdNetwork[];
  /** The project manifest's tags: in scope without a declaration
   * (#177/#210), so the palette and a retag offer them. */
  tags?: { name: string; type?: string; role?: string; unit?: string; desc?: string }[];
  /** A FUNCTION_BLOCK's body: its chips are pins and locals, not tags. */
  block?: boolean;
  /** Where the names resolve on a Logix FBD routine ("Program:Main",
   * "AOI:Valve"): live values go through resolveScoped. Absent on .fbd. */
  scope?: string;
  /** Variable chips the controller holds at External Access None (Logix
   * routines): no value is served for them. Absent from an older server. */
  noAccess?: string[];
  /** Pinned positions count from each node's network: x from the
   * diagram's left edge, y from the top of the network's content (the
   * `(* @layout relative` block; an FBD routine imported from Logix,
   * whose sheets each have their own coordinates). */
  layoutRelative?: boolean;
};

/** Arrays always arrays: an older CLI (or saved webview state) can carry
 * `null` for an empty diagram's nodes/edges. */
export function normalizeFbd(m: FbdModel): FbdModel {
  return { ...m, nodes: m.nodes ?? [], edges: m.edges ?? [] };
}

export type Placed = FbdNode & {
  x: number;
  y: number;
  w: number;
  h: number;
  titleH: number;
  ins: string[];
  outs: string[];
};

export const EXTENSIBLE = new Set(['AND', 'OR', 'XOR', 'ADD', 'MUL', 'MIN', 'MAX', 'MUX', 'CONCAT']);

// One line of a comment note — height math here, line-height in FbdNode,
// and the float editor's textarea sizing all share it.
export const NOTE_LINE_H = 15;

const PIN_PITCH = 18;
const TITLE_H = 20;
const FB_TITLE_H = 32;
const CHIP_H = 24;
const COL_GAP = 72;
const ROW_GAP = 16;
const PAD = 24;
const BAND_GAP = 44;
// How far a network's frame stays outside the wires routed in it.
const WIRE_PAD = 10;
// A network band: its header strip, and the gap between two networks.
export const NET_HEAD_H = 26;
const NET_GAP = 28;
const NET_EMPTY_H = 34;

let meter: CanvasRenderingContext2D | null = null;
function textW(s: string, px: number): number {
  // Outside a webview (the diagram export, run in the extension host) there
  // is no canvas to measure with: a monospace advance is close enough.
  if (typeof document === "undefined") return s.length * px * 0.6;
  if (!meter) meter = document.createElement("canvas").getContext("2d");
  if (!meter) return s.length * px * 0.6;
  meter.font = `${px}px ${getComputedStyle(document.body).getPropertyValue("--vscode-editor-font-family") || "monospace"}`;
  return meter.measureText(s).width;
}

export function pinOffset(n: Placed, pin: string, side: "in" | "out"): number {
  if (n.kind === "input" || n.kind === "coil") return n.h / 2;
  const list = side === "in" ? n.ins : n.outs;
  const i = Math.max(0, list.indexOf(pin));
  return n.titleH + (i + 0.5) * PIN_PITCH;
}

export function layout(model: FbdModel): {
  placed: Placed[];
  edges: FbdEdge[];
  laneIdx: Map<FbdEdge, number>;
  frames: NetFrame[];
} {
  // Pinned coordinates from the @layout block, captured before Placed
  // initializes x/y to zero for the auto pass.
  const pinned = new Map<string, { x: number; y: number }>();
  for (const n of model.nodes) {
    if (n.x !== undefined && n.y !== undefined) pinned.set(n.id, { x: n.x, y: n.y });
  }
  const placed: Placed[] = model.nodes.map((n) => {
    const ins = n.inputs ?? [];
    const outs = n.outputs ?? [];
    if (n.kind === "comment") {
      const lines = n.label.split("\n");
      const w = Math.ceil(Math.max(60, ...lines.map((l) => textW(l, 11)))) + 20;
      return { ...n, ins, outs, x: 0, y: 0, w, h: lines.length * NOTE_LINE_H + 10, titleH: 0 };
    }
    if (n.kind === "input" || n.kind === "coil") {
      return { ...n, ins, outs, x: 0, y: 0, w: Math.ceil(textW(n.label, 12)) + 22, h: CHIP_H, titleH: 0 };
    }
    const titleH = n.kind === "fb" ? FB_TITLE_H : TITLE_H;
    const rows = Math.max(ins.length, outs.length, 1);
    const inW = Math.max(0, ...ins.map((p) => textW(p, 9)));
    const outW = Math.max(0, ...outs.map((p) => textW(p, 9)));
    const titleW = Math.max(textW(n.label, 12), n.kind === "fb" ? textW(n.type ?? "", 10) : 0);
    return {
      ...n, ins, outs, x: 0, y: 0, titleH,
      w: Math.ceil(Math.max(titleW + 22, inW + outW + 34, 56)),
      h: titleH + rows * PIN_PITCH + 6,
    };
  });
  const byId = new Map(placed.map((n) => [n.id, n]));
  const edges = model.edges.filter((e) => byId.has(e.from) && byId.has(e.to));

  // Bands via union-find (the Go model splits networks; connectivity is enough).
  const parent = new Map<string, string>();
  const find = (x: string): string => {
    let r = x;
    while (parent.get(r) !== r) r = parent.get(r)!;
    while (parent.get(x) !== r) {
      const nx = parent.get(x)!;
      parent.set(x, r);
      x = nx;
    }
    return r;
  };
  for (const n of placed) parent.set(n.id, n.id);
  for (const e of edges) parent.set(find(e.from), find(e.to));
  // Comments and ghosts don't band: comments flow as notes above the network
  // they precede in the source; ghosts are always pinned (they ONLY exist as
  // layout entries).
  const comments = placed.filter((n) => n.kind === "comment");
  const bandIdx = new Map<string, number>();
  const bands: Placed[][] = [];
  for (const n of placed) {
    if (n.kind === "comment" || n.ghost) continue;
    const r = find(n.id);
    if (!bandIdx.has(r)) {
      bandIdx.set(r, bands.length);
      bands.push([]);
    }
    bands[bandIdx.get(r)!].push(n);
  }

  // Pin-aware adjacency for barycenter ordering.
  type Nb = { id: string; dy: number };
  const srcOf = new Map<string, Nb[]>();
  const dstOf = new Map<string, Nb[]>();
  const pinDy = (n: Placed, pin: string, side: "in" | "out") => pinOffset(n, pin, side) - n.h / 2;
  for (const e of edges) {
    if (e.feedback) continue;
    const from = byId.get(e.from)!;
    const to = byId.get(e.to)!;
    (srcOf.get(e.to) ?? srcOf.set(e.to, []).get(e.to)!).push({ id: e.from, dy: pinDy(from, e.fromPin ?? "", "out") });
    (dstOf.get(e.from) ?? dstOf.set(e.from, []).get(e.from)!).push({ id: e.to, dy: pinDy(to, e.toPin ?? "", "in") });
  }

  const fbCount = new Map<number, number>();
  for (const e of edges) {
    if (!e.feedback) continue;
    const b = bandIdx.get(find(e.from))!;
    fbCount.set(b, (fbCount.get(b) ?? 0) + 1);
  }

  // Assign each comment to the first band whose earliest source line
  // follows it — the note renders above that network, like in the text.
  // With numbered networks, a note only ever joins a band of its own
  // network (it stays with the statements after it, #207).
  const nets = model.networks ?? [];
  // (With networks, a band's first line is its first statement's: a chip
  // copied into another network keeps the line of the read it came from.)
  const minLine = bands.map((band) => {
    const own = nets.length ? band.filter((n) => n.kind !== 'input') : band;
    return Math.min(...(own.length ? own : band).map((n) => n.line ?? Infinity));
  });
  const bandNet = bands.map((band) => band.find((n) => n.net)?.net ?? 1);
  const notesFor = new Map<number, Placed[]>();
  const trailing: Placed[] = [];
  for (const c of comments) {
    let best = -1;
    for (let bi = 0; bi < bands.length; bi++) {
      if (nets.length && bandNet[bi] !== (c.net ?? 1)) continue;
      if (minLine[bi] >= (c.line ?? 0) && (best === -1 || minLine[bi] < minLine[best])) best = bi;
    }
    if (best === -1) trailing.push(c);
    else (notesFor.get(best) ?? notesFor.set(best, []).get(best)!).push(c);
  }

  let bandTop = PAD;
  // A relative layout counts each pinned position from its network's
  // content top (netTop); without networks the diagram is one network
  // whose content starts at PAD.
  const relative = !!model.layoutRelative;
  const netTop = new Map<number, number>();
  const placeBand = (bi: number) => {
    for (const c of notesFor.get(bi) ?? []) {
      c.x = PAD;
      c.y = bandTop;
      bandTop += c.h + 10;
    }
    const h = layoutBand(bands[bi], srcOf, dstOf, bandTop);
    const lanes = fbCount.get(bi) ?? 0;
    bandTop += h + (lanes ? 14 + lanes * 10 : 0) + BAND_GAP;
  };
  const placeNote = (c: Placed) => {
    c.x = PAD;
    c.y = bandTop;
    bandTop += c.h + 10;
  };
  const frames: NetFrame[] = [];
  if (!nets.length) {
    bands.forEach((_, bi) => placeBand(bi));
    trailing.forEach(placeNote);
  } else {
    // Networks stack in order, each a framed band: a header strip (number,
    // title), its notes and logic — network order IS execution order.
    for (const nw of nets) {
      const top = bandTop;
      bandTop += NET_HEAD_H + 10;
      const start = bandTop;
      netTop.set(nw.number, start);
      if (relative) {
        // The network's pinned elements sit at their own coordinates:
        // the band's auto-placed rest goes below them, and a band with
        // nothing left to place takes no room of its own.
        const own = placed.filter((n) => (n.net ?? 1) === nw.number && pinned.has(n.id));
        const bottom = Math.max(0, ...own.map((n) => pinned.get(n.id)!.y + n.h));
        if (own.length) bandTop = start + bottom + BAND_GAP;
        bands.forEach((band, bi) => {
          if (bandNet[bi] !== nw.number) return;
          if (band.some((n) => !pinned.has(n.id))) placeBand(bi);
          else (notesFor.get(bi) ?? []).forEach(placeNote);
        });
      } else {
        bands.forEach((_, bi) => bandNet[bi] === nw.number && placeBand(bi));
      }
      if (bandTop !== start) bandTop -= BAND_GAP - 12;
      trailing.filter((c) => (c.net ?? 1) === nw.number).forEach(placeNote);
      if (bandTop === start) bandTop += NET_EMPTY_H; // an empty network still shows
      frames.push({ ...nw, id: 'n:' + nw.number, x: PAD - 14, y: top, w: 0, h: bandTop - top, top: start });
      bandTop += NET_GAP;
    }
    // Anything of a network the list does not name (a stale model) still lands.
    bands.forEach((_, bi) => !nets.some((nw) => nw.number === bandNet[bi]) && placeBand(bi));
  }

  // Pinned positions (the @layout block) override auto placement — dragged
  // nodes sit exactly where the user left them; everything else stays auto.
  for (const n of placed) {
    const p = pinned.get(n.id);
    if (p) {
      n.x = p.x;
      n.y = p.y + (relative ? netTop.get(n.net ?? 1) ?? PAD : 0);
    }
  }

  // Backward wires (seal-in feedback, FB cycles) route in lanes: assign each
  // a stagger index so parallel lanes don't overlap. The PATH is computed
  // live in the edge component from the endpoints xyflow supplies, so lanes
  // follow node drags exactly like forward wires do.
  const laneIdx = new Map<FbdEdge, number>();
  const laneOf = new Map<number, number>();
  for (const e of edges) {
    const from = byId.get(e.from)!;
    const to = byId.get(e.to)!;
    const x1 = from.x + from.w;
    const x2 = to.x;
    if (x1 < x2 - 4) continue; // forward at rest: bezier, no lane
    const bi = bandIdx.get(find(e.from))!;
    const lane = laneOf.get(bi) ?? 0;
    laneOf.set(bi, lane + 1);
    laneIdx.set(e, lane);
  }
  if (frames.length) {
    // One width for every band: the widest network's logic (auto-placed
    // nodes only — a pinned node can sit anywhere).
    // A relative layout's pinned nodes are the sheet's own drawing: the
    // frame holds them too.
    const right = Math.max(
      340,
      ...placed.filter((n) => (relative || !pinned.has(n.id)) && !n.ghost).map((n) => n.x + n.w + 14)
    );
    for (const f of frames) f.w = right - f.x;
    // Pinned positions count from their network in a relative layout and from
    // the diagram otherwise: then no network can move without leaving them.
    holdWires(frames, placed, edges, laneIdx, (n) => relative || !pinned.has(n.id), relative || !pinned.size);
  }
  return { placed, edges, laneIdx, frames };
}

/** Grow the frames until they hold their backward wires too, which run past
 * the blocks they join (wireRoute.ts). A frame that grows downward moves the
 * networks below it. held says which nodes a frame holds: those move with
 * it, and only their wires size it (a pinned node can sit anywhere). Unless
 * movable, no network moves: a frame grows only into the gap under it (the
 * last one has nothing under it). */
function holdWires(
  frames: NetFrame[],
  placed: Placed[],
  edges: FbdEdge[],
  laneIdx: Map<FbdEdge, number>,
  held: (n: Placed) => boolean,
  movable: boolean
): void {
  let shift = 0;
  let left = frames[0].x;
  let right = frames[0].x + frames[0].w;
  for (const f of frames) {
    const fixed = !movable && f !== frames[frames.length - 1];
    const tallest = fixed ? f.h + NET_GAP - 4 : Infinity;
    f.y += shift;
    f.top += shift;
    const members = placed.filter((n) => (n.net ?? 1) === f.number);
    for (const n of members) if (held(n)) n.y += shift;
    const byId = new Map(members.map((n) => [n.id, n]));
    for (const e of edges) {
      const lane = laneIdx.get(e);
      const from = byId.get(e.from);
      const to = byId.get(e.to);
      if (lane === undefined || !from || !to || !held(from) || !held(to)) continue;
      const route = backwardRoute(
        from.x + from.w,
        from.y + pinOffset(from, e.fromPin ?? '', 'out'),
        e.negated ? to.x - 9 : to.x,
        to.y + pinOffset(to, e.toPin ?? '', 'in'),
        lane,
        members
      );
      left = Math.min(left, route.ix - WIRE_PAD);
      right = Math.max(right, route.ox + WIRE_PAD);
      const grow = Math.min(route.ly + WIRE_PAD - f.y, tallest) - f.h;
      if (grow > 0) {
        f.h += grow;
        if (!fixed) shift += grow;
      }
    }
  }
  for (const f of frames) {
    f.x = left;
    f.w = right - left;
  }
}

function layoutBand(
  band: Placed[],
  srcOf: Map<string, { id: string; dy: number }[]>,
  dstOf: Map<string, { id: string; dy: number }[]>,
  top: number
): number {
  const inBand = new Set(band.map((n) => n.id));
  const layers: Placed[][] = [];
  for (const n of band) (layers[n.layer] = layers[n.layer] ?? []).push(n);
  const cols = layers.filter((c) => c && c.length);

  const center = new Map<string, number>();
  const stack = (col: Placed[]) => {
    let y = 0;
    for (const n of col) {
      center.set(n.id, y + n.h / 2);
      y += n.h + ROW_GAP;
    }
  };
  cols.forEach(stack);
  const orderBy = (col: Placed[], nbs: Map<string, { id: string; dy: number }[]>) => {
    const bary = new Map<string, number>();
    for (const n of col) {
      const ns = (nbs.get(n.id) ?? []).filter((m) => inBand.has(m.id));
      bary.set(n.id, ns.length ? ns.reduce((a, m) => a + center.get(m.id)! + m.dy, 0) / ns.length : center.get(n.id)!);
    }
    col.sort((a, b) => bary.get(a.id)! - bary.get(b.id)!);
    stack(col);
  };
  for (let round = 0; round < 3; round++) {
    for (let i = 1; i < cols.length; i++) orderBy(cols[i], srcOf);
    for (let i = cols.length - 2; i >= 0; i--) orderBy(cols[i], dstOf);
  }
  for (let i = 1; i < cols.length; i++) orderBy(cols[i], srcOf);

  const colW = cols.map((col) => Math.max(0, ...col.map((n) => n.w)));
  const colH = cols.map((col) => col.reduce((a, n) => a + n.h, 0) + Math.max(0, col.length - 1) * ROW_GAP);
  const bandH = Math.max(0, ...colH);
  let x = PAD;
  cols.forEach((col, ci) => {
    let y = top + (bandH - colH[ci]) / 2;
    for (const n of col) {
      n.x = x + (colW[ci] - n.w) / 2;
      n.y = y;
      y += n.h + ROW_GAP;
    }
    x += colW[ci] + COL_GAP;
  });
  return bandH;
}

/** The positions to store for a setLayout: the diagram coordinates a drag
 * or a placement produced, made relative to each node's network when the
 * model's layout is (FbdModel.layoutRelative), counted the way layout()
 * draws them back. A node the model does not have yet (a ghost chip being
 * created) counts from network 1, as a ghost is drawn. */
export function storedLayout(
  model: FbdModel,
  frames: NetFrame[],
  entries: { node: string; x: number; y: number }[]
): { node: string; x: number; y: number }[] {
  if (!model.layoutRelative) return entries;
  const net = new Map(model.nodes.map((n) => [n.id, n.net ?? 1]));
  return entries.map((e) => {
    // As layout() draws it: a node's own network, a ghost chip (which
    // has none) network 1, and PAD when that network has no frame.
    const n = net.get(e.node) ?? 1;
    const top = frames.find((fr) => fr.number === n)?.top ?? PAD;
    return { ...e, y: e.y - top };
  });
}

/** The numbers of the networks that hold nothing (no element, comment or
 * ghost): the band shows a line saying so instead of a bare frame. */
export function emptyNetworks(frames: { number: number }[], placed: { net?: number }[]): Set<number> {
  const used = new Set(placed.map((n) => n.net ?? 1));
  return new Set(frames.filter((f) => !used.has(f.number)).map((f) => f.number));
}
