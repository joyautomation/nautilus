import { enumValueName, isEnum, isStringType, parseEnumWrite, type FlatType } from "./tagTypes";

// Identifier scanning and value formatting for inline live values.
// Deliberately free of any `vscode` import so it can be unit-tested in
// plain Node (see scan.test.ts, run by `npm test`).
//
// Ported from mini-scada's CodeMirror inline-values scanner.

// A resolved reference site: the accessor path as written (for the hover
// label), the offset just past it (where the chip attaches), and the value
// that path resolves to — the referenced child for a member/index access
// (RTU.VALUE → the atomic), not the whole struct.
export type Site = { path: string; end: number; value: unknown };

const NOT_FOUND = Symbol("not-found");

/**
 * Find references to live tags — a tag name optionally followed by member
 * (`.Field`) and index (`[3]`, `[2,3]`) accessors — resolving each to the
 * value it names. Skips `//` and `(* *)` comments and string literals.
 * Base-tag matching is case-insensitive (IEC identifiers are); member keys
 * match case-insensitively against the struct's fields. `logix` says the text
 * is a Logix routine's, whose member `retain` is served as `retain_` (an IEC
 * keyword with a "_" after it, which no Logix name ends in).
 */
export function scanIdentifiers(
  text: string,
  values: ReadonlyMap<string, unknown>,
  logix = false
): Site[] {
  const out: Site[] = [];
  const n = text.length;
  let i = 0;
  while (i < n) {
    const c = text[i];
    if (c === "/" && text[i + 1] === "/") {
      while (i < n && text[i] !== "\n") i++;
      continue;
    }
    if (c === "(" && text[i + 1] === "*") {
      i += 2;
      while (i < n - 1 && !(text[i] === "*" && text[i + 1] === ")")) i++;
      i = Math.min(i + 2, n);
      continue;
    }
    if (c === '"' || c === "'") {
      const q = c;
      i++;
      while (i < n && text[i] !== q && text[i] !== "\n") {
        if (text[i] === "\\" && i + 1 < n) {
          i += 2;
          continue;
        }
        i++;
      }
      if (i < n && text[i] === q) i++;
      continue;
    }
    if (isIdentStart(c)) {
      const start = i;
      i++;
      while (i < n && isIdentPart(text[i])) i++;
      const lower = text.slice(start, i).toLowerCase();
      if (!values.has(lower)) continue;

      // Walk member/index accessors, resolving into the value. Stop at the
      // first accessor that can't be resolved (or a non-accessor char), and
      // report the deepest resolved value at that point.
      let value = values.get(lower);
      let end = i;
      let j = i;
      while (j < n) {
        if (text[j] === ".") {
          let k = j + 1;
          if (!(k < n && isIdentStart(text[k]))) break;
          const ms = k;
          k++;
          while (k < n && isIdentPart(text[k])) k++;
          let resolved = resolveMember(value, text.slice(ms, k));
          if (resolved === NOT_FOUND && logix) resolved = resolveMember(value, text.slice(ms, k) + "_");
          if (resolved === NOT_FOUND) break;
          value = resolved;
          j = k;
          end = k;
        } else if (text[j] === "[") {
          const parsed = parseIndex(text, j);
          if (!parsed) break;
          let v: unknown = value;
          for (const idx of parsed.indices) {
            const r = resolveIndex(v, idx);
            if (r === NOT_FOUND) {
              v = NOT_FOUND;
              break;
            }
            v = r;
          }
          if (v === NOT_FOUND) break;
          value = v;
          j = parsed.end;
          end = parsed.end;
        } else {
          break;
        }
      }
      out.push({ path: text.slice(start, end), end, value });
      i = end;
      continue;
    }
    i++;
  }
  return out;
}

/** resolveMember reads a struct field by name, case-insensitively. */
function resolveMember(value: unknown, member: string): unknown | typeof NOT_FOUND {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return NOT_FOUND;
  const obj = value as Record<string, unknown>;
  if (member in obj) return obj[member];
  const lower = member.toLowerCase();
  for (const key of Object.keys(obj)) {
    if (key.toLowerCase() === lower) return obj[key];
  }
  return NOT_FOUND;
}

/** resolveIndex reads an array element. */
function resolveIndex(value: unknown, idx: number): unknown | typeof NOT_FOUND {
  if (!Array.isArray(value) || idx < 0 || idx >= value.length) return NOT_FOUND;
  return value[idx];
}

/** parseIndex reads a `[N]` or `[N,M]` subscript starting at `[`. */
function parseIndex(text: string, at: number): { indices: number[]; end: number } | undefined {
  let k = at + 1;
  const indices: number[] = [];
  for (;;) {
    const start = k;
    while (k < text.length && text[k] >= "0" && text[k] <= "9") k++;
    if (k === start) return undefined;
    indices.push(parseInt(text.slice(start, k), 10));
    if (text[k] === ",") {
      k++;
      continue;
    }
    break;
  }
  if (text[k] !== "]") return undefined;
  return { indices, end: k + 1 };
}

function isIdentStart(c: string): boolean {
  return (c >= "A" && c <= "Z") || (c >= "a" && c <= "z") || c === "_";
}

function isIdentPart(c: string): boolean {
  return isIdentStart(c) || (c >= "0" && c <= "9");
}

// ── FUNCTION_BLOCK instance monitoring ────────────────────────────────────
// Inside a FUNCTION_BLOCK body, bare identifiers are the block's OWN
// variables — they only have values relative to a specific called instance
// (r1.prev, not prev). These helpers find the FB regions of a document and
// the instances of a type declared across project sources, so the editor
// can scope its pills to a monitored instance, PLC-IDE style.

/** One FUNCTION_BLOCK declaration in a document (offsets into the text). */
export type FbRegion = {
  type: string; // the block's type name
  start: number; // offset of FUNCTION_BLOCK
  bodyStart: number; // offset just past the header line (pills scope below)
  end: number; // offset just past END_FUNCTION_BLOCK (or EOF)
  headerLine: number; // 0-based line of the FUNCTION_BLOCK keyword
};

/** Find every FUNCTION_BLOCK … END_FUNCTION_BLOCK region. */
export function scanFbRegions(text: string): FbRegion[] {
  const out: FbRegion[] = [];
  const re = /^[ \t]*FUNCTION_BLOCK[ \t]+([A-Za-z_][A-Za-z0-9_]*)/gim;
  const endRe = /^[ \t]*END_FUNCTION_BLOCK\b/gim;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    endRe.lastIndex = re.lastIndex;
    const endM = endRe.exec(text);
    const end = endM ? endM.index + endM[0].length : text.length;
    const nl = text.indexOf("\n", m.index);
    out.push({
      type: m[1],
      start: m.index,
      bodyStart: nl === -1 ? m.index + m[0].length : nl + 1,
      end,
      headerLine: text.slice(0, m.index).split("\n").length - 1,
    });
    re.lastIndex = end;
  }
  return out;
}

/** Find instances of an FB type declared in source (see findInstances).
 * Kept for callers that have no tag files to add. */
export function scanInstanceDecls(text: string, fbType: string): string[] {
  return findInstances(text, fbType);
}

/** A declared variable: its name, the type's name (first word after the
 * colon; "" for an ARRAY), and the section it sits in (VAR, VAR_INPUT, …,
 * or FBD for an FBD statement `r1 : Type(…)`). */
export type VarDeclScan = { name: string; type: string; section: string };

/** A POU (or GLOBAL, for VAR_GLOBAL outside any) and its declarations. */
export type PouScan = { kind: string; name: string; decls: VarDeclScan[] };

/** The source with every comment — (* … *), /* … *\/ and // … — blanked
 * out, string literals and line breaks kept. A comment like "Imported from
 * AOI:Scaler" must not read as a declaration of an instance named AOI. */
export function stripComments(text: string): string {
  let out = "";
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    const two = text.slice(i, i + 2);
    if (c === "'" || c === '"') {
      const end = text.indexOf(c, i + 1);
      const stop = end === -1 ? text.length : end + 1;
      out += text.slice(i, stop);
      i = stop;
    } else if (two === "(*") {
      // (* *) nests (#1649): "(* a (* b *) c *)" is one comment.
      let depth = 1;
      let j = i + 2;
      while (j < text.length && depth > 0) {
        const p = text.slice(j, j + 2);
        if (p === "(*") {
          depth++;
          j += 2;
        } else if (p === "*)") {
          depth--;
          j += 2;
        } else j++;
      }
      out += text.slice(i, j).replace(/[^\n]/g, " ");
      i = j;
    } else if (two === "/*") {
      // /* */ does not nest: the first */ closes it.
      const end = text.indexOf("*/", i + 2);
      const stop = end === -1 ? text.length : end + 2;
      out += text.slice(i, stop).replace(/[^\n]/g, " ");
      i = stop;
    } else if (two === "//") {
      const end = text.indexOf("\n", i);
      const stop = end === -1 ? text.length : end;
      out += " ".repeat(stop - i);
      i = stop;
    } else {
      out += c;
      i++;
    }
  }
  return out;
}

const KEYWORD =
  /\b(PROGRAM|FUNCTION_BLOCK|FUNCTION|END_PROGRAM|END_FUNCTION_BLOCK|END_FUNCTION|VAR(?:_INPUT|_OUTPUT|_IN_OUT|_TEMP|_GLOBAL|_EXTERNAL|_STAT)?|END_VAR|FBD|END_FBD|TYPE|END_TYPE)\b/gi;

/** Every POU's declarations, from VAR sections and FBD statements only:
 * text in comments, statements and TYPE bodies declares nothing. */
export function scanPous(source: string): PouScan[] {
  const text = stripComments(source);
  const pous: PouScan[] = [];
  const global: PouScan = { kind: "GLOBAL", name: "", decls: [] };
  let cur: PouScan | undefined;
  let m: RegExpExecArray | null;
  KEYWORD.lastIndex = 0;
  while ((m = KEYWORD.exec(text)) !== null) {
    const kw = m[1].toUpperCase();
    if (kw === "PROGRAM" || kw === "FUNCTION_BLOCK" || kw === "FUNCTION") {
      const name = /^[ \t]+([A-Za-z_][A-Za-z0-9_]*)/.exec(text.slice(KEYWORD.lastIndex));
      cur = { kind: kw, name: name ? name[1] : "", decls: [] };
      pous.push(cur);
    } else if (kw.startsWith("END_") && kw !== "END_VAR" && kw !== "END_FBD" && kw !== "END_TYPE") {
      cur = undefined;
    } else if (kw.startsWith("VAR") || kw === "FBD" || kw === "TYPE") {
      const close = kw === "FBD" ? /\bEND_FBD\b/gi : kw === "TYPE" ? /\bEND_TYPE\b/gi : /\bEND_VAR\b/gi;
      close.lastIndex = KEYWORD.lastIndex;
      const end = close.exec(text);
      const stop = end ? end.index : text.length;
      const body = text.slice(KEYWORD.lastIndex, stop);
      const into = (cur ?? global).decls;
      if (kw === "FBD") {
        for (const s of body.matchAll(/^[ \t]*([A-Za-z_][A-Za-z0-9_]*)[ \t]*:[ \t]*([A-Za-z_][A-Za-z0-9_]*)[ \t]*\(/gm)) {
          into.push({ name: s[1], type: s[2], section: "FBD" });
        }
      } else if (kw !== "TYPE") {
        for (const stmt of body.split(";")) {
          const d =
            /^\s*(?:(?:CONSTANT|RETAIN|NON_RETAIN|PERSISTENT)\b\s*)*([A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s*(?:AT\s+\S+\s*)?:\s*(ARRAY\b|[A-Za-z_][A-Za-z0-9_]*)/i.exec(stmt);
          if (!d) continue;
          const type = /^ARRAY$/i.test(d[2]) ? "" : d[2];
          for (const name of d[1].split(",")) into.push({ name: name.trim(), type, section: kw });
        }
      }
      KEYWORD.lastIndex = end ? end.index + end[0].length : text.length;
    }
  }
  if (global.decls.length) pous.push(global);
  return pous;
}

// Sections that make a top-level instance (a program's, or a global), and
// those that make a member of a block. VAR_IN_OUT is a reference to
// someone else's instance and VAR_TEMP lives one call: neither is one.
const TOP_SECTIONS = new Set(["VAR", "VAR_INPUT", "VAR_OUTPUT", "VAR_GLOBAL", "VAR_EXTERNAL", "VAR_STAT", "FBD"]);
const MEMBER_SECTIONS = new Set(["VAR", "VAR_INPUT", "VAR_OUTPUT", "VAR_STAT", "FBD"]);

/** How deep a member path may nest (Outer.Mid.Inner…) before the search
 * stops: a guard, not a limit anyone should meet. */
const MAX_NESTING = 4;

/** The instances of an FB type a monitor can read from, as paths into the
 * live values:
 *  - each program's and each global's declaration of the type (a VAR
 *    section or an FBD statement; never a comment);
 *  - each tag (from the project's tag files, `tags`) typed as it;
 *  - a member declared inside another block X, once per instance of X, as
 *    `<instance of X>.<member>`: a member of a block nobody instantiates
 *    has nothing live behind it, so it is not offered.
 * Case-insensitive; the first spelling of each wins; shallowest first. */
export function findInstances(
  sources: string,
  fbType: string,
  tags: readonly { name: string; type: string }[] = []
): string[] {
  const pous = scanPous(sources);
  const eq = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
  const of = (type: string, depth: number, seen: Set<string>): string[] => {
    const key = type.toLowerCase();
    if (depth > MAX_NESTING || seen.has(key)) return [];
    const inner = new Set(seen).add(key);
    const out: string[] = [];
    for (const t of tags) if (eq(t.type, type)) out.push(t.name);
    for (const p of pous) {
      for (const d of p.decls) {
        if (!d.type || !eq(d.type, type)) continue;
        if ((p.kind === "PROGRAM" || p.kind === "GLOBAL") && TOP_SECTIONS.has(d.section)) out.push(d.name);
        else if (p.kind === "FUNCTION_BLOCK" && MEMBER_SECTIONS.has(d.section) && p.name) {
          for (const outer of of(p.name, depth + 1, inner)) out.push(outer + "." + d.name);
        }
      }
    }
    return out;
  };
  const out: string[] = [];
  for (const n of of(fbType, 0, new Set())) {
    if (!out.some((x) => eq(x, n))) out.push(n);
  }
  // Shallowest first (a top-level instance before a member path), else in
  // source order: the likelier pick leads the list.
  const depth = (n: string) => n.split(".").length;
  return out.map((n, i) => ({ n, i })).sort((a, b) => depth(a.n) - depth(b.n) || a.i - b.i).map((x) => x.n);
}

/** The tags a tag file (or the manifest's tags: section, `manifest`)
 * declares with a type, as `{ name, type }`. Reads the two forms nautilus
 * writes and people write: one flow mapping per line
 * (`- { name: Mix1, role: state, type: Cnt }`) and block items
 * (`- name: Mix1` with `type: Cnt` indented under it). Anything else is
 * skipped: this feeds a picker, not the loader. */
export function tagFileTypes(yaml: string, manifest = false): { name: string; type: string }[] {
  const out: { name: string; type: string }[] = [];
  let inTags = !manifest;
  let item: Record<string, string> | undefined;
  let itemIndent = -1;
  const flush = () => {
    if (item?.name && item.type) out.push({ name: item.name, type: item.type });
    item = undefined;
  };
  const unquote = (v: string) => v.trim().replace(/^(['"])(.*)\1$/, "$2");
  for (const raw of yaml.split(/\r?\n/)) {
    const line = raw.replace(/\s+#.*$/, "");
    if (!line.trim() || /^\s*#/.test(line)) continue;
    if (manifest && /^[A-Za-z_]/.test(line)) {
      flush();
      inTags = /^tags\s*:/.test(line);
      continue;
    }
    if (!inTags) continue;
    const flow = /^\s*-\s*\{(.*)\}\s*$/.exec(line);
    if (flow) {
      flush();
      const kv: Record<string, string> = {};
      for (const part of flow[1].split(/,(?=(?:[^"']*["'][^"']*["'])*[^"']*$)/)) {
        const m = /^\s*([A-Za-z_][\w-]*)\s*:\s*(.*)$/.exec(part);
        if (m) kv[m[1]] = unquote(m[2]);
      }
      if (kv.name && kv.type) out.push({ name: kv.name, type: kv.type });
      continue;
    }
    const start = /^(\s*)-\s+([A-Za-z_][\w-]*)\s*:\s*(.*)$/.exec(line);
    if (start) {
      flush();
      item = { [start[2]]: unquote(start[3]) };
      itemIndent = start[1].length;
      continue;
    }
    const cont = /^(\s+)([A-Za-z_][\w-]*)\s*:\s*(.*)$/.exec(line);
    if (item && cont && cont[1].length > itemIndent) {
      if (!(cont[2] in item)) item[cont[2]] = unquote(cont[3]);
      continue;
    }
    flush();
  }
  flush();
  return out;
}

/** Build the value map an FB body scans against: the monitored instance's
 * members, keyed lowercased — `prev` resolves to r1.prev. undefined when
 * the instance isn't a struct in the stream (not scanning yet). */
export function instanceScope(
  values: ReadonlyMap<string, unknown>,
  instance: string
): Map<string, unknown> | undefined {
  // A member instance ("Outer.Inner") is a path into its outer instance.
  const [head, ...rest] = instance.split(".");
  let v: unknown = values.get(head.toLowerCase());
  for (const seg of rest) {
    if (v === null || typeof v !== "object" || Array.isArray(v)) return undefined;
    const obj = v as Record<string, unknown>;
    const k = Object.keys(obj).find((x) => x.toLowerCase() === seg.toLowerCase());
    v = k === undefined ? undefined : obj[k];
  }
  if (v === null || typeof v !== "object" || Array.isArray(v)) return undefined;
  const scoped = new Map<string, unknown>();
  for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
    scoped.set(k.toLowerCase(), val);
  }
  return scoped;
}

/**
 * Compact value rendering: 59.887482 → 59.887, booleans → TRUE/FALSE.
 * Compound values (UDT structs, arrays) render as a quiet size hint —
 * `{…}` / `[4]` — the full breakdown lives in the hover (formatValueHover).
 */
export function formatValue(v: unknown): string {
  if (v === null || v === undefined) return "—";
  if (typeof v === "number") {
    if (Number.isInteger(v)) return String(v);
    const abs = Math.abs(v);
    if (abs !== 0 && (abs < 1e-3 || abs >= 1e6)) return v.toExponential(2);
    return v.toFixed(3);
  }
  if (typeof v === "boolean") return v ? "TRUE" : "FALSE";
  if (typeof v === "string") {
    const s = v.length > 32 ? v.slice(0, 29) + "…" : v;
    return JSON.stringify(s);
  }
  if (Array.isArray(v)) return `[${v.length}]`;
  if (typeof v === "object") return "{…}";
  return String(v);
}

/** Parse a Set-Value input the way a pill reads: a number, or TRUE/FALSE
 * (case-insensitive). Returns undefined for anything the write API would
 * reject (POST /api/tags takes only a number or bool), so it doubles as the
 * input-box validator. Empty is rejected. */
export function parseWriteValue(raw: string): number | boolean | undefined {
  const s = raw.trim();
  if (s === "") return undefined;
  if (/^true$/i.test(s)) return true;
  if (/^false$/i.test(s)) return false;
  const n = Number(s);
  return Number.isFinite(n) ? n : undefined;
}

/** A tag's value as the Set/Force free-text box takes it, by the target's
 * declared type (tagTypes, from /api/meta — #246): a STRING tag takes a
 * quoted string ('text' or "text"; the quotes the pill shows); an
 * enumerated one a member's name (any case, `Mode#Run`) or an integer, sent
 * as the member's name or the integer; anything else — or an unknown type —
 * a number or TRUE/FALSE, as parseWriteValue. undefined for anything the
 * write would refuse, so it doubles as the validator. */
export function parseTypedWrite(raw: string, ft: FlatType | undefined): number | boolean | string | undefined {
  if (isStringType(ft)) {
    const m = /^\s*(["'])([\s\S]*)\1\s*$/.exec(raw);
    return m ? m[2] : undefined;
  }
  if (isEnum(ft)) {
    const s = raw.trim();
    if (/^[+-]?\d+$/.test(s)) return Number(s);
    const v = parseEnumWrite(s, ft);
    return v === undefined ? undefined : enumValueName(v, ft);
  }
  return parseWriteValue(raw);
}

/** What the Set/Force box asks for, by the target's type. */
export function typedWriteHint(ft: FlatType | undefined): string {
  if (isStringType(ft)) return "a quoted string, 'text'";
  if (isEnum(ft)) return `a member of ${ft.t} (${ft.e.map((m) => m.name).join(", ")}), or its integer`;
  return "a number, or TRUE/FALSE";
}

/** Hover rendering caps so a 173-member AOI doesn't flood the tooltip. */
const HOVER_MAX_LINES = 40;
const HOVER_MAX_ELEMS = 10;

/**
 * Multi-line breakdown of a value for the hover, in the spirit of how
 * TypeScript expands a type on hover:
 *
 *	{
 *	  AI: -4.000
 *	  hhalm_timer: {
 *	    PRE: 1200000
 *	    ...
 *	  }
 *	}
 *
 * Scalars pass through formatValue; long arrays elide after HOVER_MAX_ELEMS
 * elements and the whole rendering elides after HOVER_MAX_LINES lines.
 * `leaf`, when given, renders a scalar first (by its path below the root:
 * "", ".Mode", "[2].Mode") — how an enumerated member shows bare (#246);
 * undefined falls back to formatValue.
 */
export function formatValueHover(v: unknown, leaf?: (v: unknown, path: string) => string | undefined): string {
  const lines: string[] = [];
  build(v, "", "", lines, "", leaf);
  if (lines.length > HOVER_MAX_LINES) {
    const kept = lines.slice(0, HOVER_MAX_LINES);
    kept.push(`… (${lines.length - HOVER_MAX_LINES} more lines)`);
    return kept.join("\n");
  }
  return lines.join("\n");
}

function build(
  v: unknown,
  label: string,
  indent: string,
  out: string[],
  path: string,
  leaf?: (v: unknown, path: string) => string | undefined
): void {
  const prefix = label === "" ? indent : `${indent}${label}: `;
  if (Array.isArray(v)) {
    out.push(prefix + "[");
    const n = Math.min(v.length, HOVER_MAX_ELEMS);
    for (let i = 0; i < n; i++) {
      build(v[i], `[${i}]`, indent + "  ", out, `${path}[${i}]`, leaf);
    }
    if (v.length > n) out.push(`${indent}  … (${v.length - n} more elements)`);
    out.push(indent + "]");
    return;
  }
  if (v !== null && typeof v === "object") {
    out.push(prefix + "{");
    for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
      build(val, k, indent + "  ", out, `${path}.${k}`, leaf);
    }
    out.push(indent + "}");
    return;
  }
  out.push(prefix + (leaf?.(v, path) ?? formatValue(v)));
}

/** Whether a pill's hover may offer live writes (Set value, Toggle bit,
 * Force) for the name it shows: a bare top-level path in the program's
 * own text. Not inside a FUNCTION_BLOCK body (`prefix`: the member of a
 * monitored instance) and never in a Logix routine (`readonly`), whose
 * names resolve in its scope — a write by the bare name would reach a
 * namesake tag, not the one the pill shows. */

// The Logix live-write rule lives in logixRules.ts; re-exported here for
// the callers that import scan.
export { cursorWritable, pillWritable } from "./logixRules";
