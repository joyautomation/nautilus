<script lang="ts">
	// The inspector's Style section: what this symbol lets the project change,
	// written to style.yaml for this piece of equipment or for every one of
	// its asset type. Each row says where its value comes from.
	import { KIT_OPTIONS, optionSources, resolveOptions } from '@joyautomation/nautilus-hmi';
	import type { MimicEquipment, StyleOption } from '@joyautomation/nautilus-hmi';
	import StyleRow from './StyleRow.svelte';
	import { askStyleOption, editStyleValue, openStyleFile, openStylePage, style, valueAt } from './styleState.svelte';

	let { eq, onlink }: { eq: MimicEquipment; onlink: (plant: string | null) => void } = $props();

	const data = $derived(style.data);
	const options = $derived<StyleOption[]>(data?.components?.[eq.component] ?? KIT_OPTIONS[eq.component] ?? []);
	const type = $derived(eq.plant ? data?.plant?.[eq.plant.toLowerCase()] : undefined);
	// the type this one is a kind of, whose values reach it
	const base = $derived(type ? Object.entries(data?.bases ?? {}).find(([k]) => k.toLowerCase() === type.toLowerCase())?.[1] : undefined);
	let wantEvery = $state(false);
	const every = $derived(wantEvery && type !== undefined);
	const at = $derived(
		every ? ({ level: 'types', name: type! } as const) : eq.plant ? ({ level: 'equipment', name: eq.plant } as const) : undefined
	);
	const values = $derived(data ? (resolveOptions(data, eq.component, eq.plant) ?? {}) : {});
	const sources = $derived(data ? (optionSources(data, eq.component, eq.plant) ?? {}) : {});
	const FROM = { default: 'default', global: 'whole project', equipment: 'this one' } as const;
	const from = (o: StyleOption) => {
		const s = sources[o.id];
		return s === 'type' ? `every ${type}` : s === 'base' ? `every ${base}` : s ? FROM[s] : '';
	};
	const off = $derived(!style.file || !at);
	// the kit's symbol has to be copied into the project before it can change
	const kit = $derived(Boolean(KIT_OPTIONS[eq.component]));

	const set = (o: StyleOption, value: unknown) => at && editStyleValue({ ...at, id: o.id }, value);

	/** The value as the file has it at the level being edited, else what draws. */
	const raw = (o: StyleOption) => (at ? valueAt({ ...at, id: o.id }) : undefined);
	/** What the row shows, as style.yaml spells it: a colour's resolved value
	 *  is CSS, so an inherited one is read from the level it came from. */
	const shown = (o: StyleOption) => {
		const own = raw(o);
		const from = sources[o.id];
		if (own !== undefined || !from || from === 'default') return own ?? o.default;
		const level = from === 'type' || from === 'base' ? { level: 'types' as const, name: (from === 'type' ? type : base)! } : from === 'equipment' ? { level: from, name: eq.plant! } : { level: from };
		return valueAt({ ...level, id: o.id }) ?? o.default;
	};
</script>

{#if options.length || style.problems.length}
	<section class="style" aria-label="Style">
		<h4>Style</h4>
		{#each style.problems as p, i (i)}
			<p class="note problem">{p}</p>
		{/each}
		{#if data && options.length}
			{#if !style.file}
				<p class="note">No style file yet: add <code>style: style.yaml</code> to nautilus.yaml.</p>
			{/if}
			<div class="field">
				<span>plant equipment</span>
				<input
					class="nx-input"
					data-kind="equipment-plant"
					list="nx-plant-ids"
					placeholder="not linked"
					value={eq.plant ?? ''}
					onchange={(e) => onlink(e.currentTarget.value.trim() || null)}
				/>
				<datalist id="nx-plant-ids">
					{#each Object.keys(data.plant ?? {}) as id (id)}<option value={id}></option>{/each}
				</datalist>
			</div>
			{#if !eq.plant}
				<p class="note">Link it to plant equipment to style this one, or every one of its type.</p>
			{/if}
			<div class="scope" role="radiogroup" aria-label="What a change styles">
				<button class="nx-input" role="radio" aria-checked={!every} class:active={!every} onclick={() => (wantEvery = false)}>This one</button>
				<button
					class="nx-input"
					role="radio"
					aria-checked={every}
					class:active={every}
					disabled={type === undefined}
					title={type === undefined ? 'Its plant equipment has no asset type' : ''}
					onclick={() => (wantEvery = true)}>Every {type ?? 'of a type'}</button
				>
			</div>
			{#each options as o (o.id)}
				<StyleRow {o} set={raw(o)} shown={shown(o)} value={values[o.id]} from={from(o)} {off} onchange={(v) => set(o, v)} />
			{/each}
			<button class="nx-input ask" onclick={() => askStyleOption(eq.component, kit)}>Ask for another option…</button>
			{#if kit}
				<p class="note">Asking copies {eq.component} into your project: naut stops updating it.</p>
			{/if}
			{#if style.file}
				<p class="note">Saved to {style.file}: undo there, or reset a row here. <button class="link" onclick={openStyleFile}>Open {style.file}</button> <button class="link" onclick={openStylePage}>Whole project…</button></p>
			{/if}
		{/if}
	</section>
{/if}

<style>
	.style { display: flex; flex-direction: column; gap: 8px; border-top: 1px solid var(--nx-border); padding-top: 8px; }
	h4 { margin: 0; font-size: 12px; color: var(--nx-ink); }
	.note { margin: 0; font-size: 11px; color: var(--nx-muted); overflow-wrap: anywhere; }
	.problem { color: var(--nx-ink); }
	.field { display: grid; grid-template-columns: minmax(0, 1fr); gap: 3px; }
	.field > span { font-size: 11px; color: var(--nx-muted); }
	.scope { display: flex; flex-wrap: wrap; gap: 4px; }
	.scope button.active { outline: 1px solid var(--vscode-focusBorder, #007fd4); }
	.ask { align-self: flex-start; cursor: pointer; }
	.link { background: none; border: none; padding: 0; font-size: 11px; color: var(--vscode-textLink-foreground, #3794ff); cursor: pointer; }
</style>
