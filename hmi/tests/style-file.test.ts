import { describe, it, expect } from './harness.js';
import { parseStyle } from '../src/lib/config/stylefile.js';

describe('style file text', () => {
	it('reads the three levels', () => {
		const got = parseStyle('global: { spacing: 110 }\ntypes:\n  Pump: { spin: false }\nequipment:\n  P101: { body: s1 } # a note\n');
		expect(got).toEqual({ global: { spacing: 110 }, types: { Pump: { spin: false } }, equipment: { P101: { body: 's1' } } });
	});
	it('an empty file says nothing', () => {
		expect(parseStyle('')).toEqual({});
	});
	it('a file half typed is no values, not an empty set', () => {
		expect(parseStyle('global: {')).toBe(undefined);
		expect(parseStyle('- a')).toBe(undefined);
	});
	it('a level that is no map is left out', () => {
		expect(parseStyle('types: 3\nequipment: { P1: 4, P2: { spin: true } }\n')!.equipment).toEqual({ P2: { spin: true } });
		expect(parseStyle('types: 3\n')!.types).toBe(undefined);
	});
});
