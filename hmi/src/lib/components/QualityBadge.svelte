<script lang="ts">
	// The badge a write control carries when its tag is not Good: the same
	// word and colour `ValueText` puts on a readout. It marks only; whether a
	// command may be sent is the controller's decision, so nothing is disabled.
	import { STATUS_META, valueStatus } from '../quality.js';
	import type { Quality } from '../types.js';

	let { quality = 'good' }: { quality?: Quality } = $props();

	const meta = $derived(STATUS_META[valueStatus({ quality })]);
</script>

{#if meta.degraded}
	<span class="qb" style="--q: {meta.token}" title={meta.description}>{meta.label.toUpperCase()}</span>
{/if}

<style>
	.qb {
		flex: none;
		font-size: var(--font-2xs);
		font-weight: var(--weight-eyebrow);
		letter-spacing: 0.06em;
		color: var(--q);
		border: 1px solid color-mix(in srgb, var(--q) 45%, var(--border));
		background: color-mix(in srgb, var(--q) var(--tint-strength), transparent);
		border-radius: var(--radius-pill);
		padding: 0 var(--space-1);
		line-height: 1.5;
		white-space: nowrap;
	}
</style>
