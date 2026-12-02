// Which open Logix ST routine documents read which scope (logixScope.ts):
// set by the Logix view when it opens or re-scopes one, read by the live
// pills. No vscode import, so LiveValues can depend on it freely.

const scopes = new Map<string, { scope: string; locals: string[] }>();
const listeners = new Set<() => void>();

/** The scope a Logix ST document (by URI string) reads; undefined: not one. */
export function logixDocScope(uri: string): string | undefined {
  return scopes.get(uri)?.scope;
}

/** The program's own tag names, for a program routine's document. */
export function logixDocLocals(uri: string): string[] {
  return scopes.get(uri)?.locals ?? [];
}

/** Set (or with undefined, forget) a document's scope; pills re-render. */
export function setLogixDocScope(uri: string, scope: string | undefined, locals: string[] = []): void {
  if (scope === undefined) scopes.delete(uri);
  else scopes.set(uri, { scope, locals });
  for (const l of listeners) l();
}

/** Called whenever a scope changes. Returns the unsubscribe. */
export function onLogixScopes(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}
