/// <reference types="node" />
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
	attachedTransitions,
	cascadeDeleteOps,
	clipSteps,
	deleteStepsOp,
	pasteStepsOp,
	commentId,
	computeRanksAndColumns,
	connectHandlePos,
	diffSfc,
	joinCandidates,
	layoutSfc,
	ASSOC_GAP,
	stepAtPoint,
	nextStepInitial,
	stepId,
	altGroup,
	priorities,
	moveTransitionOp,
	navigate,
	type SfcModel,
	type TransRoute,
	fitLabel
} from './sfc.ts';

// A minimal linear chart: Idle -> Fill -> Drain -> Idle (a back edge).
function linearModel(): SfcModel {
	return {
		name: 'Linear',
		steps: [
			{ id: 'st:Idle', name: 'Idle', initial: true, line: 1, endLine: 2 },
			{ id: 'st:Fill', name: 'Fill', initial: false, line: 3, endLine: 4 },
			{ id: 'st:Drain', name: 'Drain', initial: false, line: 5, endLine: 6 }
		],
		trans: [
			{ id: 'tr:t1', from: ['Idle'], to: ['Fill'], cond: 'Start', kind: 'normal', line: 7, endLine: 8 },
			{ id: 'tr:t2', from: ['Fill'], to: ['Drain'], cond: 'Full', kind: 'normal', line: 9, endLine: 10 },
			{ id: 'tr:t3', from: ['Drain'], to: ['Idle'], cond: 'Empty', kind: 'normal', line: 11, endLine: 12 }
		]
	};
}

// The docs/design/sfc.md §1.2 TankBatch chart, in render-model shape: an
// alternative divergence (Fill -> Idle vs Fill -> (Heat, Mix)), a
// simultaneous divergence + matching convergence.
function tankBatchModel(): SfcModel {
	const steps: SfcModel['steps'] = [
		{ id: 'st:Idle', name: 'Idle', initial: true, line: 1, endLine: 2 },
		{ id: 'st:Fill', name: 'Fill', initial: false, line: 3, endLine: 4 },
		{ id: 'st:Heat', name: 'Heat', initial: false, line: 5, endLine: 6 },
		{ id: 'st:Mix', name: 'Mix', initial: false, line: 7, endLine: 8 },
		{ id: 'st:Drain', name: 'Drain', initial: false, line: 9, endLine: 10 }
	];
	const trans: SfcModel['trans'] = [
		{ id: 'tr:t_start', name: 't_start', from: ['Idle'], to: ['Fill'], cond: 'Start', kind: 'normal', line: 11, endLine: 12 },
		{ id: 'tr:t_abort', name: 't_abort', from: ['Fill'], to: ['Idle'], cond: 'Abort', kind: 'alt', line: 13, endLine: 14 },
		{ id: 'tr:t_full', name: 't_full', from: ['Fill'], to: ['Heat', 'Mix'], cond: 'Level >= FillSP', kind: 'simDiverge', line: 15, endLine: 16 },
		{ id: 'tr:t_done', name: 't_done', from: ['Heat', 'Mix'], to: ['Drain'], cond: 'TempC >= HeatSP', kind: 'simConverge', line: 17, endLine: 18 },
		{ id: 'tr:t_empty', name: 't_empty', from: ['Drain'], to: ['Idle'], cond: 'Level <= EmptySP', kind: 'normal', line: 19, endLine: 20 }
	];
	return { name: 'TankBatch', steps, trans };
}

test('computeRanksAndColumns: linear chart ranks steps 0,1,2 and the back edge does not affect rank', () => {
	const { rankOf } = computeRanksAndColumns(linearModel());
	assert.equal(rankOf.get('st:Idle'), 0);
	assert.equal(rankOf.get('st:Fill'), 1);
	assert.equal(rankOf.get('st:Drain'), 2);
});

test('computeRanksAndColumns: TankBatch ranks the simultaneous divergence/convergence correctly', () => {
	const { rankOf } = computeRanksAndColumns(tankBatchModel());
	assert.equal(rankOf.get('st:Idle'), 0);
	assert.equal(rankOf.get('st:Fill'), 1);
	// Heat and Mix are both discovered from Fill via the SAME simDiverge
	// transition, at the same rank.
	assert.equal(rankOf.get('st:Heat'), 2);
	assert.equal(rankOf.get('st:Mix'), 2);
	// Drain is discovered via the simConverge transition, one past both.
	assert.equal(rankOf.get('st:Drain'), 3);
});

test('computeRanksAndColumns: parallel branches get distinct, ordered columns', () => {
	const { colOf } = computeRanksAndColumns(tankBatchModel());
	const heat = colOf.get('st:Heat')!;
	const mix = colOf.get('st:Mix')!;
	assert.notEqual(heat, mix);
	// Heat is declared (and appears in the transition's To list) before Mix.
	assert.ok(heat < mix);
});

test('computeRanksAndColumns: an unreachable step still gets a slot, not dropped', () => {
	const m = linearModel();
	m.steps.push({ id: 'st:Stray', name: 'Stray', initial: false, line: 20, endLine: 21 });
	const { rankOf, colOf } = computeRanksAndColumns(m);
	assert.ok(rankOf.has('st:Stray'));
	assert.ok(colOf.has('st:Stray'));
	// Placed below every reachable step's rank.
	assert.ok(rankOf.get('st:Stray')! > rankOf.get('st:Drain')!);
});

test('layoutSfc: every step gets a unique, non-overlapping auto position (no @layout pins)', () => {
	const layout = layoutSfc(tankBatchModel());
	assert.equal(layout.steps.length, 5);
	const seen = new Set<string>();
	for (const p of layout.steps) {
		const key = `${p.x},${p.y}`;
		assert.ok(!seen.has(key), `duplicate position at ${key}`);
		seen.add(key);
	}
});

test('layoutSfc: a pinned step (@layout) overrides its auto position', () => {
	const m = tankBatchModel();
	m.layout = { 'st:Fill': { x: 999, y: 888 } };
	const layout = layoutSfc(m);
	const fill = layout.steps.find((p) => p.id === 'st:Fill')!;
	assert.equal(fill.x, 999);
	assert.equal(fill.y, 888);
	assert.equal(fill.pinned, true);
	const idle = layout.steps.find((p) => p.id === 'st:Idle')!;
	assert.equal(idle.pinned, false);
});

test('layoutSfc: forward transitions (t_start) get bar+stem geometry, not a jump', () => {
	const layout = layoutSfc(tankBatchModel());
	const tStart = layout.trans.find((r) => r.t.id === 'tr:t_start')!;
	assert.equal(tStart.jump, undefined);
	assert.equal(tStart.legsIn.length, 1);
	assert.equal(tStart.legsOut.length, 1);
});

test('layoutSfc: the simultaneous divergence fans one bar out to two legs, marked double', () => {
	const layout = layoutSfc(tankBatchModel());
	const tFull = layout.trans.find((r) => r.t.id === 'tr:t_full')!;
	assert.equal(tFull.double, true);
	assert.equal(tFull.legsIn.length, 1);
	assert.equal(tFull.legsOut.length, 2);
	assert.ok(tFull.barX2 > tFull.barX1); // spans both target columns
});

test('layoutSfc: the simultaneous convergence gathers two legs into one bar, marked double', () => {
	const layout = layoutSfc(tankBatchModel());
	const tDone = layout.trans.find((r) => r.t.id === 'tr:t_done')!;
	assert.equal(tDone.double, true);
	assert.equal(tDone.legsIn.length, 2);
	assert.equal(tDone.legsOut.length, 1);
});

test('layoutSfc: a back edge (t_abort, t_empty) renders as a jump instead of a long forward line', () => {
	const layout = layoutSfc(tankBatchModel());
	const tAbort = layout.trans.find((r) => r.t.id === 'tr:t_abort')!;
	assert.ok(tAbort.jump);
	assert.equal(tAbort.legsIn.length, 0);
	assert.ok(tAbort.jump!.label.includes('Idle'));

	const tEmpty = layout.trans.find((r) => r.t.id === 'tr:t_empty')!;
	assert.ok(tEmpty.jump);
});

test('layoutSfc: a dangling transition reference (post deleteStep) is NOT dropped from trans, and NOT rendered as a normal route — it becomes an anchored orphan chip', () => {
	const m = linearModel();
	m.trans.push({ id: 'tr:bad', from: ['Ghost'], to: ['Idle'], cond: 'X', kind: 'normal', line: 30, endLine: 31 });
	assert.doesNotThrow(() => layoutSfc(m));
	const layout = layoutSfc(m);
	// Not drawn as a normal bar+stem route (its FROM doesn't resolve)...
	assert.equal(layout.trans.some((r) => r.t.id === 'tr:bad'), false);
	// ...but visible, selectable, deletable as an orphan chip, anchored near
	// its surviving endpoint (TO Idle resolves).
	assert.equal(layout.orphans.length, 1);
	const chip = layout.orphans[0];
	assert.equal(chip.t.id, 'tr:bad');
	assert.ok(chip.anchor);
	assert.equal(chip.anchor!.id, 'st:Idle');
});

test('layoutSfc: a transition where NEITHER end resolves goes into the unanchored bottom strip', () => {
	const m = linearModel();
	m.trans.push({ id: 'tr:bad', from: ['Ghost1'], to: ['Ghost2'], cond: 'X', kind: 'normal', line: 30, endLine: 31 });
	const layout = layoutSfc(m);
	assert.equal(layout.orphans.length, 1);
	assert.equal(layout.orphans[0].anchor, undefined);
	// Placed below every step, not overlapping the chart.
	const maxStepBottom = Math.max(...layout.steps.map((p) => p.y + p.h));
	assert.ok(layout.orphans[0].y > maxStepBottom);
});

test('layoutSfc: two orphans anchored to the same surviving step stack, not overlap', () => {
	const m = linearModel();
	m.trans.push({ id: 'tr:bad1', from: ['Ghost1'], to: ['Idle'], cond: 'X', kind: 'normal', line: 30, endLine: 31 });
	m.trans.push({ id: 'tr:bad2', from: ['Ghost2'], to: ['Idle'], cond: 'Y', kind: 'normal', line: 32, endLine: 33 });
	const layout = layoutSfc(m);
	assert.equal(layout.orphans.length, 2);
	assert.notEqual(layout.orphans[0].y, layout.orphans[1].y);
});

test('layoutSfc: a comment reserves a top notes band that pushes step rank 0 down', () => {
	const withoutNotes = layoutSfc(linearModel());
	const m = linearModel();
	m.comments = [{ line: 1, endLine: 1, text: 'a note' }];
	const withNotes = layoutSfc(m);
	const idleWithout = withoutNotes.steps.find((p) => p.id === 'st:Idle')!;
	const idleWith = withNotes.steps.find((p) => p.id === 'st:Idle')!;
	assert.ok(idleWith.y > idleWithout.y);
	assert.equal(withNotes.notes.length, 1);
	assert.equal(withNotes.notes[0].index, 0);
});

test('stepId mirrors the Go id convention (st:<Name>)', () => {
	assert.equal(stepId('Idle'), 'st:Idle');
});

// ── drag-to-connect hit testing ─────────────────────────────────────────

test('stepAtPoint finds the step box containing a canvas point, else undefined', () => {
	const layout = layoutSfc(linearModel());
	const idle = layout.steps.find((p) => p.id === 'st:Idle')!;
	const inside = stepAtPoint(layout, idle.x + 5, idle.y + 5);
	assert.equal(inside?.id, 'st:Idle');
	const outside = stepAtPoint(layout, -1000, -1000);
	assert.equal(outside, undefined);
});

test('connectHandlePos sits at the bottom-center of the step box', () => {
	const layout = layoutSfc(linearModel());
	const idle = layout.steps.find((p) => p.id === 'st:Idle')!;
	const pos = connectHandlePos(idle);
	assert.equal(pos.x, idle.x + idle.w / 2);
	assert.equal(pos.y, idle.y + idle.h);
});

// ── delete-step cascade ──────────────────────────────────────────────────

test('attachedTransitions finds transitions naming the step in FROM or TO, case-insensitively', () => {
	const m = linearModel();
	const attached = attachedTransitions(m, 'fill');
	assert.deepEqual(
		attached.map((t) => t.id).sort(),
		['tr:t1', 'tr:t2'] // t1: Idle->Fill, t2: Fill->Drain
	);
	assert.equal(attachedTransitions(m, 'NoSuchStep').length, 0);
});

test('cascadeDeleteOps deletes strictly bottom-of-file-first, so an unnamed transition (line-addressed) never goes stale mid-cascade, and the step is always last', () => {
	const step = { id: 'st:Fill', name: 'Fill', initial: false, line: 3, endLine: 4 };
	const transitions = [
		{ id: 'tr:1', from: ['Idle'], to: ['Fill'], cond: 'X', kind: 'normal' as const, line: 10, endLine: 11 },
		{ id: 'tr:2', from: ['Fill'], to: ['Drain'], cond: 'Y', kind: 'normal' as const, line: 20, endLine: 21 }
	];
	const ops = cascadeDeleteOps(step, transitions);
	// Highest line (tr:2 @ 20) first, then tr:1 @ 10, then the step @ 3 last.
	assert.deepEqual(ops, [
		{ type: 'deleteTransition', transition: 'tr:2' },
		{ type: 'deleteTransition', transition: 'tr:1' },
		{ type: 'deleteStep', step: 'st:Fill' }
	]);
});

test('cascadeDeleteOps: a step with no attached transitions is just the one deleteStep op', () => {
	const step = { id: 'st:Lonely', name: 'Lonely', initial: false, line: 3, endLine: 4 };
	assert.deepEqual(cascadeDeleteOps(step, []), [{ type: 'deleteStep', step: 'st:Lonely' }]);
});

// ── comment layout pinning (drag/pin parity with FBD's diagram notes) ────

test('commentId mirrors the Go id convention (cm:<index>)', () => {
	assert.equal(commentId(0), 'cm:0');
	assert.equal(commentId(3), 'cm:3');
});

test('layoutSfc: a pinned comment (@layout cm:N) overrides its auto position', () => {
	const m = linearModel();
	m.comments = [{ line: 1, endLine: 1, text: 'a note' }];
	m.layout = { [commentId(0)]: { x: 500, y: 700 } };
	const layout = layoutSfc(m);
	assert.equal(layout.notes.length, 1);
	assert.equal(layout.notes[0].x, 500);
	assert.equal(layout.notes[0].y, 700);
	assert.equal(layout.notes[0].pinned, true);
});

test('layoutSfc: an unpinned comment auto-positions and reports pinned=false', () => {
	const m = linearModel();
	m.comments = [{ line: 1, endLine: 1, text: 'a note' }];
	const layout = layoutSfc(m);
	assert.equal(layout.notes[0].pinned, false);
});

// ── diffSfc (visual diff overlay) ─────────────────────────────────────────

/** A transition as `naut diagram model` prints it: unnamed, so its id is its
 * line and its key its ends. */
const unnamed = (line: number, from: string, to: string, cond = 'a') => ({
	id: `tr:${line}`,
	key: `${from}>${to}`,
	from: [from],
	to: [to],
	cond,
	kind: 'normal' as const,
	line,
	endLine: line + 1
});
const chart = (...trans: ReturnType<typeof unnamed>[]): SfcModel => ({ name: 'S', steps: [], trans });
const transMarks = (m: SfcModel) => m.trans.map((t) => [t.key, t.status ?? '']);

test('diffSfc: a transition inserted above unnamed ones marks only the new one', () => {
	const merged = diffSfc(chart(unnamed(10, 'One', 'Two')), chart(unnamed(10, 'Zero', 'One'), unnamed(12, 'One', 'Two')));
	assert.deepEqual(transMarks(merged), [['Zero>One', 'added'], ['One>Two', '']]);
});

test('diffSfc: a removed transition on the line a new one now holds keeps an id of its own', () => {
	const merged = diffSfc(chart(unnamed(10, 'One', 'Two')), chart(unnamed(10, 'Two', 'One')));
	assert.deepEqual(transMarks(merged), [['Two>One', 'added'], ['One>Two', 'removed']]);
	assert.equal(new Set(merged.trans.map((t) => t.id)).size, 2, JSON.stringify(merged.trans.map((t) => t.id)));
});

test('diffSfc: a model without keys on both sides is matched by id', () => {
	const base = chart(unnamed(10, 'One', 'Two'));
	delete (base.trans[0] as { key?: string }).key;
	const merged = diffSfc(base, chart(unnamed(10, 'One', 'Two')));
	assert.deepEqual(transMarks(merged), [['One>Two', '']]);
});

test('diffSfc: a step present only in head is marked added', () => {
	const base = linearModel();
	const head = linearModel();
	head.steps.push({ id: 'st:New', name: 'New', initial: false, line: 30, endLine: 31 });
	const merged = diffSfc(base, head);
	const added = merged.steps.find((s) => s.id === 'st:New')!;
	assert.equal(added.status, 'added');
	// Untouched steps carry no status (rendered as plain/"same").
	const idle = merged.steps.find((s) => s.id === 'st:Idle')!;
	assert.equal(idle.status, undefined);
});

test('diffSfc: a step present only in base is spliced back in, marked removed', () => {
	const base = linearModel();
	const head = linearModel();
	head.steps = head.steps.filter((s) => s.id !== 'st:Fill');
	head.trans = head.trans.filter((t) => t.from[0] !== 'Fill' && t.to[0] !== 'Fill');
	const merged = diffSfc(base, head);
	const removed = merged.steps.find((s) => s.id === 'st:Fill');
	assert.ok(removed);
	assert.equal(removed!.status, 'removed');
});

test('diffSfc: a step whose action associations changed is marked changed, not added/removed', () => {
	const base = linearModel();
	const head = linearModel();
	head.steps = head.steps.map((s) =>
		s.id === 'st:Idle' ? { ...s, actions: [{ qualifier: 'N', target: 'Lamp', line: 2 }] } : s
	);
	const merged = diffSfc(base, head);
	const idle = merged.steps.find((s) => s.id === 'st:Idle')!;
	assert.equal(idle.status, 'changed');
});

test('diffSfc: an unchanged transition carries no status; a changed condition is "changed"', () => {
	const base = linearModel();
	const head = linearModel();
	head.trans = head.trans.map((t) => (t.id === 'tr:t1' ? { ...t, cond: 'Different' } : t));
	const merged = diffSfc(base, head);
	assert.equal(merged.trans.find((t) => t.id === 'tr:t1')!.status, 'changed');
	assert.equal(merged.trans.find((t) => t.id === 'tr:t2')!.status, undefined);
});

test('diffSfc: an added transition is "added"; a removed one is spliced back in as "removed"', () => {
	const base = linearModel();
	const head = linearModel();
	head.trans = head.trans.filter((t) => t.id !== 'tr:t3');
	head.trans.push({ id: 'tr:extra', from: ['Idle'], to: ['Drain'], cond: 'X', kind: 'normal', line: 40, endLine: 41 });
	const merged = diffSfc(base, head);
	assert.equal(merged.trans.find((t) => t.id === 'tr:extra')!.status, 'added');
	assert.equal(merged.trans.find((t) => t.id === 'tr:t3')!.status, 'removed');
});

test('diffSfc: comments match by text — identical notes stay unchanged, a new one is added, a dropped one is removed', () => {
	const base: SfcModel = { ...linearModel(), comments: [{ line: 1, endLine: 1, text: 'keep me' }, { line: 2, endLine: 2, text: 'drop me' }] };
	const head: SfcModel = { ...linearModel(), comments: [{ line: 1, endLine: 1, text: 'keep me' }, { line: 2, endLine: 2, text: 'brand new' }] };
	const merged = diffSfc(base, head);
	const kept = merged.comments!.find((c) => c.text === 'keep me')!;
	assert.equal(kept.status, undefined);
	const added = merged.comments!.find((c) => c.text === 'brand new')!;
	assert.equal(added.status, 'added');
	const removed = merged.comments!.find((c) => c.text === 'drop me')!;
	assert.equal(removed.status, 'removed');
});

test('diffSfc: an identical model diffs with no added/removed/changed elements', () => {
	const m = linearModel();
	const merged = diffSfc(m, m);
	for (const s of merged.steps) assert.equal(s.status, undefined);
	for (const t of merged.trans) assert.equal(t.status, undefined);
});

// The tank-batch-sfc fixture: abort goes FORWARD to its own Aborted step,
// so Fill has two forward exits — an alternative divergence — and Drain
// carries three actions.
function tankBatchWithAborted(): SfcModel {
	const m = tankBatchModel();
	m.steps.push({ id: 'st:Aborted', name: 'Aborted', initial: false, line: 21, endLine: 22 });
	m.trans.find((t) => t.id === 'tr:t_abort')!.to = ['Aborted'];
	m.steps.find((s) => s.id === 'st:Drain')!.actions = [
		{ qualifier: 'N', target: 'RunLamp' },
		{ qualifier: 'N', target: 'DrainValve' },
		{ qualifier: 'P1', target: 'CountBatch' }
	] as SfcModel['steps'][number]['actions'];
	return m;
}

test('layoutSfc: alternative exits from one step get their own bars, priority on top', () => {
	const layout = layoutSfc(tankBatchWithAborted());
	const abort = layout.trans.find((r) => r.t.id === 'tr:t_abort')!;
	const full = layout.trans.find((r) => r.t.id === 'tr:t_full')!;
	assert.equal(abort.jump, undefined);
	assert.ok(abort.barY < full.barY, `t_abort (declared first) bar ${abort.barY} should sit above t_full's ${full.barY}`);
	assert.ok(full.barY - abort.barY >= 20, 'the two bars must not draw on top of each other');
	// A leftward-only bar labels its own run, not the shared stem on the right.
	assert.ok(abort.condX < abort.barX2, `t_abort's label at x=${abort.condX} sits on the shared stem`);
});

test('layoutSfc: a jump glyph clears the step\'s action table', () => {
	const layout = layoutSfc(tankBatchWithAborted());
	const drain = layout.steps.find((p) => p.id === 'st:Drain')!;
	const tEmpty = layout.trans.find((r) => r.t.id === 'tr:t_empty')!;
	// three rows + the "+ action" row, 16 px each
	assert.ok(tEmpty.jump!.y - 9 >= drain.y + 4 * 16, `jump at ${tEmpty.jump!.y} overlaps Drain's action rows`);
});

// ── clipboard ────────────────────────────────────────────────────────────────

test('clipSteps: steps with their associations, and only the transitions wholly inside', () => {
	const m = linearModel();
	m.steps[1].actions = [{ qualifier: 'L', target: 'Valve', time: 'T#2S', line: 3 }];
	const lay = layoutSfc(m);
	const clip = clipSteps(m, lay, ['st:Fill', 'st:Drain'])!;
	assert.deepEqual(clip.steps.map((s) => s.name), ['Fill', 'Drain']);
	assert.deepEqual(clip.steps[0].actions, [{ qualifier: 'L', target: 'Valve', time: 'T#2S' }]);
	// t2 (Fill→Drain) comes along; t1/t3 each have an end outside.
	assert.deepEqual(clip.trans, [{ from: ['Fill'], to: ['Drain'], cond: 'Full' }]);
	assert.equal(clipSteps(m, lay, ['st:Nope']), undefined);
});

test('pasteStepsOp: relative arrangement kept, placed clear of the chart', () => {
	const m = linearModel();
	const lay = layoutSfc(m);
	const clip = clipSteps(m, lay, ['st:Fill', 'st:Drain'])!;
	const op = pasteStepsOp(clip, lay) as { type: string; steps: { x: number; y: number }[] };
	assert.equal(op.type, 'pasteSteps');
	const [a, b] = op.steps;
	assert.equal(b.y - a.y, clip.steps[1].y - clip.steps[0].y);
	for (const s of op.steps) assert.ok(s.x >= lay.width, 'lands right of the existing chart');
});

test('deleteStepsOp: the steps plus the transitions between them, one op', () => {
	const op = deleteStepsOp(linearModel(), ['st:Fill', 'st:Drain']);
	assert.deepEqual(op, { type: 'deleteSelection', nodes: ['st:Fill', 'st:Drain', 'tr:t2'] });
});

test('nextStepInitial: a new step is initial only when the chart has no initial step', () => {
	const st = (name: string, initial: boolean) => ({ id: stepId(name), name, initial, line: 1, endLine: 1 });
	assert.equal(nextStepInitial({ steps: [] }), true);
	assert.equal(nextStepInitial({ steps: null as unknown as [] }), true);
	// Steps but no INITIAL_STEP (it was deleted): the new one takes the mark.
	assert.equal(nextStepInitial({ steps: [st('Run', false), st('Stop', false)] } as Pick<SfcModel, 'steps'>), true);
	assert.equal(nextStepInitial({ steps: [st('Idle', true), st('Run', false)] } as Pick<SfcModel, 'steps'>), false);
});

// ── finding 8/13: action tables and orphan chips keep their own space ──

// Fill fans out to Empty and Overflow, side by side one rank down.
function fanModel(): SfcModel {
	return {
		name: 'Fan',
		steps: [
			{ id: 'st:Fill', name: 'Fill', initial: true, line: 1, endLine: 2, actions: [{ qualifier: 'N', target: 'PumpRun', line: 2 }] },
			{ id: 'st:Empty', name: 'Empty', initial: false, line: 3, endLine: 4, actions: [{ qualifier: 'S', target: 'AlarmHorn', line: 4 }] },
			{ id: 'st:Overflow', name: 'Overflow', initial: false, line: 5, endLine: 6 }
		],
		trans: [
			{ id: 'tr:10', from: ['Fill'], to: ['Empty'], cond: 'a', kind: 'alt', line: 10, endLine: 11 },
			{ id: 'tr:12', from: ['Fill'], to: ['Overflow'], cond: 'b', kind: 'alt', line: 12, endLine: 13 }
		]
	};
}
const tableRight = (p: { x: number; w: number; assocW: number }) => p.x + p.w + ASSOC_GAP + p.assocW;

test('layoutSfc: a step\'s action table ends before the step in the next column', () => {
	const layout = layoutSfc(fanModel());
	const empty = layout.steps.find((p) => p.id === 'st:Empty')!;
	const over = layout.steps.find((p) => p.id === 'st:Overflow')!;
	assert.equal(empty.rank, over.rank);
	assert.ok(tableRight(empty) < over.x, `table ends ${tableRight(empty)}, next step at ${over.x}`);
});

test('layoutSfc: a long action target widens its table and the column pitch with it', () => {
	const m = fanModel();
	m.steps[1].actions = [{ qualifier: 'N', target: 'AVeryLongDischargeValveOpenCommand', time: 'T#5S', line: 4 }];
	const layout = layoutSfc(m);
	const empty = layout.steps.find((p) => p.id === 'st:Empty')!;
	const over = layout.steps.find((p) => p.id === 'st:Overflow')!;
	assert.ok(empty.assocW > 164);
	assert.ok(tableRight(empty) < over.x);
});

test('layoutSfc: an orphan chip sits right of its anchor\'s action table, clear of the next column', () => {
	const m = fanModel();
	m.trans.push({ id: 'tr:20', from: ['Empty'], to: ['Drain'], cond: 'c', kind: 'normal', line: 20, endLine: 21 });
	const layout = layoutSfc(m);
	const chip = layout.orphans[0];
	const empty = layout.steps.find((p) => p.id === 'st:Empty')!;
	const over = layout.steps.find((p) => p.id === 'st:Overflow')!;
	assert.equal(chip.anchor?.id, 'st:Empty');
	// not over the table rows or its "+ action" row
	assert.ok(chip.x >= tableRight(empty), `chip at ${chip.x}, table ends ${tableRight(empty)}`);
	// and not over the neighbouring step
	assert.ok(chip.x + chip.w < over.x, `chip ends ${chip.x + chip.w}, next step at ${over.x}`);
});

// ── "+ join": steps a transition's FROM can grow by ─────────────────────

test('joinCandidates lists every step not already a source, in chart order', () => {
	const st = (name: string, line: number) => ({ id: 'st:' + name, name, initial: name === 'Idle', line, endLine: line });
	const model: SfcModel = {
		name: 'P',
		steps: [st('Idle', 1), st('PostRun', 3), st('Alternate', 5)],
		trans: [
			{ id: 'tr:t_split', from: ['Idle'], to: ['PostRun', 'Alternate'], cond: 'Go', kind: 'simDiverge', line: 7, endLine: 8 },
			{ id: 'tr:t_back', from: ['postrun'], to: ['Idle'], cond: 'Done', kind: 'normal', line: 9, endLine: 10 }
		]
	};
	assert.deepEqual(joinCandidates(model, 'tr:t_back').map((s) => s.name), ['Idle', 'Alternate']);
	assert.deepEqual(joinCandidates(model, 'tr:nope'), []);
	assert.deepEqual(joinCandidates(model, undefined), []);
});

// ── SFC editor parity (#187, #181, #76) ──────────────────────────────────

// The Codesys-shaped washer's join: legs of different lengths.
// Idle -> Fill -> (Heat, Wash); Heat -> HeatDone; (Wash, HeatDone) -> Drain;
// Drain -> Idle; and an abort out of Fill, declared first.
function washerModel(): SfcModel {
	const st = (name: string, line: number, initial = false) => ({ id: 'st:' + name, name, initial, line, endLine: line });
	const tr = (id: string, from: string[], to: string[], line: number) => ({ id, from, to, cond: 'c', kind: 'normal' as const, line, endLine: line });
	return {
		name: 'Washer',
		steps: [st('Idle', 1, true), st('Fill', 2), st('Heat', 3), st('Wash', 4), st('HeatDone', 5), st('Drain', 6), st('Aborted', 7)],
		trans: [
			tr('tr:10', ['Idle'], ['Fill'], 10),
			tr('tr:abort', ['Fill'], ['Aborted'], 11),
			tr('tr:12', ['Fill'], ['Heat', 'Wash'], 12),
			tr('tr:13', ['Heat'], ['HeatDone'], 13),
			tr('tr:join', ['Wash', 'HeatDone'], ['Drain'], 14),
			tr('tr:15', ['Drain'], ['Idle'], 15),
			tr('tr:16', ['Aborted'], ['Idle'], 16)
		]
	};
}

test('#187 a convergence whose legs have different lengths sits below every leg and draws as a real convergence', () => {
	const m = washerModel();
	const { rankOf } = computeRanksAndColumns(m);
	assert.equal(rankOf.get('st:HeatDone'), 3);
	assert.equal(rankOf.get('st:Drain'), 4, 'Drain below HeatDone, not level with it');
	const L = layoutSfc(m);
	const join = L.trans.find((r) => r.t.id === 'tr:join')!;
	assert.equal(join.jump, undefined, 'the join is not a ↩ jump');
	assert.equal(join.legsIn.length, 2, 'both legs run into the bar');
	const drain = L.steps.find((p) => p.id === 'st:Drain')!;
	const heatDone = L.steps.find((p) => p.id === 'st:HeatDone')!;
	assert.ok(join.barY > heatDone.y + heatDone.h && join.barY < drain.y, 'the bar is between HeatDone and Drain');
	// The loop backs stay jumps.
	assert.ok(L.trans.find((r) => r.t.id === 'tr:15')!.jump);
	assert.ok(L.trans.find((r) => r.t.id === 'tr:16')!.jump);
});

test('#187 a convergence that loops back to an earlier step stays a jump (no rank push)', () => {
	const m = washerModel();
	m.trans.push({ id: 'tr:back', from: ['Wash', 'HeatDone'], to: ['Fill'], cond: 'c', kind: 'simConverge', line: 20, endLine: 20 });
	const { rankOf } = computeRanksAndColumns(m);
	assert.equal(rankOf.get('st:Fill'), 1);
	assert.ok(layoutSfc(m).trans.find((r) => r.t.id === 'tr:back')!.jump);
});

test('#181 priorities: the alternative branches out of Fill are numbered in declaration order; a lone transition has none', () => {
	const m = washerModel();
	assert.deepEqual(altGroup(m, 'tr:12').map((t) => t.id), ['tr:abort', 'tr:12']);
	const p = priorities(m);
	assert.equal(p.get('tr:abort'), 1);
	assert.equal(p.get('tr:12'), 2);
	assert.equal(p.get('tr:10'), undefined);
	assert.equal(layoutSfc(m).trans.find((r) => r.t.id === 'tr:abort')!.prio, 1);
	assert.deepEqual(moveTransitionOp(m, 'tr:12', -1), { type: 'moveTransition', transition: 'tr:12', delta: -1 });
	assert.equal(moveTransitionOp(m, 'tr:abort', -1), undefined, 'already first');
	assert.equal(moveTransitionOp(m, 'tr:10', 1), undefined, 'no rival');
});

test('#76 navigate: arrows follow the flow — step ↓ transition ↓ step, ← → between parallel steps and alternative branches', () => {
	const m = washerModel();
	const L = layoutSfc(m);
	const go = (sel: Parameters<typeof navigate>[2], dir: Parameters<typeof navigate>[3]) => navigate(m, L, sel, dir);
	assert.deepEqual(go(null, 'down'), { kind: 'step', id: 'st:Idle' }, 'nothing selected: the initial step');
	assert.deepEqual(go({ kind: 'step', id: 'st:Idle' }, 'down'), { kind: 'trans', id: 'tr:10' });
	assert.deepEqual(go({ kind: 'trans', id: 'tr:10' }, 'down'), { kind: 'step', id: 'st:Fill' });
	assert.deepEqual(go({ kind: 'step', id: 'st:Fill' }, 'down'), { kind: 'trans', id: 'tr:abort' }, 'highest priority first');
	assert.deepEqual(go({ kind: 'trans', id: 'tr:abort' }, 'right'), { kind: 'trans', id: 'tr:12' });
	assert.deepEqual(go({ kind: 'trans', id: 'tr:12' }, 'left'), { kind: 'trans', id: 'tr:abort' });
	assert.equal(go({ kind: 'trans', id: 'tr:abort' }, 'left'), undefined);
	const heat = go({ kind: 'trans', id: 'tr:12' }, 'down');
	assert.deepEqual(heat, { kind: 'step', id: 'st:Heat' }, 'the leftmost target');
	assert.deepEqual(go(heat!, 'right'), { kind: 'step', id: 'st:Wash' });
	assert.deepEqual(go({ kind: 'step', id: 'st:Wash' }, 'left'), { kind: 'step', id: 'st:Heat' });
	assert.deepEqual(go({ kind: 'step', id: 'st:Drain' }, 'up'), { kind: 'trans', id: 'tr:join' }, 'up prefers the forward way in over a loop back');
	assert.deepEqual(go({ kind: 'trans', id: 'tr:join' }, 'up'), { kind: 'step', id: L.steps.filter((p) => p.id === 'st:Wash' || p.id === 'st:HeatDone').sort((a, b) => a.x - b.x)[0].id });
	assert.deepEqual(go({ kind: 'step', id: 'st:Idle' }, 'up'), { kind: 'trans', id: 'tr:15' }, 'a loop back when that is the only way in');
});

test('layoutSfc: an alternative branch and a join sharing its source get separate bars (no overlap)', () => {
	const st = (name: string, line: number, initial = false) => ({ id: 'st:' + name, name, initial, line, endLine: line });
	const tr = (id: string, from: string[], to: string[], line: number) => ({ id, from, to, cond: 'c', kind: 'normal' as const, line, endLine: line });
	const m: SfcModel = {
		name: 'Station',
		steps: [st('Start', 1, true), st('Fill', 2), st('Mix', 3), st('Empty', 4), st('Overflow', 5)],
		trans: [tr('tr:a', ['Start'], ['Fill', 'Mix'], 10), tr('tr:join', ['Fill', 'Mix'], ['Empty'], 11), tr('tr:ov', ['Fill'], ['Overflow'], 12)]
	};
	const L = layoutSfc(m);
	const join = L.trans.find((r) => r.t.id === 'tr:join')!;
	const ov = L.trans.find((r) => r.t.id === 'tr:ov')!;
	assert.ok(!join.jump && !ov.jump);
	assert.ok(Math.abs(join.barY - ov.barY) >= 20, `bars at ${join.barY} and ${ov.barY} overlap`);
	assert.ok(join.barY < ov.barY, 'the higher priority (declared first) on top');
});

// #563: a loop-back's name (drawn above its glyph) must clear the step box
// above it, and a second loop back out of the same step stacks below the first.
test('layoutSfc: a jump-back glyph clears its step box and stacked jumps do not share a row', () => {
	const model = {
		name: 'Loop',
		vars: [],
		steps: [
			{ id: 'st:Idle', name: 'Idle', initial: true, line: 1, endLine: 2 },
			{ id: 'st:Run', name: 'Run', initial: false, line: 3, endLine: 4 }
		],
		trans: [
			{ id: 'tr:1', name: 't_go', from: ['Idle'], to: ['Run'], cond: 'Go', kind: 'normal', line: 5, endLine: 6 },
			{ id: 'tr:2', name: 't_back', from: ['Run'], to: ['Idle'], cond: 'Done', kind: 'normal', line: 7, endLine: 8 },
			{ id: 'tr:3', name: 't_abort', from: ['Run'], to: ['Idle'], cond: 'Abort', kind: 'normal', line: 9, endLine: 10 }
		],
		actions: []
	} as unknown as SfcModel;
	const lay = layoutSfc(model);
	const run = lay.steps.find((p) => p.id === 'st:Run')!;
	const jumps = lay.trans.filter((r) => r.jump).map((r) => r.jump!);
	assert.equal(jumps.length, 2);
	// The name is drawn at y-12 (10px text, middle baseline): its top edge is ~y-17.
	for (const j of jumps) assert.ok(j.y - 17 >= run.y + run.h, `jump at ${j.y} puts its name over the step box (bottom ${run.y + run.h})`);
	// 12px of name row + 18px of glyph: rows closer than 30px would collide.
	assert.ok(Math.abs(jumps[1].y - jumps[0].y) >= 30, 'stacked jumps must not share a row');
	assert.ok(lay.height >= Math.max(...jumps.map((j) => j.y)) + 9, 'the canvas must reach the lowest jump');
});

// #571: a chain Idle -> S1 -> S2 whose S1 also loops back to Idle `backs`
// times; S1 has `actions` action associations.
function loopModel(backs: number, actions: number, backName = (i: number) => `t_back${i}`): SfcModel {
	const trans = [
		{ id: 'tr:1', name: 't1', from: ['Idle'], to: ['S1'], cond: 'Go', kind: 'normal', line: 1, endLine: 1 },
		{ id: 'tr:2', name: 't2', from: ['S1'], to: ['S2'], cond: 'Go', kind: 'normal', line: 2, endLine: 2 }
	];
	for (let i = 0; i < backs; i++) trans.push({ id: `tr:b${i}`, name: backName(i), from: ['S1'], to: ['Idle'], cond: 'Abort', kind: 'normal', line: 3 + i, endLine: 3 + i });
	return {
		name: 'Loop',
		vars: [],
		steps: [
			{ id: 'st:Idle', name: 'Idle', initial: true, line: 1, endLine: 1 },
			{ id: 'st:S1', name: 'S1', initial: false, line: 2, endLine: 2, actions: Array.from({ length: actions }, (_, i) => ({ qualifier: 'N', target: `A${i}` })) },
			{ id: 'st:S2', name: 'S2', initial: false, line: 3, endLine: 3 }
		],
		trans,
		actions: []
	} as unknown as SfcModel;
}

// The top edge of a forward transition's drawing: its name at condY - 9 (10 px).
const fwdTop = (r: TransRoute) => Math.min(r.barY, r.condY - 18);

test('layoutSfc: a loop-back under an action table hangs just below the table, above the forward labels (#571)', () => {
	const lay = layoutSfc(loopModel(1, 3));
	const s1 = lay.steps.find((p) => p.id === 'st:S1')!;
	const jump = lay.trans.find((r) => r.jump)!.jump!;
	const t2 = lay.trans.find((r) => r.t.id === 'tr:2')!;
	// 3 rows + "+ action" = 70 px of table; 14 px under it, not 30.
	assert.equal(jump.y, s1.y + 3 * 16 + 6 + 16 + 14);
	assert.ok(jump.y + 10 <= fwdTop(t2), `jump at ${jump.y} runs into t2's labels (top ${fwdTop(t2)})`);
});

test('layoutSfc: many loop-backs out of one step grow the gap to the next rank (#571)', () => {
	for (const backs of [1, 2, 3, 4, 5]) {
		for (const actions of [0, 3]) {
			const lay = layoutSfc(loopModel(backs, actions));
			const s2 = lay.steps.find((p) => p.id === 'st:S2')!;
			const t2 = lay.trans.find((r) => r.t.id === 'tr:2')!;
			const jumps = lay.trans.filter((r) => r.jump).map((r) => r.jump!);
			assert.equal(jumps.length, backs);
			const lowest = Math.max(...jumps.map((j) => j.y));
			assert.ok(lowest + 10 <= fwdTop(t2), `${backs} jumps / ${actions} actions: the lowest (${lowest}) runs into t2's labels (top ${fwdTop(t2)})`);
			assert.ok(lowest + 10 <= s2.y, `${backs} jumps / ${actions} actions: the lowest (${lowest}) lands on S2 (top ${s2.y})`);
		}
	}
	// Room is added only where it is needed: one bare loop-back keeps the pitch.
	const one = layoutSfc(loopModel(1, 0));
	const plain = layoutSfc(loopModel(0, 0));
	assert.equal(one.steps.find((p) => p.id === 'st:S2')!.y, plain.steps.find((p) => p.id === 'st:S2')!.y);
});

test('layoutSfc: the canvas is wide enough for a long loop-back name', () => {
	const name = 't_an_extremely_long_transition_name_that_goes_on_and_on_and_on';
	const lay = layoutSfc(loopModel(1, 0, () => name));
	const jump = lay.trans.find((r) => r.jump)!.jump!;
	assert.ok(lay.width >= jump.x + 16 + name.length * 6.2, `canvas ${lay.width} clips the name (ends ~${jump.x + 16 + name.length * 6.2})`);
});

test('layoutSfc: a bar labelled over its own left run stops its labels short of the source stem', () => {
	const lay = layoutSfc(tankBatchWithAborted());
	const abort = lay.trans.find((r) => r.t.id === 'tr:t_abort')!;
	assert.ok(abort.condMax !== undefined && abort.nameMax !== undefined);
	assert.ok(abort.condX + abort.condMax! * 6.7 <= abort.barX2 - 8, 'the condition may reach the source stem');
	assert.equal(fitLabel('abcdef', 4), 'abc…');
	assert.equal(fitLabel('abc', 4), 'abc');
	assert.equal(fitLabel('abc', undefined), 'abc');
});
