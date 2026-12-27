// "Presets on the controller differ from the project" (pure half: no vscode
// import). `naut logix serve` puts a presetChange on its driver status when
// the controller holds a timer's or counter's preset the project's source
// states at another value, changed there: an operator at an HMI, or a value
// typed in Studio 5000 (logix/facade/presetwatch.go). That is normal running,
// so this never pops up: a status-bar item shows it, and only a click on it
// asks. Update runs the same pull as Read Controller into Project.

export type PresetDiff = { name: string; controller: string; project: string };
export type PresetChange = { id: string; controller: string; presets: PresetDiff[] };

export const PRESETS_DIFFER = "Presets on the controller differ from the project: update the project?";
/** Said too when the controller's logic changed as well: the pull takes it. */
export const LOGIC_TOO = "Its logic changed too, and the update takes that as well.";
export const UPDATE = "Update the project";
export const NOT_NOW = "Not now";

/** The presetChange a live frame's driver block reports. A serve with no
 * project names no controller: there is nothing to update. */
export function presetChangeIn(drivers: unknown): PresetChange | undefined {
  if (!Array.isArray(drivers)) return undefined;
  for (const d of drivers) {
    const c = (d as { extra?: { presetChange?: { id?: unknown; controller?: unknown; presets?: unknown } } } | null)?.extra?.presetChange;
    if (typeof c?.id !== "string" || !c.id || typeof c.controller !== "string" || !c.controller || !Array.isArray(c.presets)) continue;
    const presets = c.presets.filter(
      (p): p is PresetDiff => typeof p?.name === "string" && typeof p?.controller === "string" && typeof p?.project === "string"
    );
    if (presets.length > 0) return { id: c.id, controller: c.controller, presets };
  }
  return undefined;
}

/** The controller serve last compared and found no preset that differs
 * on (`presetsAgree`): a Not now on it is forgotten, so the same values set
 * there again later show again. Serve says nothing before its first compare,
 * so a reload or a restart keeps the Not now. */
export function presetsAgreeIn(drivers: unknown): string | undefined {
  if (!Array.isArray(drivers)) return undefined;
  for (const d of drivers) {
    const a = (d as { extra?: { presetsAgree?: unknown } } | null)?.extra?.presetsAgree;
    if (typeof a === "string" && a) return a;
  }
  return undefined;
}

/** The status-bar item's text. */
export function itemText(c: PresetChange): string {
  return c.presets.length === 1 ? "$(watch) A preset differs" : `$(watch) ${c.presets.length} presets differ`;
}

/** Its tooltip: each preset, the controller's value and the project's. */
export function itemTooltip(c: PresetChange): string {
  return [
    `Presets on ${c.controller} differ from the project:`,
    ...c.presets.map((p) => `${p.name}: ${p.controller} on the controller, ${p.project} in the project`),
    "Click to update the project, or to leave them.",
  ].join("\n");
}

/** The question a click asks. */
export function question(logicToo: boolean): string {
  return logicToo ? `${PRESETS_DIFFER} ${LOGIC_TOO}` : PRESETS_DIFFER;
}

export type Deps = {
  /** The projects open here that name this controller. */
  projects(controller: string): Promise<string[]>;
  /** Shows the item for this change, or hides it. */
  show(c: PresetChange | undefined): void;
  ask(text: string): Promise<string | undefined>;
  pull(projects: string[]): Promise<unknown>;
  /** The last change put off with Not now, by controller; kept over a reload. */
  dismissed(controller: string): string | undefined;
  dismiss(controller: string, id: string): void;
  /** Forgets the Not now for a controller. */
  forget(controller: string): void;
};

/** Shows a change until it is gone, put off, or another question stands.
 * Nothing runs but on a click. */
export class PresetNotice {
  private current?: PresetChange;
  private logicToo = false;
  private shown?: string;
  private busy = false;
  /** The change a pull took, by controller: hidden until serve has compared
   * again (it reports the change up to one compare after the pull). */
  private readonly taken = new Map<string, string>();
  /** Projects naming a controller, by change: looked for once a change. */
  private readonly where = new Map<string, Promise<string[]>>();

  constructor(private readonly deps: Deps) {}

  /** A live frame's change, whether the controller's logic changed too (a
   * code change not answered), and whether the logic's question stands now:
   * one question at a time. */
  async seen(c: PresetChange | undefined, logicToo: boolean, asking: boolean, agree?: string): Promise<void> {
    this.current = c;
    this.logicToo = logicToo;
    if (agree) this.agreed(agree.toLowerCase());
    const who = c?.controller.toLowerCase();
    if (who && this.taken.has(who) && this.taken.get(who) !== c?.id) this.taken.delete(who);
    const show =
      c && who && !asking && !this.busy && this.deps.dismissed(who) !== c.id && this.taken.get(who) !== c.id && (await this.projectsOf(c)).length > 0;
    // A newer frame may have come while the projects were looked for.
    if (this.current !== c) return;
    const want = show ? c : undefined;
    if (want?.id === this.shown) return;
    this.shown = want?.id;
    this.deps.show(want);
  }

  /** The item's click: asks, and pulls only on Update. */
  async click(): Promise<void> {
    const c = this.current;
    if (!c || this.busy) return;
    this.busy = true;
    try {
      const projects = await this.projectsOf(c);
      if (projects.length === 0) return;
      const pick = await this.deps.ask(question(this.logicToo));
      if (pick === UPDATE) await this.deps.pull(projects);
      else if (pick === NOT_NOW) {
        this.deps.dismiss(c.controller.toLowerCase(), c.id);
        if (this.current?.id === c.id) {
          this.shown = undefined;
          this.deps.show(undefined);
        }
      }
    } finally {
      this.busy = false;
    }
  }

  /** A pull, by any way, brought the project up to the controller's: what
   * was put off is forgotten, and the change it took is hidden. */
  pulled(controller: string): void {
    const who = controller.toLowerCase();
    if (this.deps.dismissed(who) !== undefined) this.deps.forget(who);
    const c = this.current;
    if (c && c.controller.toLowerCase() === who) {
      this.taken.set(who, c.id);
      if (this.shown === c.id) {
        this.shown = undefined;
        this.deps.show(undefined);
      }
    }
  }

  private agreed(who: string): void {
    this.taken.delete(who);
    if (this.deps.dismissed(who) !== undefined) this.deps.forget(who);
  }

  private projectsOf(c: PresetChange): Promise<string[]> {
    const key = c.controller.toLowerCase() + " " + c.id;
    let p = this.where.get(key);
    if (!p) {
      if (this.where.size > 64) this.where.clear();
      p = this.deps.projects(c.controller);
      this.where.set(key, p);
    }
    return p;
  }
}
