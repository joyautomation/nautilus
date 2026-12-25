// Which documents the language server is sent. Only ones that are the
// file being worked on: a diff's old side (git:, a pull request's, the
// timeline's) has the file's language but its own URI, whose query hides
// the .ld from the server, so a ladder was checked as Structured Text and
// showed a false error.

/** The URI schemes of documents a person edits: on disk, not yet saved,
 * and a browser-opened repository. */
export const LSP_SCHEMES = ["file", "untitled", "vscode-vfs"];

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

export const LSP_DOCUMENT_SELECTOR = LSP_SCHEMES.flatMap((scheme) => FILTERS.map((f) => ({ ...f, scheme })));
