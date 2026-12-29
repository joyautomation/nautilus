// The project's style on the canvas: the host's facts plus the style file's
// text draw each symbol's options, and the whole-project values colour the
// canvas only. Run against the production bundle; see README "Adding a suite".
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { recordClips, withEditor, sleepMs, exceptions } from './mimic-helpers.mjs';

recordClips('mimic-style');

const doc = () => ({
	name: 'harness',
	canvas: { width: 900, height: 500 },
	equipment: [
		{ id: 'p1', component: 'Pump', x: 120, y: 180, plant: 'P101' },
		{ id: 'p2', component: 'Pump', x: 500, y: 180 }
	],
	pipes: [],
	labels: []
});

const styled = (text) => ({
	type: 'mimicStyle',
	facts: { style: 'style.yaml', plant: { p101: 'Pump' }, components: {}, fonts: {} },
	text
});

const send = async (ed, message) => {
	await ed.b.eval(`window.dispatchEvent(new MessageEvent('message', { data: ${JSON.stringify(message)} }))`);
	await sleepMs(80);
};

/** What is drawn: each pump's markup, the canvas's accent and the page's. */
const drawn = (ed) =>
	ed.b
		.eval(`(() => {
			const html = (id) => document.querySelector('[data-kind="equipment"][data-id="' + id + '"]').innerHTML;
			const accent = (el) => getComputedStyle(el).getPropertyValue('--accent').trim();
			return JSON.stringify({ p1: html('p1'), p2: html('p2'),
				canvas: accent(document.querySelector('[data-naut-style]')), page: accent(document.body) });
		})()`)
		.then(JSON.parse);

test('style values draw on the pump they are for, and colour the canvas only', async () => {
	await withEditor(doc(), async (ed) => {
		const before = await drawn(ed);
		await send(ed, styled('global: { accent: { dark: "#123456", light: "#123456" } }\nequipment: { P101: { body: s3 } }\n'));
		const after = await drawn(ed);
		assert.match(after.p1, /--s3/);
		assert.doesNotMatch(after.p2, /--s3/);
		assert.equal(after.canvas, '#123456');
		assert.equal(after.page, before.page, 'the editor chrome changed');

		// a file half typed keeps what was drawn
		await send(ed, styled('equipment: {'));
		assert.match((await drawn(ed)).p1, /--s3/);

		// and an emptied one takes it all back
		await send(ed, styled(''));
		const cleared = await drawn(ed);
		assert.doesNotMatch(cleared.p1, /--s3/);
		assert.equal(cleared.canvas, before.canvas);
		assert.deepEqual(exceptions(ed), []);
	});
});
