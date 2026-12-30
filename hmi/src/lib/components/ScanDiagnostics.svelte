<script lang="ts">
	// PLC runtime diagnostics panel: stat tiles, scan-time and period
	// sparklines, scan-time distribution, and the last scan's phase breakdown
	// (input read → logic execute → output write). Feed it `frame.scan` from
	// the nautilus stream and it renders the whole story of the scan loop.
	import Sparkline from './Sparkline.svelte';
	import Histogram from './Histogram.svelte';
	import StatusPill from './StatusPill.svelte';
	import type { ScanStats } from '../types.js';
	import { schedPlacement, schedVerdict } from '../sched.js';

	let { scan }: { scan: ScanStats } = $props();

	const fmt = (v: number, digits = 1) => (isFinite(v) ? v.toFixed(digits) : '—');
	// A microsecond quantity with whichever unit keeps it readable.
	const fmtUs = (us: number | undefined) => {
		if (us == null || !isFinite(us)) return '—';
		return us >= 1000 ? (us / 1000).toFixed(2) + ' ms' : us.toFixed(us >= 100 ? 0 : 1) + ' µs';
	};
	// Lateness is cumulative since start; an older runtime omits it.
	let late = $derived(scan.lateness);
	let latePct = $derived(late && scan.count ? (100 * late.late) / scan.count : 0);
	// Thread placement, when asked for: "cpu 3 · fifo 50", flagged when
	// the OS refused it (REFUSED: running unpinned at normal priority) or
	// the priority was withdrawn mid-run (DEMOTED, by the priority guard).
	const sched = schedPlacement;

	// Phase widths as fractions of the last scan (logic is µs — usually a sliver).
	let phases = $derived.by(() => {
		const exec = scan.execUs / 1000;
		const total = scan.readMs + exec + scan.writeMs || 1;
		return {
			read: (scan.readMs / total) * 100,
			exec: Math.max((exec / total) * 100, 0.5),
			write: (scan.writeMs / total) * 100
		};
	});
</script>

<div class="diag">
	<div class="tiles">
		<div class="tile">
			<span class="label">scan target</span>
			<span class="value">{fmt(scan.targetMs, 0)}<small>ms</small></span>
		</div>
		<div class="tile">
			<span class="label">last scan</span>
			<span class="value">{fmt(scan.lastMs)}<small>ms</small></span>
		</div>
		<div class="tile">
			<span class="label">average</span>
			<span class="value">{fmt(scan.avgMs)}<small>ms</small></span>
		</div>
		<div class="tile">
			<span class="label">min / max</span>
			<span class="value">{fmt(scan.minMs)} / {fmt(scan.maxMs)}<small>ms</small></span>
		</div>
		<div class="tile">
			<span class="label">period jitter</span>
			<span class="value">{fmt(scan.jitterMs, 2)}<small>ms</small></span>
		</div>
		<div class="tile">
			<span class="label">scan count</span>
			<span class="value">{scan.count.toLocaleString()}</span>
		</div>
		{#if late}
			<!-- Wake-up timing: how late each scan STARTED against its period,
			     cumulative — the soft-real-time view beside the live sparklines. -->
			<div class="tile">
				<span class="label">late scans — &gt; {fmtUs(late.thresholdMs * 1000)}</span>
				<span class="value"
					>{late.late.toLocaleString()}<small>{latePct.toFixed(2)}%</small>{#if late.missed}<small
							class="bad">{late.missed.toLocaleString()} missed</small
						>{/if}</span
				>
			</div>
			<div class="tile">
				<span class="label">p99 lateness</span>
				<span class="value">{fmtUs(late.p99Us)}</span>
			</div>
			<div class="tile">
				<span class="label">max lateness</span>
				<span class="value">{fmtUs(late.maxUs)}</span>
			</div>
		{/if}
	</div>

	<div class="charts">
		<div class="chart">
			<span class="label">scan time — last {(scan.recent ?? []).length} scans</span>
			<Sparkline values={scan.recent ?? []} yMin={0} height={56} endIndex={scan.count} windowSize={180} />
		</div>
		<div class="chart">
			<span class="label">scan period — target {fmt(scan.targetMs, 0)} ms</span>
			<Sparkline
				values={scan.periods ?? []}
				color="var(--s2)"
				height={56}
				endIndex={scan.count}
				windowSize={180}
			/>
		</div>
		<div class="chart">
			<span class="label">scan time distribution</span>
			<Histogram counts={scan.histogram ?? []} />
		</div>
		{#if late}
			<div class="chart">
				<span class="label">
					lateness distribution — &lt; {fmtUs(late.bucketsUs[0])} to ≥ {fmtUs(late.bucketsUs.at(-1))}, log
				</span>
				<Histogram counts={late.histogram} />
			</div>
		{/if}
	</div>

	{#if scan.tasks?.length}
		<!-- Tasks: the resource runs more than one program. Main leads (it
		     owns field I/O); additional tasks compute at their own rates. -->
		<div class="tasks">
			<span class="label">tasks</span>
			<!-- the table is wider than a phone: it scrolls here, by keyboard too -->
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div class="scroll" role="region" aria-label="tasks" tabindex="0">
			<table>
				<thead>
					<tr><th>task</th><th class="num">target</th><th class="num">last</th><th class="num">scans</th><th class="num">late</th><th class="num">p99 late</th><th class="num">max late</th><th class="num">faults</th><th>last error</th></tr>
				</thead>
				<tbody>
					<tr>
						<td
							>main{#if sched(scan.sched)}
								<small class:bad={!!scan.sched?.error} title={scan.sched?.error}
									>{sched(scan.sched)}{schedVerdict(scan.sched) ? ' ' + schedVerdict(scan.sched) : ''}</small
								>{/if}</td
						>
						<td class="num">{fmt(scan.targetMs, 0)} ms</td>
						<td class="num">{fmt(scan.lastMs, 2)} ms</td>
						<td class="num">{scan.count.toLocaleString()}</td>
						<td class="num">{(late?.late ?? 0).toLocaleString()}</td>
						<td class="num">{fmtUs(late?.p99Us)}</td>
						<td class="num">{fmtUs(late?.maxUs)}</td>
						<td class="num" class:bad={scan.logicErrors > 0}>{scan.logicErrors}</td>
						<td class="err"></td>
					</tr>
					{#each scan.tasks as t (t.name)}
						<tr>
							<td
								>{t.name}{#if sched(t.sched)}
									<small class:bad={!!t.sched?.error} title={t.sched?.error}
										>{sched(t.sched)}{schedVerdict(t.sched) ? ' ' + schedVerdict(t.sched) : ''}</small
									>{/if}</td
							>
							<td class="num">{fmt(t.targetMs, 0)} ms</td>
							<td class="num">{fmt(t.lastMs, 2)} ms</td>
							<td class="num">{t.count.toLocaleString()}</td>
							<td class="num">{(t.lateness?.late ?? 0).toLocaleString()}</td>
							<td class="num">{fmtUs(t.lateness?.p99Us)}</td>
							<td class="num">{fmtUs(t.lateness?.maxUs)}</td>
							<td class="num" class:bad={t.logicErrors > 0}>{t.logicErrors}</td>
							<td class="err">{t.logicErrors > 0 ? (t.lastError ?? '') : ''}</td>
						</tr>
					{/each}
				</tbody>
			</table>
			</div>
		</div>
	{/if}

	<div class="phase">
		<span class="label">last scan phase breakdown</span>
		<div class="bar" role="img" aria-label="phase breakdown: input read, logic execute, output write">
			<span class="read" style="width: {phases.read}%"></span>
			<span class="exec" style="width: {phases.exec}%"></span>
			<span class="write" style="width: {phases.write}%"></span>
		</div>
		<div class="legend">
			<span><i class="read"></i>input read <b>{fmt(scan.readMs, 2)} ms</b></span>
			<span><i class="exec"></i>logic execute <b>{fmt(scan.execUs, 0)} µs</b></span>
			<span><i class="write"></i>output write <b>{fmt(scan.writeMs, 2)} ms</b></span>
			<span class="pillbox">
				<StatusPill
					kind={scan.ioHealthy ? 'good' : 'critical'}
					label={scan.ioHealthy
						? `I/O healthy · ${scan.ioErrors} errors`
						: (scan.lastIOError ?? 'I/O fault')}
				/>
			</span>
		</div>
	</div>
</div>

<style>
	.diag {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: 14px;
	}
	.label {
		display: block;
		font-size: var(--font-2xs);
		font-weight: 600;
		letter-spacing: 0.06em;
		text-transform: uppercase;
		color: var(--muted);
		margin-bottom: 4px;
	}
	.tiles {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
		gap: 10px;
	}
	.tile {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius, 8px);
		padding: 10px 12px;
	}
	.value {
		font-size: var(--font-lg);
		font-weight: 650;
		font-family: var(--mono);
		color: var(--ink);
	}
	.value small {
		font-size: var(--font-2xs);
		color: var(--muted);
		margin-left: 2px;
	}
	.charts {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
		gap: 10px;
	}
	.chart {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius, 8px);
		padding: 10px 12px;
	}
	.phase {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius, 8px);
		padding: 10px 12px;
	}
	.bar {
		display: flex;
		height: 14px;
		border-radius: 7px;
		overflow: hidden;
		background: var(--surface-2);
	}
	.bar .read { background: var(--s1); }
	.bar .exec { background: var(--warn); }
	.bar .write { background: var(--s2); }
	.legend {
		display: flex;
		flex-wrap: wrap;
		gap: 14px;
		align-items: center;
		margin-top: 8px;
		font-size: var(--font-2xs);
		color: var(--ink-2);
	}
	.legend i {
		display: inline-block;
		width: 10px;
		height: 10px;
		border-radius: 3px;
		margin-right: 5px;
		vertical-align: -1px;
	}
	.legend i.read { background: var(--s1); }
	.legend i.exec { background: var(--warn); }
	.legend i.write { background: var(--s2); }
	.legend b {
		font-family: var(--mono);
		font-weight: 600;
	}
	.pillbox {
		margin-left: auto;
	}
	.tasks {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius, 8px);
		padding: 10px 12px;
	}
	.scroll {
		overflow-x: auto;
	}
	.tasks table {
		width: 100%;
		border-collapse: collapse;
		font-size: var(--font-2xs);
	}
	.tasks th {
		text-align: left;
		font-weight: 600;
		color: var(--muted);
		padding: 4px 8px;
		border-bottom: 1px solid var(--border);
	}
	.tasks td {
		padding: 4px 8px;
		font-family: var(--mono);
		color: var(--ink-2);
		border-bottom: 1px solid var(--border);
	}
	.tasks tr:last-child td {
		border-bottom: none;
	}
	.tasks th.num,
	.tasks td.num {
		text-align: right;
	}
	.tasks td.num {
		white-space: nowrap;
	}
	.tasks td.bad {
		color: var(--crit, #e5484d);
		font-weight: 700;
	}
	.tasks td.err {
		color: var(--muted);
		font-family: var(--sans, inherit);
	}
</style>
