<script lang="ts">
	// The ladder diagram, drawn RSLogix-style from the pure layout pass
	// (ladderLayout.ts) and edited through structural ops, FBD-style: a
	// gesture posts an op, `naut ld edit` rewrites the rung's text,
	// the ladder re-renders. Text stays the source of truth.
	//
	// Interaction notes carried over from the FBD editor and tentacle-plc:
	// node listeners are DIRECT (use:action) — Svelte 5's delegated
	// click/dblclick is unreliable on SVG inside webviews — and drags are
	// pointer-based with a movement threshold (HTML5 dnd doesn't exist for
	// SVG), resolved at pointerup via elementFromPoint with a
	// nearest-hotspot snap fallback.
	import { untrack } from 'svelte';
	import { isToggleKey, ldElementTag, tagContext } from './liveTag';
	import { annotate, argIdents, functionLabel, omronValue, offerType, useTypes, type Ann, type LdElement, type LdFbType, type LdModel, type LdRung, type RungStatus } from './ladder';
	import LdBlockPicker from './LdBlockPicker.svelte';
	import OmronFBPicker from './OmronFBPicker.svelte';
	import type { OmronFBCall } from './ladder';
	import { FB_TYPES } from './suggest';
	import { layoutRung, rungMinWidth, fitArgs, assignLines, assignLineDy, L, OPERAND_LABEL_MAX, type LSpot, type LNode, type LBranch, type RungLayout } from './ladderLayout';
	import { afterWrapOr, deleteOrder, inSel, orOp, selPaths, seriesKey, toggleSel, type LdSel } from './ladderSelect';
	import { live, liveValue, liveForced, liveEnum, liveTypeNote, formatLive, liveAddress, fbMonitor } from './liveState.svelte';
	import { fbMonitorTitle } from '../../src/fbMonitorTitle';
	import { readClip, typingTarget, writeClip } from './clipboard';
	import { descLine, descTail } from './xref.svelte';

	type Diag = { line: number; message: string; severity: string };

	let {
		model,
		editable = false,
		diags = [],
		status = {},
		showLive = true,
		sampleValue,
		samplePower = false,
		zoom = 1,
		onOp,
		onTrace,
		onSelectTag,
		onToggleBit,
		onFbTypes,
		onPickMonitor,
		requestInput
	}: {
		model: LdModel;
		editable?: boolean;
		diags?: Diag[];
		status?: Record<string, RungStatus>;
		showLive?: boolean;
		sampleValue?: (ref: string, scope?: string) => number | boolean | undefined;
		samplePower?: boolean;
		/** Display scale (ZoomPane): the SVGs draw at width/height × zoom
		 * over an unscaled viewBox, so layout units never change. */
		zoom?: number;
		onOp?: (op: Record<string, unknown>) => void;
		onTrace?: (msg: string) => void;
		/** The selected element's tag (see writableTag), or null: the host's
		 * Set Live Value / Force act on it while the diagram has focus. */
		onSelectTag?: (tag: string | null) => void;
		/** T on a selected contact or coil: the host's Toggle Bit, for its tag. */
		onToggleBit?: (tag: string) => void;
		/** The FUNCTION_BLOCKs this file draws: the host finds their
		 * instances and picks the one each body's live values read from. */
		onFbTypes?: (types: string[]) => void;
		/** The monitor chip on a block's heading: choose its instance. */
		onPickMonitor?: (fbType: string) => void;
		requestInput?: (
			init: string,
			at: { x: number; y: number; w: number },
			commit: (v: string) => void,
			opts?: { suggest?: 'tags' | 'types' | 'functions'; multiline?: boolean }
		) => void;
	} = $props();

	const isCxt = $derived(!!model.omron);
	const editableRungs = $derived(new Set(model.rungs.filter(r => !isCxt || model.cxt?.[r.line]?.editable).map(r => r.name)));
	const canEditRung = (rung: string) => editable && editableRungs.has(rung);

	// `whole` selects the rung itself (click its name): Del / ✕ then post
	// deleteRung instead of an element delete. `more` holds the rest of a
	// Ctrl/Shift-click multi-selection — elements of the primary's series
	// (ladderSelect.ts), which the OR gesture turns into one branch.
	type Sel = (NonNullable<LdSel> & { cxtLine?: number }) | null;
	let selected = $state<Sel>(null);
	// CXT rung numbers and line addresses can shift after a source edit.
	$effect(() => {
		if (model.cxt) untrack(() => {
			if (selected?.whole) selected = null;
		});
	});

	/** The tag a contact, edge contact or coil names, when it is one the
	 * live actions can act on (liveTag.ts: not a FUNCTION_BLOCK local, a
	 * member or an element). */
	// Every model, not only when the names change: the same block names in
	// another file (the preview following a different document) are another
	// project's instances. The host ignores a repeat. Unmounting (the panel
	// switching to FBD or SFC) withdraws them.
	$effect(() => {
		onFbTypes?.((model.blocks ?? []).map((b) => b.name));
	});
	$effect(() => () => onFbTypes?.([]));

	const writableTag = (r: { scope?: unknown; pou?: string }, el: { kind: string; ref?: string }) =>
		ldElementTag(r, el, (pou, name) => (live.fbExternals[pou.toLowerCase()] ?? []).includes(name.toLowerCase()));

	/** The controller address an operand names (liveAddress): inside a
	 * FUNCTION_BLOCK body, a member of the monitored instance; undefined
	 * there while none is monitored, and for a Logix rung, whose scoped
	 * name is not a controller path. */
	const addrOf = (r: { scope?: string; pou?: string }, ref: string | undefined) => (r.scope ? undefined : liveAddress(ref, r.pou));
	/** An operand's live value, through the rung's scope or block. */
	const lv = (r: { scope?: string; pou?: string }, ref: string | undefined) =>
		liveValue((r.scope ? ref : liveAddress(ref, r.pou)) ?? '', r.scope);

	/** Right-click context for VS Code (webview/context menus): the tag. */
	function vsContext(r: { scope?: unknown; pou?: string }, el: { kind: string; ref?: string }): string | undefined {
		if (sampleValue) return undefined;
		return tagContext(writableTag(r, el));
	}

	// ── model → geometry ────────────────────────────────────────────────────
	// The canvas width is the VIEW width (PLC-IDE style: rails span the
	// pane, coils hug the right rail, conditions build from the left) —
	// never below what the widest rung actually needs, so narrow panes
	// fall back to horizontal scroll. The layout already right-aligns
	// coils to whatever width it's given; this just feeds it the pane.
	const LADDER_PAD_X = 28; // .ladder's 14px left + right padding (scales with zoom)
	let viewW = $state(document.documentElement.clientWidth);

	// Width comes from the SCROLL CONTAINER's clientWidth — the document
	// width overshoots by the container's own vertical scrollbar, which
	// pushed the right rail off screen. The observer also catches that
	// scrollbar appearing/disappearing, which no window resize reports.
	function measureView(el: Element) {
		const parent = el.parentElement ?? document.documentElement;
		const update = () => (viewW = parent.clientWidth);
		update();
		const ro = new ResizeObserver(update);
		ro.observe(parent);
		return {
			destroy() {
				ro.disconnect();
			}
		};
	}
	const rungs = $derived.by(() => {
		const on = sampleValue ? samplePower : showLive && live.enabled && live.fresh;
		const annotated = (model.rungs ?? []).map((r) => {
			const resolve = (label: string) => on
				? (sampleValue ? sampleValue(label, r.scope) : lv(r, label)) : undefined;
			const all = annotate([...r.elements, ...r.coils], on ? true : undefined, resolve);
			return { r, elems: all.slice(0, r.elements.length), coils: all.slice(r.elements.length) };
		});
		// The pane in layout units: zoomed OUT, the rails still span it;
		// zoomed IN, the 100% width magnifies past the pane (and scrolls) —
		// re-fitting it would just re-flow the rung, not enlarge it.
		const mins = annotated.map((a) => rungMinWidth(a.elems, a.coils));
		const width = Math.max(L.MIN_WIDTH, viewW / Math.min(zoom, 1) - LADDER_PAD_X, ...mins);
		return annotated.map((a, i) => ({
			r: a.r,
			minW: mins[i],
			lay: layoutRung(a.elems, a.coils, width),
			width,
			problems: diags.filter((d) => d.line >= a.r.line && d.line <= (a.r.endLine ?? a.r.line))
		}));
	});
	const canvasW = $derived(rungs.length ? rungs[0].width : L.MIN_WIDTH);
	// What "fit" fits: the widest rung's own need, not the pane-filling width.
	const naturalW = $derived(Math.max(L.MIN_WIDTH, ...rungs.map((x) => x.minW)) + LADDER_PAD_X);

	// Rungs and comment runs interleaved in document order — comments render
	// as note blocks above whatever follows them, just like FBD's.
	// A .ld file may define ladder FUNCTION_BLOCKs (subroutines) as well as
	// its PROGRAM; each one's rungs get a heading, and the rungs themselves
	// draw and edit exactly like the program's.
	type LBlock =
		| { t: 'rung'; line: number; x: (typeof rungs)[number] }
		| { t: 'note'; line: number; idx: number; text: string }
		| { t: 'pou'; line: number; name: string; pins: string };
	const blocks = $derived.by(() => {
		const out: LBlock[] = rungs.map((x) => ({ t: 'rung' as const, line: x.r.line, x }));
		(model.comments ?? []).forEach((c, idx) => out.push({ t: 'note', line: c.line, idx, text: c.text }));
		(model.blocks ?? []).forEach((b) =>
			out.push({
				t: 'pou',
				line: b.line,
				name: b.name,
				pins: (b.pins ?? []).map((p) => `${p.dir === 'out' ? '⇢ ' : ''}${p.name} : ${p.type}`).join(', ')
			})
		);
		return out.sort((a, b) => a.line - b.line);
	});

	const wcls = (on: boolean | undefined) => (on === true ? 'on' : on === false ? 'off' : '');
	const showVal = $derived(showLive && live.enabled && live.fresh);
	// Diff-overlay note appended to an element's tooltip.
	const diffNote = (el: { _diff?: string; _was?: string }) =>
		el._diff === 'changed' ? ` — changed${el._was ? ` (was ${el._was})` : ''}` : el._diff ? ` — ${el._diff}` : '';
	const valText = (r: { scope?: string; pou?: string }, ref: string | undefined) => {
		if (sampleValue) return ref ? omronValue(sampleValue(ref, r.scope)) : '';
		if (!showVal || !ref) return '';
		const v = lv(r, ref);
		// A Logix rung's scoped name is not a controller path: no type.
		return v === undefined ? '' : formatLive(v, addrOf(r, ref));
	};
	const trunc = (s: string | undefined, n = OPERAND_LABEL_MAX) => {
		const t = s ?? '';
		return t.length <= n ? t : t.slice(0, Math.ceil(n / 2) - 1) + '…' + t.slice(t.length - Math.floor(n / 2));
	};
	const isSel = (rung: string, path?: number[], coil?: number) => inSel(selected, rung, path, coil);

	// ── the palette ─────────────────────────────────────────────────────────
	// Each item inserts with placeholder operands (`_` retags after) — the
	// same structure-first philosophy as FBD's palette. Click appends at
	// the selection (or the last rung); drag onto a hotspot places exactly.
	type PalItem = {
		label: string;
		title: string;
		cxt?: boolean;
		accept: 'series' | 'coil';
		op?: (rung: string, series?: number[], index?: number) => Record<string, unknown>;
		/** Opens the FB picker at the target instead of inserting outright. */
		pick?: boolean;
	};
	// A palette block's instance name: the first `t<n>`/`c<n>` no rung
	// instance or header variable already declares — a duplicate
	// declaration doesn't compile, and `ld edit` refuses it.
	function freeInst(prefix: string): string {
		const taken = new Set<string>((model.vars ?? []).map((v) => v.name.toLowerCase()));
		const walk = (els: LdElement[]) => {
			for (const e of els ?? []) {
				if (e.inst) taken.add(e.inst.toLowerCase());
				for (const leg of e.legs ?? []) walk(leg);
			}
		};
		for (const r of model.rungs ?? []) {
			walk(r.elements);
			walk(r.coils);
		}
		let n = 1;
		while (taken.has(prefix + n)) n++;
		return prefix + n;
	}
	const PALETTE: PalItem[] = [
		{ label: '⊣ ⊢', cxt: true, title: 'NO contact', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'contact', path: series, index }) },
		{ label: '⊣/⊢', cxt: true, title: 'NC contact', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'contact', neg: true, path: series, index }) },
		{ label: '⊣P⊢', title: 'rising-edge contact (+Tag): TRUE for the one scan its tag goes 0→1 — the ONS / OSR habit; P on a selected contact cycles NO → P → N → NC', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'edge', mode: 'P', path: series, index }) },
		{ label: '⊣N⊢', title: 'falling-edge contact (-Tag): TRUE for the one scan its tag goes 1→0', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'edge', mode: 'N', path: series, index }) },
		{ label: 'FN( )', title: 'function contact — inserts GT(_, 0.0) as a placeholder; dblclick it to make it ANY function: LE, EQ, ABS(x) > 0 comparisons, etc.', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'fn', fn: 'GT', args: '_, 0.0', path: series, index }) },
		{ label: '{ := }', title: 'assignment — { y := x + 1 } made when the rung has power here; power passes through. dblclick to edit; several with ;', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'assign', args: '_ := 0', path: series, index }) },
		{ label: 'FB…', title: 'function block — TON, CTU, any standard block or one of the project\'s own (library) blocks; pick the type, name the instance', accept: 'series', pick: true },
		{ label: '[ | ]', cxt: true, title: 'parallel branch (two open legs)', accept: 'series', op: (rung, series, index) => ({ type: 'insert', rung, kind: 'branch', path: series, index }) },
		{ label: '( )', cxt: true, title: 'output coil', accept: 'coil', op: (rung, _s, index) => ({ type: 'insert', rung, kind: 'coil', index }) },
		{ label: '(S)', cxt: true, title: 'set (latch) coil', accept: 'coil', op: (rung, _s, index) => ({ type: 'insert', rung, kind: 'coil', mode: 'S', index }) },
		{ label: '(R)', cxt: true, title: 'reset (unlatch) coil', accept: 'coil', op: (rung, _s, index) => ({ type: 'insert', rung, kind: 'coil', mode: 'R', index }) }
	];

	function paletteClick(item: PalItem) {
		// Append at the selection's rung (after it), else the last rung's end.
		const rungName = selected?.rung ?? model.rungs.findLast(r => canEditRung(r.name))?.name ?? '';
		if (!rungName || !canEditRung(rungName)) {
			onTrace?.('palette click with no rung — add a rung first');
			return;
		}
		if (item.accept === 'coil') {
			if (item.op) post(item.op(rungName, undefined, 999));
			return;
		}
		let series: number[] = [];
		let index = 999;
		if (selected?.path && selected.rung === rungName) {
			series = selected.path.slice(0, -1);
			index = selected.path[selected.path.length - 1] + 1;
		}
		if (item.pick) picking = { rung: rungName, series, index };
		else if (item.op) post(item.op(rungName, series, index));
	}

	// ── the FB picker ───────────────────────────────────────────────────────
	// Where the next block lands (the palette click's or drop's target)
	// while the picker is open.
	let picking = $state<{ rung: string; series: number[]; index: number } | null>(null);
	let omronPicking = $state.raw<{ model: LdModel; rung?: string; cxtLine?: number } | null>(null);
	$effect(() => { if (omronPicking && omronPicking.model !== model) omronPicking = null; });
	function toggleOmronFBPicker() {
		if (omronPicking) {
			omronPicking = null;
			return;
		}
		const target = model.rungs.find(rung => rung.name === selected?.rung && model.cxt?.[rung.line]) ??
			model.rungs.findLast(rung => !!model.cxt?.[rung.line]);
		omronPicking = { model, rung: target?.name, cxtLine: target?.line };
	}

	function commitOmronFB(fb: OmronFBCall, rebind: boolean) {
		const target = omronPicking;
		omronPicking = null;
		if (!target?.rung || target.model !== model) return;
		post({ type: rebind ? 'rebindFBCall' : 'insertFBCall', rung: target.rung, cxtLine: target.cxtLine, fb });
		wrapEl?.focus({ preventScroll: true });
	}

	// The catalog comes with the model (`naut ld graph`); an older CLI sends
	// none, and the standard blocks still work.
	const STD_DEFAULTS: Record<string, { args?: string; prefix: string }> = {
		TON: { args: 'PT := T#1S', prefix: 't' },
		TOF: { args: 'PT := T#1S', prefix: 't' },
		TP: { args: 'PT := T#1S', prefix: 't' },
		CTU: { args: 'PV := 10', prefix: 'c' },
		CTD: { args: 'PV := 10', prefix: 'c' },
		CTUD: { args: 'PV := 10', prefix: 'c' }
	};
	const fbTypes = $derived<LdFbType[]>(
		model.fbTypes?.length
			? model.fbTypes
			: FB_TYPES.map((t) => ({ name: t.name, detail: t.detail, ...(STD_DEFAULTS[t.name] ?? { prefix: t.name.slice(0, 2).toLowerCase() }) }))
	);
	let wrapEl = $state<HTMLElement | null>(null);
	function insertBlock(v: { type: string; inst: string; args: string }) {
		const at = picking;
		picking = null;
		if (!at) return;
		post({ type: 'insert', rung: at.rung, kind: 'fb', inst: v.inst, fbType: v.type, args: v.args, path: at.series, index: at.index });
		// Keyboard focus back to the diagram, so Del / Ctrl+C land there.
		wrapEl?.focus({ preventScroll: true });
	}

	// ── declare what a retag introduced ─────────────────────────────────────
	// A retag (or a block's or function's arguments) may name something the
	// POU doesn't declare: the rung goes red and `naut check` says
	// "undeclared identifier". Every such name is offered here, per POU. In
	// the PROGRAM a manifest tag needs no declaration (#177/#210) unless the
	// manifest cannot type it — then into VAR_EXTERNAL; anything else into
	// VAR (a retained local). In a
	// FUNCTION_BLOCK: as a pin (VAR_INPUT for a name the rungs read,
	// VAR_OUTPUT for one a coil or `=>` writes) or a local — the AOI's
	// Parameters tab. The type is what the use says (a CTU's CV is INT, a
	// contact BOOL), over a manifest REAL that only means "a number seed".
	type Undeclared = {
		name: string;
		pou: string;
		tag?: { name: string; type?: string; role?: string; desc?: string };
		type: string;
		tagType?: string;
		writes: boolean;
	};
	const undeclared = $derived.by(() => {
		const out: Undeclared[] = [];
		const tags = new Map((model.tags ?? []).map((t) => [t.name.toLowerCase(), t]));
		// Project constants and enumeration members are in scope as they are.
		const known = new Set((model.known ?? []).map((n) => n.toLowerCase()));
		const pous = [...new Set((model.rungs ?? []).map((r) => r.pou ?? ''))];
		for (const pou of pous) {
			const rungsIn = (model.rungs ?? []).filter((r) => (r.pou ?? '') === pou);
			const vars = (model.vars ?? []).filter((v) => (v.pou ?? '') === pou);
			const declared = new Set(vars.map((v) => v.name.toLowerCase()));
			const insts = new Set<string>();
			const refs = new Map<string, string>();
			const writes = new Set<string>();
			const add = (name: string) => {
				if (!refs.has(name.toLowerCase())) refs.set(name.toLowerCase(), name);
			};
			const walk = (els: LdElement[]) => {
				for (const e of els ?? []) {
					if (e.inst) insts.add(e.inst.toLowerCase());
					if ((e.kind === 'contact' || e.kind === 'coil' || e.kind === 'edge') && e.ref) {
						const base = /^[A-Za-z_][A-Za-z0-9_]*/.exec(e.ref)?.[0];
						if (base && base !== '_') {
							add(base);
							if (e.kind === 'coil') writes.add(base.toLowerCase());
						}
					}
					// A function contact's or block's arguments, `=>` targets
					// included (`m101:MotorStarter(Reset := ResetFaults, …)`).
					if ((e.kind === 'fn' || e.kind === 'fb') && e.args) {
						for (const name of argIdents(e.args)) add(name);
						for (const m of e.args.matchAll(/=>\s*([A-Za-z_][A-Za-z0-9_]*)/g)) writes.add(m[1].toLowerCase());
					}
					for (const leg of e.legs ?? []) walk(leg);
				}
			};
			for (const r of rungsIn) {
				walk(r.elements);
				walk(r.coils);
			}
			const used = useTypes(rungsIn, model.fbTypes ?? [], vars);
			for (const [l, name] of refs) {
				if (declared.has(l) || insts.has(l) || known.has(l) || l === 'true' || l === 'false') continue;
				const tag = pou ? undefined : tags.get(l);
				// A manifest tag is in scope in the PROGRAM without a
				// declaration (#177/#210): nothing to offer when its type is
				// what the use needs. An untyped tag is still offered, and so
				// is one whose type only reads REAL from a number seed while
				// the use says INT (a CTU's CV, #219): declaring it is how the
				// program states the integer.
				if (tag?.type && offerType(used.get(l), tag.type).toUpperCase() === tag.type.toUpperCase()) continue;
				out.push({
					name,
					pou,
					tag,
					type: used.get(l) ?? 'BOOL',
					tagType: tag ? offerType(used.get(l), tag.type) : undefined,
					writes: writes.has(l)
				});
			}
		}
		return out;
	});
	let declaring = $state(false);
	$effect(() => {
		if (!undeclared.length) declaring = false;
	});
	// Open, the offer closes on a press anywhere else (capture phase: node
	// handlers stop propagation).
	$effect(() => {
		if (!declaring) return;
		const away = (ev: PointerEvent) => {
			if (!(ev.target as Element | null)?.closest?.('.declpop, button.declare')) declaring = false;
		};
		window.addEventListener('pointerdown', away, true);
		return () => window.removeEventListener('pointerdown', away, true);
	});
	function declare(name: string, section: string, varType: string, pou = '') {
		post({ type: 'declareVar', name, varType, section, ...(pou ? { block: pou } : {}) });
	}

	// ── pointer drags (palette items and existing nodes) ────────────────────
	const DRAG_THRESHOLD = 5;
	const SNAP_PX = 55;
	type Drag =
		| { kind: 'palette'; item: PalItem; x: number; y: number; sx: number; sy: number; started: boolean }
		| { kind: 'node'; rung: string; node: LNode; x: number; y: number; sx: number; sy: number; started: boolean };
	let drag = $state<Drag | null>(null);

	function beginPaletteDrag(ev: PointerEvent, item: PalItem) {
		if (!editable || ev.button !== 0) return;
		drag = { kind: 'palette', item, x: ev.clientX, y: ev.clientY, sx: ev.clientX, sy: ev.clientY, started: false };
	}

	function acceptsOf(d: Drag): 'series' | 'coil' {
		if (d.kind === 'palette') return d.item.accept;
		return d.node.kind === 'coil' ? 'coil' : 'series';
	}

	function dropSpot(x: number, y: number, accept: string): { rung: string; spot: LSpot } | null {
		const direct = document.elementFromPoint(x, y)?.closest?.('[data-spot]');
		const parse = (el: Element) => {
			try {
				const s = JSON.parse(el.getAttribute('data-spot') ?? '');
				return s.accept === accept ? s : null;
			} catch {
				return null;
			}
		};
		if (direct) {
			const s = parse(direct);
			if (s) return s;
		}
		// Nearest-spot snap: drops shouldn't need pixel-perfect aim.
		let best: { rung: string; spot: LSpot } | null = null;
		let bestD = SNAP_PX;
		for (const el of document.querySelectorAll('[data-spot]')) {
			const s = parse(el);
			if (!s) continue;
			const r = el.getBoundingClientRect();
			const d = Math.hypot(x - (r.left + r.width / 2), y - (r.top + r.height / 2));
			if (d < bestD) {
				bestD = d;
				best = s;
			}
		}
		return best;
	}

	function onPointerMove(ev: PointerEvent) {
		if (!drag) return;
		const started = drag.started || Math.hypot(ev.clientX - drag.sx, ev.clientY - drag.sy) > DRAG_THRESHOLD;
		drag = { ...drag, x: ev.clientX, y: ev.clientY, started };
	}

	function onPointerUp(ev: PointerEvent) {
		if (!drag) return;
		const d = drag;
		drag = null;
		if (!d.started) {
			// A palette press without movement is a click-append; a node
			// press without movement already selected on pointerdown.
			if (d.kind === 'palette') paletteClick(d.item);
			return;
		}
		const target = dropSpot(ev.clientX, ev.clientY, acceptsOf(d));
		if (!target) return;
		const { rung, spot } = target;
		if (d.kind === 'palette') {
			if (spot.op === 'leg') post({ type: 'addLeg', rung, path: spot.branch });
			else if (d.item.pick) picking = { rung, series: spot.series ?? [], index: spot.index ?? 999 };
			else if (!d.item.op) return;
			else if (spot.op === 'coil') post(d.item.op(rung, undefined, spot.index));
			else post(d.item.op(rung, spot.series, spot.index));
		} else {
			const src = d.node.coil !== undefined ? { rung: d.rung, coil: d.node.coil } : { rung: d.rung, path: d.node.path };
			if (spot.op === 'coil') post({ type: 'move', ...src, toRung: rung, toCoil: true, toIndex: spot.index });
			else if (spot.op === 'insert') post({ type: 'move', ...src, toRung: rung, toPath: spot.series, toIndex: spot.index });
			// dropping a node on an add-leg spot isn't a move target (yet)
		}
	}

	// ── direct node listeners (use:action — never delegated) ───────────────
	function nodeInteract(el: Element, args: { rung: string; node: LNode }) {
		let a = args;
		const onDown = (ev: Event) => {
			const pe = ev as PointerEvent;
			if (!canEditRung(a.rung) || pe.button !== 0) return;
			ev.stopPropagation();
			// Without this the browser's text-selection gesture runs alongside the
			// drag and highlights every rung label the pointer passes over.
			ev.preventDefault();
			// Take keyboard focus so Del/N/M/Ctrl+C land (window keydown is
			// dead in a webview while nothing in the document has focus).
			(el.closest('.wrap') as HTMLElement | null)?.focus({ preventScroll: true });
			if (pe.ctrlKey || pe.metaKey || pe.shiftKey) {
				// Ctrl/Shift-click: grow (or shrink) the selection within the
				// series — no drag; the OR gesture takes the whole set.
				selected = toggleSel(selected, a.rung, a.node.path, a.node.coil);
				return;
			}
			selected = { rung: a.rung, path: a.node.path, coil: a.node.coil };
			drag = { kind: 'node', rung: a.rung, node: a.node, x: pe.clientX, y: pe.clientY, sx: pe.clientX, sy: pe.clientY, started: false };
		};
		// The pointerdown above selects; the browser's follow-up click would
		// bubble to the ladder background and instantly CLEAR that selection,
		// so it must not escape the node.
		const onClick = (ev: Event) => {
			if (canEditRung(a.rung)) ev.stopPropagation();
		};
		const onDbl = (ev: Event) => {
			if (isCxt && editable && a.node.ann.el.kind === 'fb') {
				const target = model.rungs.find(rung => rung.name === a.rung && model.cxt?.[rung.line]?.fb);
				if (target) {
					ev.stopPropagation();
					omronPicking = { model, rung: target.name, cxtLine: target.line };
				}
				return;
			}
			if (!canEditRung(a.rung) || !requestInput) return;
			ev.stopPropagation();
			drag = null;
			const rect = (el as SVGGElement).getBoundingClientRect();
			const at = { x: rect.left, y: rect.top, w: Math.max(rect.width, 90) };
			const ann = a.node.ann;
			const addr = a.node.coil !== undefined ? { rung: a.rung, coil: a.node.coil } : { rung: a.rung, path: a.node.path };
			if (ann.el.kind === 'contact' || ann.el.kind === 'coil' || ann.el.kind === 'edge') {
				// A bare tag keeps the contact's form; +Tag / -Tag / /Tag set it.
				requestInput(ann.el.ref ?? '', at, (v) => post({ type: 'setRef', ...addr, ref: v }), { suggest: 'tags' });
			} else if (ann.el.kind === 'fn') {
				// The WHOLE call is editable — swap GT(...) for LE(...), ABS(...),
				// any function; bare args (no name+parens) keep the function.
				requestInput(
					`${ann.el.fn ?? ''}(${ann.el.args ?? ''})`,
					at,
					(v) => {
						const m = /^\s*([A-Za-z_][A-Za-z0-9_]*)\s*\((.*)\)\s*$/.exec(v);
						if (m) post({ type: 'setArgs', ...addr, fn: m[1], args: m[2] });
						else post({ type: 'setArgs', ...addr, args: v });
					},
					{ suggest: 'functions' }
				);
			} else if (ann.el.kind === 'assign') {
				requestInput(ann.el.text ?? '', { ...at, w: Math.max(rect.width, 160) }, (v) => post({ type: 'setArgs', ...addr, args: v }), { suggest: 'tags' });
			} else if (ann.el.kind === 'fb') {
				// The header (instance name, type) renames the instance —
				// declaration and every reference, in one edit; the body
				// edits the call's arguments.
				const head = (ev.target as Element | null)?.closest?.('.fbhead, .inst, .fbtype');
				if (head) {
					const old = ann.el.inst ?? '';
					requestInput(old, { ...at, w: Math.max(rect.width, 110) }, (v) => {
						if (v.trim() && v.trim() !== old) post({ type: 'renameInst', ...addr, name: v.trim() });
					});
				} else {
					requestInput(ann.el.args ?? '', at, (v) => post({ type: 'setArgs', ...addr, args: v }));
				}
			}
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('click', onClick);
		el.addEventListener('dblclick', onDbl);
		return {
			update(next: { rung: string; node: LNode }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('pointerdown', onDown);
				el.removeEventListener('click', onClick);
				el.removeEventListener('dblclick', onDbl);
			}
		};
	}

	function canSelectRung(rung: { name: string; line: number }): boolean {
		return isCxt ? editable && model.cxt?.[rung.line]?.deletable === true : canEditRung(rung.name);
	}

	function selectWholeRung(event: Event, rung: string, cxtLine?: number) {
		event.stopPropagation();
		wrapEl?.focus({ preventScroll: true });
		selected = { rung, whole: true, cxtLine };
	}

	function rungNameInteract(el: Element, rung: { name: string; line: number }) {
		let target = rung;
		// Click selects the RUNG (Del / ✕ delete it); the element-level
		// pointerdown path is for nodes only.
		const onDown = (ev: Event) => {
			if (!canSelectRung(target)) return;
			selectWholeRung(ev, target.name, isCxt ? target.line : undefined);
		};
		const onClick = (ev: Event) => {
			if (canSelectRung(target)) ev.stopPropagation();
		};
		const onDbl = (ev: Event) => {
			if (isCxt || !canEditRung(target.name) || !requestInput) return;
			ev.stopPropagation();
			const rect = (el as SVGTextElement).getBoundingClientRect();
			requestInput(target.name, { x: rect.left, y: rect.top, w: 120 }, (v) => post({ type: 'renameRung', rung: target.name, name: v }));
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('click', onClick);
		el.addEventListener('dblclick', onDbl);
		return {
			update(next: typeof rung) {
				target = next;
			},
			destroy() {
				el.removeEventListener('pointerdown', onDown);
				el.removeEventListener('click', onClick);
				el.removeEventListener('dblclick', onDbl);
			}
		};
	}

	function noteInteract(el: Element, args: { idx: number; text: string }) {
		let a = args;
		const onDbl = (ev: Event) => {
			if (!editable || isCxt || !requestInput) return;
			ev.stopPropagation();
			const rect = (el as HTMLElement).getBoundingClientRect();
			requestInput(
				a.text,
				{ x: rect.left, y: rect.top, w: Math.max(rect.width, 180) },
				(v) => post({ type: 'setComment', comment: a.idx, text: v }),
				{ multiline: true }
			);
		};
		el.addEventListener('dblclick', onDbl);
		return {
			update(next: { idx: number; text: string }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('dblclick', onDbl);
			}
		};
	}

	function rungCommentInteract(el: Element, args: { rung: string; comment: string }) {
		let a = args;
		const onDbl = (ev: Event) => {
			if (!editable || isCxt || !requestInput) return;
			ev.stopPropagation();
			const rect = (el as SVGTSpanElement).getBoundingClientRect();
			requestInput(a.comment, { x: rect.left, y: rect.top, w: Math.max(rect.width, 160) }, (v) =>
				post({ type: 'setRungComment', rung: a.rung, text: v })
			);
		};
		el.addEventListener('dblclick', onDbl);
		return {
			update(next: { rung: string; comment: string }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('dblclick', onDbl);
			}
		};
	}

	// A branch's own wrapper: a press on its OR tab, its rails or the space
	// between its legs selects the WHOLE branch — Del deletes it, O adds a
	// leg, Ctrl/Shift adds it to a multi-selection like any series element.
	// Its legs' elements sit above this hit area and keep their own.
	function branchInteract(el: Element, args: { rung: string; br: LBranch }) {
		let a = args;
		// Only this branch's own hit area or tab: a press on a leg's element
		// is that element's (its listener stops propagation first anyway),
		// and a nested branch's tab is the nested branch's.
		const own = (ev: Event) =>
			(ev.target as Element | null)?.closest?.('.branch-hit, .branch-tab')?.parentElement === el;
		const onDown = (ev: Event) => {
			const pe = ev as PointerEvent;
			if (!canEditRung(a.rung) || pe.button !== 0) return;
			if (!own(ev)) return;
			ev.stopPropagation();
			ev.preventDefault();
			(el.closest('.wrap') as HTMLElement | null)?.focus({ preventScroll: true });
			selected =
				pe.ctrlKey || pe.metaKey || pe.shiftKey
					? toggleSel(selected, a.rung, a.br.path)
					: { rung: a.rung, path: a.br.path };
		};
		const onClick = (ev: Event) => {
			if (canEditRung(a.rung) && own(ev)) ev.stopPropagation();
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('click', onClick);
		return {
			update(next: { rung: string; br: LBranch }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('pointerdown', onDown);
				el.removeEventListener('click', onClick);
			}
		};
	}

	// A selected branch's per-leg ✕: drop that leg. A branch left with one
	// leg collapses into its series (deleteLeg in lang/ld/edit.go), so the
	// selection goes with it.
	function legDelInteract(el: Element, args: { rung: string; br: LBranch; leg: number }) {
		let a = args;
		const onDown = (ev: Event) => {
			if (editable) ev.stopPropagation();
		};
		const onClick = (ev: Event) => {
			if (!editable) return;
			ev.stopPropagation();
			post({ type: 'deleteLeg', rung: a.rung, path: a.br.path, index: a.leg });
			if (a.br.legYs.length <= 2) selected = null;
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('click', onClick);
		return {
			update(next: { rung: string; br: LBranch; leg: number }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('pointerdown', onDown);
				el.removeEventListener('click', onClick);
			}
		};
	}

	function spotInteract(el: Element, args: { rung: string; spot: LSpot }) {
		let a = args;
		const onClick = (ev: Event) => {
			if (!editable) return;
			ev.stopPropagation();
			const { rung, spot } = a;
			if (spot.op === 'insert') post({ type: 'insert', rung, kind: 'contact', path: spot.series, index: spot.index });
			else if (spot.op === 'coil') post({ type: 'insert', rung, kind: 'coil', index: spot.index });
			else if (spot.op === 'leg') post({ type: 'addLeg', rung, path: spot.branch });
		};
		el.addEventListener('click', onClick);
		return {
			update(next: { rung: string; spot: LSpot }) {
				a = next;
			},
			destroy() {
				el.removeEventListener('click', onClick);
			}
		};
	}

	function addNote() {
		// Above-the-next-rung note; lands after the selected rung (or at the
		// end) with placeholder text — dblclick edits, FBD-style.
		const after = selected?.rung ?? (model.rungs.length ? model.rungs[model.rungs.length - 1].name : '');
		post({ type: 'addComment', after, text: 'note' });
	}

	function addRung() {
		let i = model.rungs.length + 1;
		const taken = new Set(model.rungs.map((r) => r.name.toLowerCase()));
		while (taken.has('rung' + i)) i++;
		const after = isCxt
			? selected?.rung ?? model.rungs.findLast(r => model.cxt?.[r.line])?.name ?? ''
			: model.rungs.at(-1)?.name ?? '';
		post({ type: 'addRung', name: 'rung' + i, after, cxtLine: selected?.cxtLine });
	}

	// ── selection actions: delete, toggles, and the clipboard ──────────────
	// Every action exists as a plain function so the palette buttons drive
	// them by mouse; the keyboard is a shortcut layer on top. Keys are
	// captured EARLY (capture phase on window + direct listener on the
	// focusable wrap) because VS Code's webview plumbing preventDefaults /
	// swallows some editing keys (Delete, Ctrl+X) before bubble listeners
	// see them — so the handler dedupes with its own WeakSet and ignores
	// defaultPrevented entirely.
	// The clipboard holds an element, or a whole rung (its name selected):
	// a rung pastes as a new rung below the selection (pasteRung: m1 → m2,
	// its block instances renamed the same way).
	type RungClip = { name: string; comment?: string; elements: LdElement[]; coils: LdElement[] };
	type Clip = { el: LdElement; coil: boolean; rung?: undefined } | { rung: RungClip; el?: undefined; coil?: undefined };
	let clipboard = $state<Clip | null>(null);
	// What ⧉ / ✂ / Ctrl+C can take: the selected element, or the rung.
	const canCopy = $derived(
		!!selected && (selected.whole ? model.rungs.some((r) => r.name === selected!.rung) : !!findSelected(selected))
	);

	// NOTE: `selected` is $state, so anything read from it is a reactive
	// Proxy — and proxies can't cross postMessage (structured clone throws
	// DataCloneError). Snapshot the path; post() below is the backstop.
	function selAddr(): Record<string, unknown> | null {
		const sel = selected;
		if (!sel || sel.whole) return null;
		return sel.coil !== undefined
			? { rung: sel.rung, coil: sel.coil }
			: { rung: sel.rung, path: sel.path ? [...sel.path] : sel.path };
	}

	// Single exit for ops: plain-JSON snapshot (no proxies can survive it)
	// and a trace instead of a silent death if posting still throws.
	function post(op: Record<string, unknown>) {
		try {
			onOp?.(JSON.parse(JSON.stringify(op)));
		} catch (e) {
			onTrace?.('post FAILED: ' + String(e) + ' op=' + String(op?.type));
		}
	}

	// Model elements as the editor got them, minus the diff overlay's marks.
	const plain = (els: LdElement[]): LdElement[] =>
		JSON.parse(JSON.stringify(els, (k, v) => (k === '_diff' || k === '_was' ? undefined : v)));

	function doCopy(): boolean {
		const sel = selected;
		if (sel?.whole) {
			const r = model.rungs.find((x) => x.name === sel.rung);
			if (!r) return false;
			clipboard = { rung: { name: r.name, comment: r.comment, elements: plain(r.elements), coils: plain(r.coils) } };
			writeClip('ld', clipboard);
			return true;
		}
		const node = sel ? findSelected(sel) : undefined;
		if (!sel || !node) return false;
		clipboard = { el: JSON.parse(JSON.stringify(node.el)), coil: sel.coil !== undefined };
		// Also onto the system clipboard, so another ladder panel can paste it.
		writeClip('ld', clipboard);
		return true;
	}

	function doDelete(): boolean {
		if (selected?.whole) {
			post({ type: 'deleteRung', rung: selected.rung, cxtLine: selected.cxtLine });
			selected = null;
			return true;
		}
		const addr = selAddr();
		onTrace?.(`doDelete addr=${JSON.stringify(addr)}`);
		if (!addr) return false;
		const paths = selPaths(selected);
		if (paths.length > 1) {
			// A multi-selection deletes highest index first, one op each.
			const ordered = deleteOrder(paths);
			if (isCxt) post({ type: 'deleteMany', rung: addr.rung, paths: ordered });
			else for (const path of ordered) post({ type: 'delete', rung: addr.rung, path });
		} else post({ type: 'delete', ...addr });
		selected = null;
		return true;
	}

	// The OR gesture (O, or the toolbar's OR): several selected elements
	// become ONE branch with a leg each; a selected branch gets one more
	// leg; a lone element gets a 2-leg OR around it (= B).
	function kindAt(rung: string, path: number[]): string | undefined {
		const lay = rungs.find((x) => x.r.name === rung)?.lay;
		const key = path.join('.');
		return (
			lay?.branches.find((b) => b.path.join('.') === key)?.ann.el.kind ??
			lay?.nodes.find((n) => n.path?.join('.') === key)?.ann.el.kind
		);
	}
	const canOr = $derived(!!selected && !!orOp(selected, (p) => kindAt(selected!.rung, p)));
	function doOr(): boolean {
		const sel = selected;
		if (!sel) return false;
		const op = orOp(sel, (p) => kindAt(sel.rung, p));
		if (!op) return false;
		post(op);
		if (op.type === 'wrapOr') selected = afterWrapOr(sel);
		return true;
	}

	function doCut(): boolean {
		return doCopy() && doDelete();
	}

	function doPaste(): boolean {
		// The system clipboard's copy (possibly from another panel) wins;
		// readClip falls back to this panel's own when there's none.
		void readClip<Clip>('ld').then((c) => pasteElement(c ?? clipboard));
		return true;
	}

	function pasteElement(clip: Clip | null): boolean {
		if (!clip) return false;
		if (clip.rung) {
			// Below the selected rung; with nothing selected, below the rung
			// it was copied from (still here), else at the end.
			const here = (n: string | undefined) => (n && model.rungs.some((r) => r.name === n) ? n : undefined);
			const after =
				here(selected?.rung) ?? here(clip.rung.name) ?? (model.rungs.length ? model.rungs[model.rungs.length - 1].name : '');
			const { name, comment, elements, coils } = clip.rung;
			post({ type: 'pasteRung', name, after, body: { comment, elements, coils } });
			return true;
		}
		const rungName = selected?.rung ?? (model.rungs.length ? model.rungs[model.rungs.length - 1].name : '');
		if (!rungName) return false;
		const el = JSON.parse(JSON.stringify(clip.el));
		if (clip.coil || el.kind === 'coil') {
			const index = selected?.rung === rungName && selected?.coil !== undefined ? selected.coil + 1 : 999;
			post({ type: 'insert', rung: rungName, kind: 'coil', index, element: el });
			return true;
		}
		let series: number[] = [];
		let index = 999;
		if (selected?.path && selected.rung === rungName) {
			series = selected.path.slice(0, -1);
			index = selected.path[selected.path.length - 1] + 1;
		}
		post({ type: 'insert', rung: rungName, kind: el.kind, path: series, index, element: el });
		return true;
	}

	const handledKeys = new WeakSet<Event>();
	function handleKey(ev: KeyboardEvent) {
		if (handledKeys.has(ev)) return;
		// T (Toggle Bit) is a live action, not an edit: it works read-only too.
		if (!editable && !(isToggleKey(ev) && lastSelTag)) return;
		if (ev.key === 'Escape' && omronPicking) {
			handledKeys.add(ev);
			omronPicking = null;
			ev.preventDefault();
			wrapEl?.focus({ preventScroll: true });
			return;
		}
		if (typingTarget(ev)) return;
		const ctrl = ev.ctrlKey || ev.metaKey;
		const node = selected ? findSelected(selected) : undefined;
		let acted = false;
		if (ev.key === 'Escape' && drag) {
			// Esc abandons an in-flight drag: no drop, no op.
			drag = null;
			acted = true;
		} else if (!isCxt && ctrl && ev.key === 'c') {
			acted = doCopy();
		} else if (!isCxt && ctrl && ev.key === 'x') {
			acted = doCut();
		} else if (!isCxt && ctrl && ev.key === 'v') {
			acted = doPaste();
		} else if (!ctrl && (ev.key === 'Delete' || ev.key === 'Backspace')) {
			acted = doDelete();
		} else if (!ctrl && (ev.key === 'n' || ev.key === 'N') && node?.el.kind === 'contact') {
			post({ type: 'toggleNeg', ...selAddr() });
			acted = true;
		} else if (!ctrl && (ev.key === 'n' || ev.key === 'N') && node?.el.kind === 'edge') {
			post({ type: 'setContactForm', ...selAddr(), mode: 'NC' });
			acted = true;
		} else if (!ctrl && (ev.key === 'p' || ev.key === 'P') && (node?.el.kind === 'contact' || node?.el.kind === 'edge')) {
			// One key through the contact's forms: NO → P → N → NC → NO.
			const form = node.el.kind === 'edge' ? (node.el.mode === 'N' ? 'N' : 'P') : node.el.neg ? 'NC' : 'NO';
			const next = isCxt ? (form === 'NO' ? 'NC' : 'NO') : ({ NO: 'P', P: 'N', N: 'NC', NC: 'NO' } as Record<string, string>)[form];
			post({ type: 'setContactForm', ...selAddr(), mode: next });
			acted = true;
		} else if (!ctrl && (ev.key === 'm' || ev.key === 'M') && node?.el.kind === 'coil') {
			const next = !node.el.mode ? 'S' : node.el.mode === 'S' ? 'R' : '';
			post({ type: 'setCoilMode', ...selAddr(), mode: next });
			acted = true;
		} else if (!ctrl && (ev.key === 'b' || ev.key === 'B') && selected && !selected.whole && selected.coil === undefined) {
			// Wrap the selection in a parallel branch (OR path around it).
			post({ type: 'wrapBranch', ...selAddr() });
			acted = true;
		} else if (!ctrl && (ev.key === 'o' || ev.key === 'O')) {
			acted = doOr();
		} else if (isToggleKey(ev) && lastSelTag && onToggleBit) {
			// Toggle Bit on the selection (Ctrl+T in the workbench too).
			onToggleBit(lastSelTag);
			acted = true;
		}
		if (
			(!ctrl && (ev.key === 'Delete' || ev.key === 'Backspace')) ||
			(ctrl && (ev.key === 'c' || ev.key === 'x' || ev.key === 'v'))
		) {
			onTrace?.(
				`key ${ctrl ? 'Ctrl+' : ''}${ev.key} acted=${acted} sel=${JSON.stringify(selected)} clip=${!!clipboard} defaultPrevented=${ev.defaultPrevented}`
			);
		}
		if (acted) {
			handledKeys.add(ev);
			ev.preventDefault();
			ev.stopPropagation();
		}
	}

	function keyInteract(el: Element) {
		const h = (ev: Event) => handleKey(ev as KeyboardEvent);
		el.addEventListener('keydown', h);
		// Capture phase beats any bubble-phase interception in the webview
		// host page; the WeakSet keeps the two registrations idempotent.
		window.addEventListener('keydown', h, true);
		return {
			destroy() {
				el.removeEventListener('keydown', h);
				window.removeEventListener('keydown', h, true);
			}
		};
	}

	function findSelected(sel: NonNullable<Sel>): Ann | undefined {
		if (sel.whole) return undefined;
		for (const { r, lay } of rungs) {
			if (r.name !== sel.rung) continue;
			for (const n of lay.nodes) {
				if (sel.coil !== undefined ? n.coil === sel.coil : JSON.stringify(n.path) === JSON.stringify(sel.path)) {
					return n.ann;
				}
			}
			if (sel.coil === undefined) {
				const b = lay.branches.find((x) => JSON.stringify(x.path) === JSON.stringify(sel.path));
				if (b) return b.ann;
			}
		}
		return undefined;
	}
	// Tell the host which tag is selected, when that changes.
	let lastSelTag: string | undefined;
	$effect(() => {
		const sel = selected;
		let tag: string | undefined;
		if (sel && !sel.whole) {
			const rung = rungs.find(({ r }) => r.name === sel.rung);
			const ann = rung ? findSelected(sel) : undefined;
			if (rung && ann) tag = writableTag(rung.r, ann.el);
		}
		if (tag !== lastSelTag) {
			lastSelTag = tag;
			onSelectTag?.(tag ?? null);
		}
	});


	const spotData = (rung: string, s: LSpot) =>
		JSON.stringify({ rung, spot: s, accept: s.op === 'coil' ? 'coil' : 'series' });
</script>

{#snippet nodeEl(r: LdRung, n: LNode)}
	<g
		transform="translate({n.x}, {n.y})"
		class="node"
		data-kind={n.kind}
		data-id={n.ann.el.ref ?? n.ann.el.inst ?? n.ann.el.fn}
		data-rung={r.name}
		data-path={n.path?.join('.')}
		data-xref={n.ann.el.ref ?? n.ann.el.inst} data-xref-line={r.line} data-xref-end={r.endLine ?? r.line}
		data-vscode-context={vsContext(r, n.ann.el)}
		class:on={n.ann.val === true}
		class:off={n.ann.val === false}
		class:dadd={n.ann.el._diff === 'added'}
		class:drem={n.ann.el._diff === 'removed'}
		class:dchg={n.ann.el._diff === 'changed'}
		class:selected={isSel(r.name, n.path, n.coil)}
		class:editable={canEditRung(r.name)}
		use:nodeInteract={{ rung: r.name, node: n }}
	>
		<rect class="hit" x="-2" y={-L.LABEL_TOP} width={n.w + 4} height={n.h + L.LABEL_TOP + L.LABEL_BOT - 4} rx="3" />
		{#if n.kind === 'contact'}
			<title>{n.ann.el.ref}{n.ann.el.neg ? ' (NC)' : ''} = {sampleValue ? valText(r, n.ann.el.ref) || "unknown" : formatLive(lv(r, n.ann.el.ref), addrOf(r, n.ann.el.ref))}{liveTypeNote(addrOf(r, n.ann.el.ref))}{diffNote(n.ann.el)}{isCxt ? (canEditRung(r.name) ? ' — double-click to edit · N: NO/NC · B: branch around · Del · drag to move' : '') : editable ? ' — dblclick: retag (+Tag / -Tag: an edge) · N: NO/NC · P: NO → P → N → NC · B: branch around · Del · drag to move' : ''}{descTail(n.ann.el.ref)}</title>
			<line x1="0" y1={n.h / 2} x2={n.w / 2 - 5} y2={n.h / 2} class="w {wcls(n.ann.in)}" />
			<line x1={n.w / 2 + 5} y1={n.h / 2} x2={n.w} y2={n.h / 2} class="w {wcls(n.ann.out)}" />
			<line x1={n.w / 2 - 5} y1="2" x2={n.w / 2 - 5} y2={n.h - 2} class="post" />
			<line x1={n.w / 2 + 5} y1="2" x2={n.w / 2 + 5} y2={n.h - 2} class="post" />
			{#if n.ann.el.neg}
				<line x1={n.w / 2 - 9} y1={n.h - 1} x2={n.w / 2 + 9} y2="1" class="post" />
			{/if}
			<text x={n.w / 2} y={n.h + 12} text-anchor="middle" class="operand">{trunc(n.ann.el.ref)}</text>
			{#if !n.ann.el._diff && descLine(n.ann.el.ref, n.w)}<text x={n.w / 2} y={n.h + (valText(r, n.ann.el.ref) ? 35 : 23)} text-anchor="middle" class="nx-desc">{descLine(n.ann.el.ref, n.w)}</text>{/if}
			{#if valText(r, n.ann.el.ref)}
				<text x={n.w / 2} y={n.h + 24} text-anchor="middle" class="liveval" class:lit={n.ann.val === true} class:enum={liveEnum(addrOf(r, n.ann.el.ref))}>{#if liveForced(addrOf(r, n.ann.el.ref))}<tspan class="nx-forced-mark">{'F '}</tspan>{/if}{valText(r, n.ann.el.ref)}</text>
			{/if}
		{:else if n.kind === 'edge'}
			<title>{n.ann.el.mode === 'N' ? '-' : '+'}{n.ann.el.ref} — {n.ann.el.mode === 'N' ? 'falling' : 'rising'}-edge contact: TRUE for one scan when {n.ann.el.ref} goes {n.ann.el.mode === 'N' ? '1→0' : '0→1'} ({n.ann.el.ref} = {sampleValue ? valText(r, n.ann.el.ref) || "unknown" : formatLive(lv(r, n.ann.el.ref), addrOf(r, n.ann.el.ref))}{liveTypeNote(addrOf(r, n.ann.el.ref))}){diffNote(n.ann.el)}{editable ? ' — dblclick: retag · P: NO → P → N → NC · Del · drag to move' : ''}{descTail(n.ann.el.ref)}</title>
			<line x1="0" y1={n.h / 2} x2={n.w / 2 - 8} y2={n.h / 2} class="w {wcls(n.ann.in)}" />
			<line x1={n.w / 2 + 8} y1={n.h / 2} x2={n.w} y2={n.h / 2} class="w {wcls(n.ann.out)}" />
			<line x1={n.w / 2 - 8} y1="2" x2={n.w / 2 - 8} y2={n.h - 2} class="post" />
			<line x1={n.w / 2 + 8} y1="2" x2={n.w / 2 + 8} y2={n.h - 2} class="post" />
			<text x={n.w / 2} y={n.h / 2 + 3.5} text-anchor="middle" class="mark edgemark">{n.ann.el.mode === 'N' ? 'N' : 'P'}</text>
			<text x={n.w / 2} y={n.h + 12} text-anchor="middle" class="operand">{trunc(n.ann.el.ref)}</text>
			{#if !n.ann.el._diff && descLine(n.ann.el.ref, n.w)}<text x={n.w / 2} y={n.h + (valText(r, n.ann.el.ref) ? 35 : 23)} text-anchor="middle" class="nx-desc">{descLine(n.ann.el.ref, n.w)}</text>{/if}
			{#if valText(r, n.ann.el.ref)}
				<text x={n.w / 2} y={n.h + 24} text-anchor="middle" class="liveval" class:lit={n.ann.val === true} class:enum={liveEnum(addrOf(r, n.ann.el.ref))}>{valText(r, n.ann.el.ref)}</text>
			{/if}
		{:else if n.kind === 'coil'}
			<title>{n.ann.el.mode ? n.ann.el.mode + ' ' : ''}{n.ann.el.ref} = {sampleValue ? valText(r, n.ann.el.ref) || "unknown" : formatLive(lv(r, n.ann.el.ref), addrOf(r, n.ann.el.ref))}{liveTypeNote(addrOf(r, n.ann.el.ref))}{diffNote(n.ann.el)}{editable ? ' — dblclick: retag · M: mode · Del · drag to reorder' : ''}{descTail(n.ann.el.ref)}</title>
			<line x1="0" y1={n.h / 2} x2={n.w / 2 - 12} y2={n.h / 2} class="w {wcls(n.ann.in)}" />
			<line x1={n.w / 2 + 12} y1={n.h / 2} x2={n.w} y2={n.h / 2} class="w {wcls(n.ann.val)}" />
			<path d="M {n.w / 2 - 8} 2 Q {n.w / 2 - 16} {n.h / 2} {n.w / 2 - 8} {n.h - 2}" fill="none" class="post" />
			<path d="M {n.w / 2 + 8} 2 Q {n.w / 2 + 16} {n.h / 2} {n.w / 2 + 8} {n.h - 2}" fill="none" class="post" />
			{#if n.ann.el.mode}
				<text x={n.w / 2} y={n.h / 2 + 4} text-anchor="middle" class="mark">{n.ann.el.mode}</text>
			{/if}
			<text x={n.w / 2} y={n.h + 12} text-anchor="middle" class="operand">{trunc(n.ann.el.ref)}</text>
			{#if !n.ann.el._diff && descLine(n.ann.el.ref, n.w)}<text x={n.w / 2} y={n.h + (valText(r, n.ann.el.ref) ? 35 : 23)} text-anchor="middle" class="nx-desc">{descLine(n.ann.el.ref, n.w)}</text>{/if}
			{#if valText(r, n.ann.el.ref)}
				<text x={n.w / 2} y={n.h + 24} text-anchor="middle" class="liveval" class:lit={n.ann.val === true} class:enum={liveEnum(addrOf(r, n.ann.el.ref))}>{#if liveForced(addrOf(r, n.ann.el.ref))}<tspan class="nx-forced-mark">{'F '}</tspan>{/if}{valText(r, n.ann.el.ref)}</text>
			{/if}
		{:else if n.kind === 'fn'}
			<title>{functionLabel(n.ann.el)}{diffNote(n.ann.el)}{editable ? ' — dblclick: edit the call (any function) · Del · drag to move' : ''}</title>
			<rect x="0" y="0" width={n.w} height={n.h} rx="4" class="box" />
			<text x={n.w / 2} y={n.h / 2 + 3.5} text-anchor="middle" class="fntext">{functionLabel(n.ann.el)}</text>
			{#if n.ann.el.ref && sampleValue}
				<text x={n.w / 2} y={n.h + 13} text-anchor="middle" class="liveval">{valText(r, n.ann.el.ref + '.PV')}</text>
			{/if}
		{:else if n.kind === 'assign'}
			<title>{'{ ' + (n.ann.el.text ?? '') + ' }'}{diffNote(n.ann.el)}{editable ? ' — dblclick: edit the assignment(s) · Del · drag to move' : ''}</title>
			<rect x="0" y="0" width={n.w} height={n.h} rx="4" class="box" />
			{@const lines = assignLines(n.ann.el.text)}
			{#each lines as line, li (li)}
				<text x={n.w / 2} y={n.h / 2 + assignLineDy(li, lines.length)} text-anchor="middle" class="fntext">{line}</text>
			{/each}
		{:else if n.kind === 'fb'}
			<title>{n.ann.el.inst} : {n.ann.el.type}({n.ann.el.args}){diffNote(n.ann.el)}{isCxt
				? (editable && model.cxt?.[r.line]?.fb ? ' — double-click to edit EN and pin bindings' : '')
				: (editable ? ' — dblclick the name: rename the instance · dblclick the body: edit args · Del · drag to move' : '')}{descTail(n.ann.el.inst)}</title>
			<rect x="0" y="0" width={n.w} height={n.h} rx="3" class="box fbbox" />
			<rect x="0" y={-L.LABEL_TOP - 8} width={n.w} height={L.LABEL_TOP + 28} class="fbhead" />
			<text x={n.w / 2} y="-4" text-anchor="middle" class="operand inst">{n.ann.el.inst}</text>
			<text x={n.w / 2} y="15" text-anchor="middle" class="fbtype">{n.ann.el.type}</text>
			{#if n.ann.el.args}
				<text x={n.w / 2} y={n.h - 5} text-anchor="middle" class="fbargs">{fitArgs(n.ann.el.args)}</text>
			{/if}
			<text x="3" y="9" class="pin">{n.ann.el.powerIn}</text>
			<text x={n.w - 3} y="9" text-anchor="end" class="pin">{n.ann.el.powerOut}</text>
		{/if}
		{#if n.ann.el._diff}
			<rect
				class="dmark {n.ann.el._diff}"
				x="-4"
				y={-L.LABEL_TOP - 2}
				width={n.w + 8}
				height={n.h + L.LABEL_TOP + 16}
				rx="4"
			/>
			{#if n.ann.el._diff === 'changed' && n.ann.el._was}
				<text x={n.w / 2} y={n.h + 24} text-anchor="middle" class="dwas">was {trunc(n.ann.el._was, 20)}</text>
			{:else if n.ann.el._diff === 'removed'}
				<text x={n.w / 2} y={n.h + 24} text-anchor="middle" class="dwas gone">removed</text>
			{/if}
		{/if}
	</g>
{/snippet}

<!-- One series of a rung ('' = the root; '1.0' = leg 0 of the branch at
     index 1): its elements, then its branches — each branch ONE <g> that
     wraps a <g> per leg, which renders that leg's series the same way. So
     the DOM nests like the rung: g.branch > g.leg > g.node (and deeper
     branches), and a branch is addressable, selectable and testable. -->
{#snippet series(r: LdRung, lay: RungLayout, key: string)}
	{#each lay.nodes.filter((n) => n.coil !== undefined ? key === '' : seriesKey(n.path) === key) as n (n.coil !== undefined ? 'c' + n.coil : n.path?.join('.'))}
		{@render nodeEl(r, n)}
	{/each}
	{#each lay.branches.filter((b) => seriesKey(b.path) === key) as br (br.path.join('.'))}
		<g
			class="branch"
			role="group"
			aria-label="OR branch, {br.legYs.length} legs"
			data-kind="branch"
			data-id={`branch:${r.name}:${br.path.join('.')}`}
			data-rung={r.name}
			data-path={br.path.join('.')}
			data-legs={br.legYs.length}
			class:selected={isSel(r.name, br.path)}
			class:dadd={br.ann.el._diff === 'added'}
			class:drem={br.ann.el._diff === 'removed'}
			class:dchg={br.ann.el._diff === 'changed'}
			class:editable
			use:branchInteract={{ rung: r.name, br }}
		>
			<rect class="branch-hit" x={br.x} y={br.y} width={br.w} height={br.h} rx="4">
				<title>OR branch, {br.legYs.length} legs{editable ? ' — click its rails: select · O: add a leg · Del · B: branch around it · Ctrl+C/X' : ''}</title>
			</rect>
			{#if canEditRung(r.name)}
				<!-- The branch's handle: an OR tab on its left rail, between the
				     first two legs (the gap column left of the rail is always
				     clear there), so a branch is selectable at sight. -->
				{@const tx = br.x + 8 - L.BRANCH_OUTER_GAP / 2}
				{@const ty = (br.legYs[0] + br.legYs[1]) / 2}
				<g class="branch-tab" data-kind="branch-tab" transform="translate({tx}, {ty})">
					<title>OR branch — click: select · Del deletes it · ✕ on a leg deletes that leg</title>
					<rect x="-8.5" y="-7" width="17" height="14" rx="3" />
					<text y="3" text-anchor="middle">OR</text>
				</g>
			{/if}
			{#each br.legYs as _y, li (li)}
				<g class="leg" role="group" aria-label="leg {li + 1} of {br.legYs.length}" data-kind="leg" data-path={[...br.path, li].join('.')}>
					{@render series(r, lay, [...br.path, li].join('.'))}
				</g>
			{/each}
		</g>
	{/each}
{/snippet}

<!-- svelte-ignore a11y_no_static_element_interactions a11y_click_events_have_key_events a11y_no_noninteractive_tabindex -->
<div class="wrap" bind:this={wrapEl} class:dragging={drag?.started} tabindex={editable ? 0 : undefined} use:keyInteract use:measureView>
	{#if editable}
		<div class="palette" onclick={(e) => e.stopPropagation()}>
			{#each PALETTE.filter(item => !isCxt || item.cxt) as item (item.label)}
				<button
					data-kind="chip"
					data-id={item.label}
					title="{item.title} — click to append at the selection, or drag onto a rung"
					onpointerdown={(e) => beginPaletteDrag(e, item)}
				>{item.label}</button>
			{/each}
			{#if isCxt && model.omronFBs}
				<button title="Omron Function Blocks" aria-expanded={!!omronPicking} onclick={toggleOmronFBPicker}>FB…</button>
			{/if}
			<span class="sep"></span>
			{#if !isCxt}<button title="Add a comment (after the selection; dblclick it to edit, empty text deletes)" onclick={addNote}>//</button>{/if}
			<button title="Add a rung at the bottom" onclick={addRung}>+ rung</button>
			<span class="sep"></span>
			{#if !isCxt}
			<button title={selected?.whole ? `Cut rung ${selected.rung} (Ctrl+X)` : 'Cut the selected element — or the rung, when its name is selected (Ctrl+X)'} disabled={!canCopy} onclick={() => doCut()}>✂</button>
			<button title={selected?.whole ? `Copy rung ${selected.rung} (Ctrl+C) — it pastes as a new rung, its blocks renamed` : 'Copy the selected element — or the rung, when its name is selected (Ctrl+C)'} disabled={!canCopy} onclick={() => doCopy()}>⧉</button>
			<button title={clipboard?.rung ? `Paste rung ${clipboard.rung.name} below the selected rung (Ctrl+V)` : 'Paste after the selection (Ctrl+V)'} disabled={!clipboard} onclick={() => doPaste()}>⎘</button>
			{/if}
			<button title={selected?.whole ? `Delete rung ${selected.rung} (Del)` : 'Delete the selected element — or the rung, when its name is selected (Del)'} disabled={!selected} onclick={() => doDelete()}>✕</button>
			<button
				data-kind="chip"
				data-id="or"
				title={selPaths(selected).length > 1
					? `OR the ${selPaths(selected).length} selected elements: one branch, a leg each (O)`
					: 'OR: with several elements selected (Ctrl/Shift-click), ONE branch with a leg each; with a branch selected, one more leg; with one element, a 2-leg OR around it (O)'}
				disabled={!canOr}
				onclick={() => doOr()}
			>OR</button>
			{#if !isCxt && undeclared.length}
				<span class="sep"></span>
				<button
					class="declare"
					title="{undeclared.map((u) => u.name).join(', ')} {undeclared.length === 1 ? 'is' : 'are'} used here but not declared — click to declare"
					onclick={() => (declaring = !declaring)}
				>⚠ declare {undeclared.length === 1 ? undeclared[0].name : undeclared.length + ' names'}…</button>
			{/if}
			{#if omronPicking}
				<OmronFBPicker
					inventory={model.omronFBs}
					rung={omronPicking.rung}
					call={omronPicking.cxtLine === undefined ? undefined : model.cxt?.[omronPicking.cxtLine]?.fb}
					onCommit={commitOmronFB}
					onClose={() => (omronPicking = null)}
				/>
			{/if}
			{#if picking}
				<LdBlockPicker types={fbTypes} {freeInst} onInsert={insertBlock} onClose={() => (picking = null)} />
			{/if}
			{#if declaring && undeclared.length}
				<!-- svelte-ignore a11y_no_static_element_interactions -->
				<div class="declpop" onpointerdown={(e) => e.stopPropagation()}>
					{#each undeclared as u (u.pou + ':' + u.name)}
						<div class="declrow" data-pou={u.pou}>
							<span class="declname" title={u.tag ? `nautilus.yaml: ${u.tag.role ?? ''} ${u.tag.type ?? ''} ${u.tag.desc ?? ''}` : u.pou ? `used in FUNCTION_BLOCK ${u.pou}` : 'not a nautilus.yaml tag'}>{u.name}{#if u.pou}<span class="declpou"> · {u.pou}</span>{/if}</span>
							{#if u.pou}
								{#each [u.writes ? 'VAR_OUTPUT' : 'VAR_INPUT', u.writes ? 'VAR_INPUT' : 'VAR_OUTPUT'] as section, i (section)}
									<button
										class="declbtn"
										class:primary={i === 0}
										data-name={u.name}
										data-section={section}
										data-pou={u.pou}
										title="a pin of {u.pou} — add it to its {section}"
										onclick={() => declare(u.name, section, u.type, u.pou)}
									>{section} : {u.type}</button>
								{/each}
							{:else if u.tag}
								<button
									class="declbtn primary"
									data-name={u.name}
									data-section="VAR_EXTERNAL"
									title="the project tag — add it to this program's VAR_EXTERNAL{u.tagType !== (u.tag.type || 'BOOL') ? ` (typed ${u.tagType} by its use; the manifest seed says ${u.tag.type})` : ''}"
									onclick={() => declare(u.name, 'VAR_EXTERNAL', u.tagType || 'BOOL')}
								>VAR_EXTERNAL : {u.tagType || 'BOOL'}</button>
							{/if}
							<button
								class="declbtn"
								data-name={u.name}
								data-section="VAR"
								data-pou={u.pou}
								title={u.pou ? `a local of ${u.pou} — add it to its VAR` : 'a retained local of this program — add it to VAR'}
								onclick={() => declare(u.name, 'VAR', u.type, u.pou)}
							>VAR : {u.type}</button>
						</div>
					{/each}
				</div>
			{/if}
		</div>
	{/if}
	<div
		class="ladder"
		style:--z={zoom}
		data-zoom-content
		data-natural-w={naturalW}
		onclick={() => (selected = null)}
	>
		{#each blocks as b (b.t === 'rung' ? 'r:' + b.x.r.name : b.t === 'pou' ? 'p:' + b.name : 'n:' + b.idx)}
			{#if b.t === 'pou'}
				<div class="pouhead" title="a FUNCTION_BLOCK written in ladder — callable from any language">
					<span class="poukw">FUNCTION_BLOCK</span> <span class="pouname">{b.name}</span>
					{#if b.pins}<span class="poupins">{b.pins}</span>{/if}
					{#if showLive && live.enabled}
						{@const mon = fbMonitor(b.name)}
						<button
							type="button"
							class="poumon"
							class:none={!mon.inst}
							data-fb-monitor={b.name}
							title="which called instance this block's live values read from — click to choose"
							onclick={(e) => {
								e.stopPropagation();
								onPickMonitor?.(b.name);
							}}>{fbMonitorTitle(mon.inst, mon.candidates)}</button
						>
					{/if}
				</div>
			{:else if b.t === 'note'}
				<div
					class="note"
					data-kind="comment"
					data-id={`note:${b.idx}`}
					class:editable={editable && !isCxt}
					title={editable && !isCxt ? 'comment — double-click to edit (Ctrl+Enter saves); empty text deletes' : undefined}
					use:noteInteract={{ idx: b.idx, text: b.text }}
				>
					{#each b.text.split('\n') as line, i (i)}
						{#if i === 0 && editable && model.cxt?.[b.line]?.deletable}
							<button type="button" class="cxt-rung-name" class:selected={selected?.cxtLine === b.line}
								title="Select rung (Delete removes it)"
								onclick={(event) => selectWholeRung(event, line, b.line)}>{line}</button>
						{:else}
							<div class="noteline">{line}</div>
						{/if}
					{/each}
				</div>
			{:else}
				{@const { r, lay, problems } = b.x}
			<svg
				width={canvasW * zoom}
				height={lay.height * zoom}
				viewBox="0 0 {canvasW} {lay.height}"
				class="rsvg {status[r.name] ?? ''}"
				data-kind="rung"
				data-id={r.name}
			>
				{#if status[r.name]}
					<rect x="0" y="2" width="4" height={lay.height - 4} rx="2" class="statusbar" />
					<text x={canvasW - L.RAIL_LEFT} y="11" text-anchor="end" class="statustag">{status[r.name]}</text>
				{/if}
				{#if selected?.whole && selected.rung === r.name}
					<rect x="1" y="1" width={canvasW - 2} height={lay.height - 2} rx="4" class="rungsel" />
				{/if}
				<line x1={L.RAIL_X} y1="0" x2={L.RAIL_X} y2={lay.height} class="rail" />
				<line x1={canvasW - L.RAIL_X} y1="0" x2={canvasW - L.RAIL_X} y2={lay.height} class="rail" />
				<text x={problems.length ? L.RAIL_LEFT + 14 : L.RAIL_LEFT} y="11">
					<tspan
						class="rungname"
						data-kind="chip"
						data-id={r.name}
						class:bad={problems.length > 0}
						class:editable={canSelectRung(r)}
						class:selected={selected?.whole === true && selected.rung === r.name}
						use:rungNameInteract={r}
					>{#if canSelectRung(r)}<title>rung {r.name} — click: select the rung (Del deletes it){isCxt ? '' : ' · dblclick: rename'}</title>{/if}{r.name}</tspan>
					{#if r.comment}
						<tspan
							dx="8"
							class="rungcomment"
							data-kind="comment"
							data-id={`rungcomment:${r.name}`}
							class:editable={editable && !isCxt}
							use:rungCommentInteract={{ rung: r.name, comment: r.comment }}
						>(* {r.comment} *)</tspan>
					{:else if editable && !isCxt}
						<tspan
							dx="8"
							class="rungcomment ghosttext"
							data-kind="comment"
							data-id={`rungcomment:${r.name}`}
							use:rungCommentInteract={{ rung: r.name, comment: '' }}
						><title>dblclick to add a rung comment</title>(* … *)</tspan>
					{/if}
				</text>
				{#if problems.length}
					<g class="diag" transform="translate({L.RAIL_LEFT + 3}, 7)">
						<title>{problems.map((p) => p.message).join('\n')}</title>
						<circle r="6" class="diagdot" />
						<text y="3" text-anchor="middle" class="diagmark">!</text>
					</g>
				{/if}

				{#each lay.wires as w, i (i)}
					<line x1={w.x1} y1={w.y1} x2={w.x2} y2={w.y2} class="w {wcls(w.on)}" />
				{/each}
				{#each lay.vlines as v, i (i)}
					<line x1={v.x} y1={v.y1} x2={v.x} y2={v.y2} class="w {wcls(v.on)}" />
				{/each}

				{@render series(r, lay, '')}

				{#if canEditRung(r.name)}
					{#each lay.spots as s, i (i)}
						<g
							class="spot"
							data-kind="chip"
							data-id={`spot:${r.name}:${i}`}
							data-spot={spotData(r.name, s)}
							data-branch={s.op === 'leg' ? `branch:${r.name}:${s.branch?.join('.')}` : undefined}
							aria-label={s.op === 'leg' ? `add an OR leg to branch ${s.branch?.join('.')}` : undefined}
							transform="translate({s.x}, {s.y})"
							use:spotInteract={{ rung: r.name, spot: s }}
						>
							<title>{s.op === 'insert' ? 'insert here (click: contact; or drop a palette item)' : s.op === 'coil' ? 'add a coil here' : 'add a branch leg'}</title>
							<circle r="9" class="spot-hit" />
							<circle r="6.5" class="spot-dot" />
							<text y="3.9" text-anchor="middle" class="spot-plus">+</text>
						</g>
					{/each}
					<!-- A selected branch's leg ✕ handles, drawn after the ⊕ spots:
					     leg 0's ✕ sits just below the insert spot ahead of the
					     branch, and the one drawn last takes the click. -->
					{#each lay.branches as br (br.path.join('.'))}
						{#if isSel(r.name, br.path)}
							{#each br.legYs as y, li (li)}
								<g
									class="leg-del"
									role="button"
									aria-label="delete leg {li + 1} of {br.legYs.length}"
									data-kind="leg-del"
									data-branch={`branch:${r.name}:${br.path.join('.')}`}
									data-leg={li}
									transform="translate({br.x + 8 - L.BRANCH_OUTER_GAP / 2}, {y + 12})"
									use:legDelInteract={{ rung: r.name, br, leg: li }}
								>
									<title>delete leg {li + 1}{br.legYs.length <= 2 ? ' (the branch becomes a plain series)' : ''}</title>
									<circle r="6.5" />
									<path d="M -2.6 -2.6 L 2.6 2.6 M 2.6 -2.6 L -2.6 2.6" />
								</g>
							{/each}
						{/if}
					{/each}
				{/if}
			</svg>
			{/if}
		{/each}
	</div>
	{#if drag?.started}
		<div class="ghost" style="left: {drag.x + 10}px; top: {drag.y + 8}px">
			{drag.kind === 'palette' ? drag.item.label : (drag.node.ann.el.ref ?? drag.node.ann.el.inst ?? drag.node.ann.el.fn)}
		</div>
	{/if}
</div>

<svelte:window onpointermove={onPointerMove} onpointerup={onPointerUp} />

<style>
	.cxt-rung-name {
		padding: 0;
		border: 0;
		background: transparent;
		color: inherit;
		font: inherit;
		cursor: pointer;
		text-align: left;
	}
	.cxt-rung-name:hover, .cxt-rung-name.selected {
		text-decoration: underline;
	}

	.wrap.dragging {
		user-select: none;
		-webkit-user-select: none;
	}
	.wrap {
		display: flex;
		flex-direction: column;
		width: max-content;
		min-width: 100%;
		outline: none;
	}
	.palette {
		position: sticky;
		top: 0;
		left: 0;
		/* pane-wide (ZoomPane's --pane-w), so sticky-left holds when a
		   zoomed diagram scrolls sideways */
		box-sizing: border-box;
		width: var(--pane-w, auto);
		z-index: 10;
		display: flex;
		gap: 4px;
		align-items: center;
		padding: 5px 14px;
		/* opaque: scrolled rungs must not show through the buttons */
		background: var(--nx-bg);
		border-bottom: 1px solid var(--nx-border);
		font-family: var(--nx-mono);
	}
	.palette button {
		padding: 2px 8px;
		border: 1px solid var(--nx-border);
		border-radius: 3px;
		background: transparent;
		color: var(--nx-ui-ink);
		font-size: 11px;
		font-family: var(--nx-mono);
		cursor: grab;
		white-space: nowrap;
	}
	.palette button:hover {
		border-color: var(--nx-accent);
		background: var(--nx-hover);
	}
	.palette button:disabled {
		opacity: 0.35;
		cursor: default;
	}
	.palette button:disabled:hover {
		border-color: var(--nx-border);
		background: transparent;
	}
	.palette button.declare {
		border-color: var(--nx-warn);
		color: var(--nx-warn);
		cursor: pointer;
	}
	.declpop {
		position: absolute;
		top: calc(100% + 2px);
		right: 14px;
		z-index: 30;
		display: flex;
		flex-direction: column;
		gap: 3px;
		padding: 6px;
		background: var(--nx-panel-bg);
		border: 1px solid var(--nx-border);
		border-radius: 5px;
		box-shadow: var(--nx-shadow);
	}
	.declrow {
		display: flex;
		align-items: center;
		gap: 6px;
	}
	.declpou {
		font-size: 10px;
		color: var(--nx-muted);
	}
	.mark.edgemark {
		font-size: 9px;
	}
	.declname {
		min-width: 90px;
		font-size: 12px;
		color: var(--nx-ui-ink);
	}
	.palette .declrow button {
		cursor: pointer;
	}
	.palette .declrow button.primary {
		background: var(--nx-btn-bg);
		color: var(--nx-btn-ink);
		border-color: transparent;
	}
	.fbhead {
		fill: transparent;
	}
	.palette .sep {
		width: 1px;
		height: 16px;
		background: var(--nx-border);
		margin: 0 4px;
	}
	/* Everything inside .ladder scales with --z (the SVGs through their
	   width/height), so the zoom anchor maps exactly. */
	.ladder {
		display: flex;
		flex-direction: column;
		padding: calc(10px * var(--z)) calc(14px * var(--z));
		/* room under the last rung for the zoom controls (bottom-left,
		   ~110px tall): its first elements can always scroll out from
		   under them */
		padding-bottom: calc(10px * var(--z) + 120px);
		font-family: var(--nx-mono);
		width: max-content;
	}
	svg {
		display: block;
		overflow: visible;
	}
	.rail {
		stroke: var(--nx-ink);
		stroke-width: 3;
	}
	/* diff overlay — ladder gets its OWN palette: green is power here, so
	   added = cyan, changed = amber, removed = red (theme.css --nx-ld-*). */
	.wrap {
		--nxld-added: var(--nx-ld-added);
		--nxld-changed: var(--nx-ld-changed);
		--nxld-removed: var(--nx-removed);
	}
	.rsvg.removed {
		opacity: 0.45;
	}
	.rsvg.added .statusbar,
	.rsvg.added .statustag {
		fill: var(--nxld-added);
	}
	.rsvg.removed .statusbar,
	.rsvg.removed .statustag {
		fill: var(--nxld-removed);
	}
	.rsvg.changed .statusbar,
	.rsvg.changed .statustag {
		fill: var(--nxld-changed);
	}
	/* element-level diff marks inside a changed rung */
	.node.dadd .post,
	.node.dadd .box {
		stroke: var(--nxld-added);
	}
	.node.dadd .operand,
	.node.dadd .fntext,
	.node.dadd .fbtype {
		fill: var(--nxld-added);
	}
	.node.dchg .post,
	.node.dchg .box {
		stroke: var(--nxld-changed);
	}
	.node.dchg .operand,
	.node.dchg .fntext,
	.node.dchg .fbtype {
		fill: var(--nxld-changed);
	}
	.node.drem {
		opacity: 0.5;
	}
	.node.drem .post,
	.node.drem .box {
		stroke: var(--nxld-removed);
	}
	.node.drem .operand,
	.node.drem .fntext,
	.node.drem .fbtype {
		fill: var(--nxld-removed);
	}
	/* the outline box + "was …" line that make a mark unmissable */
	.dmark {
		fill: transparent;
		stroke-width: 1.4;
		stroke-dasharray: 3 2;
		pointer-events: none;
	}
	.dmark.added {
		stroke: var(--nxld-added);
	}
	.dmark.changed {
		stroke: var(--nxld-changed);
	}
	.dmark.removed {
		stroke: var(--nxld-removed);
	}
	.dwas {
		font-size: 9px;
		font-style: italic;
		fill: var(--nxld-changed);
	}
	.dwas.gone {
		text-decoration: line-through;
		fill: var(--nxld-removed);
	}
	.statustag {
		font-size: 9px;
		font-weight: 700;
		font-style: italic;
	}
	.rungname {
		font-size: 10px;
		fill: var(--nx-muted);
		font-style: italic;
	}
	.rungname.bad {
		fill: var(--nx-err);
		font-weight: 700;
	}
	.rungname.editable {
		cursor: pointer;
	}
	.rungname.selected {
		fill: var(--nx-accent);
		font-weight: 700;
		font-style: normal;
	}
	.rungsel {
		fill: none;
		stroke: var(--nx-accent);
		stroke-width: 1.5;
		stroke-dasharray: 4 3;
	}
	.rungcomment {
		font-size: 10px;
		fill: var(--nx-comment);
		font-style: italic;
	}
	.rungcomment.editable {
		cursor: pointer;
	}
	.ghosttext {
		opacity: 0;
		cursor: pointer;
		transition: opacity 0.12s;
	}
	svg:hover .ghosttext {
		opacity: 0.45;
	}
	.pouhead {
		margin: calc(14px * var(--z)) 0 calc(2px * var(--z));
		padding: calc(3px * var(--z)) calc(8px * var(--z));
		border-left: calc(3px * var(--z)) solid var(--nx-link);
		font-size: calc(11px * var(--z));
		opacity: 0.9;
	}
	.poukw {
		font-weight: 600;
		opacity: 0.7;
	}
	.poumon {
		margin-left: auto;
		font: inherit;
		font-size: 11px;
		color: var(--vscode-charts-green);
		background: none;
		border: 1px solid transparent;
		border-radius: 4px;
		padding: 0 6px;
		cursor: pointer;
	}
	.poumon.none {
		color: var(--vscode-descriptionForeground);
	}
	.poumon:hover {
		border-color: var(--vscode-focusBorder);
	}
	.pouname {
		font-weight: 700;
	}
	.poupins {
		opacity: 0.7;
		margin-left: calc(8px * var(--z));
	}
	.note {
		align-self: flex-start;
		margin: calc(4px * var(--z)) 0 calc(6px * var(--z)) calc(20px * var(--z));
		padding: calc(3px * var(--z)) calc(8px * var(--z));
		border: 1px dashed color-mix(in srgb, var(--nx-comment) 55%, transparent);
		border-radius: calc(4px * var(--z));
		color: var(--nx-comment);
		font-style: italic;
		font-size: calc(11px * var(--z));
		line-height: calc(15px * var(--z));
		white-space: pre;
	}
	.note.editable {
		cursor: text;
	}
	.noteline {
		min-height: calc(15px * var(--z));
	}
	.diagdot {
		fill: var(--nx-err);
	}
	.diagmark {
		font-size: 9px;
		font-weight: 800;
		fill: var(--nx-bg);
	}
	.w {
		stroke: var(--nx-ink);
		stroke-width: 2;
		opacity: 0.9;
	}
	.w.on {
		stroke: var(--nx-ok);
		opacity: 1;
	}
	.w.off {
		opacity: 0.3;
	}
	.post {
		stroke: var(--nx-ink);
		stroke-width: 2;
	}
	.node.on .post {
		stroke: var(--nx-ok);
	}
	.node.off .post {
		opacity: 0.5;
	}
	.node.editable {
		cursor: grab;
	}
	.hit {
		fill: transparent;
		pointer-events: all;
	}
	/* A branch's own box: invisible until hovered or selected; clicks on
	   its rails / the space between legs select the whole branch. */
	.branch-hit {
		fill: transparent;
		stroke: none;
	}
	.branch.editable > .branch-hit {
		pointer-events: all;
		cursor: pointer;
	}
	.branch.editable > .branch-hit:hover {
		stroke: color-mix(in srgb, var(--nx-accent) 45%, transparent);
		stroke-dasharray: 4 3;
	}
	/* The OR tab: always there while editing, quiet until the rung is
	   hovered, the accent when its branch is selected. */
	.branch-tab {
		cursor: pointer;
		opacity: 0.55;
		transition: opacity 0.12s;
	}
	svg:hover .branch-tab {
		opacity: 0.85;
	}
	.branch-tab:hover,
	.branch.selected > .branch-tab {
		opacity: 1;
	}
	.branch-tab rect {
		fill: var(--nx-bg);
		stroke: var(--nx-blue);
		stroke-width: 1.2;
		pointer-events: all;
	}
	.branch-tab text {
		font-family: var(--nx-mono);
		font-size: 8px;
		font-weight: 700;
		fill: var(--nx-blue);
		pointer-events: none;
	}
	.branch-tab:hover rect {
		fill: color-mix(in srgb, var(--nx-blue) 20%, var(--nx-bg));
	}
	.branch.selected > .branch-tab rect {
		fill: var(--nx-accent);
		stroke: var(--nx-accent);
	}
	.branch.selected > .branch-tab text {
		fill: var(--nx-bg);
	}
	.leg-del {
		cursor: pointer;
	}
	.leg-del circle {
		fill: var(--nx-bg);
		stroke: var(--nx-removed);
		stroke-width: 1.2;
		pointer-events: all;
	}
	.leg-del path {
		stroke: var(--nx-removed);
		stroke-width: 1.5;
		stroke-linecap: round;
		pointer-events: none;
	}
	.leg-del:hover circle {
		fill: color-mix(in srgb, var(--nx-removed) 20%, var(--nx-bg));
	}
	.branch.selected > .branch-hit {
		fill: color-mix(in srgb, var(--nx-accent) 7%, transparent);
		stroke: var(--nx-accent);
		stroke-width: 1.4;
		stroke-dasharray: 5 3;
	}
	.node.selected .hit {
		fill: color-mix(in srgb, var(--nx-accent) 14%, transparent);
		stroke: var(--nx-accent);
		stroke-width: 1.4;
	}
	.operand {
		font-size: 10px;
		fill: var(--nx-ui-ink);
	}
	.node.on .operand {
		fill: var(--nx-ok);
	}
	.liveval {
		font-size: 9px;
		fill: var(--nx-muted);
		font-weight: 600;
	}
	.liveval.lit {
		fill: var(--nx-ok);
	}
	/* an enumerated operand's member name (#246): italic, never quoted */
	.liveval.enum {
		font-style: italic;
		fill: var(--nx-enum);
	}
	.mark {
		font-size: 9px;
		font-weight: 700;
		fill: var(--nx-ui-ink);
	}
	.node.on .mark {
		fill: var(--nx-ok);
	}
	.box {
		fill: var(--nx-panel-bg);
		stroke: var(--nx-ink);
		stroke-width: 1.2;
	}
	.node.on .box {
		stroke: var(--nx-ok);
	}
	.node.off .box {
		opacity: 0.6;
	}
	.fntext {
		font-size: 10px;
		fill: var(--nx-ui-ink);
	}
	.node.on .fntext {
		fill: var(--nx-ok);
	}
	.inst {
		font-weight: 700;
	}
	.fbtype {
		font-size: 10px;
		fill: var(--nx-ui-ink);
		font-weight: 600;
	}
	.fbargs {
		font-size: 8.5px;
		fill: var(--nx-muted);
	}
	.pin {
		font-size: 7.5px;
		fill: var(--nx-muted);
	}
	.spot {
		cursor: copy;
		opacity: 0;
		transition: opacity 0.12s;
	}
	svg:hover .spot,
	.wrap.dragging .spot {
		opacity: 0.6;
	}
	.spot:hover {
		opacity: 1;
	}
	.spot-hit {
		fill: transparent;
		pointer-events: all;
	}
	.spot-dot {
		fill: var(--nx-bg);
		stroke: var(--nx-blue);
		stroke-width: 1.2;
		stroke-dasharray: 2 1.5;
	}
	.spot:hover .spot-dot {
		stroke-dasharray: none;
		fill: color-mix(in srgb, var(--nx-blue) 20%, var(--nx-bg));
	}
	.spot-plus {
		font-size: 11px;
		fill: var(--nx-blue);
		font-weight: 700;
	}
	.ghost {
		position: fixed;
		z-index: 50;
		pointer-events: none;
		padding: 2px 8px;
		border: 1px solid var(--nx-accent);
		border-radius: 3px;
		background: color-mix(in srgb, var(--nx-accent) 16%, var(--nx-bg));
		color: var(--nx-ui-ink);
		font-family: var(--nx-mono);
		font-size: 11px;
	}
</style>
