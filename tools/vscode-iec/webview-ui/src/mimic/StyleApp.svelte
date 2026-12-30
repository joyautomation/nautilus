<script lang="ts">
	// style.yaml as a page: the whole-project options beside the symbols that
	// take options, in each state, dark and light. It writes through the same
	// host feed as the mimic editor's Style section.
	import { onMount } from 'svelte';
	import { KIT_OPTIONS, PROJECT_OPTIONS } from '@joyautomation/nautilus-hmi';
	import type { StyleOption } from '@joyautomation/nautilus-hmi';
	import { postToHost } from './mimicState.svelte';
	import { registry } from './registry';
	import StyleRow from './StyleRow.svelte';
	import UserIsland from './UserIsland.svelte';
	import { setUserComponentDiagnostics, setUserComponentStatus } from './userComponentsState.svelte';
	import { editStyleValue, openStyleFile, setStyleMessage, style, styleCss, styledProps, valueAt } from './styleState.svelte';

	/** The states a kit symbol has props for. */
	const STATES: Record<string, [string, Record<string, unknown>][]> = {
		Pump: [['stopped', { running: false }], ['running', { running: true, speedPct: 60 }]],
		PeristalticPump: [['stopped', { running: false }], ['running', { running: true, speedPct: 60 }]],
		Motor: [['stopped', { speedPct: 0 }], ['running', { running: true, speedPct: 60 }]]
	};
	const symbols = $derived([...new Set([...Object.keys(KIT_OPTIONS), ...Object.keys(style.data?.components ?? {})])]);

	const raw = (o: StyleOption) => valueAt({ level: 'global', id: o.id });
	const set = (o: StyleOption, value: unknown) => editStyleValue({ level: 'global', id: o.id }, value);

	onMount(() => {
		const onMsg = (e: MessageEvent) => {
			const m = e.data;
			if (m?.type === 'mimicStyle') setStyleMessage(m);
			else if (m?.type === 'userComponentDiagnostics') {
				setUserComponentDiagnostics(m.diagnostics ?? []);
				setUserComponentStatus({ building: m.building });
			}
		};
		window.addEventListener('message', onMsg);
		postToHost({ type: 'styleReady' });
		return () => window.removeEventListener('message', onMsg);
	});

	$effect(() => {
		const css = styleCss('[data-naut-style]');
		if (!css) return;
		const el = document.createElement('style');
		el.textContent = css;
		document.head.append(el);
		return () => el.remove();
	});
</script>

<main>
	<section class="controls" aria-label="Whole project">
		<h2>Whole project</h2>
		{#each style.problems as p, i (i)}<p class="note problem">{p}</p>{/each}
		{#if style.data}
			{#if !style.file}
				<p class="note">No style file yet: add <code>style: style.yaml</code> to nautilus.yaml.</p>
			{/if}
			{#each PROJECT_OPTIONS as o (o.id)}
				<StyleRow {o} set={raw(o)} shown={raw(o) ?? o.default} value={o.default} from={raw(o) === undefined ? 'default' : 'whole project'} off={!style.file} onchange={(v) => set(o, v)} />
			{/each}
			{#if style.file}
				<p class="note">Saved to {style.file}: undo there, or reset a row here. <button class="link" onclick={openStyleFile}>Open as text</button></p>
			{/if}
		{/if}
		{#if style.check.length}
			<h2>naut check says</h2>
			<ul>
				{#each style.check as c, i (i)}<li class="note">{c}</li>{/each}
			</ul>
		{/if}
	</section>
	<div class="boards">
		{#each ['dark', 'light'] as const as theme (theme)}
			<section class="board" aria-label="{theme} symbols" data-theme={theme} data-naut-style>
				<h2>{theme}</h2>
				<div class="sample">
					<span>Lift station <b class="number">12.5 L/s</b></span>
					<span class="button">Start</span>
					{#each [['good', 'running'], ['warn', 'warning'], ['serious', 'serious'], ['crit', 'fault']] as [role, label] (role)}
						<span class="state"><i style="background: var(--{role})"></i>{label}</span>
					{/each}
				</div>
				{#each symbols as name (name)}
					{@const C = registry[name]}
					{#each STATES[name] ?? [['', {}]] as [state, props] (state)}
						<figure data-symbol={name} data-state={state}>
							{#if C}<C {...props} {...styledProps(name, undefined)} />{:else}<UserIsland {name} props={styledProps(name, undefined)} />{/if}
							<figcaption>{name} {state}</figcaption>
						</figure>
					{/each}
				{/each}
			</section>
		{/each}
	</div>
</main>

<style>
	main { display: flex; flex-wrap: wrap; align-items: flex-start; gap: 16px; padding: 12px; height: 100vh; overflow: auto; box-sizing: border-box; }
	h2 { margin: 0; font-size: 13px; width: 100%; }
	.controls { display: flex; flex-direction: column; gap: 10px; flex: 1 1 220px; max-width: 320px; min-width: 0; }
	.boards { display: flex; flex-wrap: wrap; gap: 12px; flex: 3 1 320px; min-width: 0; }
	.board { display: flex; flex-wrap: wrap; align-content: flex-start; gap: 16px; flex: 1 1 300px; min-width: 0; padding: 12px; border: 1px solid var(--nx-border); border-radius: 8px; background: var(--bg); color: var(--ink); }
	.sample { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-3, 10px); width: 100%; box-sizing: border-box; padding: var(--space-3, 10px); border: 1px solid var(--edge); border-radius: var(--radius); font-family: var(--font); font-size: var(--font-md, 0.9375rem); }
	.number { font-family: var(--mono); }
	.button { padding: 3px 12px; border: 1px solid var(--primary-border, var(--accent)); border-radius: var(--radius-sm, 6px); background: var(--primary-bg, var(--accent)); color: #fff; }
	.state { display: inline-flex; align-items: center; gap: 4px; }
	.state i { width: 10px; height: 10px; border-radius: 50%; }
	figure { margin: 0; display: flex; flex-direction: column; align-items: center; gap: 4px; }
	figcaption { font-size: 11px; color: var(--muted); }
	.note { margin: 0; font-size: 11px; color: var(--nx-muted); overflow-wrap: anywhere; }
	.problem { color: var(--nx-ink); }
	ul { margin: 0; padding-left: 16px; }
	.link { background: none; border: none; padding: 0; font-size: 11px; color: var(--vscode-textLink-foreground, #3794ff); cursor: pointer; }
</style>
