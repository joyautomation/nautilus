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

/** Can this routine be drawn yet? Ladder only, for now: FBD, ST and SFC
 * are listed and say so instead of disappearing. */
export function drawable(type: string): boolean {
  return type.toUpperCase() === "RLL";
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
