// A setpoint that is not Good says so on the field itself (an unconfirmed
// Sparkplug write is stale, a never reported tag not connected), and stays a
// field the operator can use.
import assert from 'node:assert/strict';
import { renderer } from './render.mjs';

const badge = (html) => html.match(/class="qb[^"]*"[^>]*>([^<]*)</)?.[1];
const badges = (html) => [...html.matchAll(/class="qb[ "][^>]*>([^<]*)</g)].map((m) => m[1]);
const write = async () => null;

const number = await renderer('WriteNumber');
const props = { tag: 'Tank.SP', label: 'Level', value: 42, write };
assert.equal(badge(number(props)), undefined, 'good is unmarked');
for (const [quality, word] of [['stale', 'STALE'], ['bad', 'BAD'], ['notConnected', 'BAD'], ['substituted', 'SUBST']]) {
	const html = number({ ...props, quality });
	assert.equal(badge(html), word, quality);
	const input = html.match(/<input[^>]*>/)[0];
	assert.match(input, /value="42\.0"/, `${quality} keeps its number`);
	assert.doesNotMatch(input, /disabled|readonly/, `${quality} stays editable`);
}

const toggle = await renderer('WriteToggle');
const sw = { tag: 'P1.Auto', label: 'Auto', write };
assert.equal(badge(toggle(sw)), undefined);
const stale = toggle({ ...sw, quality: 'stale' });
assert.equal(badge(stale), 'STALE');
assert.match(stale, /^(<!--[^>]*-->)*<button/, 'a stale switch is still a switch');

// each field of a group answers for its own tag; a member answers for its root
const group = await renderer('SetpointGroup');
const items = [{ tag: 'A' }, { tag: 'B' }, { tag: 'M.SP' }];
const tags = { A: 1, B: 2, M: { SP: 3 } };
assert.deepEqual(badges(group({ items, tags, quality: { B: 'stale', M: 'notConnected' } })), ['STALE', 'BAD']);

// the hops: a loop faceplate, an equipment panel, an asset page, a mimic
const panel = {
	loop: { pv: 'L.PV', sp: 'L.SP', out: 'L.CV', mode: 'L.Mode', manual: 'L.Man' },
	toggles: [{ tag: 'P1.Auto', label: 'Auto' }],
	setpoints: [{ tag: 'P1.SpeedSP', label: 'Speed' }]
};
const live = { L: { PV: 1, SP: 2, CV: 3, Mode: 1, Man: 4 }, P1: { Auto: true, SpeedSP: 5 } };
const quality = { 'L.SP': 'stale', 'P1.Auto': 'substituted', 'P1.SpeedSP': 'bad' };

const loop = await renderer('LoopFaceplate');
assert.deepEqual(badges(loop({ loop: panel.loop, tags: live, quality })), ['STALE', 'STALE'], 'setpoint bar and field, in auto');
assert.deepEqual(badges(loop({ loop: panel.loop, tags: { L: { ...live.L, Mode: 0 } }, quality: { 'L.Man': 'stale' } })), ['STALE'], 'output, in manual');

const doc = { canvas: { width: 400, height: 200 }, equipment: [{ id: 'P1', component: 'Pump', x: 0, y: 0, panel }] };
const equipment = await renderer('EquipmentPanel');
assert.deepEqual(badges(equipment({ doc, selected: 'P1', tags: live, quality })), ['STALE', 'STALE', 'SUBST', 'BAD']);

const asset = await renderer('AssetPage');
assert.deepEqual(badges(asset({ asset: { id: 'P1', panel }, tags: live, quality })), ['STALE', 'STALE', 'SUBST', 'BAD']);

const mimic = await renderer('Mimic');
const grouped = {
	canvas: { width: 400, height: 200 },
	equipment: [{ id: 'S1', component: 'SetpointGroup', x: 0, y: 0, props: { items } }]
};
assert.deepEqual(badges(mimic({ doc: grouped, registry: { SetpointGroup: group.component }, tags, quality: { B: 'stale' } })), ['STALE']);

// a write control placed on the drawing itself is marked once: by the mimic
// when a binding names its tag, by the control when only `tag` does
const marks = (html) => [...html.matchAll(/class="(?:qbadge|qb)[ "][^>]*>([^<]*)</g)].map((m) => m[1]);
const placed = (extra) => ({
	canvas: { width: 400, height: 200 },
	equipment: [{ id: 'T1', component: 'WriteToggle', x: 0, y: 0, props: { tag: 'P1.Auto', label: 'Auto' }, ...extra }]
});
const onMimic = (d) => marks(mimic({ doc: d, registry: { WriteToggle: toggle.component }, tags: live, quality: { 'P1.Auto': 'stale' } }));
assert.deepEqual(onMimic(placed({ bind: { value: 'P1.Auto' } })), ['STALE'], 'bound: one mark');
assert.deepEqual(onMimic(placed({})), ['STALE'], 'tag only: still marked');

// the field's number takes the quality colour: its label carries it
const coloured = number({ ...props, quality: 'stale' });
assert.match(coloured, /<label class="f[^"]*degraded[^"]*" style="[^"]*--q: var\(--q-stale\)/);
assert.doesNotMatch(number(props).match(/<label[^>]*>/)[0], /degraded/);

// what the panel and the page only read, and their commands
const button = await renderer('CommandButton');
const start = { tag: 'P1.Start', label: 'Start', write };
assert.equal(badge(button(start)), undefined);
const marked = button({ ...start, quality: 'stale' });
assert.equal(badge(marked), 'STALE');
assert.doesNotMatch(marked.match(/<button[^>]*>/)[0], /disabled/, 'a stale command can be sent');

const bars = (quality) => badges(loop({ loop: panel.loop, tags: { L: { ...live.L, Mode: 2 } }, quality }));
for (const tag of ['L.PV', 'L.SP', 'L.CV', 'L.Mode']) assert.deepEqual(bars({ [tag]: 'stale' }), ['STALE'], tag);
assert.deepEqual(bars({}), []);
assert.deepEqual(bars(undefined), []);
const modes = loop({ loop: panel.loop, tags: live, quality: { 'L.Mode': 'bad' } });
for (const b of modes.match(/<button[^>]*>/g)) assert.doesNotMatch(b, /disabled/, 'the mode can still be changed');

const read = {
	readings: [{ tag: 'P1.Flow', label: 'Flow' }, { tag: 'P1.Fault', label: 'Fault', alarm: true }],
	commands: [{ tag: 'P1.Start', label: 'Start', held: 'P1.Running' }]
};
const readTags = { P1: { Flow: 5, Fault: false, Start: false, Running: true } };
const pages = (quality) => [
	equipment({ doc: { ...doc, equipment: [{ ...doc.equipment[0], panel: read }] }, selected: 'P1', tags: readTags, quality }),
	asset({ asset: { id: 'P1', panel: read }, tags: readTags, quality })
];
for (const [quality, words] of [
	[{ 'P1.Flow': 'stale' }, ['STALE']],
	[{ 'P1.Fault': 'notConnected' }, ['BAD']],
	[{ 'P1.Start': 'stale' }, ['STALE']],
	[{ 'P1.Running': 'substituted' }, ['SUBST']],
	[{ 'P1.Start': 'bad', 'P1.Running': 'stale' }, ['BAD']],
	[undefined, []]
]) {
	for (const html of pages(quality)) assert.deepEqual(badges(html), words, JSON.stringify(quality));
}

console.log('write-quality: ok');
