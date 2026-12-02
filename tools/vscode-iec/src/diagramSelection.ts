// The tag selected in each diagram webview (ladder, FBD, SFC; custom editor
// or preview panel), so the commands that act on "the tag here" (Toggle Bit,
// Set Live Value, Force, Unforce) act on the diagram's selection when a
// diagram has focus, the way they act on the identifier under the cursor in
// text.
import type * as vscode from "vscode";

type Panel = Pick<vscode.WebviewPanel, "active" | "onDidDispose">;

const selected = new Map<Panel, string | undefined>();

/** A webview's `{type: "diagramSelection", tag}` message: remember it for
 * that panel. Returns true when msg was one (the caller is done with it). */
export function trackDiagramSelection(panel: Panel, msg: unknown): boolean {
  const m = msg as { type?: unknown; tag?: unknown } | undefined;
  if (m?.type !== "diagramSelection") return false;
  if (!selected.has(panel)) panel.onDidDispose(() => selected.delete(panel));
  selected.set(panel, typeof m.tag === "string" && m.tag ? m.tag : undefined);
  return true;
}

/** A diagram webview's live-action messages, which every diagram surface
 * routes through this before its own handling: `diagramSelection` (the
 * selected element's tag, remembered for the panel) and `toggleBit` (T on a
 * selected element: `run("nautilus.toggleBit", tag)`). Returns true when msg
 * was one of them. */
export function handleDiagramLiveMessage(
  panel: Panel,
  msg: unknown,
  run: (command: string, tag: string) => void,
): boolean {
  if (trackDiagramSelection(panel, msg)) return true;
  const m = msg as { type?: unknown; tag?: unknown; fbType?: unknown } | undefined;
  // A FUNCTION_BLOCK heading's monitor chip: the same instance picker as
  // the text editor's CodeLens (nautilus.fb.monitor).
  if (m?.type === "pickFbMonitor") {
    if (typeof m.fbType === "string" && m.fbType) run("nautilus.fb.monitor", m.fbType);
    return true;
  }
  if (m?.type !== "toggleBit") return false;
  if (typeof m.tag === "string" && m.tag) run("nautilus.toggleBit", m.tag);
  return true;
}

/** The tag selected in the diagram that has focus, if one does. */
export function activeDiagramTag(): string | undefined {
  for (const [panel, tag] of selected) if (panel.active) return tag;
  return undefined;
}

/** True while a diagram webview has focus (its selection, or none, is what
 * "the tag here" means then, not a text cursor elsewhere). */
export function diagramHasFocus(): boolean {
  for (const panel of selected.keys()) if (panel.active) return true;
  return false;
}

/** A READ-ONLY Logix routine panel's live-action messages. Its names
 * resolve in a scope (a chip `Count` is MainProgram_Count), so a write by
 * the bare name would reach a namesake: whatever the webview sends, the
 * panel is remembered as focused with NO tag (palette commands then say
 * "select a tag" rather than falling back to a text cursor), and T,
 * Toggle Bit and the FB-monitor picker do nothing. The webview already
 * sends no tag; this keeps a regression there from reopening a write to
 * the wrong tag. Returns true when msg was one of these. */
export function readOnlyDiagramMessage(panel: Panel, msg: unknown): boolean {
  const m = msg as { type?: unknown } | undefined;
  if (m?.type === "diagramSelection") return trackDiagramSelection(panel, { type: "diagramSelection", tag: null });
  return m?.type === "toggleBit" || m?.type === "pickFbMonitor";
}
