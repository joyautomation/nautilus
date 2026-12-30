// Shared mimic-editor state (Svelte 5 runes module) + the op seam to the
// extension host. Every gesture ends in postOp(); the host applies it to
// the *.mimic.json text and the updated doc flows back as a mimicDoc
// message — the webview never owns the document, only in-flight gestures.
import { vscode } from '../vscodeApi';
import type { MimicDoc, MimicPipeAnchor } from '@joyautomation/nautilus-hmi';
import type { ComponentsManifest, Port } from './ports';
import { cloneSafe, opFailureMessage } from './opPayload';
import { writeRefusal } from './liveWrite';

/** Mirror of src/mimicOps.ts (extension host). Patch semantics: a key set
 * to null DELETES the optional field; a present value sets it. */
export type MimicOp =
	| { type: 'batch'; ops: MimicOp[] }
	| { type: 'setName'; name?: string | null }
	| { type: 'setCanvas'; width: number; height: number }
	| { type: 'setLook'; look?: 'isa101' | 'realistic' | null }
	| { type: 'addEquipment'; component: string; x: number; y: number; id?: string }
	| { type: 'moveEquipment'; id: string; x: number; y: number }
	| { type: 'updateEquipment'; id: string; patch: Record<string, unknown> }
	| { type: 'deleteEquipment'; id: string }
	| { type: 'setEquipmentPorts'; id: string; ports: Port[] | null }
	| {
			type: 'addPipe';
			points: [number, number][];
			id?: string;
			from?: MimicPipeAnchor;
			to?: MimicPipeAnchor;
			/** Route-suggestion gesture (autoroute.ts) — see EditorCanvas's
			 * finishPipe(): a port-to-port draw with zero interior clicks
			 * defaults its suggested route to 'orthogonal'. Absent = 'direct'. */
			routing?: 'direct' | 'orthogonal';
	  }
	| { type: 'setPipePoints'; id: string; points: [number, number][] }
	| { type: 'updatePipe'; id: string; patch: Record<string, unknown> }
	| { type: 'deletePipe'; id: string }
	| { type: 'addLabel'; text: string; x: number; y: number }
	| { type: 'updateLabel'; index: number; patch: Record<string, unknown> }
	| { type: 'deleteLabel'; index: number };

export type Selection =
	| { kind: 'equipment'; id: string }
	| { kind: 'pipe'; id: string }
	/** Shift-click on vertex handles builds this up, one pipe at a time —
	 * starting it (or a plain click on a pipe/stroke) clears the other mode. */
	| { kind: 'nodes'; pipeId: string; indices: number[] }
	/** A pipe's terminal (start/end) handle, clicked directly — distinct from
	 * plain `'pipe'` selection so a keyboard nudge (EditorCanvas's Arrow-key
	 * handling) knows WHICH end to move without guessing. Applies to a
	 * terminal handle whether or not it's currently anchored (an anchored
	 * end's nudge detaches-and-nudges; a plain terminal point's nudge just
	 * moves it, same as any vertex). PropsPanel treats this the same as a
	 * `'pipe'` selection (resolving `pipeId`), so the properties panel and
	 * the pipe-selected highlight/handles keep working from it unchanged. */
	| { kind: 'end'; pipeId: string; end: 'from' | 'to' }
	| { kind: 'label'; index: number }
	/** Several items (Shift- or Ctrl/Cmd-click, Ctrl+A, or a paste of more
	 * than one): equipment `ids` plus label indices `labels`. A drag on any
	 * of them, an arrow nudge and Del act on all; copy/cut/duplicate carry
	 * the equipment. */
	| { kind: 'multi'; ids: string[]; labels?: number[] };

export type Tool = 'select' | 'pipe' | 'label' | 'place';

/** Ports editing targets either the SHARED manifest entry for the
 * instance's component (every instance of that component inherits it) or
 * just this one instance (writes eq.ports). Manifest is the default —
 * that's the point of the manifest tier. */
export type PortsEditTarget = 'manifest' | 'instance';
export type PortsEdit = { id: string; target: PortsEditTarget };

/** Mirror of src/mimicComponents.ts's ManifestOp. */
export type ManifestOp = { type: 'setComponentPorts'; component: string; ports: Port[] | null };

export const ed = $state({
	doc: null as MimicDoc | null,
	title: 'mimic',
	/** Parse error from the host — the JSON is being hand-edited mid-keystroke. */
	error: '',
	/** Live tag snapshot from the controller; null = offline or live values
	 * off (defaults render). */
	tags: null as Record<string, unknown> | null,
	/** Mirrors `nautilus.liveValues.enabled` (the shared live switch — see
	 * toggleLive()); false = the host isn't polling at all. */
	liveEnabled: true,
	/** The controller is starting (the playground compiling the project):
	 * no tags yet, but not offline either. */
	liveStarting: false,
	/** Whether the host has reported live state yet: until it has, the pill
	 * says it is connecting rather than claiming "offline". */
	liveSeen: false,
	/** Resolved component ports, aggregated from the project's
	 * *.component.json sidecars and keyed by component name; null until the
	 * host's first mimicManifest message. */
	manifest: null as ComponentsManifest | null,
	/** Palette "custom components" section: names with a project sidecar
	 * and/or referenced by this doc's equipment, built-ins already excluded
	 * host-side (mimicEditor.ts's paletteCustomComponents). Empty until the
	 * first mimicManifest message. */
	customComponents: [] as string[],
	selection: null as Selection | null,
	tool: 'select' as Tool,
	placeComponent: '',
	/** Non-null while the ports editor is active for one equipment instance
	 * (see EditorCanvas's port-drag handles + PropsPanel's ports section). */
	portsEdit: null as PortsEdit | null,
	/** Whether dragging equipment/labels/pipe vertices snaps to GRID —
	 * mirrors the `nautilus.mimic.snapToGrid` setting (see the toolbar
	 * toggle in MimicApp.svelte and setSnapToGrid() below). Defaults on
	 * (existing behavior) until the host's first mimicConfig message.
	 * Shift-arrow nudging ignores this — it always steps by GRID. */
	snapToGrid: true,
	/** The HMI theme the canvas previews in (the toolbar's Dark/Light
	 * switch); null follows VS Code's light/dark kind. A view setting only:
	 * dark or light is the operator screen's choice, never the document's. */
	previewTheme: null as 'dark' | 'light' | null
});

/** The canvas's DOM-measured box for an equipment id (EditorCanvas's
 * eqBox(), registered while it is mounted) — for panels that need port
 * positions (PropsPanel's detach / Re-route) without a DOM of their own.
 * Deliberately not reactive: it is read inside gestures, never rendered. */
export const canvasBox: {
	measure: ((id: string) => { x: number; y: number; w: number; h: number } | undefined) | null;
} = { measure: null };

/** Post to the host with the op copied to plain data first (cloneSafe — a
 * `$state` proxy anywhere in it would otherwise make postMessage throw
 * DataCloneError and silently drop the op). Should the post still fail, the
 * user hears about it (the host shows it as a warning toast, like an op it
 * refuses) and the caller learns it through the `false` return — a gesture
 * must never be left half-committed on the canvas. */
function send(type: 'mimicOp' | 'manifestOp', op: { type: string }): boolean {
	try {
		vscode.postMessage({ type, op: cloneSafe(op) });
		return true;
	} catch (err) {
		const msg = opFailureMessage(op.type, err);
		try {
			vscode.postMessage({ type: 'mimicError', msg });
		} catch {
			// nothing left to tell
		}
		console.error('nautilus mimic: ' + msg);
		return false;
	}
}

/** While the document doesn't parse (ed.error), the canvas is a stale
 * read-only picture — MimicApp locks it, and ops are dropped here as a
 * backstop (a gesture already in flight, a keyboard nudge) so the host
 * isn't asked to edit text it would refuse with a warning toast apiece.
 * Returns whether the op reached the host. */
export function postOp(op: MimicOp): boolean {
	if (ed.error) return false;
	return send('mimicOp', op);
}

/** Commit a component-level ports edit to the project manifest. */
export function postManifestOp(op: ManifestOp): boolean {
	if (ed.error) return false;
	return send('manifestOp', op);
}

/** The live pill: the same `nautilus.liveValues.toggle` as the diagrams'
 * pill and the status-bar item; the host answers with a fresh mimicTags. */
export function toggleLive(): void {
	vscode.postMessage({ type: 'toggleLive' });
}

/** Write one tag on the running controller (POST /api/tags, through the
 * host): what an operator control on the canvas is handed as `write`.
 * Resolves to null once the controller took it, or the reason it didn't —
 * live values off, no controller, or the controller's own refusal — for
 * the control to show beside itself. */
let writeSeq = 0;
const pendingWrites = new Map<number, (error: string | null) => void>();
export function writeTag(name: string, value: unknown): Promise<string | null> {
	const refused = writeRefusal(ed);
	if (refused) return Promise.resolve(refused);
	const id = ++writeSeq;
	return new Promise((resolve) => {
		pendingWrites.set(id, resolve);
		try {
			vscode.postMessage({ type: 'writeTag', id, name, value: cloneSafe(value) });
		} catch (err) {
			pendingWrites.delete(id);
			resolve('could not send the write: ' + String(err));
		}
	});
}

/** The host's answer to one writeTag. */
export function writeResult(id: number, error: string | null): void {
	const resolve = pendingWrites.get(id);
	if (!resolve) return;
	pendingWrites.delete(id);
	resolve(error);
}

/** Leave the graphical editor for VS Code's text editor on this file —
 * the way out when the JSON doesn't parse. */
export function reopenAsText(): void {
	vscode.postMessage({ type: 'reopenAsText' });
}

export function trace(msg: string): void {
	vscode.postMessage({ type: 'mimicTrace', msg });
}

/** Tell the host the message listener is up — it answers with the current
 * doc + tags. Without this handshake the one-shot mimicDoc post can land
 * before the app's listener exists and the canvas waits forever. */
export function announceReady(): void {
	vscode.postMessage({ type: 'mimicReady' });
}

/** Flip the snap-to-grid toggle: update local state immediately (the
 * toolbar button reflects it right away) and ask the host to persist it as
 * `nautilus.mimic.snapToGrid` (workspace-scoped when a folder is open, same
 * convention as the live-values toggle) so it survives editor reloads. */
export function setSnapToGrid(value: boolean): void {
	ed.snapToGrid = value;
	vscode.postMessage({ type: 'setSnapToGrid', value });
}

/** Placement grid, canvas units. */
export const GRID = 10;
/** Round to the grid when snap-to-grid is on; otherwise round to the
 * nearest whole pixel (free dragging, but still integer coordinates in the
 * saved doc). Shift-arrow nudging (EditorCanvas's onkeydown) bypasses this
 * entirely and always steps by GRID, regardless of the toggle. */
export const snap = (v: number): number => (ed.snapToGrid ? Math.round(v / GRID) * GRID : Math.round(v));

/** The Style section's writes to style.yaml (mimicEditor.ts). */
export function postToHost(msg: { type: 'styleEdit'; base: string; text: string } | { type: 'askStyleOption'; component: string; kit: boolean } | { type: 'openStyle' | 'openStylePage' | 'styleReady' } | { type: 'mimicError'; msg: string }): void {
	vscode.postMessage(msg);
}
