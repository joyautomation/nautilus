// A Logix ladder box (CPT, MOVE, GE …) shows each operand's live value under
// it (logix-view-gaps): plain rung, a member and an array element, an operand
// inside an expression, a literal (none), and a rung seen through an AOI
// instance, where the operand is the instance's member, not the controller
// tag of the same name. A value the stream lacks leaves the operand out.
//
// Run: `npm run test:gestures` (from webview-ui, after `vite build`).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { recordClips, withPage, deliver } from './diagram-helpers.mjs';

recordClips('ladder-box-values');

const live = (values) => ({ type: 'liveValues', enabled: true, fresh: true, values, forced: {} });
const model = (scope, elements) => ({
	name: 'R',
	vars: [],
	rungs: [{ name: '0', line: 3, endLine: 3, scope, elements, coils: [] }]
});
const boxVals = (b) => b.eval(`[...document.querySelectorAll('text.fnvals')].map((el) => el.querySelector('title').textContent.trim())`);

test('a plain rung: each operand of a box shows its value; a literal shows none', async () => {
	await withPage(async (b) => {
		const els = [
			{ kind: 'fn', fn: 'MOVE', args: '7, Scratch' },
			{ kind: 'fn', fn: 'CPT', args: 'RunHours, (RunHours + 1) / 2' },
			{ kind: 'fn', fn: 'GE', args: 'P101.EU, Tbl[2]' }
		];
		await deliver(b, { type: 'ldModel', model: model('Program:MainProgram', els), title: 'r.ld' });
		await deliver(
			b,
			live({ mainprogram_scratch: 7, mainprogram_runhours: 41, mainprogram_p101: { eu: 100 }, mainprogram_tbl: [1, 2, 3] })
		);
		assert.deepEqual(await boxVals(b), ['Scratch = 7', 'RunHours = 41', 'P101.EU = 100 · Tbl[2] = 3']);
		// An older server (no values): blank.
		await deliver(b, live({}));
		assert.deepEqual(await boxVals(b), []);
	});
});

test('through an AOI instance: the instance member, not the controller tag of the same name', async () => {
	await withPage(async (b) => {
		const els = [{ kind: 'fn', fn: 'MOVE', args: 'In, Out' }];
		await deliver(b, { type: 'ldModel', model: model('AOI:Scaler@FlowScale', els), title: 'r.ld' });
		await deliver(b, live({ flowscale: { in: 5, out: 9 }, in: 111, out: 222 }));
		assert.deepEqual(await boxVals(b), ['In = 5 · Out = 9']);
	});
});

test('a box with many operands: the line ends in … and stays within its box', async () => {
	await withPage(async (b) => {
		const els = [
			{ kind: 'fn', fn: 'CPT', args: 'Dest, (Alpha + Bravo * Charlie - Delta) / Echo' },
			{ kind: 'fn', fn: 'MOVE', args: 'Src, Out' }
		];
		await deliver(b, { type: 'ldModel', model: model('Program:MainProgram', els), title: 'r.ld' });
		const v = {};
		for (const k of ['dest', 'alpha', 'bravo', 'charlie', 'delta', 'echo', 'src', 'out']) v['mainprogram_' + k] = 123456;
		await deliver(b, live(v));
		const r = await b.eval(`[...document.querySelectorAll('text.fnvals')].map((el) => {
			const box = el.parentElement.querySelector('rect.box').getBoundingClientRect();
			const t = el.getBoundingClientRect();
			return { txt: [...el.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join(''), inside: t.left >= box.left - 1 && t.right <= box.right + 1 };
		})`);
		assert.ok(r[0].txt.endsWith('…') && r[0].inside, JSON.stringify(r));
		assert.ok(r[1].inside, JSON.stringify(r));
	});
});

// External Access None (logix-view-access): an operand the graph lists in the
// rung's noAccess reads "no access" in place of its blank — in a pill and in a
// box — with the full words in the tooltip. It replaces ONLY a blank (a served
// value wins), only while live, and an older server (no field) stays blank.
const pills = (b) => b.eval(`[...document.querySelectorAll('text.liveval:not(.fnvals)')].map((el) => el.textContent.trim())`);
const pillTitles = (b) => b.eval(`[...document.querySelectorAll('g.node')].map((g) => g.querySelector('title')?.textContent ?? '')`);
const accModel = (noAccess, extra = {}) => {
	const m = model('Program:MainProgram', [
		{ kind: 'contact', ref: 'Hidden' },
		{ kind: 'contact', ref: 'Served' },
		{ kind: 'fn', fn: 'MOVE', args: 'P1.Secret, Out' }
	]);
	m.rungs[0].coils = [{ kind: 'coil', ref: 'Other' }];
	if (noAccess) m.rungs[0].noAccess = noAccess;
	return { type: 'ldModel', model: m, title: 'r.ld', ...extra };
};

test('External Access None: the label replaces a blank, not a value; live only; old server blank', async () => {
	await withPage(async (b) => {
		await deliver(b, accModel(['hidden', 'SERVED', 'P1.Secret']));
		await deliver(b, live({ mainprogram_served: true, mainprogram_out: 4 }));
		// Hidden: blank -> label (names fold case). Served has a value: the value. Other: not listed, blank.
		assert.deepEqual(await pills(b), ['no access', 'TRUE']);
		assert.deepEqual(await boxVals(b), ['P1.Secret = External Access: None · Out = 4']);
		// The short words fit under their contact without moving the layout.
		const fit = await b.eval(`[...document.querySelectorAll('g.node text.liveval:not(.fnvals)')].filter((el) => el.textContent.trim() === 'no access').map((el) => { const g = el.closest('g.node').getBoundingClientRect(); const t = el.getBoundingClientRect(); return [Math.round(t.width), Math.round(g.width)]; })`);
		assert.ok(fit.length === 1 && fit[0][0] <= 60, JSON.stringify(fit));
		const t = (await pillTitles(b)).join('|');
		assert.match(t, /Hidden.*External Access: None/);
		assert.doesNotMatch(t, /Served.*External Access: None/);
		// The box line shows the short words (cut at the box's end like any line).
		const line = await b.eval(`[...document.querySelectorAll('text.fnvals')].map((el) => [...el.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join(''))`);
		assert.ok(line[0].startsWith('P1.Secret = no access'), line[0]);
		// Offline (not fresh): what is shown today, no label.
		await deliver(b, { type: 'liveValues', enabled: true, fresh: false, values: {}, forced: {} });
		assert.deepEqual(await pills(b), []);
		assert.deepEqual(await boxVals(b), []);
		assert.doesNotMatch((await pillTitles(b)).join('|'), /External Access/);
	});
});

test('External Access None: an older server (no noAccess field) leaves the blank', async () => {
	await withPage(async (b) => {
		await deliver(b, accModel(undefined));
		await deliver(b, live({ mainprogram_served: true }));
		assert.deepEqual(await pills(b), ['TRUE']);
		assert.deepEqual(await boxVals(b), []);
	});
});
