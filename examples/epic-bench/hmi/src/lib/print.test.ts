// Print redraws when its key changes: the same lettering made again is the
// same key, a changed text, colour, plate or size is another.
//
//	npm test
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { printKey, type Ink } from './print.ts';

const ink = (): Ink[] => [{ text: '23.0 °C', x: 3, y: 10.6, size: 5, color: '#ffffff', weight: 650 }];
const plate = () => ({ fill: 'rgba(22,22,21,0.94)', radius: 2 });

test('a new array with the same lettering is the same key', () => {
	assert.equal(printKey(54, 20, ink(), 14, plate()), printKey(54, 20, ink(), 14, plate()));
	assert.equal(printKey(54, 20, ink(), 14), printKey(54, 20, ink(), 14, undefined));
});

test('a changed text, colour, position, plate, size or resolution is another key', () => {
	const base = printKey(54, 20, ink(), 14, plate());
	const changed = (f: (i: Ink[]) => void) => {
		const i = ink();
		f(i);
		return printKey(54, 20, i, 14, plate());
	};
	assert.notEqual(changed((i) => (i[0].text = '23.1 °C')), base);
	assert.notEqual(changed((i) => (i[0].color = '#fab219')), base);
	assert.notEqual(changed((i) => (i[0].x = 4)), base);
	assert.notEqual(changed((i) => i.push({ text: 'x', x: 0, y: 0, size: 1 })), base);
	assert.notEqual(printKey(54, 20, ink(), 14, { ...plate(), fill: '#000' }), base);
	assert.notEqual(printKey(54, 20, ink(), 14), base);
	assert.notEqual(printKey(55, 20, ink(), 14, plate()), base);
	assert.notEqual(printKey(54, 20, ink(), 16, plate()), base);
});
