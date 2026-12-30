// PeristalticPump draws on Pump's box and nozzles, turns its rollers only when
// running, and takes the project's style values.
import assert from 'node:assert/strict';
import { renderer } from './render.mjs';

const pump = await renderer('PeristalticPump');
const running = pump({ running: true, speedPct: 100 });
assert.match(running, /class="[^"]*spin/, 'rollers turn by default');
assert.match(running, /data-part="suction"/);
assert.match(running, /data-part="discharge"/);
assert.doesNotMatch(pump({}), /class="[^"]*spin/, 'a stopped pump holds still');

const styled = pump.resolveOptions({ global: { 'outline-width': 6, spin: false } }, 'PeristalticPump');
assert.doesNotMatch(pump({ running: true, speedPct: 100, options: styled }), /class="[^"]*spin/, 'rollers held still');
assert.match(pump({ options: styled }), /class="casing[^"]*"[^>]*stroke-width="6"/, 'outline');

const faulted = pump({ fault: true, running: true, speedPct: 100 });
assert.match(faulted, /class="casing[^"]*"[^>]*fill="var\(--eq-state-fault/, 'fault colour');
assert.doesNotMatch(faulted, /class="[^"]*spin/);
assert.match(faulted, /aria-label="Peristaltic pump : faulted"/);
console.log('peristaltic style: ok');
