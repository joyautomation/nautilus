// The pure half of "nautilus: Report a Problem…" (#1600 R3): which error
// lines the extension remembers, the arguments it gives `naut report`, and
// what it reads back from that command's output. The report itself (what
// goes in it, what gets scrubbed) is entirely naut report's: the extension
// only hands it error lines on stdin and shows what it printed.
// No vscode import, so node --test runs it.

/** The button every error popup gets (errorPopup.ts). */
export const REPORT_ITEM = "Report…";

/** naut report keeps the last 20 error lines it is given, each cut to
 * 4096 bytes (internal/report MaxErrors, cmd/naut lastLines). */
export const MAX_ERRORS = 20;
const MAX_LINE = 4096;

/** The prefilled issue form naut report prints (cmd/naut issueBase). */
export const ISSUE_BASE = "https://github.com/joyautomation/nautilus/issues/new";

/** One line, as naut report reads lines: a popup's message may span
 * several, and each would otherwise count as an error of its own. */
export function oneLine(s: string): string {
  const l = s
    .split(/\r?\n/)
    .map((x) => x.trim())
    .filter(Boolean)
    .join(" | ");
  return l.length > MAX_LINE ? l.slice(0, MAX_LINE) : l;
}

/** Whether an output-channel line reports an error. Most channel lines are
 * progress ("[install] downloading …"), and only errors belong in a
 * report. */
export function isErrorLine(line: string): boolean {
  if (/\b(no|0) (errors?|failures?)\b/i.test(line)) return false;
  return /\b(errors?|fail(s|ed|ure)?|fatal|panic|crash(ed|es)?|refused|denied|cannot|can't|couldn't|could not|unable to|exception|timed out)\b/i.test(line);
}

/** Whether an error popup is one nautilus did not mean to show: naut
 * panicking or killed, the language server crashing, a bug in the
 * extension itself. Only these get the Report button; an ordinary error (a
 * compile error, a refused write, no naut installed, a file not open) is
 * the person's to fix, and a button would keep its toast open until
 * dismissed. "nautilus: Report a Problem…" is in the palette either way. */
export function isUnexpected(message: string): boolean {
  return UNEXPECTED.some((re) => re.test(message));
}

const UNEXPECTED: RegExp[] = [
  // Go: a panic, a runtime fatal error, a goroutine dump.
  /\bpanic:/,
  /\bfatal error:/,
  /\bgoroutine \d+ \[/,
  // A process ended by a signal it did not choose.
  /\bSIG(SEGV|ABRT|BUS|ILL|KILL|TRAP)\b/,
  /\b(killed|terminated) by signal\b/i,
  // The language server (vscode-languageclient's own words) or naut.
  /\bcrash(ed|es)?\b/i,
  /\binternal error\b/i,
  // The extension's own bugs, as JavaScript words them.
  /\b(TypeError|ReferenceError|RangeError)\b/,
  /\bCannot read propert(y|ies) of (undefined|null)\b/,
  /\bis not a function\b/,
  /\bUnexpected (token|end of JSON input)\b/,
  /\bmaxBuffer length exceeded\b/,
];

/** Joins the pieces an output channel is given (append, appendLine) into
 * whole lines. A line that never ends is cut, so a channel fed one long
 * stream of text cannot grow it without bound. */
export class LineSplitter {
  private partial = "";

  constructor(private readonly onLine: (line: string) => void) {}

  push(text: string, endLine: boolean): void {
    const parts = (this.partial + text + (endLine ? "\n" : "")).split(/\r?\n/);
    this.partial = parts.pop() ?? "";
    if (this.partial.length > MAX_LINE) {
      this.onLine(this.partial.slice(0, MAX_LINE));
      this.partial = "";
    }
    for (const l of parts) this.onLine(l);
  }
}

type Entry = { seq: number; text: string };

/** The last error popups and the last error lines from the output
 * channels, kept apart so a burst of channel lines cannot push out the
 * popups a person actually saw. Held in memory only: never written to
 * disk or to a channel. */
export class ErrorRing {
  private seq = 0;
  private popups: Entry[] = [];
  private channel: Entry[] = [];

  constructor(private readonly size = MAX_ERRORS) {}

  popup(message: string): void {
    this.add(this.popups, oneLine(message));
  }

  channelLine(channelName: string, line: string): void {
    const l = oneLine(line);
    if (!l || !isErrorLine(l)) return;
    this.add(this.channel, `[${channelName}] ${l}`);
  }

  private add(list: Entry[], text: string): void {
    if (!text) return;
    // A repeat moves to the end instead of taking a second place.
    const i = list.findIndex((e) => e.text === text);
    if (i >= 0) list.splice(i, 1);
    list.push({ seq: this.seq++, text });
    if (list.length > this.size) list.splice(0, list.length - this.size);
  }

  /** At most `size` lines, oldest first: every remembered popup, then as
   * many of the latest channel lines as still fit. */
  lines(): string[] {
    const room = Math.max(0, this.size - this.popups.length);
    const picked = [...this.popups.slice(-this.size), ...(room ? this.channel.slice(-room) : [])];
    return picked.sort((a, b) => a.seq - b.seq).map((e) => e.text);
  }

  /** What goes to naut report's stdin. */
  stdin(): string {
    const l = this.lines();
    return l.length ? l.join("\n") + "\n" : "";
  }
}

/** showErrorMessage's arguments with the Report button added after the
 * caller's own buttons. The buttons are strings or MessageItems, never a
 * mix, and an options object may come first. */
export function withReportItem(args: readonly unknown[]): unknown[] {
  const [message, ...rest] = args;
  const options = rest.length && !isItem(rest[0]) ? [rest[0]] : [];
  const items = rest.slice(options.length);
  const objects = items.some((x) => typeof x === "object" && x !== null);
  return [message, ...options, ...items, objects ? { title: REPORT_ITEM } : REPORT_ITEM];
}

function isItem(x: unknown): boolean {
  return typeof x === "string" || (typeof x === "object" && x !== null && typeof (x as { title?: unknown }).title === "string");
}

/** Whether the picked button is the Report button. */
export function isReportPick(pick: unknown): boolean {
  if (pick === REPORT_ITEM) return true;
  return typeof pick === "object" && pick !== null && (pick as { title?: unknown }).title === REPORT_ITEM && !("isCloseAffordance" in pick);
}

/** naut report's arguments: flags only (a positional word would be taken
 * as the failed command), each with its value after "=" so no value is
 * read as a flag. */
export function reportArgs(o: { project?: string; extensionVersion: string; vscodeVersion: string }): string[] {
  return [
    "report",
    "--stdin-errors",
    ...(o.project ? [`--project=${o.project}`] : []),
    `--extension-version=${o.extensionVersion}`,
    `--vscode-version=${o.vscodeVersion}`,
  ];
}

export type ReportOutput = {
  /** The report file as naut report named it (relative to its cwd). */
  file?: string;
  /** The prefilled GitHub issue link. */
  issueUrl?: string;
  /** The private address to send the file to. */
  email?: string;
};

/** What naut report said it did. Only the lines after its "Wrote …" are read:
 * the preview above them holds error lines, and an error line can hold
 * anything, a link included. */
export function parseReportOutput(stdout: string): ReportOutput {
  const lines = stdout.split(/\r?\n/);
  // The last such line: naut report prints it after the preview, so an
  // error line in the preview that reads like it cannot be taken for it.
  let at = -1;
  lines.forEach((l, i) => {
    if (/^Wrote .+\. Send it one of two ways:$/.test(l)) at = i;
  });
  if (at < 0) return {};
  const out: ReportOutput = { file: lines[at].replace(/^Wrote /, "").replace(/\. Send it one of two ways:$/, "") };
  for (const raw of lines.slice(at + 1)) {
    const l = raw.trim();
    if (!out.issueUrl && l.startsWith(ISSUE_BASE + "?") && !/\s/.test(l)) out.issueUrl = l;
    const m = /^E-mail \(private\): ([^\s,]+@[^\s,]+), with /.exec(l);
    if (m && !out.email) out.email = m[1];
  }
  return out;
}

/** Whether naut is too old to have `naut report`. */
export function noReportCommand(stderr: string): boolean {
  return /unknown command "report"/.test(stderr);
}

/** The e-mail link for the "E-mail" button: the address naut report
 * printed and a subject; the person attaches the file. */
export function mailtoLink(email: string): string {
  return `mailto:${email}?subject=${encodeURIComponent("nautilus problem report")}`;
}
