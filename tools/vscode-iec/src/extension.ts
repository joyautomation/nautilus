// nautilus IEC 61131-3 Structured Text extension.
//
// Three layers, each independent of the next:
//   1. Declarative syntax highlighting (contributes.grammars — no code).
//   2. Language intelligence: spawns `naut lsp` (the nautilus CLI's
//      language-server subcommand) over stdio for compile diagnostics,
//      go-to-definition, hover, and completion.
//   3. Inline live values: subscribes to a running controller's tag API
//      (server package, /api/stream) and decorates identifiers in .st
//      files with their current runtime values — the mini-scada
//      CodeMirror inline-values idea, ported to VS Code.

import { LSP_DOCUMENT_SELECTOR, LSP_MIDDLEWARE } from "./lspSelector";
import { setGitTrust } from "./gitHistory";
import * as vscode from "vscode";
import { errorAwareChannel, errorRing, showError } from "./errorPopup";
import { registerProblemReport } from "./problemReport";
import {
  CloseAction,
  ErrorHandler,
  LanguageClient,
  LanguageClientOptions,
  ServerOptions,
} from "vscode-languageclient/node";
import { FbMonitorLenses, LiveValues } from "./liveValues";
import { LiveValuesView } from "./liveValuesView";
import { fireTransition, setActiveStep } from "./sfcCommands";
import { OnlineEdit } from "./onlineEdit";
import { LogixDeploy } from "./logixDeploy";
import { initLogixToken } from "./logixToken";
import { broadcastSyncState, FbdEditorProvider, FbdPreview } from "./fbdPreview";
import { LdEditorProvider, LdPreview } from "./ldPreview";
import { registerLogixView } from "./logixView";
import { LogixCompare } from "./logixCompare";
import { codeChangeNotice } from "./codeChange";
import { codeChangeIn } from "./codeChangeLogic";
import { presetNotice } from "./presetChange";
import { presetChangeIn, presetsAgreeIn } from "./presetChangeLogic";
import { LogixRead } from "./logixRead";
import { SfcEditorProvider, SfcPreview } from "./sfcPreview";
import { registerDiagramExport } from "./diagramExport";
import { registerDiagramCommands } from "./diagramCommands";
import { MimicEditorProvider } from "./mimicEditor";
import { SceneEditorProvider } from "./sceneEditor";
import { KindEditorProvider } from "./kindEditor";
import { UserComponentManager } from "./userComponents";
import { registerStylePage } from "./stylePage";
import { registerEditComponentPortsCommand } from "./editComponentPorts";
import { registerComponentPreview } from "./componentPreview";
import { registerPagePreview } from "./pagePreview";
import { registerCopyKitComponentCommand } from "./copyKitComponent";
import { registerNewProjectCommand } from "./newProject";
import { AcceptanceTests } from "./acceptanceTests";
import {
  addCliToPathCommand,
  cliVersion,
  checkCliVersion,
  initCli,
  installCliCommand,
  removeCliFromPathCommand,
  resolveCliNow,
  showCliInfo,
  showCliMissing,
  syncTerminalPath,
} from "./cli";
import { initTestState } from "./testState";
import { notifyInfo, notifyWarning, openEditors } from "./testHooks";
import { setLspClient } from "./lspClient";
import { connectTarget, UNTRUSTED_CONNECT_MESSAGE } from "./connectSave";
import { registerDiagramDescriptions } from "./diagramXref";
import { IS_WEB, registerPlatform } from "./platform";
import { registerAgentsMd } from "./agentsMd";
import { runPreviewKey } from "./diagramKeys";
import { apiFetch, initApiAuth } from "./apiFetch";

/** The id `workbench.action.openWalkthrough` wants: `<extension id>#<walkthrough id>`,
 * matching this file's `contributes.walkthroughs[0].id` in package.json. */
function walkthroughId(context: vscode.ExtensionContext): string {
  return `${context.extension.id}#gettingStarted`;
}

/** Getting Started's "Create a project" step also completes from a
 * terminal `naut new` (not just the nautilus.newProject command): whether
 * the workspace has a nautilus.yaml anywhere is exposed as a `when`-clause
 * context, live-updated as one comes or goes. */
function watchHasProject(context: vscode.ExtensionContext): void {
  const refresh = async () => {
    const found = await vscode.workspace.findFiles("**/nautilus.yaml", "**/node_modules/**", 1);
    void vscode.commands.executeCommand("setContext", "nautilus.hasProject", found.length > 0);
  };
  void refresh();
  const watcher = vscode.workspace.createFileSystemWatcher("**/nautilus.yaml");
  context.subscriptions.push(watcher, watcher.onDidCreate(refresh), watcher.onDidDelete(refresh));
}

/** NAUTILUS_TEST_STATE=<file>: keep a JSON snapshot of the extension's
 * observable state for the test rig. Off (and free) otherwise. */
function wireTestState(context: vscode.ExtensionContext): void {
  const t = initTestState();
  if (!t) return;
  const refresh = () => {
    const cli = resolveCliNow();
    t.update({
      cliPath: cli.found ? cli.command : "",
      runtimeUrl: vscode.workspace.getConfiguration("nautilus").get<string>("runtimeUrl", "http://localhost:8080"),
      liveValuesEnabled: vscode.workspace.getConfiguration("nautilus").get<boolean>("liveValues.enabled", true),
      openEditors: openEditors(),
    });
  };
  refresh();
  const cli = resolveCliNow();
  if (cli.found) void cliVersion(cli.command).then((v) => t.update({ cliVersion: v ?? "" }));
  context.subscriptions.push(
    vscode.window.tabGroups.onDidChangeTabs(refresh),
    vscode.workspace.onDidChangeConfiguration(refresh)
  );
}

let client: LanguageClient | undefined;
// One channel for the whole session: a LanguageClient makes its own when none
// is given, and stop() does not dispose it, so each restart leaked one (#137).
let outputChannel: vscode.OutputChannel | undefined;
let live: LiveValues | undefined;

export async function activate(context: vscode.ExtensionContext): Promise<void> {
  // git is started only in a trusted workspace; asked on every call.
  setGitTrust(() => vscode.workspace.isTrusted);
  // Before anything resolves the CLI: the managed install's directory is
  // part of the search.
  initCli(context);
  // First, so an error popup from anything below can offer "Report…".
  if (!IS_WEB) registerProblemReport(context);
  // Where the origins the user lets their token go to are remembered.
  initApiAuth(context);
  // The Logix agent token, asked for when an agent wants one.
  if (!IS_WEB) initLogixToken(context);
  // Real-machine features (a test harness writing files, installing the
  // CLI, Logix, compiling user components) stay out of the web build, the
  // browser playground: platform.ts.
  if (!IS_WEB) wireTestState(context);

  // Register commands and live values FIRST, independent of the language
  // client: they don't need it, and if the CLI is missing we must not let a
  // failed/slow client start block them (otherwise the toggle command is
  // "not found" and live values never connect).
  live = new LiveValues();
  context.subscriptions.push(live);

  // The Live Values panel: a tree of tags/locals with a per-tag "Set value"
  // pencil, for setting several values in a row from a list.
  const liveValuesView = new LiveValuesView(live);
  context.subscriptions.push(
    liveValuesView,
    vscode.window.registerTreeDataProvider("nautilusLiveValues", liveValuesView),
    vscode.commands.registerCommand("nautilus.liveValues.refresh", () => liveValuesView.refresh())
  );

  // Acceptance tests in the Test Explorer. Independent of the language
  // client too: it shells out to the CLI, and a project's tests should be
  // runnable whether or not the server came up.
  context.subscriptions.push(new AcceptanceTests());

  // The status poll's verdict streams into every diagram webview, so
  // divergence from the live program is visible where the editing happens.
  const online = new OnlineEdit(broadcastSyncState);
  context.subscriptions.push(online);
  // A project with a Logix target deploys through `naut logix serve`.
  const logix = IS_WEB ? undefined : new LogixDeploy(online, context.workspaceState);
  if (logix) context.subscriptions.push(logix);
  const logixCompare = IS_WEB ? undefined : new LogixCompare();
  if (logixCompare) context.subscriptions.push(logixCompare);
  const logixRead = IS_WEB ? undefined : new LogixRead();
  if (logixRead) {
    context.subscriptions.push(logixRead);
    const notice = codeChangeNotice(context.workspaceState, logixRead);
    const presets = presetNotice(context, logixRead);
    live.onDrivers = (drivers) => {
      const code = codeChangeIn(drivers);
      void notice.seen(code);
      // Quieter: an item only, hidden while the logic's question stands.
      void presets.seen(presetChangeIn(drivers), notice.untaken(code), notice.asking, presetsAgreeIn(drivers));
    };
  }

  const fbd = new FbdPreview(context, live);
  context.subscriptions.push(fbd);

  // Tag descriptions on diagram elements: re-sent when the setting or a
  // tag file changes (diagramXref.ts).
  registerDiagramDescriptions(context);

  const ladder = new LdPreview(context, live);
  context.subscriptions.push(ladder);
  const sfc = new SfcPreview(context, live);
  context.subscriptions.push(sfc);
  // "Open With → FBD Diagram": the diagram as a real editor over the .fbd
  // document (text remains the default editor).
  context.subscriptions.push(new FbdEditorProvider(context, live).register());
  const ldEditor = new LdEditorProvider(context, live);
  context.subscriptions.push(ldEditor.register());
  // Rockwell L5X exports render through the same ladder editor.
  context.subscriptions.push(ldEditor.register(LdEditorProvider.l5xViewType));
  // The Logix tree and per-routine panels for an L5X (needs the CLI).
  if (!IS_WEB) registerLogixView(context, live);
  context.subscriptions.push(new SfcEditorProvider(context, live).register());
  // Title-bar hops between the text and the diagram editor.
  context.subscriptions.push(registerDiagramCommands());
  registerHmiAndProjectTools(context);

  // Getting Started walkthrough: its own command (also reachable from the
  // Command Palette any time, not just on a fresh install), and the
  // "workspace already has a project" context its "Create a project" step
  // completes on.
  context.subscriptions.push(
    vscode.commands.registerCommand("nautilus.getStarted", () =>
      vscode.commands.executeCommand("workbench.action.openWalkthrough", walkthroughId(context), false)
    )
  );
  watchHasProject(context);
  // AGENTS.md for AI assistants: offered when a project lacks it or has an
  // older naut's text; the text itself comes from naut (#645).
  if (!IS_WEB) registerAgentsMd(context);

  // Auto-open the walkthrough at most once ever (a globalState flag, not
  // per-workspace), and only into a workspace that isn't already a nautilus
  // project — someone opening an existing project for the first time with
  // this extension doesn't need onboarding, and VS Code already offers its
  // own "open walkthrough" prompt on a fresh extension install for anyone
  // starting from nothing.
  if (!IS_WEB && !context.globalState.get<boolean>("nautilus.walkthroughShown", false)) {
    void context.globalState.update("nautilus.walkthroughShown", true);
    void vscode.workspace.findFiles("**/nautilus.yaml", "**/node_modules/**", 1).then((found) => {
      if (found.length === 0) {
        void vscode.commands.executeCommand("workbench.action.openWalkthrough", walkthroughId(context), false);
      }
    });
  }

  context.subscriptions.push(
    vscode.commands.registerCommand("nautilus.liveValues.toggle", () =>
      live?.toggle()
    ),
    // FUNCTION_BLOCK instance monitoring: the CodeLens over each block
    // header picks which called instance the body's pills read from.
    vscode.commands.registerCommand("nautilus.fb.monitor", (fbType?: string) => {
      if (fbType) void live?.pickMonitor(fbType);
    }),
    vscode.languages.registerCodeLensProvider(
      { language: "iec-st" },
      new FbMonitorLenses(live)
    ),
    vscode.commands.registerCommand("nautilus.diagramPreview.key", (action: unknown) => runPreviewKey(action)),
    vscode.commands.registerCommand("nautilus.fbd.preview", () => fbd.preview()),
    vscode.commands.registerCommand("nautilus.ld.preview", () => ladder.preview()),
    vscode.commands.registerCommand("nautilus.sfc.preview", () => sfc.preview()),
    vscode.commands.registerCommand("nautilus.fbd.diff", () => fbd.diff()),
    vscode.commands.registerCommand("nautilus.fbd.diffController", () => fbd.diffController()),
    vscode.commands.registerCommand("nautilus.ld.diff", () => ladder.diff()),
    vscode.commands.registerCommand("nautilus.ld.diffController", () => ladder.diffController()),
    vscode.commands.registerCommand("nautilus.sfc.diff", () => sfc.diff()),
    vscode.commands.registerCommand("nautilus.sfc.diffController", () => sfc.diffController()),
    vscode.commands.registerCommand("nautilus.fbd.diffRevisions", () => fbd.diffRevisions()),
    vscode.commands.registerCommand("nautilus.ld.diffRevisions", () => ladder.diffRevisions()),
    vscode.commands.registerCommand("nautilus.sfc.diffRevisions", () => sfc.diffRevisions()),
    // Export / print an LD, FBD or SFC diagram (SVG or paginated PDF).
    ...(IS_WEB ? [] : registerDiagramExport(context, live)),
    // The connection is just the nautilus.runtimeUrl setting; this command
    // is the discoverable way to change it. The config watcher below does
    // the actual reconnect, so writing the setting IS connecting. Recently
    // used controllers are offered first — a plant floor is many of them —
    // with free-text entry for a new URL.
    vscode.commands.registerCommand("nautilus.connect", async () => {
      const where = connectTarget(vscode.workspace.isTrusted, !!vscode.workspace.workspaceFolders);
      if (where === "refuse") {
        // Nothing is written: see connectSave.ts.
        const manage = "Manage Workspace Trust";
        const pick = await vscode.window.showWarningMessage(UNTRUSTED_CONNECT_MESSAGE, manage);
        if (pick === manage) await vscode.commands.executeCommand("workbench.trust.manage");
        return;
      }
      const cfg = vscode.workspace.getConfiguration("nautilus");
      const current = cfg.get<string>("runtimeUrl", "http://localhost:8080");
      const recent = context.globalState.get<string[]>("nautilus.recentControllers", []);
      const known = [current, ...recent.filter((u) => u !== current)];
      const items = (typed: string): vscode.QuickPickItem[] => {
        const list: vscode.QuickPickItem[] = known.map((u) => ({
          label: u,
          description: u === current ? "current" : "recent",
        }));
        // The typed value is always acceptable as-is; alwaysShow keeps it
        // visible when it matches no recent entry.
        if (typed && !known.includes(typed)) {
          list.unshift({ label: typed, description: "connect", alwaysShow: true });
        }
        return list;
      };
      const qp = vscode.window.createQuickPick();
      qp.title = "nautilus: Connect to Controller";
      qp.placeholder = "Pick a recent controller or type a base URL, e.g. http://plc-01:8080";
      qp.items = items("");
      qp.onDidChangeValue((v) => (qp.items = items(v.trim())));
      const url = await new Promise<string | undefined>((resolve) => {
        qp.onDidAccept(() => {
          const pick = qp.selectedItems[0]?.label ?? qp.value.trim();
          try {
            new URL(pick);
          } catch {
            qp.title = "Enter a full URL, e.g. http://plc-01:8080";
            return; // stay open — the title is the validation message
          }
          resolve(pick);
          qp.hide();
        });
        qp.onDidHide(() => {
          resolve(undefined); // no-op if already resolved by accept
          qp.dispose();
        });
        qp.show();
      });
      if (!url) return;
      const target =
        where === "workspace" ? vscode.ConfigurationTarget.Workspace : vscode.ConfigurationTarget.Global;
      await cfg.update("runtimeUrl", url, target);
      await context.globalState.update(
        "nautilus.recentControllers",
        [url, ...recent.filter((u) => u !== url)].slice(0, 8)
      );
      // Probe once for immediate feedback; the live-values stream retries
      // on its own either way, so a miss here is a warning, not a failure.
      try {
        const res = await apiFetch(url + "/api/state", { signal: AbortSignal.timeout(3000) });
        if (!res.ok) throw new Error(res.statusText);
        void notifyInfo(`nautilus: connected — following ${url}`);
      } catch {
        void notifyWarning(
          `nautilus: no controller answering at ${url} yet — live values will keep retrying`
        );
      }
    }),
    vscode.commands.registerCommand("nautilus.setValue", (tag?: string) => live?.setValue(tag)),
    vscode.commands.registerCommand("nautilus.toggleBit", (tag?: string) => live?.toggleBit(tag)),
    vscode.commands.registerCommand("nautilus.force", (tag?: string) => live?.force(tag)),
    vscode.commands.registerCommand("nautilus.unforce", (tag?: string) => live?.unforce(tag)),
    vscode.commands.registerCommand("nautilus.unforceAll", () => live?.unforceAll()),
    vscode.commands.registerCommand("nautilus.forces.show", () => live?.showForces()),
    vscode.commands.registerCommand("nautilus.sfc.setStep", (arg?: string) => live && setActiveStep(live, arg)),
    vscode.commands.registerCommand("nautilus.sfc.fireTransition", (arg?: string) => live && fireTransition(live, arg)),
    vscode.commands.registerCommand("nautilus.program.download", () => online.download()),
    vscode.commands.registerCommand("nautilus.program.diff", () => online.diff()),
    vscode.commands.registerCommand("nautilus.program.rollback", () => online.rollback()),
    vscode.commands.registerCommand("nautilus.program.pull", () => online.pull()),
    vscode.commands.registerCommand("nautilus.logix.onlineEdit", () => logix?.onlineEdit()),
    vscode.commands.registerCommand("nautilus.logix.download", () => logix?.download()),
    vscode.commands.registerCommand("nautilus.logix.plan", (kind?: string) => logix?.plan(kind)),
    vscode.commands.registerCommand("nautilus.logix.compare", () => logixCompare?.compare()),
    vscode.commands.registerCommand("nautilus.logix.read", () => logixRead?.read()),
    vscode.commands.registerCommand("nautilus.installCli", () => installCliCommand()),
    vscode.commands.registerCommand("nautilus.showCliInfo", () => showCliInfo()),
    vscode.commands.registerCommand("nautilus.addCliToPath", () => addCliToPathCommand()),
    vscode.commands.registerCommand("nautilus.removeCliFromPath", () => removeCliFromPathCommand()),
    vscode.commands.registerCommand("nautilus.restartLanguageServer", async () => {
      setLspClient(undefined);
      await client?.stop().catch(() => undefined);
      client = undefined;
      await startLanguageClient(context);
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("nautilus.runtimeUrl") || e.affectsConfiguration("nautilus.liveValues.enabled")) {
        live?.configChanged();
      }
      if (e.affectsConfiguration("nautilus.cliPath")) {
        // Integrated terminals follow the naut the extension now runs.
        syncTerminalPath();
        void vscode.commands.executeCommand("nautilus.restartLanguageServer");
      }
    })
  );

  // The web build's own pieces (the playground's Run button); nothing
  // natively.
  registerPlatform(context, live);

  await startLanguageClient(context);
}


/** The HMI editors (mimic, scene, kind), user components and their
 * previews, page preview and the new-project wizard. The web build has the
 * mimic editor, the component preview and its port editor, compiling with
 * the playground's Svelte (src/web/userComponents.ts, web/previewBuild.ts);
 * the rest run npm or write the disk, so they are not in the web build yet. */
function registerHmiAndProjectTools(context: vscode.ExtensionContext): void {
  // User-authored Svelte components rendered for real inside the mimic/
  // component preview webviews — gated on workspace trust (it compiles and
  // runs the project's own code via esbuild + its svelte/compiler).
  const userComponents = new UserComponentManager(context);
  context.subscriptions.push(userComponents);
  context.subscriptions.push(
    vscode.workspace.onDidGrantWorkspaceTrust(() => userComponents.activateTrust())
  );

  // "*.mimic.json" opens as the graphical HMI mimic editor by default (the
  // doc is spatial-first; the JSON is an "Open With → Text Editor" away).
  const mimic = new MimicEditorProvider(context, userComponents);
  context.subscriptions.push(mimic.register());
  // "Open Style Page": style.yaml as a page.
  context.subscriptions.push(registerStylePage(context, userComponents));
  // "Open Component Preview": a `{Name}.svelte` rendered live beside its
  // text editor, compiled from the buffer as you type; also the editor for
  // a `{Name}.component.json` — opens as JSON, its preview button lands here
  // (componentPreview.ts). In the browser too: there it compiles
  // with the playground's Svelte (web/previewBuild.ts).
  context.subscriptions.push(registerComponentPreview(context, userComponents, mimic.componentIndex));
  // "Edit Component Ports…": pick any component (built-in or custom) and
  // edit its ports on its render in the component preview pane — shares the
  // mimic editor's workspace-wide sidecar index so a sidecar written there
  // shows up in every open mimic panel immediately.
  context.subscriptions.push(registerEditComponentPortsCommand(mimic.componentIndex));
  if (IS_WEB) return;
  // "*.scene.json" opens as the 3D scene editor by default, for the same
  // reason (docs/design/spatial-hmi.md §3g).
  context.subscriptions.push(new SceneEditorProvider(context).register());
  // "*.kind.json" — a 3D kind in a file of its own — opens as the kind on
  // a turntable with its drives (§3g, slice 2).
  context.subscriptions.push(new KindEditorProvider(context).register());
  // "Copy Kit Component to Project…": start a symbol of your own from one
  // the kit ships — its .svelte copied into src/lib, sidecar seeded with
  // the kit's ports, opened with the preview beside (copyKitComponent.ts).
  context.subscriptions.push(registerCopyKitComponentCommand(mimic.componentIndex));
  // "Preview HMI Page": a route served by the project's own `npm run dev`
  // in VS Code's Simple Browser beside the text (pagePreview.ts).
  context.subscriptions.push(registerPagePreview());
  context.subscriptions.push(registerNewProjectCommand());
}

async function startLanguageClient(context: vscode.ExtensionContext): Promise<void> {
  const cli = resolveCliNow();
  if (!cli.found) {
    // Don't spawn a command we already know isn't there: the language
    // client would add its own error dialog and output-channel noise on top
    // of ours. Syntax highlighting, commands, and live values still work.
    showCliMissing(cli.command);
    return;
  }
  const cliPath = cli.command;
  // Logs which naut and what version, and warns if it's too old. Not
  // awaited: a slow `naut version` must not hold up the language server.
  void checkCliVersion();

  const serverOptions: ServerOptions = {
    command: cliPath,
    args: ["lsp"],
  };
  outputChannel ??= errorAwareChannel("nautilus Structured Text");
  // vscode-languageclient's own restart policy, except that its "crashed,
  // will not be restarted" popup comes through showError, with Report.
  let restartPolicy: ErrorHandler | undefined;
  const errorHandler: ErrorHandler = {
    error: (error, message, count) => restartPolicy!.error(error, message, count),
    closed: async () => {
      const r = await restartPolicy!.closed();
      errorRing.channelLine("nautilus Structured Text", "the language server (naut lsp) crashed");
      if (r.action !== CloseAction.DoNotRestart || r.handled) return r;
      void showError(r.message ?? "nautilus: the language server (naut lsp) crashed and was not restarted.");
      return { ...r, handled: true };
    },
  };
  const clientOptions: LanguageClientOptions = {
    outputChannel,
    errorHandler,
    documentSelector: LSP_DOCUMENT_SELECTOR,
    middleware: LSP_MIDDLEWARE,
    // nautilus.yaml and its tag-files are never sent as documents, but the
    // server reports their tag errors and every program's tags come from
    // them: a save, fix or delete must reach it. Tag-files may be named
    // anything, so all YAML is watched and the server keeps what matters.
    synchronize: {
      fileEvents: watchedYaml(context),
    },
  };

  client = new LanguageClient(
    "nautilus-st",
    "nautilus Structured Text",
    serverOptions,
    clientOptions
  );
  restartPolicy = client.createDefaultErrorHandler();

  try {
    await client.start();
    setLspClient(client);
    context.subscriptions.push({ dispose: () => client?.stop() });
  } catch (err) {
    client = undefined;
    // Syntax highlighting, commands, and live values still work without the
    // server. Found-but-won't-start is usually an explicit cliPath that's
    // wrong, or a CLI too old to have `lsp`.
    showCliMissing(cliPath, `"${cliPath} lsp" failed: ${err instanceof Error ? err.message : String(err)}`);
  }
}

/** The YAML watcher handed to the language client's fileEvents. */
function watchedYaml(context: vscode.ExtensionContext): vscode.FileSystemWatcher {
  const watcher = vscode.workspace.createFileSystemWatcher("**/*.{yaml,yml}");
  context.subscriptions.push(watcher);
  return watcher;
}

export function deactivate(): Thenable<void> | undefined {
  live?.dispose();
  const stopped = client?.stop();
  outputChannel?.dispose();
  outputChannel = undefined;
  return stopped;
}
