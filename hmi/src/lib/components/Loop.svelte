<script lang="ts">
	// A control loop as its instrument bubble: the circle with a line across
	// (an instrument in the control room), the value above the line, the mode
	// below it (M, A or C) and the output along the bottom. It is a symbol, so
	// it keeps its shape when resized; no pipe meets it, so it has no ports.
	import type { MimicLook } from '../mimic.js';

	let {
		pv = Number.NaN,
		sp = Number.NaN,
		outPct = 0,
		mode = Number.NaN,
		fault = false,
		label = '',
		width = 90,
		height,
		look = 'isa101',
		options = {}
	}: {
		pv?: number;
		sp?: number;
		outPct?: number;
		/** 0 manual, 1 auto, 2 cascade. */
		mode?: number;
		/** An alarm of the loop's: a heavy ring in the fault colour. */
		fault?: boolean;
		label?: string;
		width?: number;
		height?: number;
		look?: MimicLook;
		/** The project's style values (Loop.component.json); unset keys draw
		 *  the kit's own. */
		options?: Record<string, unknown>;
	} = $props();

	const uid = `lp${Math.random().toString(36).slice(2, 8)}`;

	// drawn in a 90 x 90 space, scaled to the box and centred in it
	let w = $derived(Math.max(1, width));
	let h = $derived(Math.max(1, height ?? width));
	let k = $derived(Math.min(w, h) / 90);

	let real = $derived(look === 'realistic');
	let body = $derived((options.body as string | undefined) ?? 'var(--surface-2, #232321)');
	let frame = $derived(real ? `url(#${uid}-face)` : body);
	let ink = $derived(real ? '#15181b' : 'var(--ink, #e6e6e6)');
	let edge = $derived(real ? '#2e3134' : 'var(--edge, #7a7973)');
	// an alarm is a heavy ring, so the figures keep the theme's ink and stay readable
	let ring = $derived(fault ? 'var(--eq-state-fault, #d03b3b)' : edge);
	let outline = $derived((options['outline-width'] as number | undefined) ?? 3);
	let showSp = $derived(options['show-setpoint'] !== false);
	// as the block reads it: below 1 is manual, 2 is cascade
	let letter = $derived(!Number.isFinite(mode) ? '—' : mode < 1 ? 'M' : mode === 2 ? 'C' : 'A');
	let word = $derived({ M: 'manual', A: 'auto', C: 'cascade' }[letter] ?? 'mode unknown');
	let fmt = (v: number) => (Number.isFinite(v) ? (Math.abs(v) >= 100 ? v.toFixed(0) : v.toFixed(1)) : '—');
	let percent = $derived(Math.max(0, Math.min(100, Number.isFinite(outPct) ? outPct : 0)));
</script>

<svg
	viewBox="0 0 {w} {h}"
	width={w}
	height={h}
	role="img"
	aria-label={`Loop ${label}: ${fmt(pv)}, setpoint ${fmt(sp)}, ${word}${fault ? ', in alarm' : ''}`}
>
	{#if real}
		<defs>
			<linearGradient id="{uid}-face" x1="0" y1="0" x2="0" y2="1">
				<stop offset="0" stop-color="#f1f2f3" />
				<stop offset="1" stop-color="#b9bcc0" />
			</linearGradient>
		</defs>
	{/if}

	<g transform="translate({(w - 90 * k) / 2} {(h - 90 * k) / 2}) scale({k})">
		<circle class="frame" cx="45" cy="35" r="32" fill={frame} stroke={ring} stroke-width={fault ? Math.max(5, outline + 2) : outline} />
		<line x1="13" y1="40" x2="77" y2="40" stroke={edge} stroke-width={outline / 2} />
		<text class="pv" x="45" y="37" text-anchor="middle" font-size="16" font-weight="700" fill={ink}>{fmt(pv)}</text>
		<text class="mode" x="45" y="58" text-anchor="middle" font-size="14" font-weight="700" fill={ink}>{letter}</text>
		{#if showSp}
			<text class="sp" x="45" y="18" text-anchor="middle" font-size="12" fill={ink}>{fmt(sp)}</text>
		{/if}

		<!-- output bar -->
		<rect x="17" y="71" width="56" height="6" rx="2" fill="var(--surface-2, #232321)" stroke={edge} stroke-width="1" />
		<rect data-part="out" x="17" y="71" width={(56 * percent) / 100} height="6" rx="2" fill="var(--ink-2, #c3c2b7)" />

		{#if label}
			<text x="45" y="88" text-anchor="middle" font-size="12" font-weight="600" fill="var(--ink-2, #c3c2b7)">{label}</text>
		{/if}
	</g>
</svg>

<style>
	/* `width` stays a real attribute, but the rendered box also shrinks under
	   a narrower parent instead of overflowing it. */
	svg {
		max-width: 100%;
		height: auto;
	}
	.frame {
		transition: fill 0.25s linear;
	}
</style>
