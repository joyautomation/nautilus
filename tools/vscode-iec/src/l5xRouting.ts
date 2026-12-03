// Which CLI verb renders a ladder, and whether the result is editable.
//
// The ladder view serves two completely different kinds of file — nautilus
// `.ld` source and Rockwell `.L5X` exports — and downstream they are
// indistinguishable, because `naut logix graph` emits exactly the model
// `naut ld graph` emits. The dispatch lives here, free of any vscode
// import, so it can be tested directly: get it wrong and an L5X is handed
// to `ld graph`, which reports a parse error on XML and reads like a broken
// reader rather than a wiring mistake.

/** Is this path a Rockwell L5X export? */
export function isL5X(pathOrUri: string | undefined): boolean {
  return !!pathOrUri && /\.l5x$/i.test(pathOrUri);
}

/** CLI arguments that render the source on stdin as a ladder model. */
export function graphArgs(at?: string): string[] {
  // An L5X carries its own context — the whole controller is in the file —
  // so it needs no `at` for library resolution. Passing one would be read
  // as a ROUTINE selector and silently select nothing. Add-On Instruction
  // logic is part of the project, so it is drawn too (-aois, before the
  // positional: Go's flag parsing stops at the first one).
  if (isL5X(at)) return ["logix", "graph", "-aois", "-"];
  return at ? ["ld", "graph", "-", at] : ["ld", "graph", "-"];
}

/** What `naut logix graph` answered for an export with no ladder routine
 * to draw: "no-ladder", with how many routines in other languages it holds
 * and the message naming them (lang/l5x NoLadderError). */
export type GraphAnswer = { error?: string; kind?: string; routines?: number };

/** The one-line note, or undefined, for an L5X opened in the ladder view
 * that has nothing to draw as ladder. Such a file opens as text instead of
 * as a red error: the I/O-only hardware.L5X `naut logix import --project`
 * writes (the controller and its modules, no routines) is the common one,
 * and an export of FBD/ST/SFC routines only is the other; its routines open
 * from the Logix outline. */
export function noLadderNote(answer: GraphAnswer, fileName: string): string | undefined {
  if (answer.kind !== "no-ladder") return undefined;
  if (!answer.routines) {
    return `nautilus: ${fileName} is a hardware configuration (the controller and its I/O modules, no routines): ` +
      "in a nautilus project it is target.logix's hardware, edited in Studio 5000. Opened as text.";
  }
  const why = (answer.error ?? "").replace(/^l5x:\s*/, "");
  return `nautilus: ${fileName}: ${why}. Opened as text.`;
}
