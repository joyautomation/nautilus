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

const posted = (ed, type) =>
	ed.b.eval(`JSON.stringify(window.__posted().filter((m) => m && m.type === '${type}'))`).then(JSON.parse);
const click = async (ed, selector) => {
	const [x, y] = JSON.parse(
		await ed.b.eval(`(() => { const el = document.querySelector('${selector}'); el.scrollIntoView({ block: 'center' });
			const r = el.getBoundingClientRect(); return JSON.stringify([r.x + r.width / 2, r.y + r.height / 2]); })()`)
	);
	await ed.b.click(x, y);
	await sleepMs(80);
};
const select = async (ed, id) => {
	const r = await ed.locate('equipment', id);
	await ed.b.click(r.cx, r.cy);
	await sleepMs(80);
};

test('one click in the Style section writes one value and keeps the file', async () => {
	await withEditor(doc(), async (ed) => {
		const file = '# the house style\nequipment:\n  P101: { body: s3 } # blue pump\n';
		await send(ed, styled(file));
		await select(ed, 'p1');
		await click(ed, '[data-option="spin"] input');
		const edits = await posted(ed, 'styleEdit');
		assert.equal(edits.length, 1);
		assert.equal(edits[0].base, file);
		assert.equal(edits[0].text, '# the house style\nequipment:\n  P101: { body: s3, spin: false } # blue pump\n');

		// reset takes it out again, from the text the first edit made
		await click(ed, '[data-option="spin"] .reset');
		const [, back] = await posted(ed, 'styleEdit');
		assert.equal(back.base, edits[0].text);
		assert.equal(back.text, file);
		assert.deepEqual(exceptions(ed), []);
	});
});

test('every kind of option has its control, and an unknown one a named row', async () => {
	await withEditor(doc(), async (ed) => {
		const list = [
			{ id: 'a', ui: 'slider', min: 0, max: 5, default: 1 },
			{ id: 'b', ui: 'colour', default: '#112233' },
			{ id: 'c', ui: 'switch', default: true },
			{ id: 'd', ui: 'choice', of: ['x', 'y'], default: 'x' },
			{ id: 'e', ui: 'dial', name: 'Dial' }
		];
		const message = styled('');
		message.facts.components = { Pump: list };
		await send(ed, message);
		await select(ed, 'p1');
		const got = await ed.b.eval(`JSON.stringify([...document.querySelectorAll('[data-option]')].map((row) =>
			[row.dataset.option, row.querySelector('input, select')?.type ?? row.querySelector('.note')?.textContent.trim()]))`);
		assert.deepEqual(JSON.parse(got), [
			['a', 'range'], ['b', 'select-one'], ['c', 'checkbox'], ['d', 'select-one'],
			['e', 'This version has no “dial” control: set it in style.yaml.']
		]);
		assert.deepEqual(exceptions(ed), []);
	});
});

test('equipment with no plant link can only be linked', async () => {
	await withEditor(doc(), async (ed) => {
		await send(ed, styled(''));
		await select(ed, 'p2');
		assert.equal(await ed.b.eval(`[...document.querySelectorAll('.style .row input, .style .row select')].every((el) => el.disabled)`), true);
		await ed.b.eval(`(() => { const el = document.querySelector('[data-kind="equipment-plant"]'); el.value = 'p101'; el.dispatchEvent(new Event('change', { bubbles: true })); })()`);
		await sleepMs(80);
		const [op] = await posted(ed, 'mimicOp');
		assert.deepEqual(op.op, { type: 'updateEquipment', id: 'p2', patch: { plant: 'p101' } });
		assert.deepEqual(exceptions(ed), []);
	});
});

test('an inherited colour shows in its row and seeds a custom pair', async () => {
	await withEditor(doc(), async (ed) => {
		const message = styled('types: { Pump: { b: s3 } }\n');
		message.facts.components = { Pump: [{ id: 'b', ui: 'colour', default: '#112233' }] };
		await send(ed, message);
		await select(ed, 'p1');
		assert.equal(await ed.b.eval(`document.querySelector('[data-option="b"] select').value`), 's3');
		assert.deepEqual(exceptions(ed), []);
	});
});

test('Ask for another option posts the symbol, and says the kit one gets copied', async () => {
	await withEditor(doc(), async (ed) => {
		await send(ed, styled(''));
		await select(ed, 'p1');
		assert.match(await ed.b.eval(`document.querySelector('.style').textContent`), /copies Pump into your project/);
		await click(ed, '.style button.ask');
		assert.deepEqual(await posted(ed, 'askStyleOption'), [{ type: 'askStyleOption', component: 'Pump', kit: true }]);
		assert.deepEqual(exceptions(ed), []);
	});
});
