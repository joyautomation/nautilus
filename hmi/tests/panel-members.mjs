// The equipment panel reads a struct member (P101.Auto, P101.SpeedSP) from the
// frame's nested tags: it is present, not faded as a tag nobody published.
import assert from 'node:assert/strict';
import { renderer } from './render.mjs';

const panel = await renderer('EquipmentPanel');
const doc = {
	canvas: { width: 400, height: 200 },
	equipment: [
		{
			id: 'P101',
			component: 'Pump',
			x: 0,
			y: 0,
			panel: {
				toggles: [
					{ tag: 'P101.Auto', label: 'Auto' },
					{ tag: 'P101.Nope', label: 'Nope' }
				],
				setpoints: [{ tag: 'P101.SpeedSP', label: 'Speed' }]
			}
		}
	]
};
const html = panel({ doc, selected: 'P101', tags: { P101: { Auto: true, SpeedSP: 42 } } });
const rows = (label) => html.split(/<(?=(?:button|div)[^>]*class="t[ "])/).find((r) => r.includes(`>${label}<`));
assert.ok(rows('Auto'), 'the Auto toggle is drawn');
assert.doesNotMatch(rows('Auto'), /absent/, 'a published member is not absent');
assert.match(rows('Nope'), /absent/, 'an unpublished one still is');
assert.match(html, /value="42"/, 'the member setpoint shows its value');
assert.doesNotMatch(html.match(/<input[^>]*>/)[0], /disabled/, 'the member setpoint is present');

// a half-written item (no tag) still draws
const half = structuredClone(doc);
half.equipment[0].panel = { toggles: [{ label: 'Half' }], setpoints: [{ label: 'Half' }] };
assert.match(panel({ doc: half, selected: 'P101', tags: {} }), />Half</);
console.log('panel members: ok');
