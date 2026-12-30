// The project's style as the canvas draws it: the host's facts
// (styleFeed.ts) with the values read from the style file's current text.

import { globalCss, resolveOptions, type StyleData } from '@joyautomation/nautilus-hmi';
import { editStyle, parseStyle, type StyleAt, type StyleValues } from '@joyautomation/nautilus-hmi/config';
import { postToHost } from './mimicState.svelte';

export const style = $state({
	data: null as StyleData | null,
	/** The style file's text and the manifest's name for it. */
	text: '',
	file: '',
	/** What naut check says about the saved file. */
	check: [] as string[],
	/** Why nothing, or not everything, is drawn. */
	problems: [] as string[]
});

/** The last values that read: a file half typed keeps the canvas as it was. */
let values: StyleValues = {};

export function setStyleMessage(m: {
	facts?: Omit<StyleData, keyof StyleValues> & { style: string; check?: string[]; problems?: string[] };
	text?: string;
	problem?: string;
}): void {
	style.text = m.text ?? '';
	style.file = m.facts?.style ?? '';
	style.check = m.facts?.check ?? [];
	style.problems = m.problem ? [m.problem] : (m.facts?.problems ?? []);
	values = parseStyle(style.text) ?? values;
	style.data = m.facts
		? { ...values, plant: m.facts.plant, bases: m.facts.bases, components: m.facts.components, fonts: m.facts.fonts }
		: null;
}

/** What the file has at one place, spelled however it spells the name. */
export function valueAt(at: StyleAt): unknown {
	const level = at.level === 'global' ? style.data?.global : style.data?.[at.level];
	let map = level as Record<string, unknown> | undefined;
	if (map && at.level !== 'global') {
		const key = Object.keys(map).find((k) => k.toLowerCase() === at.name!.toLowerCase());
		map = key === undefined ? undefined : (map[key] as Record<string, unknown>);
	}
	return map?.[at.id];
}

/** Writes one value (undefined takes it out). Drawn at once; the host
 *  refuses it if the file moved on, and sends what it has instead. */
export function editStyleValue(at: StyleAt, value: unknown): void {
	const next = editStyle(style.text, at, value);
	if (next === undefined) {
		postToHost({ type: 'mimicError', msg: `${style.file} can't be edited here: fix it in the file first` });
		return;
	}
	if (next === style.text) return;
	postToHost({ type: 'styleEdit', base: style.text, text: next });
	style.text = next;
	values = parseStyle(next) ?? values;
	if (style.data) style.data = { ...style.data, global: values.global, types: values.types, equipment: values.equipment };
}

export const openStyleFile = () => postToHost({ type: 'openStyle' });
export const askStyleOption = (component: string, kit: boolean) => postToHost({ type: 'askStyleOption', component, kit });
export const openStylePage = () => postToHost({ type: 'openStylePage' });

/** The `options` prop one piece of equipment draws with. */
export function styledProps(component: string, plant: string | undefined): { options?: Record<string, unknown> } {
	const options = style.data ? resolveOptions(style.data, component, plant) : undefined;
	// the kit's symbols draw their own defaults without a style, the same
	return options ? { options } : {};
}

/** The whole-project values, for what is inside `scope` only. */
export function styleCss(scope: string): string {
	return style.data ? globalCss(style.data, scope) : '';
}
