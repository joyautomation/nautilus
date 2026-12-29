<script lang="ts">
	// The inspector's Style section: what this symbol lets the project change,
	// written to style.yaml for this piece of equipment or for every one of
	// its asset type. Each row says where its value comes from.
	import { KIT_OPTIONS, STATE_ROLES, STYLE_KINDS, STYLE_ROLES, optionSources, resolveOptions } from '@joyautomation/nautilus-hmi';
	import type { MimicEquipment, StyleOption } from '@joyautomation/nautilus-hmi';
	import { editStyleValue, openStyleFile, style, valueAt } from './styleState.svelte';

	let { eq, onlink }: { eq: MimicEquipment; onlink: (plant: string | null) => void } = $props();

	const data = $derived(style.data);
	const options = $derived<StyleOption[]>(data?.components?.[eq.component] ?? KIT_OPTIONS[eq.component] ?? []);
	const type = $derived(eq.plant ? data?.plant?.[eq.plant.toLowerCase()] : undefined);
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
		return s === 'type' ? `every ${type}` : s ? FROM[s] : '';
	};
	const off = $derived(!style.file || !at);

	const set = (o: StyleOption, value: unknown) => at && editStyleValue({ ...at, id: o.id }, value);

	/** The value as the file has it at the level being edited, else what draws. */
	const raw = (o: StyleOption) => (at ? valueAt({ ...at, id: o.id }) : undefined);
	/** What the row shows, as style.yaml spells it: a colour's resolved value
	 *  is CSS, so an inherited one is read from the level it came from. */
	const shown = (o: StyleOption) => {
		const own = raw(o);
		const from = sources[o.id];
		if (own !== undefined || !from || from === 'default') return own ?? o.default;
		const level = from === 'type' ? { level: 'types' as const, name: type! } : from === 'equipment' ? { level: from, name: eq.plant! } : { level: from };
		return valueAt({ ...level, id: o.id }) ?? o.default;
	};
	const roles = (o: StyleOption) => STYLE_ROLES.filter((r) => o.state || !STATE_ROLES.includes(r));
	const pair = (v: unknown) => (typeof v === 'object' && v ? (v as { dark?: string; light?: string }) : undefined);
	const HEX = /^#[0-9a-fA-F]{6}$/;
	const colourChoice = (o: StyleOption) => {
		const v = shown(o);
		if (pair(v)) return 'custom';
		return typeof v === 'string' && !HEX.test(v) ? v : '';
	};
	const hexOf = (o: StyleOption, theme: 'dark' | 'light') => {
		const v = shown(o);
		const h = typeof v === 'string' ? v : pair(v)?.[theme];
		return h && HEX.test(h) ? h.toLowerCase() : '#808080';
	};
	function setRole(o: StyleOption, role: string) {
		set(o, role === 'custom' ? { dark: hexOf(o, 'dark'), light: hexOf(o, 'light') } : role);
	}
	const setHex = (o: StyleOption, theme: 'dark' | 'light', hex: string) =>
		set(o, { dark: hexOf(o, 'dark'), light: hexOf(o, 'light'), [theme]: hex });
	const known = (ui: string) => (STYLE_KINDS as readonly string[]).includes(ui);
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
				<div class="row" data-option={o.id}>
					<div class="head">
						<span class="name">{o.name ?? o.id}</span>
						<span class="from">{from(o)}</span>
						<button class="reset" title="Take this value out of style.yaml" disabled={off || raw(o) === undefined} onclick={() => set(o, undefined)}>reset</button>
					</div>
					{#if o.ui === 'slider'}
						<div class="slider">
							<input type="range" aria-label={o.name ?? o.id} min={o.min} max={o.max} step={o.step ?? 1} disabled={off} value={(raw(o) ?? values[o.id]) as number} onchange={(e) => set(o, Number(e.currentTarget.value))} />
							<output>{raw(o) ?? values[o.id]}</output>
						</div>
					{:else if o.ui === 'switch'}
						<input type="checkbox" aria-label={o.name ?? o.id} disabled={off} checked={(raw(o) ?? values[o.id]) === true} onchange={(e) => set(o, e.currentTarget.checked)} />
					{:else if o.ui === 'choice'}
						<select class="nx-input" aria-label={o.name ?? o.id} disabled={off} value={(raw(o) ?? values[o.id]) as string} onchange={(e) => set(o, e.currentTarget.value)}>
							{#each o.of ?? [] as c (c)}<option value={c}>{c}</option>{/each}
						</select>
					{:else if o.ui === 'colour'}
						<div class="colour">
							<select class="nx-input" aria-label={o.name ?? o.id} disabled={off} value={colourChoice(o)} onchange={(e) => setRole(o, e.currentTarget.value)}>
								{#if colourChoice(o) === ''}<option value="">as drawn</option>{/if}
								{#each roles(o) as r (r)}<option value={r}>{r}</option>{/each}
								<option value="custom">custom…</option>
							</select>
							{#if colourChoice(o) === 'custom'}
								<label>dark <input type="color" disabled={off} value={hexOf(o, 'dark')} onchange={(e) => setHex(o, 'dark', e.currentTarget.value)} /></label>
								<label>light <input type="color" disabled={off} value={hexOf(o, 'light')} onchange={(e) => setHex(o, 'light', e.currentTarget.value)} /></label>
							{/if}
						</div>
					{/if}
					{#if !known(o.ui)}
						<p class="note">This version has no “{o.ui}” control: set it in style.yaml.</p>
					{/if}
				</div>
			{/each}
			{#if style.file}
				<p class="note">Saved to {style.file}: undo there, or reset a row here. <button class="link" onclick={openStyleFile}>Open {style.file}</button></p>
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
	.field > span, .from { font-size: 11px; color: var(--nx-muted); }
	.scope { display: flex; flex-wrap: wrap; gap: 4px; }
	.scope button.active { outline: 1px solid var(--vscode-focusBorder, #007fd4); }
	.row { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.head { display: flex; align-items: baseline; gap: 6px; }
	.name { font-size: 12px; color: var(--nx-ink); }
	.from { flex: 1; }
	.reset, .link { background: none; border: none; padding: 0; font-size: 11px; color: var(--vscode-textLink-foreground, #3794ff); cursor: pointer; }
	.reset:disabled { visibility: hidden; }
	.slider { display: flex; align-items: center; gap: 6px; }
	.slider input { flex: 1; min-width: 0; }
	.colour { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 11px; color: var(--nx-muted); }
	input[type='checkbox'] { align-self: flex-start; }
</style>
