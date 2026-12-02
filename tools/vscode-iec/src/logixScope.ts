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
  scope: string
): ReadonlyMap<string, unknown> | undefined {
  const prog = /^Program:(.+)$/i.exec(scope);
  if (prog) {
    const prefix = servedName("x", "Program:" + prog[1]).slice(0, -1).toLowerCase(); // "mainprogram_"
    const out = new Map(values);
    for (const [k, v] of values) {
      if (k.startsWith(prefix) && k.length > prefix.length) out.set(k.slice(prefix.length), v);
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
    for (const [k, mv] of Object.entries(v as Record<string, unknown>)) out.set(k.toLowerCase(), mv);
    return out;
  }
  if (/^AOI:/i.test(scope)) return undefined;
  return values;
}
