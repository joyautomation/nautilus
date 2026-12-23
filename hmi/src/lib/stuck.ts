// A task that is not completing its scan (`frame.stuck`, #2098) stops writing
// its values, and they stay on screen looking live. This says so: a line per
// task for the page banner, and the STALE indication for that task's locals.
// Pure, so both rules are tested (tests/stuck.test.ts).
import type { NautilusFrame, Quality } from './types.js';

/** `HH:MM:SS` of an epoch-ms time, in the viewer's own time zone. */
export function clockTime(ms: number): string {
	const d = new Date(ms);
	return [d.getHours(), d.getMinutes(), d.getSeconds()].map((n) => String(n).padStart(2, '0')).join(':');
}

/** One banner line per stuck task; empty when every task scans. */
export function stuckLines(stuck: NautilusFrame['stuck']): string[] {
	return (stuck ?? []).map(
		(t) =>
			`Task ${t.task} is not completing its scan since ${clockTime(t.sinceMs)}: values it writes are not updating` +
			// The main task also reads the inputs and evaluates the alarms.
			(t.task === 'main' ? ', and neither are inputs and project alarms' : '')
	);
}

/** What to pass `ValueText` for a local of one task. */
export interface LocalStatus {
	quality: Quality;
	/** How old the locals are. Absent when live, or when the controller never read them. */
	ageMs?: number;
}

/**
 * The status of the locals of `task`. The frame does not say which task a
 * local belongs to, so the caller does.
 *
 * ```svelte
 * <ValueText value={rt.frame?.locals?.Integral as number} {...rt.localStatus('main')} />
 * ```
 *
 * The age counts from `localsMs`, when the locals were read, and not from
 * `sinceMs`, when the scan hung: they can be much older than the hang.
 */
export function localStatus(
	frame: Pick<NautilusFrame, 'ts' | 'stuck'> | null | undefined,
	task = 'main'
): LocalStatus {
	const t = frame?.stuck?.find((s) => s.task === task);
	if (!frame || !t) return { quality: 'good' };
	if (t.localsMs === undefined) return { quality: 'stale' };
	return { quality: 'stale', ageMs: frame.ts - t.localsMs };
}
