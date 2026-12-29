// The values of a style.yaml, from its text: an editor draws with what is in
// its buffer, saved or not. `naut check` judges the file; this only reads it.

import { parse } from 'yaml';
import type { StyleData } from '../style.js';

export type StyleValues = Pick<StyleData, 'global' | 'types' | 'equipment'>;

const isMap = (v: unknown): v is Record<string, unknown> =>
	typeof v === 'object' && v !== null && !Array.isArray(v);

/** Undefined when the text isn't YAML, or isn't a map. A section or an entry
 *  that isn't a map is left out. */
export function parseStyle(text: string): StyleValues | undefined {
	let doc: unknown;
	try {
		doc = parse(text);
	} catch {
		return undefined;
	}
	if (doc === null) return {};
	if (!isMap(doc)) return undefined;
	const entries = (v: unknown) =>
		isMap(v)
			? (Object.fromEntries(Object.entries(v).filter(([, m]) => isMap(m))) as Record<
					string,
					Record<string, unknown>
				>)
			: undefined;
	return {
		global: isMap(doc.global) ? doc.global : undefined,
		types: entries(doc.types),
		equipment: entries(doc.equipment)
	};
}
