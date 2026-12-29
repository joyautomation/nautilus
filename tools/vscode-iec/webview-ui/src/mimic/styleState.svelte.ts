// The project's style as the canvas draws it: the host's facts
// (styleFeed.ts) with the values read from the style file's current text.

import { globalCss, resolveOptions, type StyleData } from '@joyautomation/nautilus-hmi';
import { parseStyle, type StyleValues } from '@joyautomation/nautilus-hmi/config';

export const style = $state({
	data: null as StyleData | null,
	/** The style file's text and the manifest's name for it. */
	text: '',
	file: '',
	/** Why nothing, or not everything, is drawn. */
	problems: [] as string[]
});

/** The last values that read: a file half typed keeps the canvas as it was. */
let values: StyleValues = {};

export function setStyleMessage(m: {
	facts?: Omit<StyleData, keyof StyleValues> & { style: string; problems?: string[] };
	text?: string;
	problem?: string;
}): void {
	style.text = m.text ?? '';
	style.file = m.facts?.style ?? '';
	style.problems = m.problem ? [m.problem] : (m.facts?.problems ?? []);
	values = parseStyle(style.text) ?? values;
	style.data = m.facts
		? { ...values, plant: m.facts.plant, components: m.facts.components, fonts: m.facts.fonts }
		: null;
}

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
