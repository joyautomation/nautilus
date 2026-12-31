// Every option a Loop declares changes what is drawn, its defaults are what it
// draws with none, and the value, mode, output and fault show in either look.
import assert from 'node:assert/strict';
import { renderer, normalize } from './render.mjs';

const loop = await renderer('Loop');
const defaults = loop.resolveOptions({}, 'Loop');
assert.ok(defaults, 'the kit knows the Loop has options');
for (const look of ['isa101', 'realistic'])
	for (const props of [{ look }, { look, pv: 52, sp: 50, outPct: 45, mode: 0 }])
		assert.equal(normalize(loop({ ...props, options: defaults })), normalize(loop(props)), `default options, ${look}`);

const styled = (global) => loop.resolveOptions({ global }, 'Loop');
const frame = /class="frame[^"]*"[^>]*/;
assert.match(loop({ options: styled({ body: 's1' }) }).match(frame)[0], /fill="var\(--s1, #3987e5\)"/, 'bubble colour');
assert.match(loop({ options: styled({ 'outline-width': 6 }) }).match(frame)[0], /stroke-width="6"/, 'outline');
assert.match(loop({ sp: 61 }), /class="sp/, 'setpoint shown');
assert.doesNotMatch(loop({ sp: 61, options: styled({ 'show-setpoint': false }) }), /class="sp/, 'setpoint hidden');

const text = (html, cls) => html.replace(/<!--[^>]*-->/g, '').match(new RegExp(`class="${cls}[^"]*"[^>]*>([^<]*)<`))[1];
assert.equal(text(loop({ pv: 52.44 }), 'pv'), '52.4', 'the value');
assert.equal(text(loop({ pv: 452.4 }), 'pv'), '452', 'a large value keeps inside the bubble');
assert.equal(text(loop({}), 'pv'), '—', 'no value is no number');
for (const [mode, letter] of [[0, 'M'], [1, 'A'], [2, 'C'], [-1, 'M'], [Number.NaN, '—']]) assert.equal(text(loop({ mode }), 'mode'), letter, `mode ${mode}`);
const bar = (outPct) => Number(loop({ outPct }).match(/data-part="out"[^>]*width="([^"]*)"/)[1]);
assert.equal(bar(50), 28, 'half output');
assert.equal(bar(150), 56, 'output bar stops at full');
assert.equal(bar(-5), 0, 'and at empty');
for (const look of ['isa101', 'realistic']) {
	const html = loop({ fault: true, look });
	assert.match(html.match(frame)[0], /stroke="var\(--eq-state-fault/, `fault ring, ${look}`);
	assert.match(html.match(frame)[0], /stroke-width="5"/, 'a heavy ring');
	assert.doesNotMatch(html, /fill="var\(--eq-state-fault/, 'the figures keep their background');
	assert.match(html, /in alarm"/, 'fault in words');
}

// The faceplate offers only the entry the mode allows.
const face = await renderer('LoopFaceplate');
const tags = (mode) => ({ 'F.Pv': 40, 'F.Sp': 50, 'F.OutPct': 30, 'F.ManPct': 30, 'F.Mode': mode });
const wiring = { pv: 'F.Pv', sp: 'F.Sp', out: 'F.OutPct', manual: 'F.ManPct', mode: 'F.Mode' };
for (const [mode, name, has, not] of [
	[0, 'Manual', 'Output (CV)', 'Setpoint (SP)'],
	[1, 'Auto', 'Setpoint (SP)', 'Output (CV)'],
	[2, 'Cascade', 'controller above', 'Setpoint (SP)']
]) {
	const html = face({ loop: wiring, tags: tags(mode) });
	assert.ok(html.includes(has), `mode ${mode} shows ${has}`);
	assert.ok(!html.includes(not) && (mode !== 2 || !html.includes('Output (CV)')), `mode ${mode} hides the other entry`);
	assert.match(html, new RegExp(`aria-pressed="true"[^>]*>(<!--[^>]*-->)*${name}`), `mode ${mode} pressed`);
}
// Both entries refuse what is outside their range and write nothing; the
// input's own `min` and `max` don't stop a typed number.
const answers = [];
const writes = [];
globalThis.answers = answers;
const keep = (name, v) => (writes.push([name, v]), Promise.resolve(null));
async function typed(mode, values, loopWiring, extra = {}) {
	answers.length = writes.length = 0;
	const stub = await renderer('LoopFaceplate', {
		'WriteNumber.svelte': `<script>let { tag, write } = $props(); for (const v of ${JSON.stringify(values)}) globalThis.answers.push(write(tag, v));</script>`
	});
	stub({ loop: loopWiring, tags: { ...tags(mode), ...extra }, write: keep });
	return [await Promise.all(answers), writes.map(([, v]) => v)];
}

assert.deepEqual(await typed(0, [-50, 150], wiring), [[null, null], [-50, 150]], 'no output limits named');
const ranged = { ...wiring, unit: 'gpm', lo: 'F.Lo', hi: 'F.Hi' };
assert.deepEqual(
	await typed(1, [-50.5, -50, 0, 150, 150.5], ranged, { 'F.Lo': -50, 'F.Hi': 150 }),
	[['-50 gpm or more', null, null, null, '150 gpm or less'], [-50, 0, 150]],
	'setpoint follows the loop range'
);
assert.deepEqual(await typed(1, [-40, -10, 0], { ...wiring, hi: 'F.Hi' }, { 'F.Hi': -10 }), [[null, null, '-10 or less'], [-40, -10]], 'only a high named');
// A PLC's REAL arrives widened; the range ends can still be typed.
assert.deepEqual(await typed(1, [99.9, 100.1], ranged, { 'F.Lo': Math.fround(99.9), 'F.Hi': Math.fround(100.1) }), [[null, null], [99.9, 100.1]], 'float32 range ends');
// No range named, or named but unreadable, is no limit: 0..100 would be a guess.
assert.deepEqual(await typed(1, [-5, 200], wiring), [[null, null], [-5, 200]], 'no range named');
assert.deepEqual(await typed(1, [-5, 450], ranged), [[null, null], [-5, 450]], 'unread range');
assert.deepEqual(await typed(1, [450, -1], ranged, { 'F.Lo': 0 }), [[null, '0 gpm or more'], [450]], 'only the low end read');
// The output is held to the block's own limits when the panel names them.
const limited = { ...wiring, outLo: 'F.OutMin', outHi: 'F.OutMax' };
const limits = (a, b) => ({ 'F.OutMin': a, 'F.OutMax': b });
assert.deepEqual(await typed(0, [-150, -100, -50, 100, 101], limited, limits(-100, 100)), [['-100 % or more', null, null, null, '100 % or less'], [-100, -50, 100]], 'a negative OutMin');
assert.deepEqual(await typed(0, [-1, 100, 100.5], limited, limits(0, 0)), [['0 % or more', null, '100 % or less'], [100]], 'both 0 is 0..100');
assert.deepEqual(await typed(0, [-60, -50, 50, 60], limited, limits(50, -50)), [['-50 % or more', null, null, '50 % or less'], [-50, 50]], 'a reversed pair');
assert.deepEqual(await typed(0, [-150, 150], limited, { 'F.OutMin': -100 }), [[null, null], [-150, 150]], 'one limit unread');
assert.deepEqual(await typed(0, [-150, 150], { ...wiring, outHi: 'F.OutMax' }, { 'F.OutMax': 100 }), [[null, null], [-150, 150]], 'one limit named');
assert.deepEqual(await typed(0, [99.9], limited, limits(Math.fround(99.9), 100)), [[null], [99.9]], 'a float32 output limit');
assert.deepEqual(await typed(1, [0, 150, 200], ranged, { 'F.Lo': 150, 'F.Hi': -50 }), [[null, null, '150 gpm or less'], [0, 150]], 'a reversed setpoint range');

// The fields hint at the limits they enforce, and no others.
const hints = await renderer('LoopFaceplate', {
	'WriteNumber.svelte': '<script>let { min, max } = $props();</script><i>{String(min)} {String(max)}</i>'
});
const hint = (mode, loopWiring, extra = {}) => hints({ loop: loopWiring, tags: { ...tags(mode), ...extra } }).match(/<i>(.*?)<\/i>/)[1].replace(/<!--[^>]*-->/g, '');
assert.equal(hint(1, wiring), 'undefined undefined', 'no setpoint range, no hint');
assert.equal(hint(0, wiring), 'undefined undefined', 'no output limits, no hint');
assert.equal(hint(1, ranged, { 'F.Lo': -50, 'F.Hi': 150 }), '-50 150');
assert.equal(hint(0, limited, limits(-100, 80)), '-100 80');
console.log('loop style: ok');
