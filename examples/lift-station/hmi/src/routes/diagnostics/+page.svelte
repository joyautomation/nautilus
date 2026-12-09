<script lang="ts">
	// Diagnostics: how the station and the controller are doing over time.
	// The level trend (kept by the app's client from the moment it
	// connected, so it already has history when you arrive), the field
	// drivers, the scan timing of every task, and, on a controller with an
	// auth: block, the audit journal (who did what, for a role with audit).
	import { Trend, DriverStatusPanel, ScanDiagnostics, AuditTable, currentAuth } from '@joyautomation/nautilus-hmi';
	import { rt, levelBuf } from '$lib/client.svelte';
</script>

<svelte:head><title>Lift Station · Diagnostics</title></svelte:head>

<div class="scroll">
	<div class="page">
		<section class="card">
			<h2>Wet-well level · LIT-101</h2>
			<Trend series={[{ name: 'Level', color: 'var(--s1)', points: levelBuf.points }]} unit="%" yMin={0} yMax={100} height={200} />
		</section>

		<section class="card">
			<h2>Field drivers</h2>
			<DriverStatusPanel drivers={rt.frame?.drivers ?? []} />
		</section>

		<section class="card wide">
			<h2>Scan diagnostics</h2>
			{#if rt.frame}
				<ScanDiagnostics scan={rt.frame.scan} />
			{:else}
				<p class="muted">Waiting for the controller…</p>
			{/if}
		</section>

		{#if currentAuth()?.me?.auth}
			<section class="card wide">
				<h2>Audit journal</h2>
				<AuditTable />
			</section>
		{/if}
	</div>
</div>

<style>
	.scroll {
		position: absolute;
		inset: 0;
		overflow-y: auto;
	}
	.page {
		max-width: 1100px;
		margin: 0 auto;
		padding: 20px 24px 48px;
		display: grid;
		/* minmax(0, …): a wide table inside a card scrolls or stacks in the
		   card instead of widening the column past the window. */
		grid-template-columns: minmax(0, 1fr);
		gap: 16px;
	}
	/* A wide window gets two columns, so the whole page fits the window and
	   an operator doesn't scroll to read it: the trend beside the drivers,
	   the scan timing and the journal across both. */
	@media (min-width: 1200px) {
		.page {
			max-width: 1800px;
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		.wide {
			grid-column: 1 / -1;
		}
	}
	@media (max-width: 600px) {
		.page {
			padding: 12px 12px 32px;
		}
	}
	.card {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius, 10px);
		padding: 16px;
	}
	h2 {
		font-size: 0.78rem;
		font-weight: 700;
		letter-spacing: 0.07em;
		text-transform: uppercase;
		color: var(--muted);
		margin: 0 0 0.7rem;
	}
	.muted {
		color: var(--muted);
		margin: 0;
	}
</style>
