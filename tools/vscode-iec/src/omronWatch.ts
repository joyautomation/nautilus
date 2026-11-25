import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { createInterface } from "node:readline";
import * as vscode from "vscode";
import { cliCommand } from "./cli";
import { endpointError } from "./omronBuild";
import type { OmronLiveRow } from "./liveActions";

type WatchBinding = { name: string; address: string; type: string };
export type OmronWatchModel = { bindings: WatchBinding[]; rows: OmronLiveRow[]; error?: string };
export type OmronWatchSample = {
  cpu: { connected: boolean; mode: number; lastError?: string; cpu?: { status: number } };
  values: Record<string, number | boolean>;
  quality: Record<string, string>;
};

export type SharedOmronFrame = { sourceKey: string; endpoint: string; sample?: OmronWatchSample; error?: string };

interface OmronFrameSource {
  readonly omronWatchFrame: SharedOmronFrame | undefined;
  readonly onDidChangeOmronWatch: vscode.Event<void>;
  disconnectOmron(): void;
}

/** Synthetic watch keys are tied to this exact project snapshot. */
export function omronSourceKey(uri: vscode.Uri, source: string | Uint8Array): string {
  return `${uri.toString()}#${createHash("sha256").update(source).digest("hex")}`;
}

/** Start the same read-only FINS subscription for the diagram or the Live Values view. */
export function startOmronWatch(
  endpoint: string, bindings: WatchBinding[],
  sample: (value: OmronWatchSample) => void, failed: (message: string) => void,
): vscode.Disposable {
  const child = spawn(cliCommand(), [
    "omron", "watch", "-transport", "tcp", "-endpoint", endpoint, "-tags", "-", "-poll", "500ms",
  ], { windowsHide: true });
  const lines = createInterface({ input: child.stdout });
  let stderr = "";
  let stopped = false;
  const dispose = () => {
    if (stopped) return;
    stopped = true;
    lines.close();
    child.kill();
  };
  const fail = (message: string) => {
    if (stopped) return;
    dispose();
    failed(message);
  };
  child.stderr.setEncoding("utf8");
  child.stderr.on("data", (chunk: string) => { stderr = (stderr + chunk).slice(-2048); });
  child.stdin.on("error", () => {});
  child.stdin.end(JSON.stringify(bindings));
  lines.on("line", (line) => {
    if (stopped) return;
    let value: OmronWatchSample;
    try {
      value = JSON.parse(line) as OmronWatchSample;
      if (!value.cpu || !value.values || !value.quality) throw new Error("Invalid sample");
    } catch {
      fail("Invalid data from naut omron watch.");
      return;
    }
    sample(value);
  });
  child.once("error", (error) => fail(error.message));
  child.once("close", (code) => fail(stderr.trim() || `Omron watch exited (${code ?? "signal"}).`));
  return new vscode.Disposable(dispose);
}

export class OmronWatch implements vscode.Disposable {
  private config?: OmronWatchModel;
  private subscription?: vscode.Disposable;
  private request?: vscode.CancellationTokenSource;
  private lastEndpoint?: string;
  private silence?: NodeJS.Timeout;

  private sourceKey?: string;
  private sharedListener?: vscode.Disposable;

  constructor(private readonly webview: vscode.Webview, private readonly shared?: OmronFrameSource) {}

  bind(model: unknown, sourceKey?: string): void {
    this.config = (model as { omron?: OmronWatchModel } | undefined)?.omron;
    this.sourceKey = sourceKey;
    this.sharedListener?.dispose();
    this.sharedListener = sourceKey ? this.shared?.onDidChangeOmronWatch(() => this.showShared()) : undefined;
    this.showShared();
  }

  private sharedFrame(): SharedOmronFrame | undefined {
    const frame = this.shared?.omronWatchFrame;
    return frame && frame.sourceKey === this.sourceKey ? frame : undefined;
  }

  private showShared(): void {
    if (this.subscription) return;
    const frame = this.sharedFrame();
    this.post(!!frame, frame?.sample, frame?.error, frame?.endpoint);
  }

  async toggle(): Promise<void> {
    if (this.subscription) {
      this.stop();
      this.showShared();
      return;
    }
    if (this.sharedFrame()) {
      this.shared?.disconnectOmron();
      return;
    }
    if (this.request || !this.config?.bindings.length || this.config.error) return;
    if (!vscode.workspace.isTrusted) {
      this.post(false, undefined, "Omron monitoring requires a trusted workspace.");
      return;
    }
    const request = new vscode.CancellationTokenSource();
    this.request = request;
    let target: string | undefined;
    try {
      target = await vscode.window.showInputBox({
        title: "Omron CJ1 Watch",
        prompt: "Read-only FINS/TCP endpoint",
        placeHolder: "192.0.2.10:9600",
        value: this.lastEndpoint,
        validateInput: endpointError,
      }, request.token);
      if (!target || request.token.isCancellationRequested) return;
      this.start(target.trim());
    } finally {
      if (this.request === request) this.request = undefined;
      request.dispose();
    }
  }

  private start(endpoint: string): void {
    const bindings = this.config?.bindings;
    if (!bindings?.length || this.config?.error || this.subscription) return;
    const invalid = endpointError(endpoint);
    if (invalid) {
      this.post(false, undefined, invalid);
      return;
    }
    this.lastEndpoint = endpoint;
    this.subscription = startOmronWatch(endpoint, bindings, (sample) => {
      this.post(true, sample);
      clearTimeout(this.silence);
      this.silence = setTimeout(() => this.post(true, undefined, "Waiting for a fresh sample…"), 4500);
    }, (error) => {
      this.stop();
      this.post(false, undefined, error);
    });
    this.post(true);
  }

  private post(active: boolean, sample?: OmronWatchSample, error?: string, endpoint = this.lastEndpoint): void {
    void this.webview.postMessage({ type: "omronWatch", active, endpoint, sample, error });
  }

  private stop(): void {
    clearTimeout(this.silence);
    this.subscription?.dispose();
    this.subscription = undefined;
  }

  reset(): void {
    this.dispose();
    this.post(false);
  }

  dispose(): void {
    this.sharedListener?.dispose();
    this.sharedListener = undefined;
    this.sourceKey = undefined;
    this.config = undefined;
    this.request?.cancel();
    this.request = undefined;
    this.stop();
  }
}
