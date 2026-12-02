// A Logix FBD routine (the Logix view's FBD panel): drawn read-only, live
// values still on it, and names resolved in the routine's scope — a program
// tag the routine calls `Count` is served as `MainProgram_Count`, and it
// shadows a controller tag of the same name, as on the controller.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { recordClips, withPage, deliver, posted, reset, sleep } from './diagram-helpers.mjs';

recordClips('logix-fbd');

const MODEL = {
	name: 'FlowLogic',
	scope: 'Program:MainProgram',
	networks: [{ number: 1, title: 'Sheet 1' }],
	nodes: [
		{ id: 's1.0', kind: 'input', label: 'FlowRaw', layer: 0, net: 1 },
		{ id: 's1.1', kind: 'fb', label: 'FlowScale', type: 'Scaler', inputs: ['Raw'], outputs: ['Value'], layer: 1, net: 1 },
		{ id: 's1.2', kind: 'coil', label: 'Count', layer: 2, net: 1 }
	],
	edges: [
		{ from: 's1.0', to: 's1.1', toPin: 'Raw' },
		{ from: 's1.1', fromPin: 'Value', to: 's1.2' }
	]
};
const live = (values) => ({ type: 'liveValues', enabled: true, fresh: true, values, forced: {}, types: {} });
const pills = (b) => b.eval(`[...document.querySelectorAll('.nx-pill')].map((el) => el.textContent.trim())`);
const emptyPoint = (b) =>
	b.eval(`(() => {
		const pane = document.querySelector('.svelte-flow__pane').getBoundingClientRect();
		const free = (x, y) => document.elementFromPoint(x, y)?.classList.contains('svelte-flow__pane');
		for (let y = pane.bottom - 60; y > pane.top + 20; y -= 15)
			for (let x = pane.right - 60; x > pane.left + 20; x -= 15)
				if (free(x, y) && free(x - 10, y - 10)) return { x, y };
		return null;
	})()`);
const buttons = (b) => b.eval(`[...document.querySelectorAll('.bar button')].map((x) => x.textContent.trim())`);

test('Logix FBD: read-only, live values in the routine scope, the program tag shadowing the controller one', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'model', model: MODEL, title: 'MainProgram/FlowLogic', readOnly: true });
		await deliver(b, live({ flowraw: 5.5, flowscale: { Raw: 5.5, Value: 7.25 }, count: 99, mainprogram_count: 4 }));
		await sleep(200);
		const ps = await pills(b);
		for (const want of ['5.500', '7.250', '4']) assert.ok(ps.includes(want), `pill ${want} among ${JSON.stringify(ps)}`);
		assert.ok(!ps.includes('99'), `the controller's Count showed instead of the program's: ${JSON.stringify(ps)}`);
		const bs = await buttons(b);
		assert.ok(!bs.includes('+ add'), `read-only shows no insert button: ${JSON.stringify(bs)}`);
	});
});

test('Logix FBD: a gesture posts no edit on a read-only routine', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'model', model: MODEL, title: 'MainProgram/FlowLogic', readOnly: true });
		await reset(b);
		const dbl = await emptyPoint(b);
		assert.ok(dbl, 'an empty spot of canvas');
		await b.dblclick(dbl.x, dbl.y);
		await sleep(200);
		const palette = await b.eval(`!!document.querySelector('button.item')`);
		assert.equal(palette, false, 'a double-click on the canvas opens no palette');
		const edits = (await posted(b)).filter((m) => m.type === 'edit');
		assert.deepEqual(edits, [], 'no edit posted');
	});
});

test('Logix FBD: the same model without readOnly is the ordinary editable view', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'model', model: { ...MODEL, scope: undefined }, title: 'n.fbd' });
		assert.ok((await buttons(b)).includes('+ add'), 'an editable FBD has its insert button');
		// The double-click the read-only test makes does open the palette
		// here, so that test's "no palette" means something.
		const dbl = await emptyPoint(b);
		assert.ok(dbl, 'an empty spot of canvas');
		await b.dblclick(dbl.x, dbl.y);
		await sleep(200);
		assert.equal(await b.eval(`!!document.querySelector('button.item')`), true, 'the double-click opens the palette when editable');
	});
});
