// The SFC render model (mirror of lang/sfc.Model, see lang/sfc/graph.go) and
// a pure, deterministic layout pass: steps flow top-to-bottom by rank
// (distance from the initial step along transitions); parallel/alternative
// legs fan into columns. No physics, no iteration to convergence — a single
// BFS assigns ranks (first-discovery wins, exactly like a shortest-path
// tree), then a post-order pass assigns each step a column as the average of
// its tree children's columns (leaves get the next integer column in visit
// order). A transition whose target(s) don't lie strictly BELOW its
// source(s) — a loop back to an earlier/same step, which every real chart
// has (aborts, "go back to Idle") — is a structurally back edge: instead of
// stretching a line back up the canvas, it renders as a compact "jump"
// glyph near its source (see TransRoute.jump).

export type SfcAssoc = { qualifier: string; target: string; time?: string; line: number };

// DiffStatus marks an element's relationship to a diff's base version — set
// only by diffSfc (never present in a model straight from `naut sfc
// graph`), the same overlay convention lang/fbd's diff.ts (mergeDiff) and
// ladder.ts (diffLd) use, rendered with the shared --nx-added/removed/
// changed palette (App.svelte's diff legend).
export type DiffStatus = 'added' | 'removed' | 'changed';

export type SfcStep = {
	id: string;
	name: string;
	initial: boolean;
	actions?: SfcAssoc[];
	line: number;
	endLine: number;
	status?: DiffStatus;
};

export type SfcTransKind = 'normal' | 'alt' | 'simDiverge' | 'simConverge';

export type SfcTransition = {
	id: string;
	/** `naut diagram model`'s identity for the transition: its name, or
	 * "<from>><to>" for an unnamed one, whose id is its line. */
	key?: string;
	name?: string;
	from: string[];
	to: string[];
	cond: string;
	kind: SfcTransKind;
	line: number;
	endLine: number;
	status?: DiffStatus;
};

export type SfcAction = { id: string; name: string; body: string; line: number; endLine: number; status?: DiffStatus };
export type SfcVar = { name: string; type: string; init?: string; section: string; line: number };
export type SfcComment = { line: number; endLine: number; text: string; status?: DiffStatus };

export type SfcModel = {
	name: string;
	vars?: SfcVar[];
	/** The project manifest's tags (`naut sfc graph - <file>`): in scope in
	 * the chart without a declaration (#177/#210). */
	tags?: { name: string; type?: string; role?: string; unit?: string; desc?: string }[];
	steps: SfcStep[];
	trans: SfcTransition[];
	actions?: SfcAction[];
	comments?: SfcComment[];
	// User-pinned positions, keyed by the same stable ids (st:/tr:/ac:) —
	// only step (`st:`) entries affect layout in v1 (§4.2: "drag a STEP").
	layout?: Record<string, { x: number; y: number }>;
	/** A whitespace-only source: no POU yet; the first op seeds one. */
	blank?: boolean;
};

/** Arrays always arrays: an older CLI (or saved webview state) can carry
 * `null` for an empty chart's steps/trans. */
export function normalizeSfc(m: SfcModel): SfcModel {
	return {
		...m,
		steps: m.steps ?? [],
		trans: (m.trans ?? []).map((t) => ({ ...t, from: t.from ?? [], to: t.to ?? [] }))
	};
}

/** Whether a step added now should be the INITIAL_STEP: when the chart has
 * none yet — an empty chart, or one whose steps all lost the mark (its
 * initial step deleted). Go refuses a second INITIAL_STEP, so this never
 * makes two. */
export function nextStepInitial(model: Pick<SfcModel, 'steps'>): boolean {
	return !(model.steps ?? []).some((s) => s.initial);
}

export function stepId(name: string): string {
	return 'st:' + name;
}

// A comment's stable id (its ordinal into Model.Comments) — the same "cm:N"
// scheme lang/fbd uses for its own diagram notes, mirrored in
// lang/sfc/edit.go's commentID, so setLayout/setComment/deleteComment all
// address a note the same way.
export function commentId(index: number): string {
	return 'cm:' + index;
}

// ── layout geometry constants ───────────────────────────────────────────────

export const G = {
	STEP_W: 130,
	STEP_H: 44,
	ASSOC_ROW_H: 16,
	ASSOC_W: 168,
	COL_W: 300,
	RANK_H: 190,
	MARGIN: 40,
	NOTE_W: 220,
	NOTE_H: 30,
	CHIP_W: 190,
	CHIP_H: 40,
} as const;

export type PlacedStep = {
	step: SfcStep;
	id: string;
	x: number;
	y: number;
	w: number;
	h: number;
	/** Width of the action table drawn right of the box (assocTableWidth). */
	assocW: number;
	rank: number;
	col: number;
	pinned: boolean;
};

/** Rank (BFS distance from the initial step, first-discovery-wins) and the
 * column (post-order tree layout over the first-discovery parent edges).
 * Exported separately from layoutSfc so ops (e.g. "insert after") can also
 * reason about structure without recomputing pixel geometry. */
export function computeRanksAndColumns(model: SfcModel): {
	rankOf: Map<string, number>;
	colOf: Map<string, number>;
} {
	const steps = model.steps ?? [];
	const rankOf = new Map<string, number>();
	const colOf = new Map<string, number>();
	if (steps.length === 0) return { rankOf, colOf };

	const initial = steps.find((s) => s.initial) ?? steps[0];

	// children: step id -> ordered, deduped list of target ids reachable via
	// any transition where this step is a FROM member (declaration order).
	const childrenOf = new Map<string, string[]>();
	for (const t of model.trans ?? []) {
		for (const fromName of t.from) {
			const fid = stepId(fromName);
			let arr = childrenOf.get(fid);
			if (!arr) {
				arr = [];
				childrenOf.set(fid, arr);
			}
			for (const toName of t.to) {
				const tid = stepId(toName);
				if (!arr.includes(tid)) arr.push(tid);
			}
		}
	}

	const treeChildren = new Map<string, string[]>();
	const parentOf = new Map<string, string>();
	const queue: string[] = [initial.id];
	rankOf.set(initial.id, 0);
	let qi = 0;
	while (qi < queue.length) {
		const cur = queue[qi++];
		for (const kid of childrenOf.get(cur) ?? []) {
			if (rankOf.has(kid)) continue; // already discovered: a jump/converge edge, not a tree edge
			rankOf.set(kid, rankOf.get(cur)! + 1);
			parentOf.set(kid, cur);
			let arr = treeChildren.get(cur);
			if (!arr) {
				arr = [];
				treeChildren.set(cur, arr);
			}
			arr.push(kid);
			queue.push(kid);
		}
	}

	// A simultaneous convergence's step sits below EVERY leg it joins, not
	// just the one BFS reached it through first: `(Wash, HeatDone) TO
	// Drain`, legs of different lengths, puts Drain under HeatDone too —
	// else the join reads as a loop back (#187). Each forward convergence
	// edge (its target no tree ancestor of the source — that would be a loop
	// back to an earlier step) is a "below" constraint, and the tree edges
	// carry the push down to the target's own successors. Bounded passes, so
	// a pathological chart can't spin.
	const isAncestor = (anc: string, node: string): boolean => {
		for (let cur: string | undefined = node; cur !== undefined; cur = parentOf.get(cur)) if (cur === anc) return true;
		return false;
	};
	const below: [string, string][] = [];
	for (const t of model.trans ?? []) {
		if (t.from.length < 2) continue;
		for (const f of t.from) {
			for (const to of t.to) {
				const fid = stepId(f);
				const tid = stepId(to);
				if (rankOf.has(fid) && rankOf.has(tid) && !isAncestor(tid, fid)) below.push([fid, tid]);
			}
		}
	}
	if (below.length) {
		for (const [p, kids] of treeChildren) for (const k of kids) below.push([p, k]);
		for (let pass = 0; pass <= steps.length; pass++) {
			let changed = false;
			for (const [a, b] of below) {
				const need = rankOf.get(a)! + 1;
				if (rankOf.get(b)! < need) {
					rankOf.set(b, need);
					changed = true;
				}
			}
			if (!changed) break;
		}
	}

	// Steps never reached from the initial step (a malformed/disconnected
	// chart `naut sfc check` would flag) still get a visible slot: append
	// them as further roots below the deepest reached rank, in declaration
	// order, rather than dropping them from the diagram.
	let maxRank = 0;
	for (const r of rankOf.values()) maxRank = Math.max(maxRank, r);
	const roots = [initial.id];
	for (const s of steps) {
		if (!rankOf.has(s.id)) {
			maxRank += 1;
			rankOf.set(s.id, maxRank);
			roots.push(s.id);
		}
	}

	let counter = 0;
	function assignCol(id: string): number {
		const have = colOf.get(id);
		if (have !== undefined) return have;
		const kids = treeChildren.get(id) ?? [];
		let col: number;
		if (kids.length === 0) {
			col = counter++;
		} else {
			const cols = kids.map(assignCol);
			col = (Math.min(...cols) + Math.max(...cols)) / 2;
		}
		colOf.set(id, col);
		return col;
	}
	for (const r of roots) assignCol(r);

	return { rankOf, colOf };
}

export function stepBoxHeight(s: SfcStep): number {
	return G.STEP_H;
}

/** Gap between a step box and its action table. */
export const ASSOC_GAP = 12;
// A 10 px monospace glyph's advance, generously rounded — the table sizes
// to its longest "target(time)" so a long name never runs under the ✕ or
// into the next column.
const ASSOC_CHAR_W = 6.2;
const ASSOC_MIN_W = 164;

/** The action table's width: the fixed 164 px column, wider for a long
 * target (the ✕ sits 14 px inside the right edge). */
export function assocTableWidth(s: SfcStep): number {
	let w = ASSOC_MIN_W;
	for (const a of s.actions ?? []) {
		const text = a.target + (a.time ? `(${a.time})` : '');
		w = Math.max(w, Math.ceil(26 + text.length * ASSOC_CHAR_W + 22));
	}
	return w;
}

export function assocTableHeight(s: SfcStep): number {
	const n = s.actions?.length ?? 0;
	return n === 0 ? 0 : n * G.ASSOC_ROW_H + 6;
}

// Gap between an action table and an orphan chip beside it.
const CHIP_GAP = 16;

// Where a jump glyph's centre sits under its step. The transition's name is
// drawn 12 px ABOVE the glyph (its top ~21 px above), so under a bare box
// the glyph drops JUMP_DROP to keep the name off the box; under an action
// table (which ends with the editor's "+ action" row) JUMP_BELOW_TABLE is
// enough, the name's ink clearing that row's.
const JUMP_DROP = 30;
const JUMP_BELOW_TABLE = 14;
// Row pitch between stacked jump glyphs (name row + glyph row).
const JUMP_PITCH = 34;
// How far below a jump's centre y its glyph and label reach.
const JUMP_BOTTOM = 10;
// Top of a forward transition's labels relative to its condY: the name is
// drawn at condY - 9 (10 px), the condition at condY + 4 (11 px).
const FWD_NAME_TOP = 18;
const FWD_COND_TOP = 6;
// Clear space kept between a jump stack and what lies below it.
const JUMP_GAP = 6;
// Label glyph advances (monospace): the 11 px condition, the 10 px bold name.
const COND_CHAR_W = 6.7;
const NAME_CHAR_W = 6.2;

/** Where the jump glyph in `slot` (0 = first) under step `p` is centred. */
export function jumpY(p: PlacedStep, slot: number): number {
	const below = Math.max(p.h + JUMP_DROP, assocTableHeight(p.step) + G.ASSOC_ROW_H + JUMP_BELOW_TABLE);
	return p.y + below + slot * JUMP_PITCH;
}

/** A transition label cut to `max` characters (ending in `…`); the full
 * text stays in the transition's tooltip and its edit input. */
export function fitLabel(text: string, max: number | undefined): string {
	if (max === undefined || text.length <= max) return text;
	return max <= 1 ? '…' : text.slice(0, max - 1).trimEnd() + '…';
}

// Vertical spacing between the staggered bars of an alternative divergence.
const ALT_BAR_GAP = 26;

export type Leg = { x: number; y1: number; y2: number };

export type TransRoute = {
	t: SfcTransition;
	// Forward geometry: a horizontal bar (single line for normal/alt, a
	// double line — two close parallel strokes — for simDiverge/simConverge)
	// with vertical stems in from every source and out to every target.
	barY: number;
	barX1: number;
	barX2: number;
	double: boolean;
	legsIn: Leg[];
	legsOut: Leg[];
	condX: number;
	condY: number;
	/** Set when the labels must stop short of a stem they would otherwise
	 * cross (a bar labelled over its own left run): the most characters
	 * the condition / the name may show (fitLabel). */
	condMax?: number;
	nameMax?: number;
	// Present INSTEAD of the forward fields when the transition's target(s)
	// don't lie strictly below its source(s) (a loop back to an earlier
	// step): a compact glyph anchored under the (first) source, labelled
	// with the destination step name(s), rather than a line stretching back
	// up the canvas.
	jump?: { x: number; y: number; label: string; anchor: string };
	/** 1-based priority among the transitions sharing a source step (§2.3:
	 * declaration order), set only when there are two or more. */
	prio?: number;
};

// A rendered diagram note (from a `//` comment run) — a fixed-size box in a
// strip along the top edge, ahead of rank 0, so the step ranks below shift
// down to make room (§ layoutSfc). `index` is the Model.Comments index a
// setComment op addresses.
export type PlacedNote = { c: SfcComment; index: number; x: number; y: number; w: number; h: number; pinned: boolean };

// A transition whose FROM and/or TO references a step name that doesn't
// resolve — a dangling reference (typically left by deleteStep's breadcrumb
// philosophy, see docs/design/sfc.md §4.2). Rendered as a small "problem"
// chip rather than silently dropped (the bug this fixes: layoutSfc used to
// `continue` past these). `anchor`, when set, is the surviving endpoint's
// PlacedStep — the chip renders beside it; when both FROM and TO are
// unresolved, the chip has no anchor and lands in the bottom "unanchored"
// strip instead.
export type OrphanChip = {
	t: SfcTransition;
	anchor?: PlacedStep;
	x: number;
	y: number;
	w: number;
	h: number;
};

export type SfcLayout = {
	steps: PlacedStep[];
	trans: TransRoute[];
	notes: PlacedNote[];
	orphans: OrphanChip[];
	width: number;
	height: number;
};

/** True iff every target of `t` lies at a strictly greater rank than every
 * source — i.e. the transition flows forward through the chart. A partial
 * mix (rare, exotic topology) is treated as a whole-transition jump; see the
 * module doc. */
function isForward(t: SfcTransition, rankOf: Map<string, number>): boolean {
	const srcRanks = t.from.map((n) => rankOf.get(stepId(n)) ?? 0);
	const tgtRanks = t.to.map((n) => rankOf.get(stepId(n)) ?? 0);
	return Math.min(...tgtRanks) > Math.max(...srcRanks);
}

/** Lay out an SFC chart: a notes strip along the top edge (comments), step
 * boxes by rank/column below it (pinned steps override their auto position,
 * FBD/LD-style), a route for every transition whose FROM/TO both
 * resolve — forward transitions as bar+stems, back/converge-to-earlier
 * transitions as a compact jump glyph — and a "problem" chip for every
 * transition that DOESN'T fully resolve (a dangling FROM/TO, typically left
 * by deleteStep's breadcrumb philosophy): anchored beside its surviving
 * endpoint when it has one, else collected into a strip along the bottom
 * edge. Pure function of the model; deterministic. */
export function layoutSfc(model: SfcModel): SfcLayout {
	const first = placeSfc(model, []);
	// A step whose loop-backs stack below it can run its jump glyphs into
	// the forward transition under it (or into a step further down): grow
	// the gap below that rank by what they need, and lay out again.
	const extra = jumpRoom(first);
	return extra.some((e) => e > 0) ? placeSfc(model, extra) : first;
}

/** Per rank, how much the gap below it must grow so every jump stack
 * hanging under a step of that rank clears what lies below it: the bar and
 * labels of the step's own forward transitions (they sit midway down the
 * gap, so they move half as far as the gap grows) and any step box under
 * the stack. */
function jumpRoom(lay: SfcLayout): number[] {
	const extra: number[] = [];
	const byId = new Map(lay.steps.map((p) => [p.id, p]));
	const lowest = new Map<string, number>();
	const widest = new Map<string, number>();
	for (const r of lay.trans) {
		if (!r.jump) continue;
		lowest.set(r.jump.anchor, Math.max(lowest.get(r.jump.anchor) ?? -Infinity, r.jump.y));
		widest.set(r.jump.anchor, Math.max(widest.get(r.jump.anchor) ?? 0, jumpLabelW(r)));
	}
	for (const [id, y] of lowest) {
		const p = byId.get(id);
		if (!p || p.pinned) continue;
		const bottom = y + JUMP_BOTTOM + JUMP_GAP;
		let need = 0;
		for (const r of lay.trans) {
			if (r.jump || !r.t.from.some((n) => stepId(n) === id)) continue;
			const top = Math.min(r.barY - 3, r.condY - (r.t.name ? FWD_NAME_TOP : FWD_COND_TOP));
			need = Math.max(need, 2 * (bottom - top));
		}
		const x1 = p.x;
		const x2 = p.x + p.w / 2 + (widest.get(id) ?? 0);
		for (const q of lay.steps) {
			if (q.rank <= p.rank || q.pinned || q.x > x2 || q.x + q.w < x1) continue;
			need = Math.max(need, bottom - q.y);
		}
		if (need > 0) extra[p.rank] = Math.max(extra[p.rank] ?? 0, Math.ceil(need));
	}
	return extra;
}

/** How far right of the glyph's centre a jump's drawing reaches: its
 * "↩ target: cond" label or its name, whichever is longer. */
function jumpLabelW(r: TransRoute): number {
	if (!r.jump) return 0;
	return 16 + Math.ceil(Math.max((r.jump.label.length + 2 + r.t.cond.length) * COND_CHAR_W, (r.t.name ?? '').length * NAME_CHAR_W));
}

/** layoutSfc's single pass; `rankExtra[r]` is extra room below rank r. */
function placeSfc(model: SfcModel, rankExtra: number[]): SfcLayout {
	const { rankOf, colOf } = computeRanksAndColumns(model);
	const rankShift = (rank: number) => {
		let s = 0;
		for (let q = 0; q < rank; q++) s += rankExtra[q] ?? 0;
		return s;
	};
	const byId = new Map<string, PlacedStep>();
	const steps: PlacedStep[] = [];

	const comments = model.comments ?? [];
	const notes: PlacedNote[] = comments.map((c, i) => {
		const autoX = G.MARGIN + i * (G.NOTE_W + 12);
		const autoY = G.MARGIN;
		const pin = model.layout?.[commentId(i)];
		return {
			c,
			index: i,
			x: pin ? pin.x : autoX,
			y: pin ? pin.y : autoY,
			w: G.NOTE_W,
			h: G.NOTE_H,
			pinned: !!pin,
		};
	});
	// Reserve a band for the notes strip: every step rank shifts down to make
	// room, so a comment never overlaps step 0's row.
	const notesBand = notes.length > 0 ? G.NOTE_H + 24 : 0;

	// Column pitch: a box, its action table (the widest in the chart) and a
	// clear gap — side-by-side steps never run a table into the next box.
	// A chart with an orphan chip anchored beside a step (a FROM/TO that no
	// longer resolves) also reserves the chip's slot right of the table, so
	// the chip covers neither the table's "+ action" nor the next column.
	const ids = new Set((model.steps ?? []).map((s) => s.id));
	// (The same test the dangling pass below applies: no source or no
	// target resolves, but one end does.)
	const anchoredOrphan = (model.trans ?? []).some((t) => {
		const f = t.from.some((n) => ids.has(stepId(n)));
		const to = t.to.some((n) => ids.has(stepId(n)));
		return f !== to;
	});
	const maxAssocW = Math.max(ASSOC_MIN_W, ...(model.steps ?? []).map(assocTableWidth));
	const colW = Math.max(
		G.COL_W,
		G.STEP_W + ASSOC_GAP + maxAssocW + 32 + (anchoredOrphan ? CHIP_GAP + G.CHIP_W : 0)
	);

	for (const s of model.steps ?? []) {
		const rank = rankOf.get(s.id) ?? 0;
		const col = colOf.get(s.id) ?? 0;
		const autoX = G.MARGIN + col * colW;
		const autoY = G.MARGIN + notesBand + rank * G.RANK_H + rankShift(rank);
		const pin = model.layout?.[s.id];
		const x = pin ? pin.x : autoX;
		const y = pin ? pin.y : autoY;
		const p: PlacedStep = {
			step: s,
			id: s.id,
			x,
			y,
			w: G.STEP_W,
			h: stepBoxHeight(s),
			assocW: assocTableWidth(s),
			rank,
			col,
			pinned: !!pin,
		};
		steps.push(p);
		byId.set(s.id, p);
	}

	const centerX = (p: PlacedStep) => p.x + p.w / 2;

	// Forward transitions that compete for a source step (§2.3: FROM sets
	// sharing any step — `Fill -> Overflow` and the join `(Fill, Mix) ->
	// Empty` too), in declaration order — the alternative-divergence groups
	// the bar stagger below needs.
	const forwardIds = new Set(
		(model.trans ?? [])
			.filter((t) => [...t.from, ...t.to].every((n) => byId.has(stepId(n))) && isForward(t, rankOf))
			.map((t) => t.id)
	);
	const forwardGroup = (t: SfcTransition) => altGroup(model, t.id).filter((u) => forwardIds.has(u.id));

	const trans: TransRoute[] = [];
	// Jump glyphs already hung under each source step: a second loop back
	// out of the same step stacks below the first instead of on top of it.
	const jumpsUnder = new Map<string, number>();
	const prioOf = priorities(model);
	// Transitions whose FROM and/or TO don't fully resolve — collected here,
	// positioned into OrphanChips once every step's final position is known.
	const dangling: { t: SfcTransition; anchor?: PlacedStep }[] = [];
	for (const t of model.trans ?? []) {
		const sources = t.from.map((n) => byId.get(stepId(n))).filter((p): p is PlacedStep => !!p);
		const targets = t.to.map((n) => byId.get(stepId(n))).filter((p): p is PlacedStep => !!p);
		if (sources.length === 0 || targets.length === 0) {
			dangling.push({ t, anchor: sources[0] ?? targets[0] });
			continue;
		}
		if (!isForward(t, rankOf)) {
			const anchor = sources[0];
			const slot = jumpsUnder.get(anchor.id) ?? 0;
			jumpsUnder.set(anchor.id, slot + 1);
			trans.push({
				t,
				barY: 0,
				barX1: 0,
				barX2: 0,
				double: t.kind === 'simDiverge' || t.kind === 'simConverge',
				legsIn: [],
				legsOut: [],
				condX: 0,
				condY: 0,
				prio: prioOf.get(t.id),
				jump: {
					x: centerX(anchor),
					// Below the box AND below its action table (plus the
					// "+ action" row the editor draws under it): a step with
					// three actions reaches further down than the box, and
					// the glyph's label runs right, into that column.
					y: jumpY(anchor, slot),
					label: '↩ ' + t.to.join(', '),
					anchor: anchor.id,
				},
			});
			continue;
		}
		const srcBottom = Math.max(...sources.map((p) => p.y + p.h));
		const tgtTop = Math.min(...targets.map((p) => p.y));
		// Forward transitions leaving the SAME source set (an alternative
		// divergence, e.g. Fill -> Aborted vs Fill -> (Heat, Mix)) would all
		// put their bar at the same midpoint — drawn on top of each other,
		// with one condition label sitting on the other's bar. Stagger them
		// in declaration (= priority) order, highest priority on top.
		const group = forwardGroup(t);
		const slot = group.indexOf(t) - (group.length - 1) / 2;
		const barY = (srcBottom + tgtTop) / 2 + slot * ALT_BAR_GAP;
		const xs = [...sources, ...targets].map(centerX);
		const barX1 = Math.min(...xs);
		const barX2 = Math.max(...xs);
		// A bar that only runs LEFT of its source would label its right end —
		// which is the source's own stem, where a sibling's bar continues.
		// Label it above its own left run instead.
		const leftOnly = group.length > 1 && Math.max(...targets.map(centerX)) < Math.min(...sources.map(centerX));
		// Those labels run right from the bar's left end, towards the
		// source's stem coming down to the bar: stop them short of it
		// rather than write across it.
		const room = Math.min(...sources.map(centerX)) - 8 - (barX1 + 10);
		trans.push({
			t,
			barY,
			barX1,
			barX2,
			double: t.kind === 'simDiverge' || t.kind === 'simConverge',
			legsIn: sources.map((p) => ({ x: centerX(p), y1: p.y + p.h, y2: barY })),
			legsOut: targets.map((p) => ({ x: centerX(p), y1: barY, y2: p.y })),
			condX: leftOnly ? barX1 + 10 : barX2 + 10,
			condY: leftOnly ? barY - 12 : barY,
			...(leftOnly ? { condMax: Math.floor(room / COND_CHAR_W), nameMax: Math.floor(room / NAME_CHAR_W) } : {}),
			prio: prioOf.get(t.id),
		});
	}

	let width = G.MARGIN * 2 + G.STEP_W;
	let height = G.MARGIN * 2 + G.STEP_H;
	for (const p of steps) {
		width = Math.max(width, p.x + p.w + ASSOC_GAP + p.assocW + G.MARGIN);
		height = Math.max(height, p.y + p.h + G.MARGIN);
	}
	for (const r of trans) {
		if (r.jump) {
			height = Math.max(height, r.jump.y + G.MARGIN);
			// The label and the name run right of the glyph.
			width = Math.max(width, r.jump.x + jumpLabelW(r) + G.MARGIN);
		} else {
			// The condition and the name run right of condX.
			const cond = fitLabel(r.t.cond || '…', r.condMax).length * COND_CHAR_W;
			const name = fitLabel(r.t.name ?? '', r.nameMax).length * NAME_CHAR_W;
			width = Math.max(width, r.condX + Math.max(220, Math.ceil(Math.max(cond, name)) + G.MARGIN));
		}
	}
	for (const n of notes) {
		width = Math.max(width, n.x + n.w + G.MARGIN);
		height = Math.max(height, n.y + n.h + G.MARGIN);
	}

	// Anchored orphan chips stack beside their surviving endpoint (right of
	// its action table); unanchored ones (neither FROM nor TO resolves) go in a
	// left-to-right strip along the bottom edge, below everything else.
	const stackAt = new Map<string, number>();
	const orphans: OrphanChip[] = [];
	let unanchoredX = G.MARGIN;
	for (const d of dangling) {
		if (d.anchor) {
			const n = stackAt.get(d.anchor.id) ?? 0;
			stackAt.set(d.anchor.id, n + 1);
			// Right of the anchor's action table (never over its rows or
			// its "+ action"), in the slot the column pitch reserved.
			const x = d.anchor.x + d.anchor.w + ASSOC_GAP + d.anchor.assocW + CHIP_GAP;
			const y = d.anchor.y + n * (G.CHIP_H + 8);
			orphans.push({ t: d.t, anchor: d.anchor, x, y, w: G.CHIP_W, h: G.CHIP_H });
			width = Math.max(width, x + G.CHIP_W + G.MARGIN);
			height = Math.max(height, y + G.CHIP_H + G.MARGIN);
		} else {
			orphans.push({ t: d.t, x: unanchoredX, y: 0, w: G.CHIP_W, h: G.CHIP_H }); // y fixed below, once `height` settles
			unanchoredX += G.CHIP_W + 12;
		}
	}
	const stripY = height + 16;
	let sawUnanchored = false;
	for (const o of orphans) {
		if (!o.anchor) {
			o.y = stripY;
			sawUnanchored = true;
		}
	}
	if (sawUnanchored) {
		height = stripY + G.CHIP_H + G.MARGIN;
		width = Math.max(width, unanchoredX + G.MARGIN);
	}

	return { steps, trans, notes, orphans, width, height };
}

// ── drag-to-connect ──────────────────────────────────────────────────────

/** The step (if any) whose box contains canvas point (x, y) — the
 * drag-to-connect gesture's live drop-target lookup. */
export function stepAtPoint(layout: SfcLayout, x: number, y: number): PlacedStep | undefined {
	return layout.steps.find((p) => x >= p.x && x <= p.x + p.w && y >= p.y && y <= p.y + p.h);
}

/** Where a step's connect handle sits: bottom-center of its box — steps
 * flow top-to-bottom (§ the module doc), so this is the natural "drag to
 * make a transition" affordance, mirroring FBD's output-pin-on-the-right. */
export function connectHandlePos(p: PlacedStep): { x: number; y: number } {
	return { x: p.x + p.w / 2, y: p.y + p.h };
}

// ── simultaneous convergence ("+ join") ─────────────────────────────────

/** Steps "+ join" can add to a transition's FROM set (joinSimultaneousBranch):
 * every step not already one of its sources, in chart order. Whether the
 * sources then share a simultaneous divergence is `naut sfc check`'s call,
 * not the picker's — a chart is often wired one leg at a time. */
export function joinCandidates(model: SfcModel, transId: string | undefined): SfcStep[] {
	const t = (model.trans ?? []).find((x) => x.id === transId);
	if (!t) return [];
	const from = new Set(t.from.map((n) => n.toLowerCase()));
	return (model.steps ?? []).filter((s) => !from.has(s.name.toLowerCase()));
}

// ── delete-step cascade ──────────────────────────────────────────────────

/** Transitions "attached" to a step: its name appears (case-insensitive) in
 * either the transition's FROM or TO set — what the delete-step popover
 * offers to cascade-delete alongside the step itself. */
export function attachedTransitions(model: SfcModel, stepName: string): SfcTransition[] {
	const lower = stepName.toLowerCase();
	return (model.trans ?? []).filter(
		(t) => t.from.some((n) => n.toLowerCase() === lower) || t.to.some((n) => n.toLowerCase() === lower)
	);
}

export type CascadeOp = { type: 'deleteTransition'; transition: string } | { type: 'deleteStep'; step: string };

/** Ops for "delete step + its attached transitions", ordered so every op's
 * id stays resolvable against the CURRENT text as the host's edit queue
 * applies them one at a time (each op is resolved against a FRESH parse —
 * see sfcPreview.ts's sfcEditQueue — but an UNNAMED transition's id is its
 * TRANSITION keyword's LINE NUMBER, tr:<line>, which shifts when an earlier
 * deletion in this same cascade removes lines above it). Deleting
 * strictly bottom-of-file-first (highest line number first) means every
 * remaining target in the batch is still entirely above every completed
 * deletion, so its line — and hence its id — never goes stale; the step
 * itself (always the topmost of the group, since steps are declared before
 * transitions) is deleted last. */
export function cascadeDeleteOps(step: SfcStep, transitions: SfcTransition[]): CascadeOp[] {
	const items: { line: number; op: CascadeOp }[] = transitions.map((t) => ({
		line: t.line,
		op: { type: 'deleteTransition', transition: t.id }
	}));
	items.push({ line: step.line, op: { type: 'deleteStep', step: step.id } });
	items.sort((a, b) => b.line - a.line);
	return items.map((i) => i.op);
}

// ── visual diff (base ↔ head) ─────────────────────────────────────────────
// A TypeScript port of the same overlay shape lang/fbd's diff.ts (mergeDiff)
// and ladder.ts (diffLd) use: match base and head by stable id, stamp a
// DiffStatus on every element, splice removed elements back into the head
// list (ghosted, never editable — SfcView only enables edit gestures when
// !diffing) so a reviewer sees what left as well as what arrived. Steps/
// actions are id-addressed exactly like the live editor addresses them
// (st:/ac:), transitions by the model's key where it has one (else their
// tr: id) — a RENAME changes these, so like FBD's
// wire/instance rename it shows as removed+added rather than "changed",
// the same accepted trade-off. Comments have no stable id (purely
// positional prose), so they match by exact text instead — good enough to
// show a note arriving or leaving; an EDITED comment shows as one of each,
// not "changed".
function stepShape(s: SfcStep): string {
	return JSON.stringify({ initial: s.initial, actions: s.actions ?? [] });
}
function transShape(t: SfcTransition): string {
	return JSON.stringify({ from: t.from, to: t.to, cond: t.cond, kind: t.kind, name: t.name ?? '' });
}

export function diffSfc(base: SfcModel, head: SfcModel): SfcModel {
	const bSteps = new Map(base.steps.map((s) => [s.id, s]));
	const hStepIds = new Set(head.steps.map((s) => s.id));
	const steps: SfcStep[] = head.steps.map((s) => {
		const b = bSteps.get(s.id);
		return b
			? { ...s, status: stepShape(b) !== stepShape(s) ? ('changed' as const) : undefined }
			: { ...s, status: 'added' as const };
	});
	for (const b of base.steps) if (!hStepIds.has(b.id)) steps.push({ ...b, status: 'removed' });

	const keyed = [...base.trans, ...head.trans].every((t) => t.key);
	const transId = (t: SfcTransition) => (keyed ? t.key! : t.id);
	const bTrans = new Map(base.trans.map((t) => [transId(t), t]));
	const hTransIds = new Set(head.trans.map(transId));
	const trans: SfcTransition[] = head.trans.map((t) => {
		const b = bTrans.get(transId(t));
		return b
			? { ...t, status: transShape(b) !== transShape(t) ? ('changed' as const) : undefined }
			: { ...t, status: 'added' as const };
	});
	// A removed transition's id (tr:<line>) may be a head transition's too, and
	// the view needs them apart.
	const used = new Set(head.trans.map((t) => t.id));
	for (const b of base.trans) {
		if (hTransIds.has(transId(b))) continue;
		let id = b.id;
		while (used.has(id)) id += '~removed';
		used.add(id);
		trans.push({ ...b, id, status: 'removed' });
	}

	const bActions = new Map((base.actions ?? []).map((a) => [a.id, a]));
	const hActionIds = new Set((head.actions ?? []).map((a) => a.id));
	const actions: SfcAction[] = (head.actions ?? []).map((a) => {
		const b = bActions.get(a.id);
		return b
			? { ...a, status: b.body !== a.body ? ('changed' as const) : undefined }
			: { ...a, status: 'added' as const };
	});
	for (const b of base.actions ?? []) if (!hActionIds.has(b.id)) actions.push({ ...b, status: 'removed' });

	// Greedy text match: each head comment consumes the first unmatched base
	// comment with identical text, so N identical notes diff as N unchanged
	// rather than all-removed-all-added.
	const baseRemaining = [...(base.comments ?? [])];
	const comments: SfcComment[] = (head.comments ?? []).map((c) => {
		const i = baseRemaining.findIndex((b) => b.text === c.text);
		if (i === -1) return { ...c, status: 'added' };
		baseRemaining.splice(i, 1);
		return { ...c };
	});
	comments.push(...baseRemaining.map((c) => ({ ...c, status: 'removed' as const })));

	return {
		name: head.name || base.name,
		vars: head.vars,
		steps,
		trans,
		actions,
		comments,
		layout: head.layout,
	};
}

// ── clipboard (copy / cut / paste of steps) ─────────────────────────────────

/** What a copy of SFC steps carries: each step's name, associations and
 * position, plus the transitions WHOLLY inside the selection (both ends
 * copied) — a transition to a step left behind would paste dangling. */
export type SfcClip = {
	steps: { name: string; actions: { qualifier: string; target: string; time?: string }[]; x: number; y: number }[];
	trans: { name?: string; from: string[]; to: string[]; cond: string }[];
};

/** The transitions whose every FROM and TO step is in `names`. */
export function innerTransitions(model: SfcModel, names: Set<string>): SfcTransition[] {
	const inSet = (n: string) => names.has(n.toLowerCase());
	return (model.trans ?? []).filter((t) => t.from.length > 0 && t.to.length > 0 && t.from.every(inSet) && t.to.every(inSet));
}

export function clipSteps(model: SfcModel, layout: SfcLayout, ids: string[]): SfcClip | undefined {
	const placed = new Map(layout.steps.map((p) => [p.id, p]));
	const steps: SfcClip['steps'] = [];
	for (const id of ids) {
		const p = placed.get(id);
		if (!p) continue;
		steps.push({
			name: p.step.name,
			actions: (p.step.actions ?? []).map((a) => (a.time ? { qualifier: a.qualifier, target: a.target, time: a.time } : { qualifier: a.qualifier, target: a.target })),
			x: p.x,
			y: p.y
		});
	}
	if (!steps.length) return undefined;
	const names = new Set(steps.map((s) => s.name.toLowerCase()));
	const trans = innerTransitions(model, names).map((t) => ({
		...(t.name ? { name: t.name } : {}),
		from: [...t.from],
		to: [...t.to],
		cond: t.cond
	}));
	return { steps, trans };
}

/** The pasteSteps op for a clip: the copies keep their relative
 * arrangement and land in a clear column to the right of the current
 * chart, top-aligned with it — never on top of an existing step. */
export function pasteStepsOp(clip: SfcClip, layout: SfcLayout): Record<string, unknown> {
	const minX = Math.min(...clip.steps.map((s) => s.x));
	const minY = Math.min(...clip.steps.map((s) => s.y));
	const top = layout.steps.length ? Math.min(...layout.steps.map((p) => p.y)) : G.MARGIN;
	// layout.width spans the action tables and notes too, not just the boxes.
	const left = layout.steps.length ? layout.width + 20 : G.MARGIN;
	return {
		type: 'pasteSteps',
		steps: clip.steps.map((s) => ({
			name: s.name,
			actions: s.actions,
			x: Math.round(left + (s.x - minX)),
			y: Math.round(top + (s.y - minY))
		})),
		trans: clip.trans
	};
}

/** One deleteSelection op for a set of steps: the steps plus every
 * transition wholly between them (what a cut copied along). */
export function deleteStepsOp(model: SfcModel, ids: string[]): Record<string, unknown> {
	const steps = (model.steps ?? []).filter((s) => ids.includes(s.id));
	const names = new Set(steps.map((s) => s.name.toLowerCase()));
	return { type: 'deleteSelection', nodes: [...steps.map((s) => s.id), ...innerTransitions(model, names).map((t) => t.id)] };
}

// ── alternative branches: priority, reorder ───────────────────────────────

/** The transitions competing with `t` for a source step (§2.3: FROM sets
 * that share any step), `t` included, in declaration (= priority) order. */
export function altGroup(model: Pick<SfcModel, 'trans'>, transId: string | undefined): SfcTransition[] {
	const t = (model.trans ?? []).find((x) => x.id === transId);
	if (!t) return [];
	const from = new Set(t.from.map((n) => n.toLowerCase()));
	return (model.trans ?? []).filter((u) => u.id === t.id || u.from.some((n) => from.has(n.toLowerCase())));
}

/** Each transition's 1-based priority within its alternative group, for
 * groups of two or more (the chart's small priority badges). */
export function priorities(model: Pick<SfcModel, 'trans'>): Map<string, number> {
	const out = new Map<string, number>();
	for (const t of model.trans ?? []) {
		const g = altGroup(model, t.id);
		if (g.length > 1) out.set(t.id, g.findIndex((u) => u.id === t.id) + 1);
	}
	return out;
}

/** The moveTransition op that raises (-1) or lowers (+1) a transition's
 * priority, or undefined when it is already first/last or has no rival. */
export function moveTransitionOp(model: Pick<SfcModel, 'trans'>, transId: string | undefined, delta: -1 | 1): Record<string, unknown> | undefined {
	const g = altGroup(model, transId);
	const i = g.findIndex((u) => u.id === transId);
	if (g.length < 2 || i < 0 || i + delta < 0 || i + delta >= g.length) return undefined;
	return { type: 'moveTransition', transition: transId, delta };
}

// ── keyboard navigation (arrow keys along the flow) ───────────────────────

export type NavSel = { kind: 'step'; id: string } | { kind: 'trans'; id: string };
export type NavDir = 'up' | 'down' | 'left' | 'right';

/** Where an arrow key moves the selection, following the chart's flow:
 * Down from a step to its first outgoing transition (priority order) and
 * from a transition to its (leftmost) target; Up the reverse; Left/Right to
 * the neighbouring step on the same row, or the neighbouring alternative
 * branch (else the nearest transition on the same row). Nothing selected:
 * the initial step. Undefined: nowhere to go (the selection stays). */
export function navigate(model: SfcModel, layout: SfcLayout, sel: NavSel | null, dir: NavDir): NavSel | undefined {
	const steps = layout.steps;
	if (!sel) {
		const init = steps.find((p) => p.step.initial) ?? steps[0];
		return init ? { kind: 'step', id: init.id } : undefined;
	}
	const placed = new Map(steps.map((p) => [p.step.name.toLowerCase(), p]));
	const cx = (p: PlacedStep) => p.x + p.w / 2;
	const cy = (p: PlacedStep) => p.y + p.h / 2;
	const route = (id: string) => layout.trans.find((r) => r.t.id === id);
	const routePt = (r: TransRoute) => (r.jump ? { x: r.jump.x, y: r.jump.y } : { x: (r.barX1 + r.barX2) / 2, y: r.barY });
	const leftmost = (names: string[]) =>
		names
			.map((n) => placed.get(n.toLowerCase()))
			.filter((p): p is PlacedStep => !!p)
			.sort((a, b) => cx(a) - cx(b))[0];
	// Nearest candidate strictly left/right of x, on roughly the same row.
	function sideways<T>(items: T[], pt: (v: T) => { x: number; y: number }, x: number, y: number): T | undefined {
		let best: T | undefined;
		let bd = Infinity;
		for (const v of items) {
			const q = pt(v);
			const dx = q.x - x;
			if (Math.abs(q.y - y) > G.RANK_H / 2 || (dir === 'left' ? dx >= -1 : dx <= 1)) continue;
			if (Math.abs(dx) < bd) {
				bd = Math.abs(dx);
				best = v;
			}
		}
		return best;
	}

	if (sel.kind === 'step') {
		const p = steps.find((q) => q.id === sel.id);
		if (!p) return undefined;
		const name = p.step.name.toLowerCase();
		const has = (names: string[]) => names.some((n) => n.toLowerCase() === name);
		if (dir === 'down') {
			const t = layout.trans.find((r) => has(r.t.from));
			return t ? { kind: 'trans', id: t.t.id } : undefined;
		}
		if (dir === 'up') {
			const ins = layout.trans.filter((r) => has(r.t.to));
			const t = ins.find((r) => !r.jump) ?? ins[0];
			return t ? { kind: 'trans', id: t.t.id } : undefined;
		}
		const q = sideways(steps.filter((o) => o.id !== p.id), (o) => ({ x: cx(o), y: cy(o) }), cx(p), cy(p));
		return q ? { kind: 'step', id: q.id } : undefined;
	}

	const r = route(sel.id);
	const t = r?.t ?? (model.trans ?? []).find((x) => x.id === sel.id);
	if (!t) return undefined;
	if (dir === 'down' || dir === 'up') {
		const q = leftmost(dir === 'down' ? t.to : t.from);
		return q ? { kind: 'step', id: q.id } : undefined;
	}
	const group = altGroup(model, t.id).filter((u) => route(u.id));
	if (group.length > 1) {
		const i = group.findIndex((u) => u.id === t.id) + (dir === 'left' ? -1 : 1);
		return i >= 0 && i < group.length ? { kind: 'trans', id: group[i].id } : undefined;
	}
	if (!r) return undefined;
	const at = routePt(r);
	const o = sideways(layout.trans.filter((u) => u.t.id !== t.id), routePt, at.x, at.y);
	return o ? { kind: 'trans', id: o.t.id } : undefined;
}
