// Every error popup and every output channel of the extension goes through
// here (#1600 R3), so that "nautilus: Report a Problem…" can hand naut
// report the errors the person just saw, and so that an unexpected error
// (a naut panic, a language-server crash, an extension bug) offers a
// "Report…" button. src/web/ keeps its own calls: the playground has no
// naut report. problemReport.test.ts fails on a direct call anywhere else.
//
// This file must not import ./cli (cli.ts shows errors through it); the
// report command registers itself with setReportHandler instead, and with
// no handler (the web build, or before activate) there is no button.

import * as vscode from "vscode";
import { ErrorRing, isReportPick, isUnexpected, LineSplitter, withReportItem } from "./problemReportLogic";

/** The last error popups and error-looking channel lines, in memory only. */
export const errorRing = new ErrorRing();

let reportHandler: (() => void) | undefined;

/** The report command, run when the Report button is picked. */
export function setReportHandler(handler: (() => void) | undefined): void {
  reportHandler = handler;
}

type Show = (...a: unknown[]) => Thenable<unknown>;

/** Drop-in for vscode.window.showErrorMessage: remembers the message, and
 * an unexpected one gets a "Report…" button after the caller's own. When
 * Report is picked, the report starts and the caller gets undefined, as if
 * the popup had been dismissed. */
export const showError: typeof vscode.window.showErrorMessage = ((...a: unknown[]) => {
  const message = typeof a[0] === "string" ? a[0] : "";
  errorRing.popup(message);
  const show = vscode.window.showErrorMessage as unknown as Show;
  const handler = reportHandler;
  if (!handler || !isUnexpected(message)) return show(...a);
  return show(...withReportItem(a)).then((pick) => {
    if (!isReportPick(pick)) return pick;
    handler();
    return undefined;
  });
}) as typeof vscode.window.showErrorMessage;

/** An error from the report command itself: remembered, never a button
 * (Report would only run the command that just failed). */
export function showErrorNoReport(message: string): Thenable<string | undefined> {
  errorRing.popup(message);
  return vscode.window.showErrorMessage(message);
}

/** vscode.window.createOutputChannel, with the channel's error lines
 * remembered for a report. */
export function errorAwareChannel(name: string): vscode.OutputChannel {
  const ch = vscode.window.createOutputChannel(name);
  const lines = new LineSplitter((l) => errorRing.channelLine(name, l));
  return new Proxy(ch, {
    get(target, prop) {
      if (prop === "appendLine")
        return (value: string) => {
          lines.push(value, true);
          target.appendLine(value);
        };
      if (prop === "append")
        return (value: string) => {
          lines.push(value, false);
          target.append(value);
        };
      const v = Reflect.get(target, prop, target) as unknown;
      return typeof v === "function" ? (v as (...x: unknown[]) => unknown).bind(target) : v;
    },
  });
}
