import assert from 'node:assert/strict';
import { test } from 'node:test';
import { byId, center, clickAt, deliver, esc, opsPosted, posted, reset, waitUntil, withPage } from './diagram-helpers.mjs';

const path = 'Resource[0].Programs.Program[0].Sections.Sec[0].ProgramData';
const feedback = { instance: 'Probe1', enable: 'W0.00', inputs: ['W0.01'], outputs: [] };
const model = {
	name: 'Omron',
	omron: { rows: [] },
	omronFBs: {
		definitions: [{
			name: 'Probe',
			instances: [feedback.instance],
			ports: [{ name: 'Value', type: 'BOOL', usage: 4 }]
		}]
	},
	cxt: {
		10: { path: path + '.R[0]', editable: false, deletable: true, fb: feedback },
		20: { path: path + '.R[1]', editable: false, deletable: false }
	},
	rungs: [
		{ name: 'Call', line: 10, elements: [{ kind: 'contact', ref: feedback.enable },
			{ kind: 'fb', inst: feedback.instance, type: 'Probe', args: 'Value := W0.01', powerIn: 'EN' }], coils: [] },
		{ name: 'END', line: 20, elements: [{ kind: 'fn', fn: 'END', text: 'END' }], coils: [] }
	]
};
const deliverModel = (b, version) => deliver(b, { type: 'ldModel', model, version, title: 'p.cxt' });
const picker = '[aria-label="Omron Function Blocks"]';
const button = '[title="Omron Function Blocks"]';
const edits = async b => (await posted(b)).filter(message => message.type === 'omronEditRung');

test('Omron FB palette inserts a typed graphical call and double-click rebinds it', async () => {
	await withPage(async b => {
		await deliverModel(b, 8);
		await clickAt(b, await center(b, button));
		await b.eval(`(() => {
			const select = document.querySelector('${picker} select');
			select.value = 'Probe1';
			select.dispatchEvent(new Event('change', { bubbles: true }));
		})()`);
		await waitUntil(() => b.eval(`document.querySelectorAll('${picker} input').length === 2`));
		const labels = await b.eval(`[...document.querySelectorAll('${picker} label')].map(label => label.innerText)`);
		assert.ok(labels.some(label => label.includes('Value · BOOL · In Out')), labels.join('\n'));
		await b.eval(`[...document.querySelectorAll('${picker} input')].forEach((input, index) => {
			input.value = ['W0.08', 'W0.09'][index];
			input.dispatchEvent(new Event('input', { bubbles: true }));
		})`);
		await reset(b);
		await clickAt(b, await center(b, `${picker} [type="submit"]`));
		assert.deepEqual(await opsPosted(b, edits, 1), [{
			type: 'omronEditRung', path: path + '.R[1]', version: 8,
			op: { type: 'insertFBCall', rung: 'END', cxtLine: 20,
				fb: { instance: 'Probe1', enable: 'W0.08', inputs: ['W0.09'], outputs: [] } }
		}]);

		const block = await center(b, byId('fb', feedback.instance));
		await b.dblclick(block.x, block.y);
		await waitUntil(() => b.eval(`!!document.querySelector('${picker} input')`));
		assert.deepEqual(await b.eval(`[...document.querySelectorAll('${picker} input')].map(input => input.value)`),
			['W0.00', 'W0.01']);
		await reset(b);
		await clickAt(b, await center(b, `${picker} [type="submit"]`));
		assert.deepEqual(await opsPosted(b, edits, 1), [{
			type: 'omronEditRung', path: path + '.R[0]', version: 8,
			op: { type: 'rebindFBCall', rung: 'Call', cxtLine: 10, fb: feedback }
		}]);

		await clickAt(b, await center(b, button));
		await esc(b);
		assert.equal(await b.eval(`document.querySelector('${picker}') !== null`), false);
		await clickAt(b, await center(b, button));
		await deliverModel(b, 9);
		assert.equal(await b.eval(`document.querySelector('${picker}') !== null`), false);
	});
});
