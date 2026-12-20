// A Logix timer or counter block (TON, CTU …) shows its live ACC / PRE on a
// line of its own, reserved live or not, and the power after it is the rung
// condition, not .DN (logix-ladder-timer-live).
//
// Run: `npm run test:gestures` (from webview-ui, after `vite build`).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { writeFileSync } from 'node:fs';
import { recordClips, withPage, deliver } from './diagram-helpers.mjs';

recordClips('ladder-timer-live');

const live = (values) => ({ type: 'liveValues', enabled: true, fresh: true, values, forced: {} });
const model = {
	name: 'R',
	vars: [],
	rungs: [
		{
			name: '0',
			line: 3,
			endLine: 3,
			scope: 'Program:Main',
			elements: [
				{ kind: 'contact', ref: 'Run' },
				{ kind: 'fb', inst: 'DwellTmr', type: 'TON', args: '?, ?', pass: true },
				{ kind: 'fb', inst: 'Parts', type: 'CTU', args: '?, ?', pass: true }
			],
			coils: [{ kind: 'coil', ref: 'Out' }]
		}
	]
};
const lines = (b) => b.eval(`[...document.querySelectorAll('text.fblive')].map((el) => el.textContent.trim())`);
const heights = (b) => b.eval(`[...document.querySelectorAll('rect.fbbox')].map((r) => r.getBoundingClientRect().height)`);

test('a timer and a counter show ACC / PRE; the box does not change size when values arrive', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'ldModel', model, title: 'r.ld' });
		const before = await heights(b);
		assert.deepEqual(await lines(b), ['', '']);
		await deliver(b, live({ run: true, main_dwelltmr: { ACC: 1200, PRE: 5000, DN: false }, main_parts: { ACC: 10, PRE: 10, DN: true } }));
		assert.deepEqual(await lines(b), ['1200 / 5000 ms', '10 / 10 · DN']);
		assert.deepEqual(await heights(b), before);
		// A tag the server does not serve: blank, never "undefined".
		await deliver(b, live({ run: true }));
		assert.deepEqual(await lines(b), ['', '']);
		assert.ok(!(await b.eval('document.body.textContent')).includes('undefined'));
		if (process.env.SHOT_DIR) {
			await deliver(b, live({ run: true, main_dwelltmr: { ACC: 1200, PRE: 5000, DN: false }, main_parts: { ACC: 10, PRE: 10, DN: true } }));
			const r = await b.send('Page.captureScreenshot', { format: 'png', clip: { x: 0, y: 0, width: 900, height: 260, scale: 1.5 } });
			writeFileSync(process.env.SHOT_DIR + '/ladder-timer-live.png', Buffer.from(r.data, 'base64'));
		}
	});
});
