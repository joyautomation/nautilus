// Every option a Conveyor declares changes what is drawn, its defaults are
// what it draws with none, running, stopped and faulted show in either look,
// and `dir` turns the drawing and its chutes around.
import assert from 'node:assert/strict';
import { renderer, normalize } from './render.mjs';

const conveyor = await renderer('Conveyor');
const defaults = conveyor.resolveOptions({}, 'Conveyor');
assert.ok(defaults, 'the kit knows the Conveyor has options');
for (const look of ['isa101', 'realistic'])
	for (const props of [{ look }, { look, running: true }])
		assert.equal(normalize(conveyor({ ...props, options: defaults })), normalize(conveyor(props)), `default options, ${look}`);

const styled = (global) => conveyor.resolveOptions({ global }, 'Conveyor');
const belt = /class="belt[^"]*"[^>]*/;
assert.match(conveyor({ options: styled({ body: 's1' }) }).match(belt)[0], /fill="var\(--s1, #3987e5\)"/, 'belt colour');
assert.match(conveyor({ options: styled({ 'outline-width': 6 }) }).match(belt)[0], /stroke-width="6"/, 'outline');
const asState = styled({ 'running-as': 'state colour' });
assert.match(conveyor({ running: true, options: asState }).match(belt)[0], /fill="var\(--eq-state-run/, 'state colour when running');
assert.doesNotMatch(conveyor({ options: asState }), /eq-state-run/, 'stopped takes no state colour');
assert.match(conveyor({}), /class="direction/, 'the arrow');
assert.doesNotMatch(conveyor({ options: styled({ 'show-direction': false }) }), /class="direction/, 'arrow hidden');

for (const look of ['isa101', 'realistic'])
	for (const running of [false, true]) {
		const html = conveyor({ fault: true, running, look });
		assert.match(html.match(belt)[0], /fill="var\(--eq-state-fault/, `fault colour, ${look} running=${running}`);
		assert.match(html, /aria-label="Conveyor : faulted"/, 'fault in words');
	}
// `body` colours nothing in the realistic look
assert.equal(
	normalize(conveyor({ look: 'realistic', options: styled({ body: 's1' }) })),
	normalize(conveyor({ look: 'realistic' }))
);

// the chutes and the arrow swap ends
const part = (html, name) => Number(html.match(new RegExp(`data-part="${name}" d="M ([0-9.]+)`))[1]);
const arrow = (html) => html.match(/class="direction[^"]*" d="([^"]+)"/)[1];
assert.ok(part(conveyor({}), 'feed') < part(conveyor({}), 'discharge'), 'feeds on the left');
const back = conveyor({ dir: 'left' });
assert.ok(part(back, 'feed') > part(back, 'discharge'), 'dir left feeds on the right');
assert.match(arrow(back), /L 60 44/, 'the arrow points left');
// the chutes are drawn where drawings.ts conveyorGeometry says (layout.test.ts)
assert.match(conveyor({}), /data-part="feed" d="M 14 4 H 46 /);
assert.match(conveyor({}), /data-part="discharge" d="M 134 58 H 150 L 156 72 H 128 Z/);
console.log('conveyor style: ok');
