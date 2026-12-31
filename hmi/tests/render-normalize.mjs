// normalize() takes out each symbol's random clip id, whatever the random part
// spells: "tankamilp3-" holds "lp", which is the Loop's prefix.
import assert from 'node:assert/strict';
import { normalize } from './render.mjs';

for (const [prefix, id] of [
	['tank', 'tankamilp3'],
	['tank', 'tanklp'],
	['tank', 'tankamlpqz'],
	['vlv', 'vlvtank1'],
	['pmp', 'pmpcnv9x'],
	['mtr', 'mtrvlvab'],
	['cnv', 'cnvmtr12'],
	['lp', 'lppmp3'],
	['ppm', 'ppmlp4'],
	['htr', 'htrtank7']
]) {
	assert.equal(normalize(`url(#${id}-clip)`), `url(#${prefix}X-clip)`, id);
}

console.log('render normalize: ok');
