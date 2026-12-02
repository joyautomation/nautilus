// The Logix view's decisions, free of any vscode import so they can be
// tested directly: the CLI arguments, the Controller Organizer tree built
// from `naut logix graph --list`, and which routines can be drawn yet.
//
// The tree is what a Logix programmer expects from Studio 5000: tasks, the
// programs each scans, their routines, and Add-On Instructions. Every
// routine is listed whatever its language — the bug this replaces is a
// view that drew the ladder routines only, so a program written in FBD
// looked like one NOP rung.

/** `naut logix graph --list` output (lang/l5x/outline.go). */
export interface Outline {
  controller: string;
  tasks: { name: string; type: string; rateMs?: number; programs: string[] }[];
  programs: { name: string; main?: string; disabled?: boolean; routines: OutlineRoutine[] }[];
  aois: { name: string; revision?: string; routines: OutlineRoutine[]; instances: AOIInstance[] }[];
}

export interface OutlineRoutine {
  name: string;
  type: string; // RLL | ST | FBD | SFC
  ref: string; // "Program:<p>/<r>" or "AOI:<a>/<r>": selects it for `naut logix graph`
  line: number;
}

export interface AOIInstance {
  tag: string;
  scope?: string;
  dims?: string;
}

/** The outline of the export on stdin. */
export function outlineArgs(): string[] {
  return ["logix", "graph", "--list", "-"];
}

/** One routine of the export on stdin, AOI routines included. Flags go
 * before the positional arguments: Go's flag package stops at the first
 * positional, so `- ref -aois` would read -aois as a third argument. */
export function routineArgs(ref: string): string[] {
  return ["logix", "graph", "-aois", "-", ref];
}

/** A failed `naut logix graph` call, worded for a person. A naut from
 * before --list (0.23 and older) rejects the flag: say to update rather
 * than show Go's flag error. */
export function graphFailure(stderr: string, fallback: string): string {
  if (/flag provided but not defined: -(-)?(list|aois)/.test(stderr)) {
    return "the Logix view needs a newer naut (after 0.23) — run nautilus: Install or Update the naut CLI";
  }
  const line = stderr.trim().split("\n").pop();
  return line ? line : fallback;
}

/** Which view shows a routine: the ladder view for RLL, the FBD preview
 * for FBD, a read-only text document for ST (`naut logix graph` emits
 * each). undefined for what is not shown yet (SFC), which is listed and
 * says so instead of disappearing. */
export function viewOf(type: string): "ld" | "fbd" | "st" | undefined {
  switch (type.toUpperCase()) {
    case "RLL":
      return "ld";
    case "FBD":
      return "fbd";
    case "ST":
      return "st";
  }
  return undefined;
}

/** Can this routine be drawn yet? */
export function drawable(type: string): boolean {
  return viewOf(type) !== undefined;
}

/** The message that hands a routine's model to the diagram webview, and
 * what it drew (rungs of a ladder, elements of an FBD sheet set). */
export function modelMessage(
  type: string,
  model: unknown,
  title: string
): { message: Record<string, unknown>; drawn: { rungs?: number; elements?: number } } {
  if (viewOf(type) === "fbd") {
    const nodes = (model as { nodes?: unknown[] }).nodes;
    return {
      message: { type: "model", model, title, readOnly: true },
      drawn: { elements: Array.isArray(nodes) ? nodes.length : 0 },
    };
  }
  const rungs = (model as { rungs?: unknown[] }).rungs;
  return {
    message: { type: "ldModel", model, title, readOnly: true },
    drawn: { rungs: Array.isArray(rungs) ? rungs.length : 0 },
  };
}

const LANGUAGE_NAMES: Record<string, string> = {
  RLL: "Ladder",
  FBD: "Function Block",
  ST: "Structured Text",
  SFC: "Sequential Function Chart",
};

export function languageName(type: string): string {
  return LANGUAGE_NAMES[type.toUpperCase()] ?? type;
}

/** What opening a routine that cannot be drawn yet says. */
export function notDrawnMessage(r: OutlineRoutine): string {
  return `nautilus: ${routineTitle(r)} is ${languageName(r.type)} (${r.type}), which the Logix view does not draw yet — it can show you the routine in the L5X instead.`;
}

export type TreeNode =
  | { kind: "folder"; label: string; children: TreeNode[] }
  | { kind: "task"; label: string; description: string; children: TreeNode[] }
  | { kind: "program"; label: string; description?: string; children: TreeNode[] }
  | { kind: "aoi"; label: string; description?: string; children: TreeNode[] }
  | { kind: "routine"; label: string; description: string; routine: OutlineRoutine; main: boolean };

function taskDescription(t: Outline["tasks"][number]): string {
  const kind = t.type ? t.type.charAt(0) + t.type.slice(1).toLowerCase() : "";
  return t.rateMs ? `${kind}, ${t.rateMs} ms` : kind;
}

function routineNode(r: OutlineRoutine, main: boolean): TreeNode {
  const parts = [r.type];
  if (main) parts.push("main");
  if (!drawable(r.type)) parts.push("not drawn yet");
  return { kind: "routine", label: r.name, description: parts.join(" · "), routine: r, main };
}

function programNode(p: Outline["programs"][number]): TreeNode {
  // The main routine first, as Studio lists it; the rest in export order.
  const rs = [...p.routines].sort((a, b) => Number(b.name === p.main) - Number(a.name === p.main));
  return {
    kind: "program",
    label: p.name,
    description: p.disabled ? "disabled" : undefined,
    children: rs.map((r) => routineNode(r, r.name === p.main)),
  };
}

/** The Controller Organizer: tasks and the programs they scan (in scan
 * order), programs no task scans, then Add-On Instructions. A program
 * scheduled in two tasks appears under both, as in Studio. Names compare
 * case-insensitively, as Logix compares them. */
export function buildTree(o: Outline): TreeNode[] {
  const byName = new Map(o.programs.map((p) => [p.name.toLowerCase(), p]));
  const scheduled = new Set<string>();
  const out: TreeNode[] = [];
  if (o.tasks.length) {
    out.push({
      kind: "folder",
      label: "Tasks",
      children: o.tasks.map((t) => ({
        kind: "task",
        label: t.name,
        description: taskDescription(t),
        children: t.programs.flatMap((name) => {
          const p = byName.get(name.toLowerCase());
          if (!p) return [];
          scheduled.add(name.toLowerCase());
          return [programNode(p)];
        }),
      })),
    });
  }
  const unscheduled = o.programs.filter((p) => !scheduled.has(p.name.toLowerCase()));
  if (unscheduled.length) {
    out.push({ kind: "folder", label: "Unscheduled Programs", children: unscheduled.map(programNode) });
  }
  if (o.aois.length) {
    out.push({
      kind: "folder",
      label: "Add-On Instructions",
      children: o.aois.map((a) => ({
        kind: "aoi",
        label: a.name,
        description: a.revision ? `v${a.revision}` : undefined,
        children: a.routines.map((r) => routineNode(r, false)),
      })),
    });
  }
  return out;
}

/** How a routine is named to a person: "MainProgram/Flow" for a
 * program's (Studio's own way of writing it), "AOI:Valve/Logic" for an
 * Add-On Instruction's, which could otherwise read as a program's. */
export function routineTitle(r: OutlineRoutine): string {
  return r.ref.replace(/^Program:/i, "");
}

/** Every routine, for the "Open Logix Routine…" picker: programs' first,
 * then AOIs', each labelled with its owner so two routines of the same
 * name in different programs stay distinguishable. */
export function routinePicks(o: Outline): { label: string; description: string; routine: OutlineRoutine }[] {
  const all = [...o.programs.flatMap((p) => p.routines), ...o.aois.flatMap((a) => a.routines)];
  return all.map((r) => ({
    label: routineTitle(r),
    description: drawable(r.type) ? r.type : `${r.type} · not drawn yet`,
    routine: r,
  }));
}

// ── AOI instance context ─────────────────────────────────────────────────
// An Add-On Instruction's logic names its own parameters and locals; what
// they hold depends on which instance is running it. Like a Logix IDE's
// "instance context", the view reads one instance: the model's AOI scope
// becomes "AOI:<name>@<instance as served>", which the webview resolves
// against that instance's members (liveResolve.ts resolveScoped).

/** The name the tag store serves a Logix tag under (eip.Ident, which
 * `naut logix serve` and `naut eip import` use): "Program:Main" + "Pump"
 * → "Main_Pump". Two tags whose names collide this way are told apart by
 * serve with a numeric suffix, which this cannot know. */
export function servedName(tag: string, scope?: string): string {
  let s = (scope ? scope + "." + tag : tag).replace(/^Program:/, "");
  s = s.replace(/[^A-Za-z0-9]/g, "_").replace(/^_+|_+$/g, "");
  s = s.replace(/_{2,}/g, "_");
  if (s === "" || /^[0-9]/.test(s)) s = "Tag_" + s;
  return s;
}

export interface InstanceChoice {
  /** How a person names it: "FlowScale", "MainProgram.TankScale", "Bank[2]". */
  label: string;
  /** How the tag store serves it: "FlowScale", "MainProgram_TankScale", "Bank[2]". */
  served: string;
}

/** The instances of an AOI the outline knows, an array's elements each
 * one (up to 64 of them: a picker of thousands helps nobody). */
export function instanceChoices(o: Outline | undefined, aoi: string): InstanceChoice[] {
  const a = o?.aois.find((x) => x.name.toLowerCase() === aoi.toLowerCase());
  if (!a) return [];
  const out: InstanceChoice[] = [];
  for (const inst of a.instances) {
    const label = inst.scope ? inst.scope.replace(/^Program:/, "") + "." + inst.tag : inst.tag;
    const served = servedName(inst.tag, inst.scope);
    const n = Number(inst.dims ?? "");
    if (Number.isInteger(n) && n > 0) {
      for (let i = 0; i < Math.min(n, 64); i++) out.push({ label: `${label}[${i}]`, served: `${served}[${i}]` });
    } else {
      out.push({ label, served });
    }
  }
  return out;
}

/** The AOI a routine belongs to ("AOI:Scaler/Logic" → "Scaler"), or
 * undefined for a program's routine. */
export function aoiOf(r: OutlineRoutine): string | undefined {
  const m = /^AOI:([^/]+)\//i.exec(r.ref);
  return m ? m[1] : undefined;
}

/** The model of an AOI routine read in an instance's context: every
 * "AOI:<aoi>" scope (a ladder's rungs, an FBD model's) becomes
 * "AOI:<aoi>@<served>". Unchanged without an instance, so the routine
 * shows no values rather than another instance's or a namesake tag's. */
export function inInstance(model: unknown, aoi: string, served: string | undefined): unknown {
  if (!served || model === null || typeof model !== "object") return model;
  const want = ("AOI:" + aoi).toLowerCase();
  const scoped = (s: unknown) => (typeof s === "string" && s.toLowerCase() === want ? `AOI:${aoi}@${served}` : s);
  const m = model as { scope?: unknown; rungs?: { scope?: unknown }[] };
  const out: Record<string, unknown> = { ...(model as Record<string, unknown>) };
  if (m.scope !== undefined) out.scope = scoped(m.scope);
  if (Array.isArray(m.rungs)) out.rungs = m.rungs.map((r) => ({ ...r, scope: scoped(r.scope) }));
  return out;
}

/** The instance an AOI's routine reads: the one picked, while the project
 * still has it (a pick renamed or removed in the L5X is dropped — reading
 * whatever now has its name would be another tag's values; it is kept
 * while the outline is unknown), else the only instance there is, else
 * none. */
export function resolveInstance(
  picked: InstanceChoice | undefined,
  o: Outline | undefined,
  aoi: string
): InstanceChoice | undefined {
  const choices = instanceChoices(o, aoi);
  if (picked && (!o || choices.some((c) => c.served === picked.served))) return picked;
  return choices.length === 1 ? choices[0] : undefined;
}
