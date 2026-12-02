// The Logix-wide live-write rule, in one place and import-free (so both
// the extension and the webview's tests can load it): a Logix routine's
// names resolve in its scope — chip or word `Count` is the program tag
// MainProgram_Count, or an AOI instance's member — so no live write
// (Toggle Bit, Set Live Value, Force) may ever be taken from a Logix view
// by a bare name: it would reach a namesake tag, not the one shown.

/** The scheme of a Logix ST routine's read-only document. */
export const LOGIX_SCHEME = "nautilus-logix";

/** Is this document a Logix routine's? By its SCHEME: a user can change a
 * document's language mode (or map it with files.associations), and the
 * rule must hold whatever language it ends up in (Fable review of #1642). */
export function isLogixDoc(doc: { uri: { scheme: string }; languageId?: string }): boolean {
  return doc.uri.scheme === LOGIX_SCHEME || doc.languageId === "logix-st";
}

/** May a write command run without a tag (Set value, Force, Toggle bit
 * from the palette or a key) take the word under the cursor in this
 * document? Never in a Logix routine. */
export function cursorWritable(doc: { uri: { scheme: string }; languageId?: string }): boolean {
  return !isLogixDoc(doc);
}

/** May a pill's hover offer live writes for the name it shows? A bare
 * top-level path in a program's own text only: not inside a
 * FUNCTION_BLOCK body (`prefix`: a monitored instance's member) and never
 * in a Logix routine (`readonly`). */
export function pillWritable(prefix: string, readonly: boolean | undefined, path: string): boolean {
  return prefix === "" && !readonly && /^[A-Za-z_][A-Za-z0-9_.]*$/.test(path);
}
