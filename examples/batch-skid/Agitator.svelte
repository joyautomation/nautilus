<script lang="ts">
	// Top-entry mixer: motor, gearbox shaft and impeller. It has no ports, as
	// no pipe meets it. The motor fills and the blades turn while it runs.
	// The project's own component, not part of the kit.
	let { running = false, label = '', width = 70 }: { running?: boolean; label?: string; width?: number } = $props();

	const line = 'var(--edge, #7a7973)';
	const fill = $derived(running ? 'var(--ink-2, #c3c2b7)' : 'var(--surface-2, #232321)');
	const blade = $derived(running ? 'var(--ink-2, #c3c2b7)' : 'var(--muted, #898781)');
</script>

<svg viewBox="0 0 70 92" {width} height={(width * 92) / 70} role="img" aria-label={`Agitator ${label}: ${running ? 'running' : 'stopped'}`}>
	<rect x="21" y="2" width="28" height="24" rx="4" {fill} stroke={line} stroke-width="2" />
	<line x1="35" y1="26" x2="35" y2="62" stroke={line} stroke-width="4" />
	<g class:spin={running} fill={blade}>
		<ellipse cx="22" cy="64" rx="13" ry="5" />
		<ellipse cx="48" cy="64" rx="13" ry="5" />
		<circle cx="35" cy="64" r="4" />
	</g>
	{#if label}
		<text x="35" y="88" text-anchor="middle" font-size="12" font-weight="600" fill="var(--ink-2, #c3c2b7)">{label}</text>
	{/if}
</svg>

<style>
	svg {
		max-width: 100%;
		height: auto;
	}
	/* a turning impeller seen from the side: its width swings */
	.spin {
		transform-origin: 35px 64px;
		animation: turn 0.8s ease-in-out infinite alternate;
	}
	@keyframes turn {
		to {
			transform: scaleX(0.3);
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.spin {
			animation: none;
		}
	}
</style>
