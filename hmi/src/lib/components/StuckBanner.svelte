<script lang="ts">
	// A task that is not completing its scan (#2098), on every screen while the
	// frame lists it. Put it at the top of the page. Nothing otherwise, and it
	// goes when a frame no longer lists the task.
	import { stuckLines } from '../stuck.js';
	import type { NautilusFrame } from '../types.js';

	let { frame }: { frame: Pick<NautilusFrame, 'stuck'> | null | undefined } = $props();

	const lines = $derived(stuckLines(frame?.stuck));
</script>

{#if lines.length}
	<div class="stuck-banner" role="alert">
		{#each lines as line (line)}<div>{line}</div>{/each}
	</div>
{/if}

<style>
	.stuck-banner {
		padding: 6px 16px;
		font-size: var(--font-xs, 0.85rem);
		font-weight: 600;
		background: color-mix(in srgb, var(--q-stale, #d98c00) 22%, var(--surface, transparent));
		color: var(--ink);
		border-bottom: 1px solid var(--q-stale, #d98c00);
	}
</style>
