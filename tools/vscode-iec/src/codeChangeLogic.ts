// The question "the controller's logic changed outside this project; pull it?"
// (pure half: no vscode import). `naut logix serve` puts a codeChange on its
// driver status when the controller's code was changed by anything but a
// deploy of the project (logix/facade/codewatch.go).

export type CodeChange = { id: string; controller: string };

export const CODE_CHANGED =
  "The controller's logic changed outside this project (for example in Studio 5000). Pull it into the project?";
export const PULL = "Pull";
export const NOT_NOW = "Not now";

/** The change a live frame's driver block reports. A serve with no project
 * names no controller: there is nothing to pull into. */
export function codeChangeIn(drivers: unknown): CodeChange | undefined {
  if (!Array.isArray(drivers)) return undefined;
  for (const d of drivers) {
    const c = (d as { extra?: { codeChange?: { id?: unknown; controller?: unknown } } } | null)?.extra?.codeChange;
    if (typeof c?.id === "string" && c.id && typeof c.controller === "string" && c.controller) return { id: c.id, controller: c.controller };
  }
  return undefined;
}

/** The controller a nautilus.yaml's `target: logix` names. A line scan, as
 * declaresLogixTarget. */
export function logixController(yaml: string): string | undefined {
  const m = /^target\s*:(.*(?:\r?\n(?:[ \t].*|#.*)?)*)/m.exec(yaml);
  const c = m && /(?:^|[\s{,])controller\s*:\s*(?:"([^"]+)"|'([^']+)'|([^\s,}#]+))/m.exec(m[1].replace(/^\s*#.*$/gm, ""));
  return c ? (c[1] ?? c[2] ?? c[3]) : undefined;
}

export type Deps = {
  /** The projects open here that name this controller. */
  projects(controller: string): Promise<string[]>;
  ask(): Promise<string | undefined>;
  pull(projects: string[]): Promise<unknown>;
  /** Resolves once no pull is running: one started while another runs is
   * refused, and the change would be counted as answered with none taking it. */
  idle?(): Promise<void>;
  /** The last change answered, by controller; kept over a reload. */
  answered(controller: string): string | undefined;
  remember(controller: string, id: string): void;
  /** The last change a pull took, by controller; kept over a reload. */
  took?(controller: string): string | undefined;
  noteTook?(controller: string, id: string): void;
};

/** Asks once per change: one question at a time, and never again for a change
 * that was pulled or dismissed. It pulls only on the click. */
export class CodeChangeNotice {
  private readonly latest = new Map<string, string>();
  private busy = false;
  /** Changes with no project open here: not looked for at every frame. */
  private readonly nowhere = new Set<string>();

  constructor(private readonly deps: Deps) {}

  /** Whether its question stands now. */
  get asking(): boolean {
    return this.busy;
  }

  /** Whether c is a change no pull has taken yet: put off with Not now, or
   * not answered. A pull now would take it. */
  untaken(c: CodeChange | undefined): boolean {
    return !!c && this.deps.took?.(c.controller.toLowerCase()) !== c.id;
  }

  async seen(c: CodeChange | undefined): Promise<void> {
    if (!c) return;
    const who = c.controller.toLowerCase();
    this.latest.set(who, c.id);
    if (this.busy || this.deps.answered(who) === c.id || this.nowhere.has(who + " " + c.id)) return;
    this.busy = true;
    try {
      const projects = await this.deps.projects(c.controller);
      if (projects.length === 0) {
        this.nowhere.add(who + " " + c.id);
        return;
      }
      const pick = await this.deps.ask();
      // What came while the question stood is answered with it.
      const id = this.latest.get(who);
      if (id) this.deps.remember(who, id);
      if (pick === PULL) {
        await this.deps.idle?.();
        await this.deps.pull(projects);
      }
    } finally {
      this.busy = false;
    }
  }

  /** A pull starts, by any way. What it returns is told the controller's name
   * once its program is in the project. That answers the changes known at the
   * start: one that comes while the pull runs may have missed the upload, so
   * it is still asked about. An answer given meanwhile stands. */
  pulling(): (controller: string) => void {
    const known = new Map(this.latest);
    const before = new Map([...known.keys()].map((who) => [who, this.deps.answered(who)]));
    return (controller) => {
      const who = controller.toLowerCase();
      const id = known.get(who);
      if (id && this.deps.answered(who) === before.get(who)) this.deps.remember(who, id);
      if (id) this.deps.noteTook?.(who, id);
    };
  }
}

/** The sync status while the controller runs logic changed outside the
 * project that is not pulled yet: GET /api/program says changedOutside, and
 * its source (what the live view draws) is from before the change. Undefined
 * when it does not say so. */
export function changedOutsideStatus(info: { changedOutside?: unknown }): { text: string; tooltip: string } | undefined {
  if (info.changedOutside !== true) return undefined;
  return {
    text: "$(repo-pull) nautilus: changed outside, not pulled",
    tooltip:
      "The controller's logic was changed outside this project (for example in Studio 5000) and is not pulled yet: " +
      "the live view shows the rungs from before that change. Click to pull it into the project.",
  };
}
