<script lang="ts">
	// An analog control loop's faceplate: value, setpoint and output as bars,
	// the mode switch, and the one entry the mode allows (the setpoint in
	// auto, the output in manual; in cascade neither). Each mode is one write,
	// and the controller's block keeps the output where it is across it.
	//
	// A role that may not write a tag sees that control disabled, and why
	// (#708; a convenience: the controller decides).
	import { deniedFor } from '../auth.svelte.js';
	import { hasTag, outsideLimits, tagValue } from '../asset.js';
	import type { MimicPanelLoop } from '../mimic.js';
	import { tagQuality } from '../quality.js';
	import type { Quality } from '../types.js';
	import WriteNumber from './WriteNumber.svelte';
	import QualityBadge from './QualityBadge.svelte';

	let {
		loop,
		tags = {},
		quality,
		write
	}: {
		loop: MimicPanelLoop;
		tags?: Record<string, unknown>;
		quality?: Record<string, Quality>;
		write?: (name: string, value: unknown) => Promise<string | null>;
	} = $props();

	const num = (t: string): number => {
		const v = tagValue(tags, t ?? '');
		const n = v && typeof v === 'object' && 'value' in v ? (v as { value: unknown }).value : v;
		return typeof n === 'number' ? n : Number.NaN;
	};

	const mode = $derived(num(loop.mode));
	const range = (t: string | undefined, d: number) => {
		const v = t ? num(t) : Number.NaN;
		return Number.isFinite(v) ? v : d;
	};
	const lo = $derived(range(loop.lo, 0));
	const hi = $derived(range(loop.hi, 100));
	const unit = $derived(loop.unit ?? '');
	const pct = (v: number, a: number, b: number) =>
		Number.isFinite(v) && b !== a ? Math.max(0, Math.min(100, ((v - a) / (b - a)) * 100)) : 0;
	const bars = $derived([
		{ id: 'pv', name: 'PV', tag: loop.pv, v: num(loop.pv), a: lo, b: hi, unit },
		{ id: 'sp', name: 'SP', tag: loop.sp, v: num(loop.sp), a: lo, b: hi, unit },
		{ id: 'cv', name: 'CV', tag: loop.out, v: num(loop.out), a: 0, b: 100, unit: '%' }
	]);
	const modes = [
		{ n: 0, name: 'Manual' },
		{ n: 1, name: 'Auto' },
		{ n: 2, name: 'Cascade' }
	];
	const denied = $derived(deniedFor('write', loop.mode));
	const noWrite = async () => 'This screen is read-only';
	let error = $state('');

	// An entry refuses what is outside its range: the input's own `min` and
	// `max` don't stop a typed number being written. A setpoint limit holds
	// only when the panel names its tag and it reads: the bars' 0..100 is a
	// guess about a panel's units, and would refuse a real setpoint. A limit
	// is read to 7 figures, what a REAL holds: a PLC's 99.9 arrives as
	// 99.9000015, and 99.9 typed is not below it.
	const limit = (t: string | undefined) => {
		const v = t ? num(t) : Number.NaN;
		return Number.isFinite(v) ? Number(v.toPrecision(7)) : undefined;
	};
	const ordered = (a?: number, b?: number): [number?, number?] =>
		a !== undefined && b !== undefined && a > b ? [b, a] : [a, b];
	const spRange = $derived(ordered(limit(loop.lo), limit(loop.hi)));
	// The output's limits as the PID block reads them: both 0 is 0..100, a
	// reversed pair is swapped. Unless both are named and read, nothing is
	// refused: the block may take what a guessed 0..100 would not.
	const outRange = $derived.by((): [number?, number?] => {
		const a = limit(loop.outLo);
		const b = limit(loop.outHi);
		if (a === undefined || b === undefined) return [undefined, undefined];
		return a === 0 && b === 0 ? [0, 100] : ordered(a, b);
	});
	const within = (min?: number, max?: number, u?: string) => async (name: string, v: number) =>
		outsideLimits(v, min, max, u) ?? (write ?? noWrite)(name, v);

	async function setMode(n: number) {
		if (denied || n === mode) return;
		error = (await (write ?? noWrite)(loop.mode, n)) ?? '';
	}
</script>

<div class="lp" role="group" aria-label="Control loop">
	<dl class="bars">
		{#each bars as b (b.id)}
			<dt>{b.name}</dt>
			<dd>
				<span class="track" aria-hidden="true"><span class="fill {b.id}" style:width="{pct(b.v, b.a, b.b)}%"></span></span>
				<span class="num">{Number.isFinite(b.v) ? b.v.toFixed(1) : '—'}</span>
				<span class="unit">{b.unit}</span>
				<QualityBadge quality={tagQuality(quality, b.tag ?? '')} />
			</dd>
		{/each}
	</dl>

	<QualityBadge quality={tagQuality(quality, loop.mode ?? '')} />
	<div class="modes" role="group" aria-label="Mode">
		{#each modes as m (m.n)}
			<button
				type="button"
				aria-pressed={mode === m.n}
				disabled={!!denied || !hasTag(tags, loop.mode)}
				title={denied || undefined}
				onclick={() => setMode(m.n)}>{m.name}</button
			>
		{/each}
	</div>
	{#if error}<p class="err" role="alert">{error}</p>{/if}

	{#if mode === 1}
		<WriteNumber
			tag={loop.sp}
			label="Setpoint (SP)"
			units={unit}
			value={num(loop.sp)}
			present={hasTag(tags, loop.sp)}
			quality={tagQuality(quality, loop.sp ?? '')}
			precision={1}
			step={1}
			min={spRange[0]}
			max={spRange[1]}
			write={within(...spRange, unit)}
		/>
	{:else if mode === 0}
		<WriteNumber
			tag={loop.manual}
			label="Output (CV)"
			units="%"
			value={num(loop.manual)}
			present={hasTag(tags, loop.manual)}
			quality={tagQuality(quality, loop.manual ?? '')}
			precision={1}
			step={1}
			min={outRange[0]}
			max={outRange[1]}
			write={within(...outRange, '%')}
		/>
	{:else if mode === 2}
		<p class="note">The setpoint comes from the controller above this one.</p>
	{/if}
</div>

<style>
	.lp {
		display: grid;
		gap: 10px;
	}
	.bars {
		display: grid;
		grid-template-columns: auto 1fr;
		align-items: center;
		gap: 8px 10px;
		margin: 0;
	}
	dt {
		font-weight: 700;
		color: var(--ink-2, #c3c2b7);
	}
	dd {
		display: grid;
		grid-template-columns: 1fr 4.5em 2.5em;
		align-items: center;
		gap: 8px;
		margin: 0;
	}
	.track {
		display: block;
		height: 10px;
		border-radius: 3px;
		background: var(--surface-2, #232321);
		border: 1px solid var(--border, #2a2a28);
		overflow: hidden;
	}
	.fill {
		display: block;
		height: 100%;
		background: var(--ink-2, #c3c2b7);
	}
	.fill.sp {
		background: var(--muted, #8b949e);
	}
	.num {
		text-align: right;
		font-family: var(--mono);
		font-variant-numeric: tabular-nums;
		font-weight: 650;
	}
	.unit {
		color: var(--muted, #8b949e);
	}
	/* a bar's badge under its number, the mode's above its buttons */
	dd :global(.qb) {
		grid-column: 1 / -1;
		justify-self: end;
	}
	.lp > :global(.qb) {
		justify-self: end;
	}
	.modes {
		display: grid;
		grid-template-columns: repeat(3, 1fr);
		gap: 4px;
	}
	.modes button {
		min-height: var(--tap, 40px);
		border: 1px solid var(--border, #2a2a28);
		border-radius: 6px;
		background: var(--surface-2, #232321);
		color: var(--ink, #e6e6e6);
		font: inherit;
		font-size: 0.875rem;
		cursor: pointer;
	}
	.modes button[aria-pressed='true'] {
		border-color: var(--ink, #e6e6e6);
		background: var(--ink-2, #c3c2b7);
		color: var(--bg, #0d0d0d);
		font-weight: 700;
	}
	.modes button:disabled {
		opacity: 0.45;
		cursor: default;
	}
	.err {
		margin: 0;
		color: var(--crit, #d03b3b);
		font-size: 0.875rem;
	}
	.note {
		margin: 0;
		font-size: 0.875rem;
		color: var(--ink-2, #c3c2b7);
	}
</style>
