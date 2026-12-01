// Types for client.js: the page's handle on the playground engine.

export declare const ROOT: '/project';

/** A project: {relative path: file text}. */
export type Files = Record<string, string>;

export interface LoadResult {
	ok: boolean;
	error?: string;
	/** What the browser changed to run it (simulated drivers, servers left off). */
	notices: string[];
	ms: number;
}

/** One `naut test --json` record (acceptance.Result), or {error}. */
export interface TestRecord {
	suite?: string;
	name?: string;
	line?: number;
	passed?: boolean;
	status?: 'passed' | 'failed' | 'skipped';
	skipped?: boolean;
	skipReason?: string;
	scans?: number;
	elapsedMs?: number;
	failure?: { step: number; line: number; stepLine?: number; atMs: number; reason: string; detail?: string };
	error?: string;
}

export interface ApiResponse<T = unknown> {
	status: number;
	headers: Record<string, string>;
	body: T;
}

export interface LspMessage {
	jsonrpc?: '2.0';
	id?: number;
	method?: string;
	params?: unknown;
	result?: unknown;
	error?: { code?: number; message: string };
}

export declare class Playground {
	/** Start the worker and wait for naut.wasm to be ready. */
	static start(opts: { base: string; version?: string }): Promise<Playground>;

	readonly version: string;
	readonly timing: Record<string, number> | null;
	/** Why naut.wasm stopped, once it has (name 'NautWasmExit'); every call then rejects with it. */
	readonly exited: Error | null;

	call(op: string, ...args: unknown[]): Promise<unknown>;
	on(event: 'lsp', fn: (m: { msg: LspMessage }) => void): () => void;
	on(event: 'log', fn: (m: { fd: number; text: string }) => void): () => void;
	on(event: 'fs', fn: (m: { path: string; kind: 'write' | 'delete' }) => void): () => void;
	on(event: 'exit', fn: (m: { code: number | null; error?: string }) => void): () => void;
	/** A failure the page's error reporter should hear (the screen builder's worker failing). */
	on(event: 'error', fn: (m: { kind: 'hmi-worker'; error: string }) => void): () => void;

	setProject(files: Files): Promise<void>;
	writeFile(rel: string, text: string): Promise<void>;
	removeFile(rel: string): Promise<void>;
	files(): Promise<Files>;

	run(): Promise<LoadResult>;
	stop(): Promise<void>;
	stats(): Promise<Record<string, unknown> | null>;
	api<T = unknown>(method: string, url: string, body?: unknown): Promise<ApiResponse<T>>;
	readonly fetch: typeof globalThis.fetch;
	stream(url: string, onEvent: (ev: { event: string; data: string } | null) => void): () => void;

	graph(lang: 'ld' | 'fbd' | 'sfc', src: string, at?: string): Promise<unknown>;
	edit(lang: 'ld' | 'fbd' | 'sfc', request: { source: string; op: unknown; file?: string }): Promise<{ out: unknown; code: number }>;
	lspStart(): Promise<void>;
	lspSend(msg: LspMessage): void;
	test(pattern?: string): Promise<TestRecord[]>;

	terminate(): void;
}

/** The file:// URI the language server knows a project file by. */
export declare function fileUri(rel: string): string;

/** A stop's message as the error reporter may send it: the cause only when Go's runtime wrote it. */
export declare function publicExitMessage(message: string): string;

/** The message a stop of naut.wasm rejects with: its exit code and the line naming the cause. */
export declare function exitMessage(m: { code?: number | null; error?: string }, stderr: string): string;
