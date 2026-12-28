// The FBD viewer's opening frame: chosen from the blocks' real sizes, so a
// diagram that fits is wholly in view, the last network's bottom included
// (#2191).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { recordClips, withPage, deliver } from './diagram-helpers.mjs';

recordClips('fbd-frame');

const gate = (net, i) => [
	{ id: `a${net}.${i}`, kind: 'input', label: `A${net}${i}`, layer: 0, net },
	{ id: `b${net}.${i}`, kind: 'block', label: 'AND', inputs: ['IN1', 'IN2'], outputs: ['OUT'], layer: 1, net },
	{ id: `y${net}.${i}`, kind: 'coil', label: `Y${net}${i}`, layer: 2, net }
];
const wires = (net, i) => [
	{ from: `a${net}.${i}`, to: `b${net}.${i}`, toPin: 'IN1' },
	{ from: `b${net}.${i}`, fromPin: 'OUT', to: `y${net}.${i}` }
];
const MODEL = {
	name: 'Main',
	networks: [{ number: 1, title: 'one' }, { number: 2, title: 'two' }],
	nodes: [...gate(1, 0), ...gate(2, 0), ...gate(2, 1)],
	edges: [...wires(1, 0), ...wires(2, 0), ...wires(2, 1)],
	vars: []
};

const outside = `(() => {
	const p = document.querySelector('.svelte-flow').getBoundingClientRect();
	return [...document.querySelectorAll('.svelte-flow__node')]
		.map((n) => ({ id: n.dataset.id, r: n.getBoundingClientRect() }))
		.filter(({ r }) => r.left < p.left || r.top < p.top || r.right > p.right || r.bottom > p.bottom)
		.map((n) => n.id);
})()`;

test('FBD: a two-network diagram opens with every block and both bands in view', async () => {
	await withPage(async (b) => {
		await b.send('Emulation.setDeviceMetricsOverride', { width: 1280, height: 720, deviceScaleFactor: 1, mobile: false });
		await deliver(b, { type: 'model', model: MODEL, title: 'main.st' });
		assert.equal(await b.eval(`document.querySelectorAll('.svelte-flow__node').length`), 11);
		assert.deepEqual(await b.eval(outside), [], 'framed before the sizes were known');
	});
});
