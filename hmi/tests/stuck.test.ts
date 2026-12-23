import { describe, expect, it } from './harness.js';
import { emptyDelta, mergeDelta } from '../src/lib/delta.js';
import { valueStatus } from '../src/lib/quality.js';
import { clockTime, localStatus, stuckLines } from '../src/lib/stuck.js';

// Built from local-time parts, so the text is the same in every time zone.
const since = new Date(2026, 11, 22, 9, 5, 7).getTime();
const hung = { task: 'main', sinceMs: since, localsMs: since - 4000 };
const frame = { ts: since + 6000, stuck: [hung] };

describe('the stuck-task banner', () => {
	it('names each task and the time its scan hung', () => {
		expect(clockTime(since)).toBe('09:05:07');
		expect(stuckLines([hung, { task: 'slow', sinceMs: since, late: true }])).toEqual([
			'Task main is not completing its scan since 09:05:07: values it writes are not updating, and neither are inputs and project alarms',
			'Task slow is not completing its scan since 09:05:07: values it writes are not updating'
		]);
	});

	it('says nothing on an ordinary frame', () => {
		expect(stuckLines(undefined)).toEqual([]);
		expect(stuckLines([])).toEqual([]);
	});

	it('clears on the next delta frame that lists no task', () => {
		const state = emptyDelta();
		type F = { seq: number; tags: Record<string, unknown>; stuck?: typeof frame.stuck };
		const first = mergeDelta<F>(state, { seq: 1, tags: {}, stuck: [hung] }).frame;
		expect(stuckLines(first?.stuck).length).toBe(1);
		const next = mergeDelta<F>(state, { seq: 2, tags: {} }).frame;
		expect(stuckLines(next?.stuck).length).toBe(0);
	});
});

describe("a stuck task's locals", () => {
	it('are stale on a stuck frame, as old as their last read', () => {
		expect(localStatus(frame)).toEqual({ quality: 'stale', ageMs: 10000 });
		expect(valueStatus(localStatus(frame))).toBe('stale');
	});

	it('are good on an ordinary frame, and with no frame', () => {
		expect(localStatus({ ts: since })).toEqual({ quality: 'good' });
		expect(localStatus(null)).toEqual({ quality: 'good' });
		expect(valueStatus(localStatus({ ts: since }))).toBe('good');
	});

	it('stay live for a task that still runs', () => {
		expect(localStatus(frame, 'slow')).toEqual({ quality: 'good' });
		const other = { ts: frame.ts, stuck: [{ ...hung, task: 'slow' }] };
		expect(localStatus(other)).toEqual({ quality: 'good' });
		expect(localStatus(other, 'slow').quality).toBe('stale');
	});

	it('are stale with no age when nobody had read them', () => {
		expect(localStatus({ ts: frame.ts, stuck: [{ task: 'main', sinceMs: since }] })).toEqual({ quality: 'stale' });
	});
});
