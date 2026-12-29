<script lang="ts">
	// FBD wire: bezier for forward connections, precomputed lane polyline for
	// backward/feedback wires, IEC negation circle at the input pin (click to
	// toggle NOT), and the signal name labelled at the source. Diff status
	// colors ride a class on the group.
	import { getBezierPath, type EdgeProps } from '@xyflow/svelte';
	import { postOp } from './vscodeApi';
	import { diag } from './diagState.svelte';
	import { backwardRoute } from './wireRoute';

	let {
		sourceX,
		sourceY,
		targetX,
		targetY,
		sourcePosition,
		targetPosition,
		data
	}: EdgeProps = $props();

	const d = $derived(data as {
		e: {
			from: string;
			fromPin?: string;
			to: string;
			toPin?: string;
			wire?: string;
			negated?: boolean;
			feedback?: boolean;
			status?: string;
		};
		lane?: number;
		editable: boolean;
		showWireLabel: boolean;
	});

	// The path derives from the LIVE endpoints xyflow supplies, so wires —
	// including feedback lanes — follow node drags. Forward runs are bezier;
	// backward runs route orthogonally in a lane that clears EVERY node its
	// horizontal run would cross (consulting the live rect store), staggered
	// by the layout's lane index so parallel lanes never coincide.
	const backward = $derived(sourceX >= targetX - 4);
	const path = $derived.by(() => {
		const endX = d.e.negated ? targetX - 9 : targetX;
		if (!backward) {
			const [p] = getBezierPath({
				sourceX,
				sourceY,
				targetX: endX,
				targetY,
				sourcePosition,
				targetPosition
			});
			return p;
		}
		const { ox, ix, ly } = backwardRoute(sourceX, sourceY, endX, targetY, d.lane ?? 0, diag.rects.values());
		return `M ${sourceX} ${sourceY} L ${ox} ${sourceY} L ${ox} ${ly} L ${ix} ${ly} L ${ix} ${targetY} L ${endX} ${targetY}`;
	});

	function toggleNot(ev: MouseEvent) {
		ev.stopPropagation();
		if (!d.editable) return;
		postOp({
			type: 'toggleNot',
			to: d.e.to,
			toPin: d.e.toPin ?? '',
			from: d.e.from,
			fromPin: d.e.fromPin ?? ''
		});
	}
</script>

<g class="fbd-edge {d.e.status ?? ''}" data-kind="edge" data-id="{d.e.from}->{d.e.to}:{d.e.toPin ?? ''}" class:feedback={d.e.feedback || backward}>
	<!-- wide invisible twin of the wire: the click/selection target -->
	<path class="interaction" d={path} fill="none" stroke="transparent" stroke-width="11" />
	<path class="wirepath" d={path} fill="none" />
	{#if d.e.negated}
		<circle class="neg" cx={targetX - 4.5} cy={targetY} r="4.5" />
	{/if}
	{#if d.editable}
		<!-- input-pin hit target: toggle NOT (also highlights as a drop hint) -->
		<circle
			class="not-hit"
			data-kind="chip"
			data-id="not:{d.e.to}:{d.e.toPin ?? ''}"
			data-pin={d.e.toPin ?? ''}
			cx={targetX - 4.5}
			cy={targetY}
			r="8"
			role="button"
			tabindex="-1"
			aria-label={d.e.negated ? 'remove NOT' : 'add NOT'}
			onclick={toggleNot}
		>
		</circle>
	{/if}
	{#if d.e.wire && d.showWireLabel && !backward}
		<text class="wirelabel" x={sourceX + 6} y={sourceY - 5}>{d.e.wire}</text>
	{/if}
</g>

<style>
	.fbd-edge {
		--wire: var(--nx-ink);
	}
	.fbd-edge.added {
		--wire: var(--nx-added);
	}
	.fbd-edge.removed {
		--wire: var(--nx-removed);
	}
	.fbd-edge.changed {
		--wire: var(--nx-changed);
	}
	.wirepath {
		stroke: var(--wire);
		stroke-width: 1.4;
		opacity: 0.9;
		pointer-events: none;
	}
	.interaction {
		pointer-events: stroke;
		cursor: pointer;
	}
	.fbd-edge.feedback .wirepath {
		stroke-dasharray: 6 3;
	}
	.neg {
		fill: var(--nx-bg);
		stroke: var(--wire);
		stroke-width: 1.3;
	}
	.not-hit {
		fill: transparent;
		pointer-events: all;
		cursor: pointer;
	}
	.not-hit:hover {
		fill: var(--nx-ink);
		fill-opacity: 0.18;
	}
	.wirelabel {
		font-size: 9px;
		fill: var(--wire);
		opacity: 0.85;
		font-family: var(--nx-mono);
	}
</style>
