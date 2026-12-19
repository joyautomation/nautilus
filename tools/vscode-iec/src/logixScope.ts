// The values a Logix ST routine's names read, free of any vscode import:
// a program routine's `Count` is its program tag, served as
// MainProgram_Count, shadowing a controller tag of the same name; an AOI
// routine's names are the members of the instance picked for it
// ("AOI:Scaler@MainProgram_TankScale"), and with none picked, nothing — a
// value from another instance, or a namesake controller tag, would be a
// wrong reading. The webview's resolveScoped applies the same rules.

import { servedName } from "./logixViewLogic";

/** The value map a routine in `scope` scans against (keys lowercased, as
 * LiveValues keeps them), or undefined when its names have no values. */
export function scopedValues(
  values: ReadonlyMap<string, unknown>,
  scope: string,
  locals: readonly string[] = []
): ReadonlyMap<string, unknown> | undefined {
  const prog = /^Program:(.+)$/i.exec(scope);
  if (prog) {
    const out = new Map(values);
    // A name the program declares is its own tag, whether or not it is
    // served: unserved, it shows nothing — never the controller namesake.
    for (const name of locals) {
      const key = name.toLowerCase();
      const served = values.get(servedName(name, "Program:" + prog[1]).toLowerCase());
      if (served === undefined) out.delete(key);
      else out.set(key, served);
    }
    return out;
  }
  const inst = /^AOI:[^@]*@(.+)$/i.exec(scope);
  if (inst) {
    const m = /^([^[]+)(?:\[(\d+)\])?$/.exec(inst[1]);
    if (!m) return undefined;
    let v = values.get(m[1].toLowerCase());
    if (m[2] !== undefined) v = Array.isArray(v) ? v[Number(m[2])] : undefined;
    if (v === null || typeof v !== "object" || Array.isArray(v)) return undefined;
    const out = new Map<string, unknown>();
    for (const [k, mv] of Object.entries(v as Record<string, unknown>)) out.set(k.toLowerCase().replace(/_$/, ""), mv); // served `retain_` is Logix's retain
    return out;
  }
  if (/^AOI:/i.test(scope)) return undefined;
  return values;
}
