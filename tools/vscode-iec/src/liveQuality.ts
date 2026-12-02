// What a stream frame's quality map does to the values it carries.
//
// A struct read member by member keeps its shape when the controller
// refuses one member for good (External Access None on an AOI or UDT
// member): the driver assembles that member as zero, and says so in the
// frame's quality map under the member's own path ("Pump.Span": "bad").
// A zero nobody read must never show as a reading, so the member's value
// is blanked (null, drawn "—") before any pill, diagram or panel sees it
// (#1629).
//
// Only MEMBER paths are touched. A whole tag's quality (a failed read
// holding its last value, a dropped session) is a separate question with
// its own display, and is left as it was.

/** Qualities whose value is no reading at all. Stale keeps its last value
 * (worth showing, greyed) and Substituted is the operator's value. */
const NO_READING = new Set(["bad", "notConnected"]);

/** Split "TRS.Header.Valid" / "Arr[2].X" into the root and its steps
 * (member names, or array indexes as numbers). undefined when the path is
 * a bare tag, or not a path this understands. */
export function memberSteps(path: string): { root: string; steps: (string | number)[] } | undefined {
  const head = /^([A-Za-z_][A-Za-z0-9_:]*)/.exec(path);
  if (!head) return undefined;
  const steps: (string | number)[] = [];
  let rest = path.slice(head[1].length);
  while (rest !== "") {
    const m = /^\.([A-Za-z_][A-Za-z0-9_]*)/.exec(rest) ?? /^\[(\d+)\]/.exec(rest);
    if (!m) return undefined;
    steps.push(m[0].startsWith("[") ? Number(m[1]) : m[1]);
    rest = rest.slice(m[0].length);
  }
  return steps.length ? { root: head[1], steps } : undefined;
}

/** Blank every member the quality map says is no reading. `values` is
 * keyed by lowercased tag name (as LiveValues keeps it); members keep
 * their declared casing and are matched case-insensitively, as Logix and
 * IEC names are. Mutates the frame's own (freshly parsed) objects. */
export function blankUnreadable(values: Map<string, unknown>, quality: Record<string, string> | undefined): void {
  if (!quality) return;
  for (const [path, q] of Object.entries(quality)) {
    if (!NO_READING.has(q)) continue;
    const parsed = memberSteps(path);
    if (!parsed) continue;
    let parent: unknown = values.get(parsed.root.toLowerCase());
    const last = parsed.steps.length - 1;
    for (let i = 0; i <= last && parent !== null && typeof parent === "object"; i++) {
      const step = parsed.steps[i];
      let key: string | number | undefined;
      if (typeof step === "number") {
        key = Array.isArray(parent) && step < parent.length ? step : undefined;
      } else if (!Array.isArray(parent)) {
        const lk = step.toLowerCase();
        key = Object.keys(parent).find((k) => k.toLowerCase() === lk);
      }
      if (key === undefined) break;
      const obj = parent as Record<string | number, unknown>;
      if (i === last) obj[key] = null;
      else parent = obj[key];
    }
  }
}
