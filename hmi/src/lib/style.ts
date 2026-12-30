// What a project set for the things its symbols and screens let it change:
// style.yaml, resolved. This is the one place a value is chosen; `naut check`
// (internal/hmistyle) only judges the file.
//
// A screen naut builds calls setStyle() once, before it mounts, with the
// file as JSON and what it needs to read it (StyleData).

import conveyorFile from './components/Conveyor.component.json';
import motorFile from './components/Motor.component.json';
import loopFile from './components/Loop.component.json';
import pumpFile from './components/Pump.component.json';
import peristalticFile from './components/PeristalticPump.component.json';
import tankFile from './components/Tank.component.json';
import valveFile from './components/Valve.component.json';
import projectFile from './project.options.json';
import roleFile from './roles.json';

/** One thing a symbol, or the whole project, lets a project change. */
export interface StyleOption {
	id: string;
	ui: string;
	name?: string;
	min?: number;
	max?: number;
	step?: number;
	of?: string[];
	default?: unknown;
	look?: string;
	files?: boolean;
	state?: boolean;
}

export interface StyleData {
	global?: Record<string, unknown>;
	/** By asset type name. */
	types?: Record<string, Record<string, unknown>>;
	/** By plant id. */
	equipment?: Record<string, Record<string, unknown>>;
	/** Each plant id's asset type. */
	plant?: Record<string, string>;
	/** Each asset type's base type, for a kind of another: the base's
	 *  values reach the kind, under its own. */
	bases?: Record<string, string>;
	/** A project's own option lists, by component: each replaces the kit's. */
	components?: Record<string, StyleOption[]>;
	/** The font files the values name, as data URLs. */
	fonts?: Record<string, string>;
}

/** The controls an option can ask for (internal/hmistyle Kinds). */
export const STYLE_KINDS = ['slider', 'colour', 'switch', 'choice'] as const;

const ROLE_HEX: Record<'dark' | 'light', Record<string, string>> = roleFile;

/** The colour roles a value can name (internal/hmistyle reads the same table). */
export const STYLE_ROLES = Object.keys(ROLE_HEX.dark);

/** The roles that mean something on a screen: only an option marked `state`
 *  may take one (internal/hmistyle stateRoles). */
export const STATE_ROLES = ['good', 'warn', 'serious', 'crit'];

export const KIT_OPTIONS: Record<string, StyleOption[]> = {
	Conveyor: conveyorFile.options as StyleOption[],
	Motor: motorFile.options as StyleOption[],
	Loop: loopFile.options as StyleOption[],
	Pump: pumpFile.options as StyleOption[],
	PeristalticPump: peristalticFile.options as StyleOption[],
	Tank: tankFile.options as StyleOption[],
	Valve: valveFile.options as StyleOption[]
};

export const PROJECT_OPTIONS = projectFile.options as StyleOption[];

/** A key's value in a map, case aside: plant ids and type names fold case. */
function find<T>(map: Record<string, T> | undefined, key: string): T | undefined {
	if (!map) return undefined;
	const want = key.toLowerCase();
	const hit = Object.keys(map).find((k) => k.toLowerCase() === want);
	return hit === undefined ? undefined : map[hit];
}

/** A colour value as CSS: a role follows dark and light by itself. */
function cssColour(v: unknown): string | undefined {
	if (typeof v === 'string') // the fallback is for a page without the kit's palette
		return STYLE_ROLES.includes(v) ? `var(--${v}, ${ROLE_HEX.dark[v]})` : undefined;
	const pair = v as { dark?: unknown; light?: unknown } | null;
	const hex = /^#[0-9a-fA-F]{6}$/;
	if (!pair || typeof pair !== 'object') return undefined;
	const { dark, light } = pair;
	if (typeof dark !== 'string' || typeof light !== 'string' || !hex.test(dark) || !hex.test(light)) return undefined;
	return `light-dark(${light}, ${dark})`;
}

/** What a value draws, or undefined when its option can't take it (it is
 *  set aside, and the next value down is drawn). */
function take(o: StyleOption, v: unknown): unknown {
	switch (o.ui) {
		case 'slider':
			if (typeof v !== 'number' || !Number.isFinite(v)) return undefined;
			return Math.min(o.max ?? v, Math.max(o.min ?? v, v));
		case 'switch':
			return typeof v === 'boolean' ? v : undefined;
		case 'choice':
			if (typeof v !== 'string') return undefined;
			if (o.of?.includes(v)) return v;
			return o.files && /\.(woff2?|ttf|otf)$/i.test(v) && !v.includes('://') ? v : undefined;
		case 'colour':
			return cssColour(v);
	}
	return undefined;
}

/** An option's own default. A list may give a colour as one bare hex, which
 *  a value in style.yaml can't. */
function takeDefault(o: StyleOption): unknown {
	const v = o.default;
	if (o.ui === 'colour' && typeof v === 'string' && /^#[0-9a-fA-F]{6}$/.test(v)) return v;
	return take(o, v);
}

/** Where a drawn value came from. */
export type OptionSource = 'default' | 'global' | 'base' | 'type' | 'equipment';

function resolve(data: StyleData, component: string, plant?: string) {
	const list = data.components?.[component] ?? KIT_OPTIONS[component];
	if (!list?.length) return undefined;
	const type = plant ? find(data.plant, plant) : undefined;
	const base = type ? find(data.bases, type) : undefined;
	const layers: [OptionSource, Record<string, unknown> | undefined][] = [
		['global', data.global],
		['base', base ? find(data.types, base) : undefined],
		['type', type ? find(data.types, type) : undefined],
		['equipment', plant ? find(data.equipment, plant) : undefined]
	];
	const values: Record<string, unknown> = {};
	const sources: Record<string, OptionSource> = {};
	for (const o of list) {
		let value = takeDefault(o);
		let source: OptionSource = 'default';
		for (const [from, layer] of layers) {
			const v = layer && Object.hasOwn(layer, o.id) ? take(o, layer[o.id]) : undefined;
			if (v !== undefined) [value, source] = [v, from];
		}
		values[o.id] = value;
		sources[o.id] = source;
	}
	return { values, sources };
}

/**
 * The values one piece of equipment draws with: the kit's default, then
 * `global`, then `types` (its asset type's base, then the type itself), then
 * `equipment` (its plant id),
 * the most specific winning option by option. Undefined when its component
 * has no options.
 */
export function resolveOptions(
	data: StyleData,
	component: string,
	plant?: string
): Record<string, unknown> | undefined {
	return resolve(data, component, plant)?.values;
}

/** Which level each of resolveOptions()'s values came from, for an editor. */
export function optionSources(
	data: StyleData,
	component: string,
	plant?: string
): Record<string, OptionSource> | undefined {
	return resolve(data, component, plant)?.sources;
}

const SYSTEM_FONT = "system-ui, -apple-system, 'Segoe UI', sans-serif";
const SYSTEM_MONO = "ui-monospace, 'SF Mono', 'Cascadia Mono', monospace";

/** Which palette role each project colour sets. */
const ROLE_OF: Record<string, string> = {
	accent: 'accent', outline: 'edge', background: 'bg',
	good: 'good', warning: 'warn', serious: 'serious', critical: 'crit'
};

const TYPE_SCALE: [string, number][] = [
	['--font-2xs', 0.75], ['--font-xs', 0.8125], ['--font-sm', 0.875], ['--font-md', 0.9375], ['--font-lg', 1.25]
];

/** The whole-project values as CSS over the theme's tokens; '' when the
 *  project set none of them. With a `scope` selector they apply to that
 *  element and what is in it only (an editor's canvas), its theme the
 *  element's own data-theme. A @font-face can't be scoped. */
export function globalCss(data: StyleData, scope?: string): string {
	const set: Record<string, unknown> = {};
	for (const o of PROJECT_OPTIONS) {
		const v = data.global?.[o.id];
		if (v === undefined || v === o.default) continue;
		const got = take(o, v);
		if (got !== undefined) set[o.id] = o.ui === 'colour' ? v : got;
	}
	const root: string[] = [];
	const themed: Record<'dark' | 'light', string[]> = { dark: [], light: [] };
	const faces: string[] = [];
	const font = (id: string, token: string, fallback: string) => {
		const v = set[id] as string | undefined;
		if (v === undefined) return;
		const url = data.fonts?.[v];
		if (v === 'system') root.push(`${token}: ${fallback};`);
		else if (url) {
			faces.push(`@font-face { font-family: 'naut-${id}'; src: url("${url}"); font-display: swap; }`);
			root.push(`${token}: 'naut-${id}', ${fallback};`);
		}
	};
	font('font', '--font', SYSTEM_FONT);
	font('number-font', '--mono', SYSTEM_MONO);
	const size = set['text-size'] as number | undefined;
	if (size !== undefined) for (const [token, rem] of TYPE_SCALE) root.push(`${token}: ${(rem * size) / 100}rem;`);
	const spacing = set.spacing as number | undefined;
	if (spacing !== undefined) root.push(`--space-unit: ${(0.325 * spacing) / 100}rem;`);
	const corners = set.corners as number | undefined;
	if (corners !== undefined) root.push(`--radius: ${corners}px;`, `--radius-sm: ${corners * 0.6}px;`);
	for (const [id, role] of Object.entries(ROLE_OF)) {
		const v = set[id];
		if (v === undefined) continue;
		for (const theme of ['dark', 'light'] as const) {
			// A role name is that role as the kit ships it, never var(): two
			// roles naming each other would be a cycle that blanks both.
			const colour = typeof v === 'string' ? ROLE_HEX[theme][v] : (v as Record<string, string>)[theme];
			themed[theme].push(`--${role}: ${colour};`);
			if (id === 'accent') {
				// the buttons follow the accent
				themed[theme].push(
					'--primary-bg: color-mix(in srgb, var(--accent) 60%, black);',
					'--primary-border: color-mix(in srgb, var(--accent) 75%, black);',
					'--primary-hover: color-mix(in srgb, var(--accent) 70%, black);'
				);
			}
		}
	}
	// what the root worked out from a token is worked out again on the scope
	if (scope) {
		if (set.font !== undefined) root.push('font-family: var(--font);');
		if (spacing !== undefined)
			for (const n of [1, 2, 3, 4, 6, 8]) root.push(`--space-${n}: calc(var(--space-unit) * ${n});`);
	}
	const block = (selector: string, lines: string[]) => (lines.length ? `${selector} { ${lines.join(' ')} }` : '');
	return [
		...faces,
		block(scope ?? ':root', root),
		// palette.css declares the roles on any [data-theme] element, so
		// the project's colours go on the same ones; light after dark
		block(
			scope ? `${scope}, ${scope} [data-theme='dark']` : ":root, :root[data-theme='dark'], [data-theme='dark']",
			themed.dark
		),
		block(
			scope
				? `${scope}[data-theme='light'], ${scope} [data-theme='light']`
				: ":root[data-theme='light'], [data-theme='light']",
			themed.light
		)
	]
		.filter(Boolean)
		.join('\n');
}

let current: StyleData = {};

/** Sets the project's style, once, before the screens mount. */
export function setStyle(data: StyleData): void {
	current = data;
	if (typeof document === 'undefined') return;
	const css = globalCss(data);
	if (!css) return;
	const el = document.createElement('style');
	el.id = 'nautilus-style';
	el.textContent = css;
	document.head.append(el);
}

/** resolveOptions() over the style the screen was built with. */
export function optionsFor(component: string, plant?: string): Record<string, unknown> | undefined {
	return resolveOptions(current, component, plant);
}
