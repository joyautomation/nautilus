/** The attributes on the webview page's <body>: the host's switches for
 * webview-ui/src (keyForward.ts reads forwardKeys, main.ts reads takeFocus). */
export function bodyAttrs(opts: { forwardKeys?: boolean; takeFocus?: boolean }): string {
  return (opts.forwardKeys ? ' data-forward-keys="1"' : "") + (opts.takeFocus ? ' data-take-focus="1"' : "");
}
