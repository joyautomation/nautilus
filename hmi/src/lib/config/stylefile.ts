// The values of a style.yaml, from its text: an editor draws with what is in
// its buffer, saved or not. `naut check` judges the file; this only reads it.

import { parse } from 'yaml';
import type { StyleData } from '../style.js';
import { patch, renderFlow, type Path } from './yamlpatch.js';
import type { Json } from './schema.js';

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

export interface StyleAt {
	level: 'global' | 'types' | 'equipment';
	/** The asset type or plant id; none for `global`. */
	name?: string;
	/** The option. */
	id: string;
}

/**
 * The file's text with one value set, or with `value` undefined taken out
 * (and any map that leaves empty). Comments and layout stay. Undefined when
 * the file can't be edited, which includes one that doesn't parse.
 */
export function editStyle(text: string, at: StyleAt, value: unknown): string | undefined {
	if (!parseStyle(text)) return undefined;
	try {
		const doc = (parse(text) ?? {}) as Record<string, unknown>;
		const path: string[] = [at.level, ...(at.level === 'global' ? [] : [at.name!]), at.id];
		// the file's own spelling of a name: ids and type names fold case
		let here: unknown = doc;
		let found = 0;
		for (; found < path.length && isMap(here); found++) {
			const want = path[found].toLowerCase();
			const key: string | undefined = Object.hasOwn(here, path[found])
				? path[found]
				: Object.keys(here).find((k) => k.toLowerCase() === want);
			if (key === undefined) break;
			path[found] = key;
			here = here[key];
		}
		if (value === undefined) {
			if (found < path.length) return text;
			let depth = path.length;
			let parent = doc as unknown;
			const chain = path.map((k) => (parent = (parent as Record<string, unknown>)[k]));
			// climb while this key is the only one in its map
			while (depth > 1 && Object.keys(chain[depth - 2] as object).length === 1) depth--;
			if (depth === 1 && Object.keys(doc).length === 1) return withoutTopKey(text, path[0]);
			return patch(text, [{ op: 'delete', path: path.slice(0, depth) }]);
		}
		// what is missing below the deepest key there is goes in as one value
		const nest = (from: number): Json =>
			from === path.length ? (value as Json) : { [path[from]]: nest(from + 1) };
		if (found === path.length) return patch(text, [{ op: 'set', path, value: value as Json }]);
		const holder = found === 0 ? doc : path.slice(0, found).reduce<unknown>((m, k) => (m as Record<string, unknown>)[k], doc);
		if (isMap(holder) && Object.keys(holder).length) {
			return patch(text, [{ op: 'set', path: path.slice(0, found + 1) as Path, value: nest(found + 1) }]);
		}
		// an empty or bare map is written whole; an empty file has none
		if (found > 0) return patch(text, [{ op: 'set', path: path.slice(0, found), value: nest(found) }]);
		const lines = text.replace(/^\s*\{\s*\}\s*$/m, '').replace(/\n*$/, '');
		const head =
			at.level === 'global'
				? `global: ${renderFlow(nest(1))}`
				: `${at.level}:\n  ${renderFlow(nest(1)).slice(2, -2)}`;
		return (lines ? lines + '\n' : '') + head + '\n';
	} catch {
		return undefined;
	}
}

/** The file without its only top-level key: patch() keeps a map non-empty. */
function withoutTopKey(text: string, key: string): string {
	const lines = text.split('\n');
	const start = lines.findIndex((l) => l.startsWith(`${key}:`));
	if (start < 0) return text;
	let end = start + 1;
	while (end < lines.length && /^[ \t]+\S/.test(lines[end])) end++;
	lines.splice(start, end - start);
	return lines.join('\n');
}
