import { describe, it, expect } from './harness.js';
import { KIT_OPTIONS, STYLE_KINDS, globalCss, optionSources, resolveOptions, type StyleData } from '../src/lib/style.js';
import shared from './style-cases.json';

/** Option ids a released kit has had. Dropping one orphans values in
 *  people's style.yaml, so it needs a change here, on purpose. */
const RELEASED: Record<string, string[]> = {
	Pump: ['running-as', 'body', 'outline-width', 'spin'],
	PeristalticPump: ['running-as', 'body', 'outline-width', 'spin'],
	Valve: ['open-as', 'body', 'outline-width', 'show-position'],
	Motor: ['running-as', 'body', 'outline-width', 'show-speed'],
	Tank: ['body', 'outline-width', 'show-scale'],
	Conveyor: ['running-as', 'body', 'outline-width', 'show-direction'],
	Loop: ['body', 'outline-width', 'show-setpoint']
};

describe('style: precedence', () => {
	for (const c of shared.cases) {
		it(c.name, () => {
			expect(resolveOptions(shared.data as StyleData, c.component, (c as { plant?: string }).plant)).toEqual(c.want);
		});
	}
	for (const c of shared.cases) {
		it(`${c.name}: where from`, () => {
			expect(optionSources(shared.data as StyleData, c.component, (c as { plant?: string }).plant)).toEqual(c.from);
		});
	}
	it('a component with no list has no options', () => {
		expect(resolveOptions(shared.data as StyleData, 'Heater', 'p101')).toBe(undefined);
	});
	it("a project's list replaces the kit's", () => {
		const data: StyleData = { global: { gloss: 2 }, components: { Pump: [{ id: 'gloss', ui: 'slider', min: 0, max: 1, default: 0 }] } };
		expect(resolveOptions(data, 'Pump')).toEqual({ gloss: 1 });
	});
	it('a slider out of limits is drawn at the nearest one', () => {
		expect(resolveOptions({ global: { 'outline-width': 99 } }, 'Pump')!['outline-width']).toBe(6);
		expect(resolveOptions({ global: { 'outline-width': 0 } }, 'Pump')!['outline-width']).toBe(1);
	});
});

describe('style: a colour default', () => {
	const list = (def: unknown): StyleData => ({ components: { Mixer: [{ id: 'body', ui: 'colour', default: def }] } });
	it('a bare hex draws', () => {
		expect(resolveOptions(list('#1a2B3c'), 'Mixer')).toEqual({ body: '#1a2B3c' });
	});
	it('as a value it is still set aside', () => {
		const data = { ...list('s1'), global: { body: '#1a2b3c' } };
		expect(resolveOptions(data, 'Mixer')).toEqual({ body: 'var(--s1, #3987e5)' });
	});
});

describe('style: lists', () => {
	it('every released option id is still there', () => {
		for (const [name, ids] of Object.entries(RELEASED)) {
			for (const id of ids) expect((KIT_OPTIONS[name] ?? []).some((o) => o.id === id)).toBe(true);
		}
	});
	it('every option asks for a control the kit knows', () => {
		for (const list of Object.values(KIT_OPTIONS)) {
			for (const o of list) expect((STYLE_KINDS as readonly string[]).includes(o.ui)).toBe(true);
		}
	});
});

describe('style: whole project', () => {
	it('nothing set writes nothing', () => {
		expect(globalCss({})).toBe('');
		expect(globalCss({ global: { font: 'house', 'text-size': 100, accent: 'accent', good: 'good' } })).toBe('');
	});
	it('fonts, sizes, spacing and corners go on :root', () => {
		const css = globalCss({ global: { font: 'system', 'text-size': 120, spacing: 110, corners: 4 } });
		expect(css.includes('--font: system-ui')).toBe(true);
		expect(css.includes('--font-2xs: 0.9rem;')).toBe(true);
		expect(css.includes('--space-unit: 0.3575rem;')).toBe(true);
		expect(css.includes('--radius: 4px;')).toBe(true);
	});
	it('a font file in the project is loaded from the data handed in', () => {
		const css = globalCss({ global: { 'number-font': 'f.woff2' }, fonts: { 'f.woff2': 'data:font/woff2;base64,AA' } });
		expect(css.includes("@font-face { font-family: 'naut-number-font'; src: url(\"data:font/woff2;base64,AA\")")).toBe(true);
		expect(css.includes("--mono: 'naut-number-font'")).toBe(true);
	});
	it('a pair sets each theme, dark before light, and the buttons follow the accent', () => {
		const css = globalCss({ global: { accent: { dark: '#111111', light: '#222222' }, warning: 's2' } });
		const dark = css.indexOf('--accent: #111111');
		const light = css.indexOf('--accent: #222222');
		expect(dark >= 0 && light > dark).toBe(true);
		expect(css.includes('--primary-bg:')).toBe(true);
		expect(css.includes('--warn: #c98500;')).toBe(true);
		expect(css.includes('--warn: #9c6a00;')).toBe(true);
	});
	it('roles that name each other still draw a colour', () => {
		const css = globalCss({ global: { good: 'crit', critical: 'good', accent: 'edge', outline: 'accent' } });
		for (const line of ['--good: #da6666;', '--crit: #0ca30c;', '--good: #c22f2f;', '--crit: #097709;', '--accent: #7a7973;', '--edge: #06b6d4;']) {
			expect(css.includes(line)).toBe(true);
		}
		expect(/--(good|crit|accent|edge): var\(/.test(css)).toBe(false);
	});
});

describe('style: on one element', () => {
	const set: StyleData = { global: { font: 'system', spacing: 110, accent: { dark: '#111111', light: '#222222' } } };
	const css = globalCss(set, '.canvas');
	it('touches nothing outside it', () => {
		expect(css.includes(':root')).toBe(false);
		for (const rule of css.split('\n')) {
			for (const sel of rule.split('{')[0].split(',')) expect(sel.trim().startsWith('.canvas')).toBe(true);
		}
	});
	it('follows the element\'s own theme', () => {
		expect(css.includes(".canvas[data-theme='light'], .canvas [data-theme='light'] { --accent: #222222;")).toBe(true);
	});
	it('works out again what the root worked out from a token', () => {
		expect(css.includes('--space-4: calc(var(--space-unit) * 4);')).toBe(true);
		expect(css.includes('font-family: var(--font);')).toBe(true);
	});
	it('unscoped is as it was', () => {
		expect(globalCss(set).includes('--space-4')).toBe(false);
		expect(globalCss(set).includes('font-family: var(--font);')).toBe(false);
	});
});
