// Where Connect to Controller may save the URL. No VS Code import, so a
// test can run it.
//
// An untrusted workspace's own nautilus.runtimeUrl is ignored (see
// restrictedConfigurations in package.json), so a workspace write there
// would do nothing. The user setting is not an answer either: it would
// point every other project without its own URL at this controller, and a
// write could reach the wrong machine. So an untrusted folder gets no
// write at all, and the user is told to trust it first.

export type ConnectTarget = "workspace" | "global" | "refuse";

export function connectTarget(workspaceTrusted: boolean, hasFolder: boolean): ConnectTarget {
  if (!hasFolder) return "global";
  return workspaceTrusted ? "workspace" : "refuse";
}

export const UNTRUSTED_CONNECT_MESSAGE =
  "nautilus: this workspace is not trusted, so VS Code ignores its controller URL; trust it, then connect again.";
