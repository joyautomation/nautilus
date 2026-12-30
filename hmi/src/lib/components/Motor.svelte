<script lang="ts">
	// Electric motor: the frame with its terminal box, feet and shaft, an M in
	// the middle and, where a drive reports one, the speed under it. A motor is a symbol,
	// so it keeps its shape when resized. No pipe meets it, so it has no
	// ports. Nothing turns: the fill says running.
	import type { MimicLook } from '../mimic.js';

	let {
		running = false,
		speedPct,
		fault = false,
		label = '',
		width = 90,
		height,
		look = 'isa101',
		options = {}
	}: {
		running?: boolean;
		/** A drive's speed; with none (a contactor-started motor) no speed is
		 *  drawn, whatever the show-speed option says. */
		speedPct?: number;
		/** Tripped or failed: the frame takes the fault colour. */
		fault?: boolean;
		label?: string;
		width?: number;
		height?: number;
		look?: MimicLook;
		/** The project's style values (Motor.component.json); unset keys draw
		 *  the kit's own. */
		options?: Record<string, unknown>;
	} = $props();

	const uid = `mtr${Math.random().toString(36).slice(2, 8)}`;

	// drawn in a 90 x 90 space, scaled to the box and centred in it
	let w = $derived(Math.max(1, width));
	let h = $derived(Math.max(1, height ?? width));
	let k = $derived(Math.min(w, h) / 90);

	let real = $derived(look === 'realistic');
	let on = $derived(running && !fault);
	let body = $derived((options.body as string | undefined) ?? 'var(--surface-2, #232321)');
	let solid = $derived(
		options['running-as'] === 'state colour' ? 'var(--eq-state-run, #0ca30c)' : 'var(--ink-2, #c3c2b7)'
	);
	let frame = $derived(
		fault ? 'var(--eq-state-fault, #d03b3b)' : real ? `url(#${uid}-steel)` : running ? solid : body
	);
	// terminal box, feet and shaft: `body` is the ISA-101 look's alone
	let metal = $derived(real ? '#9a9ea3' : body);
	// the letter and speed sit on the frame, so they follow its fill
	let ink = $derived(fault ? '#ffffff' : real ? '#15181b' : running ? 'var(--bg, #0d0d0d)' : 'var(--ink-2, #c3c2b7)');
	let edge = $derived(real ? '#2e3134' : 'var(--edge, #7a7973)');
	let outline = $derived((options['outline-width'] as number | undefined) ?? 3);
	let speed = $derived(speedPct !== undefined && options['show-speed'] !== false);
	let percent = $derived(Math.max(0, Math.min(100, speedPct ?? 0)).toFixed(0));
</script>

<svg
	viewBox="0 0 {w} {h}"
	width={w}
	height={h}
	role="img"
	aria-label={`Motor ${label}: ${fault ? 'faulted' : running ? 'running' : 'stopped'}`}
>
	{#if real}
		<defs>
			<linearGradient id="{uid}-steel" x1="0" y1="0" x2="0" y2="1">
				<stop offset="0" stop-color="#dfe2e5" />
				<stop offset="0.55" stop-color="#9a9ea3" />
				<stop offset="1" stop-color="#6a6d71" />
			</linearGradient>
		</defs>
	{/if}

	<g transform="translate({(w - 90 * k) / 2} {(h - 90 * k) / 2}) scale({k})">
		<!-- terminal box, feet and shaft -->
		<rect x="30" y="4" width="24" height="12" rx="2" fill={metal} stroke={edge} stroke-width={outline / 2} />
		<path d="M 20 70 L 26 56 H 58 L 64 70 Z" fill={metal} stroke={edge} stroke-width={outline / 2} stroke-linejoin="round" />
		<rect data-part="shaft" x="68" y="36" width="18" height="8" fill={metal} stroke={edge} stroke-width={outline / 2} />

		<circle class="frame" cx="42" cy="40" r="28" fill={frame} stroke={edge} stroke-width={outline} />
		<text x="42" y={speed ? 42 : 48} text-anchor="middle" font-size="22" font-weight="700" fill={ink}>M</text>
		{#if speed}
			<text class="speed" x="42" y="58" text-anchor="middle" font-size="14" fill={ink}>{percent}%</text>
		{/if}

		<!-- status lamp: colour for a normal state is the realistic look's,
		     not ISA-101's (there the solid frame says "running") -->
		{#if real}
			<circle cx="74" cy="14" r="5" fill={fault ? 'var(--eq-state-fault, #d03b3b)' : on ? 'var(--good, #0ca30c)' : '#3a3d40'} stroke="#2e3134" />
		{/if}

		{#if label}
			<text x="42" y="85" text-anchor="middle" font-size="12" font-weight="600" fill="var(--ink-2, #c3c2b7)">{label}</text>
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
