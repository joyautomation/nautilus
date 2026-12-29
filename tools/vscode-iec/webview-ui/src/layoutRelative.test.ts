/// <reference types="node" />
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { emptyNetworks, layout, pinOffset, storedLayout, type FbdModel } from './layout.ts';
import { backwardRoute } from './wireRoute.ts';
import { mergeDiff } from './diff.ts';

// A relative layout (`(* @layout relative`): each network keeps its own
// coordinates, as the sheets of an FBD routine imported from Logix do.
const model = (relative: boolean): FbdModel => ({
	name: 'P',
	layoutRelative: relative,
	networks: [{ number: 1 }, { number: 2 }],
	nodes: [
		{ id: 'v:X', kind: 'input', label: 'X', layer: 0, net: 1, x: 10, y: 10 },
		{ id: 'c:A', kind: 'coil', label: 'A', layer: 1, net: 1, x: 700, y: 180 },
		{ id: 'v:Y', kind: 'input', label: 'Y', layer: 0, net: 2 },
		{ id: 'c:B', kind: 'coil', label: 'B', layer: 1, net: 2, x: 300, y: 5 },
	],
	edges: [
		{ from: 'v:X', to: 'c:A' },
		{ from: 'v:Y', to: 'c:B' },
	],
});

test('a relative layout places pinned nodes inside their network, frames around them', () => {
	const { placed, frames } = layout(model(true));
	const at = new Map(placed.map((n) => [n.id, n]));
	const [f1, f2] = frames;
	assert.equal(at.get('c:A')!.x, 700);
	assert.equal(at.get('c:A')!.y, f1.top + 180);
	assert.equal(at.get('c:B')!.y, f2.top + 5);
	// Network 1's frame holds its pinned drawing; network 2 starts below.
	assert.ok(f1.y + f1.h >= at.get('c:A')!.y + at.get('c:A')!.h, 'frame 1 too short for its pinned node');
	assert.ok(f2.y >= f1.y + f1.h, 'network 2 overlaps network 1');
	// Network 2's unpinned chip is auto-placed below its pinned content.
	assert.ok(at.get('v:Y')!.y >= at.get('c:B')!.y + at.get('c:B')!.h, 'the auto-placed chip overlaps the pinned drawing');
	// The frames are as wide as the pinned drawing.
	assert.ok(f1.x + f1.w >= at.get('c:A')!.x + at.get('c:A')!.w);
});

test('a drag stores positions relative to the network, a ghost chip to network 1 where it is drawn', () => {
	const m = model(true);
	const { placed, frames } = layout(m);
	const back = storedLayout(m, frames, placed.filter((n) => n.x !== undefined).map((n) => ({ node: n.id, x: n.x, y: n.y })));
	const by = new Map(back.map((e) => [e.node, e]));
	assert.deepEqual([by.get('c:A')!.x, by.get('c:A')!.y], [700, 180]);
	assert.deepEqual([by.get('c:B')!.x, by.get('c:B')!.y], [300, 5]);
	// A ghost chip has no network: layout() draws it in network 1, so a
	// drop stores it against network 1 and it renders where it was put.
	const ghost = storedLayout(m, frames, [{ node: 'g:in.Z', x: 40, y: frames[1].top + 30 }]);
	assert.deepEqual(ghost[0], { node: 'g:in.Z', x: 40, y: frames[1].top + 30 - frames[0].top });
	const withGhost: FbdModel = { ...m, nodes: [...m.nodes, { id: 'g:in.Z', kind: 'input', label: 'Z', layer: 0, ghost: true, x: ghost[0].x, y: ghost[0].y }] };
	const drawn = layout(withGhost).placed.find((n) => n.id === 'g:in.Z')!;
	assert.equal(drawn.y, frames[1].top + 30);
});

test('a plain layout is the whole diagram\'s: positions pass through', () => {
	const m = model(false);
	const { placed, frames } = layout(m);
	assert.equal(placed.find((n) => n.id === 'c:A')!.y, 180);
	const e = [{ node: 'c:A', x: 1, y: 2 }];
	assert.deepEqual(storedLayout(m, frames, e), e);
});

test('diff mode keeps the relative layout', () => {
	const m = model(true);
	assert.equal(mergeDiff(m, m).layoutRelative, true);
});

test('emptyNetworks: names the networks that hold nothing', () => {
	const frames = [{ number: 1 }, { number: 2 }, { number: 3 }];
	assert.deepEqual([...emptyNetworks(frames, [{ net: 2 }, { net: 3 }])], [1]);
	assert.deepEqual([...emptyNetworks(frames, [{}])], [2, 3]); // no net = network 1
	assert.deepEqual([...emptyNetworks(frames, [])], [1, 2, 3]);
});

// Feedback wires run past the blocks they join: below them, right of the
// source and left of the target. The frame holds all of it, and the next
// network starts under the grown frame.
for (const relative of [true, false]) {
	test(`a network's frame holds its feedback wires (${relative ? 'relative' : 'auto'} layout)`, () => {
		const at = (x: number, y: number) => (relative ? { x, y } : {});
		const m: FbdModel = {
			name: 'P',
			layoutRelative: relative,
			networks: [{ number: 1 }, { number: 2 }],
			nodes: [
				{ id: 'b:X', kind: 'block', label: 'XOR', layer: 0, net: 1, inputs: ['IN1', 'IN2'], outputs: ['OUT'], ...at(10, 10) },
				{ id: 'c:A', kind: 'coil', label: 'A_LONG_COMMAND_NAME', layer: 1, net: 1, ...at(400, 20) },
				{ id: 'v:Y', kind: 'input', label: 'Y', layer: 0, net: 2, ...at(10, 10) },
			],
			edges: [
				{ from: 'b:X', fromPin: 'OUT', to: 'c:A' },
				{ from: 'c:A', to: 'b:X', toPin: 'IN2', feedback: true },
				{ from: 'c:A', to: 'b:X', toPin: 'IN1', feedback: true, negated: true },
			],
		};
		const { placed, frames, laneIdx } = layout(m);
		const byId = new Map(placed.map((n) => [n.id, n]));
		const [f1, f2] = frames;
		assert.equal(laneIdx.size, 2);
		for (const [e, lane] of laneIdx) {
			const from = byId.get(e.from)!;
			const to = byId.get(e.to)!;
			const r = backwardRoute(
				from.x + from.w,
				from.y + pinOffset(from, e.fromPin ?? '', 'out'),
				e.negated ? to.x - 9 : to.x,
				to.y + pinOffset(to, e.toPin ?? '', 'in'),
				lane,
				placed.filter((n) => n.net === 1)
			);
			assert.ok(r.ix > f1.x, `lane ${lane} leaves the frame's left edge`);
			assert.ok(r.ox < f1.x + f1.w, `lane ${lane} leaves the frame's right edge`);
			assert.ok(r.ly < f1.y + f1.h, `lane ${lane} leaves the frame's bottom`);
		}
		assert.equal(f2.y - (f1.y + f1.h), 28, 'the gap under a grown frame');
		assert.ok(byId.get('v:Y')!.y >= f2.top, 'network 2 did not move with its frame');
		assert.equal(f2.x, f1.x);
	});
}
