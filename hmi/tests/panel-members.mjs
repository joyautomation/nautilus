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

// a project's copy of the SetpointGroup (naut hmi copy) reads the tags its
// items name, as the kit's does
const mimic = await renderer('Mimic');
const group = await renderer('SetpointGroup');
const copied = {
	canvas: { width: 400, height: 200 },
	equipment: [{ id: 'S1', component: 'MyGroup', x: 0, y: 0, props: { items: [{ tag: 'Level.SP', label: 'Level' }] } }]
};
const drawn = mimic({ doc: copied, registry: { MyGroup: group.component }, tags: { Level: { SP: 37 } } });
assert.match(drawn, /value="37"/, 'a copy of the group shows its setpoint');
// a piece's own `tags` prop is not replaced by the live ones
copied.equipment[0].props.tags = { Level: { SP: 5 } };
assert.match(mimic({ doc: copied, registry: { MyGroup: group.component }, tags: { Level: { SP: 37 } } }), /value="5"/, 'its own tags win');
// a row with a `scale` shows the tag divided by it (a TIME, in milliseconds,
// as seconds), and writes what was typed times it
const timed = structuredClone(doc);
timed.equipment[0].panel = {
	readings: [{ tag: 'XV.TravelTime', label: 'Travel time', unit: 's', scale: 1000 }],
	setpoints: [{ tag: 'XV.TravelTime', label: 'Travel time', unit: 's', decimals: 1, scale: 1000 }]
};
const xv = { XV: { TravelTime: 10000 } };
const shownTimes = panel({ doc: timed, selected: 'P101', tags: xv });
assert.match(shownTimes, /class="num[^"]*">10\.0</, 'the reading is in seconds');
assert.match(shownTimes, /value="10\.0"/, 'the field is in seconds');

const writes = [];
const stubbed = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, value, write } = $props(); write(tag, value === 10 ? 1.001 : 90);</script>'
});
const keep = (name, v) => (writes.push([name, v]), Promise.resolve(null));
stubbed({ items: timed.equipment[0].panel.setpoints, tags: xv, write: keep });
stubbed({ items: [{ tag: 'XV.TravelTime' }], tags: xv, write: keep });
assert.deepEqual(writes, [['XV.TravelTime', 1001], ['XV.TravelTime', 90]], 'typed seconds are written as milliseconds; a row without a scale writes as typed');

// a scaled row refuses what is below its `min`, and writes nothing
writes.length = 0;
const answers = [];
globalThis.answers = answers;
const low = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, write } = $props(); for (const v of [0, -5, 0.5]) globalThis.answers.push(write(tag, v));</script>'
});
low({ items: [{ tag: 'XV.TravelTime', unit: 's', min: 0.5, scale: 1000 }], tags: xv, write: keep });
assert.deepEqual(await Promise.all(answers), ['0.5 s or more', '0.5 s or more', null]);
assert.deepEqual(writes, [['XV.TravelTime', 500]]);

// and what is above its `max`
writes.length = 0;
answers.length = 0;
const high = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, write } = $props(); for (const v of [5000000, 600.1, 600]) globalThis.answers.push(write(tag, v));</script>'
});
high({ items: [{ tag: 'XV.TravelTime', unit: 's', max: 600, scale: 1000 }], tags: xv, write: keep });
assert.deepEqual(await Promise.all(answers), ['600 s or less', '600 s or less', null]);
assert.deepEqual(writes, [['XV.TravelTime', 600000]]);

// a row without a scale refuses the same, and a limit of 0 is still said
writes.length = 0;
answers.length = 0;
const plain = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, write } = $props(); for (const v of [-50, 500, 0, 100]) globalThis.answers.push(write(tag, v));</script>'
});
plain({ items: [{ tag: 'XV.TravelTime', min: 0, max: 100 }], tags: xv, write: keep });
plain({ items: [{ tag: 'XV.TravelTime', unit: 'ft', min: 0 }], tags: xv, write: keep });
assert.deepEqual(await Promise.all(answers), ['0 or more', '100 or less', null, null, '0 ft or more', null, null, null]);
assert.deepEqual(writes, [['XV.TravelTime', 0], ['XV.TravelTime', 100], ['XV.TravelTime', 500], ['XV.TravelTime', 0], ['XV.TravelTime', 100]]);

// a `max` alone, below 0, is a limit too
writes.length = 0;
answers.length = 0;
const below = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, write } = $props(); for (const v of [0, -9.5, -10, -40]) globalThis.answers.push(write(tag, v));</script>'
});
below({ items: [{ tag: 'XV.TravelTime', max: -10 }], tags: xv, write: keep });
assert.deepEqual(await Promise.all(answers), ['-10 or less', '-10 or less', null, null]);
assert.deepEqual(writes, [['XV.TravelTime', -10], ['XV.TravelTime', -40]]);

// and a `max` of 0
writes.length = 0;
answers.length = 0;
const none = await renderer('SetpointGroup', {
	'WriteNumber.svelte': '<script>let { tag, write } = $props(); for (const v of [0.5, 0]) globalThis.answers.push(write(tag, v));</script>'
});
none({ items: [{ tag: 'XV.TravelTime', max: 0 }], tags: xv, write: keep });
assert.deepEqual(await Promise.all(answers), ['0 or less', null]);
assert.deepEqual(writes, [['XV.TravelTime', 0]]);

// an asset page shows a scaled reading, and trends it, in shown units
const series = [];
globalThis.series = series;
const page = await renderer('AssetPage', {
	'Trend.svelte': '<script>let { series } = $props(); globalThis.series.push(...series);</script>'
});
page.sampleTag('XV.TravelTime', 10000);
const paged = page({ asset: { id: 'XV', panel: timed.equipment[0].panel, trend: ['XV.TravelTime'] }, tags: xv });
assert.match(paged, /class="num[^"]*">10\.0</, 'the page reads in seconds');
assert.deepEqual(series[0].points.map((p) => p.v), [10], 'the trend is in seconds');
console.log('panel members: ok');
