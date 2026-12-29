<script lang="ts">
	// One style option: its control, where the value comes from, and reset.
	import { STATE_ROLES, STYLE_KINDS, STYLE_ROLES } from '@joyautomation/nautilus-hmi';
	import type { StyleOption } from '@joyautomation/nautilus-hmi';

	let {
		o,
		set,
		shown,
		value,
		from = '',
		off = false,
		onchange
	}: {
		o: StyleOption;
		/** What style.yaml has at the level being edited. */
		set: unknown;
		/** What the row shows, as style.yaml spells it. */
		shown: unknown;
		/** What draws, for a slider, a switch or a choice the file doesn't set. */
		value: unknown;
		from?: string;
		off?: boolean;
		/** undefined takes the value out. */
		onchange: (value: unknown) => void;
	} = $props();

	const HEX = /^#[0-9a-fA-F]{6}$/;
	const roles = $derived(STYLE_ROLES.filter((r) => o.state || !STATE_ROLES.includes(r)));
	const pair = (v: unknown) => (typeof v === 'object' && v ? (v as { dark?: string; light?: string }) : undefined);
	const colourChoice = $derived(pair(shown) ? 'custom' : typeof shown === 'string' && !HEX.test(shown) ? shown : '');
	const hexOf = (theme: 'dark' | 'light') => {
		const h = typeof shown === 'string' ? shown : pair(shown)?.[theme];
		return h && HEX.test(h) ? h.toLowerCase() : '#808080';
	};
	const setHex = (theme: 'dark' | 'light', hex: string) => onchange({ dark: hexOf('dark'), light: hexOf('light'), [theme]: hex });
	const current = $derived(set ?? value);
	// a font file the project set is not in the list
	const choices = $derived(
		typeof current === 'string' && !(o.of ?? []).includes(current) ? [...(o.of ?? []), current] : (o.of ?? [])
	);
	const name = $derived(o.name ?? o.id);
	const known = $derived((STYLE_KINDS as readonly string[]).includes(o.ui));
</script>

<div class="row" data-option={o.id}>
	<div class="head">
		<span class="name">{name}</span>
		<span class="from">{from}</span>
		<button class="reset" title="Take this value out of style.yaml" disabled={off || set === undefined} onclick={() => onchange(undefined)}>reset</button>
	</div>
	{#if o.ui === 'slider'}
		<div class="slider">
			<input type="range" aria-label={name} min={o.min} max={o.max} step={o.step ?? 1} disabled={off} value={current as number} onchange={(e) => onchange(Number(e.currentTarget.value))} />
			<output>{current}</output>
		</div>
	{:else if o.ui === 'switch'}
		<input type="checkbox" aria-label={name} disabled={off} checked={current === true} onchange={(e) => onchange(e.currentTarget.checked)} />
	{:else if o.ui === 'choice'}
		<select class="nx-input" aria-label={name} disabled={off} value={current as string} onchange={(e) => onchange(e.currentTarget.value)}>
			{#each choices as c (c)}<option value={c}>{c}</option>{/each}
		</select>
	{:else if o.ui === 'colour'}
		<div class="colour">
			<select class="nx-input" aria-label={name} disabled={off} value={colourChoice} onchange={(e) => onchange(e.currentTarget.value === 'custom' ? { dark: hexOf('dark'), light: hexOf('light') } : e.currentTarget.value)}>
				{#if colourChoice === ''}<option value="">as drawn</option>{/if}
				{#each roles as r (r)}<option value={r}>{r}</option>{/each}
				<option value="custom">custom…</option>
			</select>
			{#if colourChoice === 'custom'}
				<label>dark <input type="color" disabled={off} value={hexOf('dark')} onchange={(e) => setHex('dark', e.currentTarget.value)} /></label>
				<label>light <input type="color" disabled={off} value={hexOf('light')} onchange={(e) => setHex('light', e.currentTarget.value)} /></label>
			{/if}
		</div>
	{/if}
	{#if !known}
		<p class="note">This version has no “{o.ui}” control: set it in style.yaml.</p>
	{/if}
</div>

<style>
	.row { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.head { display: flex; align-items: baseline; gap: 6px; }
	.name { font-size: 12px; color: var(--nx-ink); }
	.from { flex: 1; font-size: 11px; color: var(--nx-muted); }
	.reset { background: none; border: none; padding: 0; font-size: 11px; color: var(--vscode-textLink-foreground, #3794ff); cursor: pointer; }
	.reset:disabled { visibility: hidden; }
	.note { margin: 0; font-size: 11px; color: var(--nx-muted); overflow-wrap: anywhere; }
	.slider { display: flex; align-items: center; gap: 6px; }
	.slider input { flex: 1; min-width: 0; }
	.colour { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 11px; color: var(--nx-muted); }
	input[type='checkbox'] { align-self: flex-start; }
</style>
