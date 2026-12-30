// Every option a Motor declares changes what is drawn, its defaults are what
// it draws with none, and running, stopped and faulted show in either look.
import assert from 'node:assert/strict';
import { renderer, normalize } from './render.mjs';

const motor = await renderer('Motor');
const defaults = motor.resolveOptions({}, 'Motor');
assert.ok(defaults, 'the kit knows the Motor has options');
for (const look of ['isa101', 'realistic'])
	for (const props of [{ look }, { look, running: true, speedPct: 60 }])
		assert.equal(normalize(motor({ ...props, options: defaults })), normalize(motor(props)), `default options, ${look}`);

const styled = (global) => motor.resolveOptions({ global }, 'Motor');
const frame = /class="frame[^"]*"[^>]*/;
assert.match(motor({ options: styled({ body: 's1' }) }).match(frame)[0], /fill="var\(--s1, #3987e5\)"/, 'body colour');
assert.match(motor({ options: styled({ 'outline-width': 6 }) }).match(frame)[0], /stroke-width="6"/, 'outline');
const asState = styled({ 'running-as': 'state colour' });
assert.match(motor({ running: true, options: asState }).match(frame)[0], /fill="var\(--eq-state-run/, 'state colour when running');
assert.doesNotMatch(motor({ options: asState }), /eq-state-run/, 'stopped takes no state colour');
assert.match(motor({ running: true, speedPct: 60 }), />(<!--[^>]*-->)*60(<!--[^>]*-->)*%/, 'the speed');
assert.doesNotMatch(motor({ running: true, speedPct: 60, options: styled({ 'show-speed': false }) }), /class="speed/, 'speed hidden');

for (const look of ['isa101', 'realistic'])
	for (const running of [false, true]) {
		const html = motor({ fault: true, running, look });
		assert.match(html.match(frame)[0], /fill="var\(--eq-state-fault/, `fault colour, ${look} running=${running}`);
		assert.match(html, /aria-label="Motor : faulted"/, 'fault in words');
	}
// `body` colours nothing in the realistic look
assert.equal(
	normalize(motor({ look: 'realistic', options: styled({ body: 's1' }) })),
	normalize(motor({ look: 'realistic' }))
);
// with no speed to show (a contactor-started motor) none is drawn, even
// with show-speed set by a base type's style
for (const options of [undefined, styled({ 'show-speed': true })]) {
	const dol = motor({ running: true, options });
	assert.doesNotMatch(dol, /class="speed/, 'no speed without speedPct');
	assert.doesNotMatch(dol, /%</, 'no percent without speedPct');
}
console.log('motor style: ok');
