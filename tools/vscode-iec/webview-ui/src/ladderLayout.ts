// Ladder layout pass, ported from the tentacle-plc ladder editor's
// RSLogix-style auto-layout: a pure function from the annotated rung model
// to absolute SVG geometry — nodes, wires, branch rails, and edit hotspots
// — so the renderer never does geometry inline. Layout is bottom-up: each
// element reports its box and its ascent/descent around the rung wire;
// Series flows left→right taking the max extents, Parallel stacks legs
// downward from the centerline with explicit rails, and short legs are
// right-padded with wires so every leg meets the branch's right rail.
//
// Every node carries its model PATH (and coils their index), so gestures
// address `naut ld edit` ops directly from the geometry.

import { liveMembers, type Ann } from './ladder.ts';

export const L = {
	RAIL_X: 10, // the vertical power rails
	RAIL_LEFT: 30, // where logic starts (wire from the rail feeds it)
	RAIL_RIGHT_MARGIN: 30,
	CONTACT_W: 72,
	CONTACT_H: 24,
	COIL_W: 72,
	COIL_H: 24,
	FN_H: 22,
	FN_PAD: 10,
	FN_MIN_W: 72,
	FB_MIN_W: 104,
	FB_H: 34,
	FB_ARGS_H: 13,
	FB_LIVE_H: 13, // a timer/counter's live line, reserved live or not
	WIRE_GAP: 10,
	BRANCH_OUTER_GAP: 18, // wider gap flanking a branch's rails
	BRANCH_GAP: 12,
	EMPTY_LEG_W: 36,
	LABEL_TOP: 6, // room above the symbol
	LABEL_BOT: 30, // room below: operand at +12, live value at +24
	LABEL_WAS: 34, // extra room below the box for a diff "was …"/"removed" label
	RUNG_PAD_Y: 14,
	MIN_WIDTH: 560,
} as const;

export type LNode = {
	kind: 'contact' | 'edge' | 'coil' | 'fn' | 'fb' | 'assign';
	x: number;
	y: number;
	w: number;
	h: number;
	ann: Ann;
	path?: number[]; // element address in the rung tree
	coil?: number; // coil index when this is a coil
};
export type LWire = { x1: number; y1: number; x2: number; y2: number; on?: boolean };
export type LVLine = { x: number; y1: number; y2: number; on?: boolean };
/** An edit hotspot: click to insert a contact into a series, a coil into
 * the coil zone, or a new leg onto a branch. */
export type LSpot = {
	x: number;
	y: number;
	op: 'insert' | 'coil' | 'leg';
	series?: number[];
	index?: number;
	branch?: number[];
};
/** A parallel branch (an OR): its box spans both rails and every leg, so
 * the view can draw it as ONE element — a wrapper around its legs that
 * selects, deletes and grows (addLeg) like any other element. */
export type LBranch = {
	x: number;
	y: number;
	w: number;
	h: number;
	ann: Ann;
	/** The branch element's address in the rung tree (like LNode.path). */
	path: number[];
	/** Each leg's centerline (the first rides the parent series' wire). */
	legYs: number[];
};
export type RungLayout = {
	nodes: LNode[];
	branches: LBranch[];
	wires: LWire[];
	vlines: LVLine[];
	spots: LSpot[];
	width: number;
	height: number;
	wireY: number;
};

type Res = {
	nodes: LNode[];
	branches: LBranch[];
	wires: LWire[];
	vlines: LVLine[];
	spots: LSpot[];
	width: number;
	ascent: number;
	descent: number;
};

/** Rough monospace text width at a given font size. */
const textW = (s: string, px: number) => s.length * px * 0.62;

/** Longest FB args line drawn in the box (the box grows to fit up to this). */
export const FB_ARGS_MAX = 40;

/** Longest operand label a contact/coil box sizes itself to fit — beyond
 * this, LadderView.svelte's `trunc()` still shows a middle-ellipsis and the
 * full name in a `<title>` tooltip, but the box itself stops growing (an
 * ISA-style tag like `P101_Permissive` fits readably; a much longer one
 * doesn't blow the rung layout up further). */
export const OPERAND_LABEL_MAX = 20;

/** A contact/coil box's width: fixed `min` (the symbol needs at least this
 * much), grown to fit its operand label up to OPERAND_LABEL_MAX chars so an
 * ISA-style tag (`P101_Permissive`) isn't crushed under a box the label is
 * wider than. */
function operandBoxWidth(ref: string | undefined, min: number): number {
	const s = (ref ?? '').slice(0, OPERAND_LABEL_MAX);
	return Math.max(min, Math.ceil(textW(s, 10)) + 8);
}

/** Split a call's argument list on its top-level commas (a nested call's
 * or a string literal's commas stay put). */
export function splitArgs(args: string): string[] {
	const out: string[] = [];
	let depth = 0;
	let quote = '';
	let start = 0;
	for (let i = 0; i < args.length; i++) {
		const c = args[i];
		if (quote) {
			if (c === quote) quote = '';
		} else if (c === "'" || c === '"') quote = c;
		else if (c === '(' || c === '[') depth++;
		else if (c === ')' || c === ']') depth = Math.max(0, depth - 1);
		else if (c === ',' && depth === 0) {
			out.push(args.slice(start, i).trim());
			start = i + 1;
		}
	}
	out.push(args.slice(start).trim());
	return out.filter((a) => a !== '');
}

/** The FB box's args line, at most `max` chars: whole arguments only —
 * `PT := T#5S, ET => HiSecs` never becomes `PT := T#5S…T => HiSecs` (a
 * middle cut that splices two arguments together). Arguments that don't
 * fit collapse to a trailing `, …`; a lone first argument too long for the
 * line is cut at its end. The full text stays in the box's tooltip. */
export function fitArgs(args: string | undefined, max = FB_ARGS_MAX): string {
	const parts = splitArgs(args ?? '');
	const full = parts.join(', ');
	if (full.length <= max) return full;
	let line = '';
	for (const p of parts) {
		const next = line ? `${line}, ${p}` : p;
		if (next.length + 3 > max) break; // room for ", …"
		line = next;
	}
	if (line) return `${line}, …`;
	return parts[0].slice(0, max - 1).trimEnd() + '…';
}

/** Longest assignment line drawn in a `{ … }` box; longer ones end in `…`
 * (the full text stays in the box's tooltip and the edit input). */
export const ASSIGN_LINE_MAX = 44;
/** Height of each extra statement line in a multi-statement assign box. */
export const ASSIGN_LINE_H = 12;

/** The lines an assign box draws: one per top-level `;`-separated statement
 * (a string literal's `;` stays put), each ending `;` but the last, cut to
 * ASSIGN_LINE_MAX. A box with several statements stacks them rather than
 * running one very long line off both of its sides. Anything that draws an
 * assign box (the view, an export) lays it out with assignLines,
 * assignSize and assignLineDy. */
export function assignLines(text: string | undefined): string[] {
	const stmts: string[] = [];
	let quote = '';
	let start = 0;
	const t = text ?? '';
	for (let i = 0; i < t.length; i++) {
		const c = t[i];
		if (quote) {
			// `$` escapes the next character in an ST string (`$'`, `$$`).
			if (c === '$') i++;
			else if (c === quote) quote = '';
		} else if (c === "'" || c === '"') quote = c;
		else if (c === ';') {
			stmts.push(t.slice(start, i).trim());
			start = i + 1;
		}
	}
	stmts.push(t.slice(start).trim());
	const parts = stmts.filter((x) => x !== '');
	if (parts.length === 0) return [''];
	return parts.map((x, i) => {
		const line = i < parts.length - 1 ? x + ';' : x;
		return line.length > ASSIGN_LINE_MAX ? line.slice(0, ASSIGN_LINE_MAX - 1) + '…' : line;
	});
}
/** The baseline of line `i` of `count` in an assign box, relative to the
 * box's vertical centre (the lines are centred as a block; 10 px text). */
export function assignLineDy(i: number, count: number): number {
	return 3.5 + (i - (count - 1) / 2) * ASSIGN_LINE_H;
}
/** An assign box's size: wide enough for its longest line, tall enough for
 * all of them. */
export function assignSize(a: Ann): { w: number; h: number } {
	const lines = assignLines(a.el.text);
	const longest = Math.max(...lines.map((l) => l.length));
	return {
		w: Math.max(60, Math.ceil(textW('x'.repeat(longest), 10)) + 16),
		h: L.FN_H + (lines.length - 1) * ASSIGN_LINE_H
	};
}

export function fnWidth(a: Ann): number {
	return Math.max(L.FN_MIN_W, Math.ceil(textW(`${a.el.fn}(${a.el.args ?? ''})`, 10)) + 2 * L.FN_PAD);
}
/** A timer or counter block always has a line for its live values, so the
 * box neither grows nor jumps when values arrive or drop. */
export function hasLiveLine(a: Ann): boolean {
	return liveMembers(a.el.type, a.el.pass) !== undefined;
}
const LIVE_LINE_WIDEST = '000000 / 000000 ms · DN';
export function fbWidth(a: Ann): number {
	return Math.max(
		L.FB_MIN_W,
		Math.ceil(textW(a.el.inst ?? '', 11)) + 28,
		Math.ceil(textW(a.el.type ?? '', 10)) + 28,
		Math.ceil(textW(fitArgs(a.el.args), 9)) + 20,
		hasLiveLine(a) ? Math.ceil(textW(LIVE_LINE_WIDEST, 9)) + 16 : 0
	);
}
function fbHeight(a: Ann): number {
	return L.FB_H + (a.el.args ? L.FB_ARGS_H : 0) + (hasLiveLine(a) ? L.FB_LIVE_H : 0);
}

const halfC = L.CONTACT_H / 2;

/** A changed/removed element draws a "was …" (or "removed") label under its
 * box, LadderView-style, at local y = nodeH + 24. Grow descent so that label
 * — and its own line height — never overruns into whatever follows the
 * rung (a comment note, or the next rung). */
function reserveWasLabel(a: Ann, cy: number, nodeY: number, nodeH: number, descent: number): number {
	const showsWas = a.el._diff === 'removed' || (a.el._diff === 'changed' && !!a.el._was);
	if (!showsWas) return descent;
	const need = nodeY - cy + nodeH + L.LABEL_WAS;
	return Math.max(descent, need);
}

/** Lay out one series of condition elements centered on cy, starting at x.
 * path addresses this series in the rung tree ([] = the root). */
export function layoutSeries(anns: Ann[], x: number, cy: number, path: number[] = []): Res {
	const nodes: LNode[] = [];
	const branches: LBranch[] = [];
	const wires: LWire[] = [];
	const vlines: LVLine[] = [];
	const spots: LSpot[] = [];
	let cursor = x;
	let ascent = halfC + L.LABEL_TOP;
	let descent = halfC + L.LABEL_BOT;

	if (anns.length === 0) {
		// An empty leg is a straight, always-true wire with reserved width.
		wires.push({ x1: cursor, y1: cy, x2: cursor + L.EMPTY_LEG_W, y2: cy, on: undefined });
		spots.push({ x: cursor + L.EMPTY_LEG_W / 2, y: cy, op: 'insert', series: path, index: 0 });
		return { nodes, branches, wires, vlines, spots, width: L.EMPTY_LEG_W, ascent, descent };
	}

	anns.forEach((a, i) => {
		if (i > 0) {
			const prev = anns[i - 1];
			const nearBranch = prev.el.kind === 'branch' || a.el.kind === 'branch';
			const gap = nearBranch ? L.BRANCH_OUTER_GAP : L.WIRE_GAP;
			wires.push({ x1: cursor, y1: cy, x2: cursor + gap, y2: cy, on: prev.out });
			spots.push({ x: cursor + gap / 2, y: cy, op: 'insert', series: path, index: i });
			cursor += gap;
		}
		const elPath = [...path, i];
		switch (a.el.kind) {
			case 'contact': {
				const w = operandBoxWidth(a.el.ref, L.CONTACT_W);
				const y = cy - halfC;
				nodes.push({ kind: 'contact', x: cursor, y, w, h: L.CONTACT_H, ann: a, path: elPath });
				descent = reserveWasLabel(a, cy, y, L.CONTACT_H, descent);
				cursor += w;
				break;
			}
			case 'edge': {
				// A contact's box: the P / N mark sits between its bars.
				const w = operandBoxWidth(a.el.ref, L.CONTACT_W);
				const y = cy - halfC;
				nodes.push({ kind: 'edge', x: cursor, y, w, h: L.CONTACT_H, ann: a, path: elPath });
				descent = reserveWasLabel(a, cy, y, L.CONTACT_H, descent);
				cursor += w;
				break;
			}
			case 'coil': {
				// A coil mid-rung or in a leg passes its power on: drawn in
				// the series, where it sits. (Its edit gestures come later.)
				const w = operandBoxWidth(a.el.ref, L.COIL_W);
				const y = cy - L.COIL_H / 2;
				nodes.push({ kind: 'coil', x: cursor, y, w, h: L.COIL_H, ann: a, path: elPath });
				descent = reserveWasLabel(a, cy, y, L.COIL_H, descent);
				cursor += w;
				break;
			}
			case 'fn': {
				const w = fnWidth(a);
				const y = cy - L.FN_H / 2;
				nodes.push({ kind: 'fn', x: cursor, y, w, h: L.FN_H, ann: a, path: elPath });
				descent = reserveWasLabel(a, cy, y, L.FN_H, descent);
				cursor += w;
				break;
			}
			case 'assign': {
				// A box like a function contact, sized to its text.
				const { w, h } = assignSize(a);
				const y = cy - h / 2;
				nodes.push({ kind: 'assign', x: cursor, y, w, h, ann: a, path: elPath });
				// A tall (multi-statement) box reaches further above and
				// below the wire; keep its labels clear of the rung's edges.
				ascent = Math.max(ascent, h / 2 + L.LABEL_TOP);
				descent = Math.max(descent, h / 2 + L.LABEL_BOT);
				descent = reserveWasLabel(a, cy, y, h, descent);
				cursor += w;
				break;
			}
			case 'fb': {
				const w = fbWidth(a);
				const h = fbHeight(a);
				// The box hangs mostly below the wire: power crosses near
				// its top so following elements stay on the rung line.
				const top = cy - 12;
				nodes.push({ kind: 'fb', x: cursor, y: top, w, h, ann: a, path: elPath });
				const below = top + h - cy;
				if (below + L.LABEL_BOT - 12 > descent) descent = below + 6;
				descent = reserveWasLabel(a, cy, top, h, descent);
				if (12 + L.LABEL_TOP + 12 > ascent) ascent = 12 + L.LABEL_TOP + 12; // inst label above
				cursor += w;
				break;
			}
			case 'branch': {
				const legs = (a.legs ?? []).map((leg, li) => layoutSeries(leg, 0, 0, [...elPath, li]));
				const maxW = Math.max(...legs.map((l) => l.width), L.EMPTY_LEG_W);
				// First leg rides the centerline; the rest stack downward.
				let pen = cy;
				let prevDescent = 0;
				const legYs: number[] = [];
				(a.legs ?? []).forEach((leg, li) => {
					const probe = legs[li];
					if (li > 0) pen += prevDescent + L.BRANCH_GAP + probe.ascent;
					legYs.push(pen);
					const r = layoutSeries(leg, cursor, pen, [...elPath, li]);
					nodes.push(...r.nodes);
					branches.push(...r.branches);
					wires.push(...r.wires);
					vlines.push(...r.vlines);
					spots.push(...r.spots);
					// Right-pad short legs so every leg reaches the right rail,
					// the pad wire carrying the leg's own output power.
					if (r.width < maxW) {
						const legOut = leg.length ? leg[leg.length - 1].out : a.in;
						wires.push({ x1: cursor + r.width, y1: pen, x2: cursor + maxW, y2: pen, on: legOut });
					}
					prevDescent = r.descent;
				});
				// Branch rails: left carries the branch's input power, right
				// its output.
				const top = legYs[0];
				const bottom = legYs[legYs.length - 1];
				vlines.push({ x: cursor, y1: top, y2: bottom, on: a.in });
				vlines.push({ x: cursor + maxW, y1: top, y2: bottom, on: a.out });
				// The add-leg hotspot sits below the branch's last leg labels.
				const lastProbe = legs[legs.length - 1];
				const legSpotY = bottom + lastProbe.descent + 2;
				spots.push({ x: cursor + maxW / 2, y: legSpotY, op: 'leg', branch: elPath });
				// The branch's own box: just outside rail to rail (a strip a
				// leg's elements never cover, so the rails are always a place
				// to click the branch itself), first leg's labels to the last
				// leg's (the add-leg spot sits just under it).
				const boxTop = top - legs[0].ascent;
				branches.push({
					x: cursor - 8,
					y: boxTop,
					w: maxW + 16,
					h: bottom + lastProbe.descent - boxTop,
					ann: a,
					path: elPath,
					legYs
				});
				// Extents: legs below the centerline deepen the descent.
				const depth = bottom - cy + lastProbe.descent + 14; // room for the leg spot
				if (depth > descent) descent = depth;
				if (legs[0].ascent > ascent) ascent = legs[0].ascent;
				cursor += maxW;
				break;
			}
		}
	});
	// End-of-series insert point (start inserts use index 0 via the first gap
	// or, for the root, the rail feed spot emitted by layoutRung).
	spots.push({ x: cursor + 6, y: cy, op: 'insert', series: path, index: anns.length });
	return { nodes, branches, wires, vlines, spots, width: cursor - x, ascent, descent };
}

/** Measure a rung's natural width (logic + coil zone) for the canvas pass. */
export function rungMinWidth(elems: Ann[], coils: Ann[]): number {
	const probe = layoutSeries(elems, 0, 0);
	const coilsW =
		coils.reduce((sum, c) => sum + operandBoxWidth(c.el.ref, L.COIL_W), 0) + Math.max(0, coils.length - 1) * L.WIRE_GAP;
	return L.RAIL_LEFT + probe.width + L.WIRE_GAP + coilsW + L.RAIL_RIGHT_MARGIN;
}

/** Lay out one rung at the given canvas width: logic at the left rail,
 * coils right-aligned against the right rail (RSLogix-style), the
 * connector wire stretched between them. */
export function layoutRung(elems: Ann[], coils: Ann[], width: number): RungLayout {
	const probe = layoutSeries(elems, 0, 0);
	const ascent = Math.max(probe.ascent, halfC + L.LABEL_TOP);
	let descent = Math.max(probe.descent, halfC + L.LABEL_BOT);
	const wireY = L.RUNG_PAD_Y + ascent;

	const r = layoutSeries(elems, L.RAIL_LEFT, wireY);
	const nodes = [...r.nodes];
	const wires = [...r.wires];
	const vlines = [...r.vlines];
	const spots = [...r.spots];

	// Rail feed: left rail to the first element, plus the insert-at-start spot.
	wires.push({ x1: L.RAIL_X, y1: wireY, x2: L.RAIL_LEFT, y2: wireY, on: elems.length ? elems[0].in : coils[0]?.in });
	spots.push({ x: (L.RAIL_X + L.RAIL_LEFT) / 2, y: wireY, op: 'insert', series: [], index: 0 });

	const outPower = elems.length ? elems[elems.length - 1].out : (coils[0]?.in ?? undefined);
	const coilWidths = coils.map((c) => operandBoxWidth(c.el.ref, L.COIL_W));
	const coilsW = coilWidths.reduce((sum, w) => sum + w, 0) + Math.max(0, coils.length - 1) * L.WIRE_GAP;
	const coilsX = Math.max(width - L.RAIL_RIGHT_MARGIN - coilsW, L.RAIL_LEFT + r.width + L.WIRE_GAP);

	// The stretch wire from the logic to the coil zone.
	wires.push({ x1: L.RAIL_LEFT + r.width, y1: wireY, x2: coilsX, y2: wireY, on: outPower });

	let cx = coilsX;
	coils.forEach((c, i) => {
		if (i > 0) {
			wires.push({ x1: cx, y1: wireY, x2: cx + L.WIRE_GAP, y2: wireY, on: outPower });
			cx += L.WIRE_GAP;
		}
		const w = coilWidths[i];
		const coilY = wireY - L.COIL_H / 2;
		nodes.push({ kind: 'coil', x: cx, y: coilY, w, h: L.COIL_H, ann: c, coil: i });
		descent = reserveWasLabel(c, wireY, coilY, L.COIL_H, descent);
		cx += w;
	});
	// Coil zone to the right rail, with the add-coil spot on it.
	wires.push({ x1: cx, y1: wireY, x2: width - L.RAIL_X, y2: wireY, on: outPower });
	spots.push({ x: (cx + width - L.RAIL_X) / 2, y: wireY, op: 'coil', index: coils.length });

	return { nodes, branches: r.branches, wires, vlines, spots, width, height: wireY + descent + L.RUNG_PAD_Y / 2, wireY };
}
