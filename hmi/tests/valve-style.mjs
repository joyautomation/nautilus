// At its defaults a Valve draws exactly what it drew before it had options
// (tests/golden/valve.json was rendered from that Valve), every option it
// declares changes what is drawn, and a fault shows.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { renderer, normalize } from './render.mjs';
import { CASES } from './valvecases.mjs';

const golden = JSON.parse(await readFile(new URL('./golden/valve.json', import.meta.url), 'utf8'));
const valve = await renderer('Valve');
const defaults = valve.resolveOptions({}, 'Valve');
assert.ok(defaults, 'the kit knows the Valve has options');
for (const [name, props] of Object.entries(CASES)) {
	assert.equal(normalize(valve(props)), golden[name], `${name} with no options`);
	assert.equal(normalize(valve({ ...props, options: defaults })), golden[name], `${name} with default options`);
}

const styled = (global) => valve.resolveOptions({ global }, 'Valve');
const body = /class="body[^"]*"[^>]*/;
assert.match(valve({ options: styled({ body: 's1' }) }).match(body)[0], /fill="var\(--s1, #3987e5\)"/, 'body colour');
assert.match(valve({ options: styled({ 'outline-width': 6 }) }).match(body)[0], /stroke-width="6"/, 'outline');
const asState = styled({ 'open-as': 'state colour' });
assert.match(valve({ openPct: 100, options: asState }).match(body)[0], /fill="var\(--eq-state-run/, 'state colour when open');
assert.doesNotMatch(valve({ openPct: 0, options: asState }), /eq-state-run/, 'closed takes no state colour');
const hidden = valve({ openPct: 40, label: 'XV-101', options: styled({ 'show-position': false }) });
assert.match(hidden, />\s*(<!--[^>]*-->)*XV-101(<!--[^>]*-->)*<\/text>/, 'the label without its position');

// a fault is drawn in either look, open or closed
for (const look of ['isa101', 'realistic'])
	for (const openPct of [0, 100]) {
		const html = valve({ fault: true, openPct, look });
		assert.match(html.match(body)[0], /fill="var\(--eq-state-fault/, `fault colour, ${look} at ${openPct}`);
		assert.match(html, /aria-label="Valve : faulted, /, 'fault in words');
	}
console.log('valve style: ok');
