import { describe, it, expect } from './harness.js';
import { editStyle, parseStyle } from '../src/lib/config/stylefile.js';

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

describe('style file edits', () => {
	const at = (level: 'global' | 'types' | 'equipment', name?: string) => ({ level, name, id: 'body' });
	const set = (text: string, level: 'global' | 'types' | 'equipment', name: string | undefined, value: unknown) =>
		editStyle(text, at(level, name), value);

	it('writes into a file with nothing in it, keeping its comments', () => {
		expect(set('', 'equipment', 'P101', 's1')).toBe('equipment:\n  P101: { body: s1 }\n');
		expect(set('# ours\n', 'global', undefined, 's1')).toBe('# ours\nglobal: { body: s1 }\n');
		expect(set('{}\n', 'types', 'Pump', 's1')).toBe('types:\n  Pump: { body: s1 }\n');
	});
	it('adds a level, a name or a key, and leaves the rest alone', () => {
		const file = 'global: { spin: true } # keep\ntypes:\n  Pump:\n    spin: false # and this\n';
		const got = set(file, 'equipment', 'P101', 's1')!;
		expect(got.startsWith(file)).toBe(true);
		expect(parseStyle(got)!.equipment).toEqual({ P101: { body: 's1' } });
		expect(parseStyle(set(file, 'types', 'Tank', 's1')!)!.types).toEqual({ Pump: { spin: false }, Tank: { body: 's1' } });
		expect(set(file, 'types', 'Pump', 's1')).toBe(file.replace('spin: false # and this', 'spin: false # and this\n    body: s1'));
	});
	it('finds a name whatever its case', () => {
		expect(set('equipment:\n  p101: { body: s2 }\n', 'equipment', 'P101', 's1')).toBe('equipment:\n  p101: { body: s1 }\n');
	});
	it('writes a pair, and into an empty or bare level', () => {
		const pair = { dark: '#111111', light: '#222222' };
		expect(parseStyle(set('equipment: {}\n', 'equipment', 'P1', pair)!)!.equipment).toEqual({ P1: { body: pair } });
		expect(parseStyle(set('equipment:\n', 'equipment', 'P1', 's1')!)!.equipment).toEqual({ P1: { body: 's1' } });
		expect(parseStyle(set('equipment:\n  P1:\n', 'equipment', 'P1', 's1')!)!.equipment).toEqual({ P1: { body: 's1' } });
	});
	it('a reset takes the key, and a map it leaves empty', () => {
		const file = 'global: { spin: true }\nequipment:\n  P101: { body: s1 }\n';
		expect(set(file, 'equipment', 'p101', undefined)).toBe('global: { spin: true }\n');
		const two = 'equipment:\n  P101: { body: s1, spin: true }\n  P102: { body: s1 }\n';
		expect(parseStyle(set(two, 'equipment', 'P101', undefined)!)!.equipment).toEqual({ P101: { spin: true }, P102: { body: 's1' } });
		expect(set(file, 'types', 'Pump', undefined)).toBe(file);
	});
	it('a file it cannot read is not edited', () => {
		expect(set('global: {', 'global', undefined, 's1')).toBe(undefined);
		expect(set('- a\n', 'global', undefined, 's1')).toBe(undefined);
	});
});
