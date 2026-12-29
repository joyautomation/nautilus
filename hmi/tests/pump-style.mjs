// At its defaults a Pump draws exactly what it drew before it had options
// (tests/golden/pump.json was rendered from that Pump), and a project's
// values change it.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { renderer, normalize } from './render.mjs';
import { CASES } from './pumpcases.mjs';

const golden = JSON.parse(await readFile(new URL('./golden/pump.json', import.meta.url), 'utf8'));
const pump = await renderer('Pump');
const defaults = pump.resolveOptions({}, 'Pump');
for (const [name, props] of Object.entries(CASES)) {
	assert.equal(normalize(pump(props)), golden[name], `${name} with no options`);
	assert.equal(normalize(pump({ ...props, options: defaults })), golden[name], `${name} with default options`);
}

// the fallback a page without the kit's palette draws with (normalize drops it)
assert.match(pump({ options: defaults }), /class="casing[^"]*"[^>]*fill="var\(--surface-2, #232321\)"/, 'body fallback');

const styled = pump.resolveOptions(
	{ global: { 'outline-width': 6, body: 's1', 'running-as': 'state colour', spin: false } },
	'Pump'
);
const stopped = pump({ options: styled });
assert.match(stopped, /class="casing[^"]*"[^>]*fill="var\(--s1, #3987e5\)"/, 'body colour');
assert.match(stopped, /class="casing[^"]*"[^>]*stroke-width="6"/, 'outline');
const running = pump({ running: true, speedPct: 100, options: styled });
assert.match(running, /class="casing[^"]*"[^>]*fill="var\(--eq-state-run/, 'state colour when running');
assert.doesNotMatch(running, /class="[^"]*spin/, 'impeller held still');
assert.match(pump({ running: true, speedPct: 100 }), /class="[^"]*spin/, 'impeller turns by default');

// a fault is drawn in either look, running or not
const faulted = pump({ fault: true, running: true, speedPct: 100 });
assert.match(faulted, /class="casing[^"]*"[^>]*fill="var\(--eq-state-fault/, 'fault colour');
assert.doesNotMatch(faulted, /class="[^"]*spin/, 'a faulted pump does not spin');
assert.match(faulted, /aria-label="Pump : faulted"/, 'fault in words');
assert.match(pump({ fault: true, look: 'realistic' }), /<circle[^>]*fill="var\(--eq-state-fault/, 'fault lamp');

// <Mimic> hands each piece the values for its plant id.
const mimic = await renderer('Mimic');
mimic.setStyle({ global: { 'outline-width': 2 }, equipment: { P102: { 'outline-width': 5 } } });
const page = mimic({
	doc: {
		canvas: { width: 400, height: 200 },
		equipment: [
			{ id: 'a', component: 'Pump', x: 0, y: 0, plant: 'P101' },
			{ id: 'b', component: 'Pump', x: 200, y: 0, plant: 'P102' }
		]
	}
});
const lines = [...page.matchAll(/class="casing[^"]*"[^>]*stroke-width="([\d.]+)"/g)].map((m) => m[1]);
assert.deepEqual(lines, ['2', '5'], 'each pump its own outline');
console.log('pump style: ok');
