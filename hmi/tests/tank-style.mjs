// At its defaults a Tank draws exactly what it drew before it had options
// (tests/golden/tank.json was rendered from that Tank), every option it
// declares changes what is drawn, and the alarm levels draw as marks.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { renderer, normalize } from './render.mjs';
import { CASES } from './tankcases.mjs';

const golden = JSON.parse(await readFile(new URL('./golden/tank.json', import.meta.url), 'utf8'));
const tank = await renderer('Tank');
const defaults = tank.resolveOptions({}, 'Tank');
assert.ok(defaults, 'the kit knows the Tank has options');
for (const [name, props] of Object.entries(CASES)) {
	assert.equal(normalize(tank(props)), golden[name], `${name} with no options`);
	assert.equal(normalize(tank({ ...props, options: defaults })), golden[name], `${name} with default options`);
}

const styled = (global) => tank.resolveOptions({ global }, 'Tank');
const shell = /<rect data-part="vessel"[^>]*>/;
assert.match(tank({ options: styled({ body: 's1' }) }).match(shell)[0], /fill="var\(--s1, #3987e5\)"/, 'shell colour');
assert.match(tank({ options: styled({ 'outline-width': 6 }) }).match(shell)[0], /stroke-width="6"/, 'outline');
assert.match(tank({}), />100<\/text>/, 'the scale');
assert.doesNotMatch(tank({ options: styled({ 'show-scale': false }) }), />100<\/text>/, 'no scale');
// hiding it moves nothing: the editor places the ports from the vessel's box
assert.equal(
	tank({ options: styled({ 'show-scale': false }) }).match(shell)[0].replace(/ class="[^"]*"/, ''),
	tank({}).match(shell)[0].replace(/ class="[^"]*"/, ''),
	'the vessel stays put'
);
const hatch = (options) => normalize(tank({ shape: 'pit', options })).match(/<rect x="[^"]*" y="[^"]*" width="[^"]*" height="([^"]*)" fill="var\(--bg\)" stroke=/)[1];
assert.equal(hatch(styled({ 'outline-width': 6 })), hatch({}), "a thick outline keeps the pit's hatch");

// the alarm levels, as the text each mark writes
const marks = (props) =>
	[...normalize(tank(props)).matchAll(/>(HH|H|L|LL|Mine) <tspan[^>]*>(\d+)</g)].map((m) => `${m[1]} ${m[2]}`).sort();
const levels = { highHigh: 90, high: 80, low: 20, lowLow: 10 };
assert.deepEqual(marks(levels), ['H 80', 'HH 90', 'L 20', 'LL 10']);
assert.deepEqual(marks({ high: 75 }), ['H 75'], 'only what is given');
assert.deepEqual(marks({ ...levels, marks: [{ label: 'Mine', value: 50 }] }), ['Mine 50'], 'marks replaces them');
assert.deepEqual(marks({ ...levels, marks: [] }), [], 'even an empty list');

// a level lights when reached: high from below, low from above
const lit = (props) =>
	[...normalize(tank({ ...levels, ...props })).matchAll(/fill="(var\(--serious\))"[^>]*><\/path>(?:(?!<text).)*<text[^>]*>(\w+) /g)].map((m) => m[2]).sort();
assert.deepEqual(lit({ levelPct: 50 }), []);
assert.deepEqual(lit({ levelPct: 80 }), ['H']);
assert.deepEqual(lit({ levelPct: 95 }), ['H', 'HH']);
assert.deepEqual(lit({ levelPct: 20 }), ['L']);
assert.deepEqual(lit({ levelPct: 5 }), ['L', 'LL']);
console.log('tank style: ok');
