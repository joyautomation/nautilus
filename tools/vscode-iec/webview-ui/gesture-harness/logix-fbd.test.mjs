// A Logix FBD routine (the Logix view's FBD panel): drawn read-only, live
// values still on it, and names resolved in the routine's scope — a program
// tag the routine calls `Count` is served as `MainProgram_Count`, and it
// shadows a controller tag of the same name, as on the controller.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { recordClips, withPage, deliver, posted, reset, sleep, node, center, clickAt, key, ctrlKey } from './diagram-helpers.mjs';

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

// The review's must-fix (#1636): a Logix chip `Count` is the program tag
// MainProgram_Count, so no live action (Toggle Bit, Set Value, Force: the
// selection, T, the right-click context) may name the controller tag
// `Count`; forces and enums of that namesake must not decorate it; and no
// key cuts, pastes or moves anything.
test('Logix FBD: no live action, force badge or edit key reaches a namesake controller tag', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'model', model: MODEL, title: 'MainProgram/FlowLogic', readOnly: true });
		await deliver(b, { ...live({ count: 99, mainprogram_count: 4, flowraw: 5.5, flowscale: { Raw: 5.5, Value: 7.25 } }), forced: { count: 99 } });
		await sleep(150);
		assert.equal(await b.eval(`document.querySelector('.nx-pill.forced') ? 'forced' : null`), null, 'the namesake\'s force decorated a scoped chip');
		assert.equal(await b.eval(`document.querySelector('${node('s1.2')} [data-vscode-context]')?.getAttribute('data-vscode-context') ?? null`), null, 'a right-click context names no tag');
		await reset(b);
		await clickAt(b, await center(b, node('s1.2')));
		await sleep(100);
		await key(b, 't', 'KeyT', 84);
		await ctrlKey(b, 'x');
		await ctrlKey(b, 'v');
		await sleep(200);
		const msgs = await posted(b);
		assert.deepEqual(msgs.filter((m) => m.type === 'diagramSelection').map((m) => m.tag).filter((t) => t !== null && t !== undefined), [], 'the selection names no tag');
		assert.deepEqual(msgs.filter((m) => m.type === 'toggleBit'), [], 'T toggles nothing');
		assert.deepEqual(msgs.filter((m) => m.type === 'edit'), [], 'Ctrl+X / Ctrl+V edit nothing');
	});
});

test('Logix FBD: the same webview turns editable again on an editable model', async () => {
	await withPage(async (b) => {
		await deliver(b, { type: 'model', model: MODEL, title: 'MainProgram/FlowLogic', readOnly: true });
		assert.ok(!(await buttons(b)).includes('+ add'));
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

// External Access None (logix-view-access): a chip the model lists in noAccess
// reads "no access" in place of its blank, replaces only a blank (a served
// value wins), only while the stream is current; an older server (no field)
// leaves the blank.
test('Logix FBD: External Access None label replaces a blank, not a value; live only; old server blank', async () => {
	await withPage(async (b) => {
		const m = { ...MODEL, noAccess: ['flowraw', 'Count'] };
		await deliver(b, { type: 'model', model: m, title: 'MainProgram/FlowLogic', readOnly: true });
		await deliver(b, live({ mainprogram_count: 4 }));
		await sleep(200);
		let ps = await pills(b);
		assert.ok(ps.includes('no access'), `label for FlowRaw (no value) in ${JSON.stringify(ps)}`);
		assert.ok(ps.includes('4'), `Count's served value wins in ${JSON.stringify(ps)}`);
		assert.equal(ps.filter((p) => p === 'no access').length, 1, JSON.stringify(ps));
		assert.match(await b.eval(`document.querySelector('.nx-pill.noacc').title`), /External Access: None/);
		// Not current: what is shown today, no label.
		await deliver(b, { type: 'liveValues', enabled: true, fresh: false, values: {}, forced: {}, types: {} });
		await sleep(100);
		assert.ok(!(await pills(b)).includes('no access'));
		// An older server: no field, blank.
		await deliver(b, { type: 'model', model: MODEL, title: 'MainProgram/FlowLogic', readOnly: true });
		await deliver(b, live({ mainprogram_count: 4 }));
		await sleep(200);
		assert.ok(!(await pills(b)).includes('no access'));
	});
});
