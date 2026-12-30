<script lang="ts">
	// Belt conveyor seen from the side: a feed chute over the tail pulley and
	// a discharge chute under the head. A conveyor is a symbol, so it keeps
	// its shape when resized. Pipes meet the chutes' mouths (`data-part="feed"`
	// and `data-part="discharge"`), so `dir` moves the ports with the drawing.
	// Nothing moves: the fill says running.
	import type { MimicLook } from '../mimic.js';

	let {
		running = false,
		fault = false,
		dir = 'right',
		label = '',
		width = 160,
		height,
		look = 'isa101',
		options = {}
	}: {
		/** The belt is moving. */
		running?: boolean;
		/** Tripped or failed: the belt takes the fault colour. */
		fault?: boolean;
		/** The way the belt carries: `right` or `left`. */
		dir?: 'right' | 'left';
		label?: string;
		width?: number;
		height?: number;
		look?: MimicLook;
		/** The project's style values (Conveyor.component.json); unset keys
		 *  draw the kit's own. */
		options?: Record<string, unknown>;
	} = $props();

	const uid = `cnv${Math.random().toString(36).slice(2, 8)}`;

	// drawn in a 160 x 90 space, scaled to the box and centred in it
	let w = $derived(Math.max(1, width));
	let h = $derived(Math.max(1, height ?? (width * 90) / 160));
	let k = $derived(Math.min(w / 160, h / 90));

	// the drawing carries to the right; `left` mirrors the x of each part
	let left = $derived(dir === 'left');
	let x = $derived((v: number) => (left ? 160 - v : v));

	let real = $derived(look === 'realistic');
	let on = $derived(running && !fault);
	let body = $derived((options.body as string | undefined) ?? 'var(--surface-2, #232321)');
	let solid = $derived(
		options['running-as'] === 'state colour' ? 'var(--eq-state-run, #0ca30c)' : 'var(--ink-2, #c3c2b7)'
	);
	let belt = $derived(
		fault ? 'var(--eq-state-fault, #d03b3b)' : real ? `url(#${uid}-rubber)` : running ? solid : body
	);
	// chutes and pulleys: `body` is the ISA-101 look's alone
	let metal = $derived(real ? `url(#${uid}-steel)` : body);
	// the arrow sits on the belt, so it follows the belt's fill
	let ink = $derived(fault || real ? '#ffffff' : running ? 'var(--bg, #0d0d0d)' : 'var(--ink-2, #c3c2b7)');
	let edge = $derived(real ? '#2e3134' : 'var(--edge, #7a7973)');
	let outline = $derived((options['outline-width'] as number | undefined) ?? 3);
	let arrow = $derived(options['show-direction'] !== false);
</script>

<svg
	viewBox="0 0 {w} {h}"
	width={w}
	height={h}
	role="img"
	aria-label={`Conveyor ${label}: ${fault ? 'faulted' : running ? 'running' : 'stopped'}`}
>
	{#if real}
		<defs>
			<linearGradient id="{uid}-steel" x1="0" y1="0" x2="0" y2="1">
				<stop offset="0" stop-color="#dfe2e5" />
				<stop offset="0.55" stop-color="#9a9ea3" />
				<stop offset="1" stop-color="#6a6d71" />
			</linearGradient>
			<linearGradient id="{uid}-rubber" x1="0" y1="0" x2="0" y2="1">
				<stop offset="0" stop-color="#5a5e63" />
				<stop offset="1" stop-color="#26292c" />
			</linearGradient>
		</defs>
	{/if}

	<g transform="translate({(w - 160 * k) / 2} {(h - 90 * k) / 2}) scale({k})">
		<!-- feed chute over the tail, discharge chute under the head -->
		<path data-part="feed" d="M {x(14)} 4 H {x(46)} L {x(38)} 26 H {x(22)} Z" fill={metal} stroke={edge} stroke-width={outline / 2} stroke-linejoin="round" />
		<path data-part="discharge" d="M {x(134)} 58 H {x(150)} L {x(156)} 72 H {x(128)} Z" fill={metal} stroke={edge} stroke-width={outline / 2} stroke-linejoin="round" />

		<rect class="belt" x="12" y="28" width="136" height="32" rx="16" fill={belt} stroke={edge} stroke-width={outline} />
		{#each [28, 132] as cx (cx)}
			<circle {cx} cy="44" r="9" fill={metal} stroke={edge} stroke-width={outline / 2} />
		{/each}
		{#if arrow}
			<path class="direction" d="M {x(62)} 41 H {x(86)} V 35 L {x(100)} 44 L {x(86)} 53 V 47 H {x(62)} Z" fill={ink} />
		{/if}

		<!-- status lamp: colour for a normal state is the realistic look's,
		     not ISA-101's (there the solid belt says "running") -->
		{#if real}
			<circle cx={x(80)} cy="14" r="5" fill={fault ? 'var(--eq-state-fault, #d03b3b)' : on ? 'var(--good, #0ca30c)' : '#3a3d40'} stroke="#2e3134" />
		{/if}

		{#if label}
			<text x="80" y="85" text-anchor="middle" font-size="12" font-weight="600" fill="var(--ink-2, #c3c2b7)">{label}</text>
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
	.belt {
		transition: fill 0.25s linear;
	}
</style>
