// Which documents the language server is sent: every one in its
// languages, whatever filesystem it is on, except a read-only copy of a
// file. A diff's old side (git:, a pull request's, the timeline's) has the
// file's language but its own URI, whose query hides the .ld from the
// server, so a ladder was checked as Structured Text and showed a false
// error.

/** The URI schemes of read-only copies: VS Code's git (the old side of a
 * diff and both sides of a merge), the timeline, a pull request's views and
 * the online edit compare. */
export const READ_ONLY_SCHEMES = new Set([
  "git",
  "gitfs",
  "vscode-local-history",
  "pr",
  "review",
  "nautilus-controller",
  "nautilus-workspace",
]);

const FILTERS: { language: string; pattern?: string }[] = [
  { language: "iec-st" },
  { language: "iec-fbd" },
  { language: "iec-ld" },
  { language: "iec-sfc" },
  // Acceptance suites: YAML holding ST expectation expressions, which
  // the server compiles and completes like any other ST. The language
  // id is "yaml" with the YAML extension installed and "plaintext"
  // without it, and both must reach the server.
  { language: "yaml", pattern: "**/*_test.yaml" },
  { language: "plaintext", pattern: "**/*_test.yaml" },
];

export const LSP_DOCUMENT_SELECTOR = FILTERS;

type Doc = { uri: { scheme: string } };

const unlessCopy = <T>(doc: Doc, send: () => Promise<T>): Promise<T | void> =>
  READ_ONLY_SCHEMES.has(doc.uri.scheme) ? Promise.resolve() : send();

/** A document selector can't leave a scheme out, so the client drops a
 * copy's text here: the server, never sent it, answers nothing for it. */
export const LSP_MIDDLEWARE = {
  didOpen: <D extends Doc>(doc: D, next: (doc: D) => Promise<void>) => unlessCopy(doc, () => next(doc)),
  didChange: <E extends { document: Doc }>(event: E, next: (event: E) => Promise<void>) =>
    unlessCopy(event.document, () => next(event)),
  didClose: <D extends Doc>(doc: D, next: (doc: D) => Promise<void>) => unlessCopy(doc, () => next(doc)),
};
