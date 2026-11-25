<script lang="ts">
	import type { OmronFBCall, OmronFBInventory, OmronFBPort } from './ladder';

	let { inventory, rung, call, onCommit, onClose }: {
		inventory?: OmronFBInventory;
		rung?: string;
		call?: OmronFBCall;
		onCommit: (call: OmronFBCall, rebind: boolean) => void;
		onClose: () => void;
	} = $props();

	let rebind = $state(false);
	let instance = $state('');
	let enable = $state('');
	let inputs = $state<string[]>([]);
	let outputs = $state<string[]>([]);
	const definitions = $derived(inventory?.definitions ?? []);
	const definition = $derived(definitions.find(def => def.instances.includes(instance)));
	const inputPorts = $derived(definition?.ports.filter(port => port.usage !== 2) ?? []);
	const outputPorts = $derived(definition?.ports.filter(port => port.usage === 2) ?? []);
	const ready = $derived(!!rung && !!definition && enable.trim() !== '' &&
		inputPorts.every((_, i) => !!inputs[i]?.trim()) && outputPorts.every((_, i) => !!outputs[i]?.trim()));

	function selectInstance(value: string) {
		instance = value;
		enable = '';
		inputs = [];
		outputs = [];
	}

	function chooseMode(edit: boolean, original = call) {
		rebind = edit && !!original;
		selectInstance(rebind ? original?.instance ?? '' : '');
		if (rebind && original) {
			enable = original.enable;
			inputs = [...original.inputs];
			outputs = [...original.outputs];
		}
	}

	// Each open is scoped to the rung that was selected when opening.
	$effect(() => {
		const original = call;
		chooseMode(!!original, original);
	});

	function portLabel(port: OmronFBPort) {
		return port.name + ' · ' + port.type + (port.usage === 4 ? ' · In Out' : port.usage === 2 ? ' · Output' : ' · Input');
	}

	function commit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready) return;
		onCommit({
			instance, enable: enable.trim(),
			inputs: inputPorts.map((_, i) => inputs[i].trim()),
			outputs: outputPorts.map((_, i) => outputs[i].trim()),
		}, rebind);
	}
</script>

<form onsubmit={commit} class="fb-picker" aria-label="Omron Function Blocks">
	<div class="header">
		<strong>Function Blocks</strong>
		<button type="button" onclick={onClose} aria-label="Close Function Blocks">×</button>
	</div>
	{#if inventory?.issue}
		<p>{inventory.issue}</p>
	{:else if !definitions.length}
		<p>This CXT resource has no function block definitions.</p>
	{/if}
	{#if definitions.length}
		{#if rung}
			<div class="target">{rung}</div>
		{/if}
		{#if call}
			<label>
				Action
				<select value={rebind ? 'edit' : 'insert'} onchange={(event) => chooseMode(event.currentTarget.value === 'edit')}>
					<option value="edit">Edit selected call</option>
					<option value="insert">Insert a call on a separate rung</option>
				</select>
			</label>
		{/if}
		<label>
			Allocated global instance
			<select value={instance} disabled={rebind} onchange={(event) => selectInstance(event.currentTarget.value)}>
				<option value="">Select an instance</option>
				{#each definitions as def (def.name)}
					<optgroup label={def.name}>
						{#each def.instances as name (name)}
							<option value={name}>{name}</option>
						{:else}
							<option disabled value="">No instance with a supported layout</option>
						{/each}
					</optgroup>
				{/each}
			</select>
		</label>
		{#if definition}
			<label>EN · BOOL <input bind:value={enable} placeholder="Symbol or bit address" /></label>
			{#each inputPorts as port, index (port.name)}
				<label>{portLabel(port)} <input bind:value={inputs[index]} /></label>
			{/each}
			{#each outputPorts as port, index (port.name)}
				<label>{portLabel(port)} <input bind:value={outputs[index]} /></label>
			{/each}
		{/if}
		<div class="actions">
			<button type="submit" disabled={!ready}>{rebind ? 'Apply bindings' : 'Insert FB rung'}</button>
		</div>
	{/if}
</form>

<style>
	.fb-picker {
		position: absolute;
		top: 100%;
		left: 8px;
		z-index: 8;
		display: grid;
		gap: 8px;
		width: min(360px, calc(100vw - 32px));
		max-height: min(65vh, 480px);
		overflow: auto;
		box-sizing: border-box;
		padding: 12px;
		background: var(--vscode-editorWidget-background);
		color: var(--vscode-editorWidget-foreground);
		border: 1px solid var(--vscode-editorWidget-border, var(--vscode-panel-border));
		border-radius: 4px;
		box-shadow: 0 2px 10px var(--vscode-widget-shadow);
	}
	.header, .actions { display: flex; align-items: center; justify-content: space-between; }
	.actions { justify-content: flex-end; }
	.target { color: var(--vscode-descriptionForeground); }
	p { margin: 0; overflow-wrap: anywhere; }
	label { display: grid; gap: 3px; }
	input, select { width: 100%; box-sizing: border-box; background: var(--vscode-input-background); color: var(--vscode-input-foreground); border: 1px solid var(--vscode-input-border, var(--vscode-panel-border)); padding: 4px; }
	button { color: var(--vscode-button-foreground); background: var(--vscode-button-background); border: 0; padding: 4px 8px; cursor: pointer; }
	button:disabled { opacity: .55; cursor: default; }
</style>
