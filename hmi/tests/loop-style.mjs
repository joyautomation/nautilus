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
console.log('loop style: ok');
