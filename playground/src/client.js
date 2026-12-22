// The page's handle on the playground engine (worker.js + naut.wasm).
//
//   const pg = await Playground.start({ base: '/playground/0.1.0/' });
//   await pg.setProject({ 'nautilus.yaml': '...', 'program.ld': '...' });
//   const { ok, error, notices } = await pg.run();
//   const state = await pg.api('GET', '/api/state');
//   const stop = pg.stream('/api/stream?delta=1', (ev) => ...);
//
// Every method that reaches Go is async; the worker runs the scan loop, so
// the page's main thread only ever renders.

export const ROOT = '/project';

// How much of Go's stderr a stop's message may quote from: a panic's first
// line and its goroutine header fit many times over.
const STDERR_TAIL = 4096;
// A whole line naming why Go stopped.
const CAUSE = /(^|\n)(panic|fatal error): [^\n]*\n/;

// Go's own runtime failures, which name no project: what a report may keep
// of a stop's cause. Any other cause (a panic naut raised itself, or a last
// log line) may name a tag, a file or a device, so a report says only that
// it was withheld (#1600); the page itself still shows all of it.
const RUNTIME_CAUSE = /^(panic: runtime error: |panic: assignment to entry in nil map$|panic: interface conversion: |fatal error: |RuntimeError: )/;

/**
 * A stop's message as the site's error reporter may send it: the exit code,
 * and the cause only when Go's runtime wrote it.
 * @param {string} message  an exitMessage()
 */
export function publicExitMessage(message) {
	const m = /^(naut\.wasm stopped(?: \(exit code -?\d+\))?)(?:: (.*))?$/s.exec(String(message || ''));
	if (!m) return 'naut.wasm stopped';
	if (!m[2]) return m[1];
	if (RUNTIME_CAUSE.test(m[2])) return `${m[1]}: ${m[2]}`;
	return `${m[1]}: ${m[2].startsWith('panic: ') ? 'panic' : 'cause'} withheld (it may name the project)`;
}

/**
 * What a stop of naut.wasm says: its exit code, and the line that names the
 * cause (Go's "panic: …" or "fatal error: …", else the module's own trap).
 * @param {{ code?: number | null, error?: string }} m  the worker's 'exit'
 * @param {string} stderr  the end of what Go wrote to fd 2
 */
export function exitMessage(m, stderr) {
	const lines = (stderr || '').split('\n');
	let cause = lines.find((l) => /^(panic|fatal error): /.test(l));
	if (!cause && m.error) cause = String(m.error).split('\n', 1)[0];
	if (!cause) cause = lines.map((l) => l.trim()).filter(Boolean).pop();
	const code = m.code == null ? '' : ` (exit code ${m.code})`;
	return `naut.wasm stopped${code}${cause ? ': ' + cause.slice(0, 200) : ''}`;
}

export class Playground {
	/**
	 * Start the worker and wait for naut.wasm to be ready.
	 * @param {{ base: string, version?: string }} opts  base: URL of the
	 *   directory holding worker.js, memfs.js, wasm_exec.js and naut.wasm;
	 *   version, when given, tags the worker and wasm URLs for caching.
	 */
	static async start(opts) {
		const base = new URL(opts.base, location.href);
		const worker = new Worker(new URL('worker.js' + (opts.version ? '?v=' + encodeURIComponent(opts.version) : ''), base));
		const pg = new Playground(worker);
		await pg.ready;
		return pg;
	}

	constructor(worker) {
		this.worker = worker;
		this.seq = 0;
		this.pending = new Map();
		this.streams = new Map();
		this.listeners = { lsp: new Set(), fs: new Set(), log: new Set(), exit: new Set(), error: new Set() };
		this.version = '';
		this.timing = null;
		// The end of what Go wrote to stderr: a panic's text, for the error
		// a stop rejects with. Bounded, and never sent anywhere.
		this.stderrTail = '';
		/** Why naut.wasm stopped, once it has: every call rejects with it. */
		this.exited = null;
		this.ready = new Promise((resolve, reject) => {
			this._ready = resolve;
			this._fatal = reject;
		});
		worker.onmessage = (e) => this._onMessage(e.data);
		worker.onerror = (e) => this._fatal(new Error(e.message || 'playground worker failed to start'));
	}

	_onMessage(m) {
		if (m.event) {
			switch (m.event) {
				case 'ready':
					this.version = m.version;
					this.timing = m.timing;
					this._ready(this);
					return;
				case 'fatal':
					this._fatal(new Error(m.error));
					return;
				case 'log':
					// Whole lines, their last newline dropped (memfs.js). Kept
					// until it holds a cause line, then frozen: the goroutine
					// dump after a panic can run far past the bound.
					if (m.fd === 2 && !CAUSE.test(this.stderrTail)) this.stderrTail = (this.stderrTail + m.text + '\n').slice(-STDERR_TAIL);
					break;
				case 'exit': {
					// Before 'ready' this is startup failing (without it the
					// page waited on "Loading…" for good); after, every call
					// waiting on the engine would wait for good too.
					const err = new Error(exitMessage(m, this.stderrTail));
					err.name = 'NautWasmExit';
					this.exited = err;
					this._fatal(err);
					for (const p of this.pending.values()) p.reject(err);
					this.pending.clear();
					for (const s of this.streams.values()) s(null);
					this.streams.clear();
					break;
				}
				case 'stream': {
					const s = this.streams.get(m.sid);
					if (s) s(m.chunk);
					if (m.chunk === null) this.streams.delete(m.sid);
					return;
				}
			}
			for (const fn of this.listeners[m.event] || []) fn(m);
			return;
		}
		const p = this.pending.get(m.id);
		if (!p) return;
		this.pending.delete(m.id);
		if (m.ok) return p.resolve(m.result);
		// A file-system error keeps its code, so a caller can tell a missing
		// file from a failure.
		p.reject(Object.assign(new Error(m.error), m.code && { code: m.code }));
	}

	/** Low-level RPC into the worker. */
	call(op, ...args) {
		return new Promise((resolve, reject) => {
			if (this.exited) return reject(this.exited);
			const id = ++this.seq;
			this.pending.set(id, { resolve, reject });
			this.worker.postMessage({ id, op, args });
		});
	}

	/** Subscribe to 'lsp' | 'fs' | 'log' | 'exit' | 'error' events; returns unsubscribe. */
	on(event, fn) {
		this.listeners[event].add(fn);
		return () => this.listeners[event].delete(fn);
	}

	// ---- the project's files (under ROOT in the worker's file system)

	/** Replace the whole project. files: {relativePath: text}. */
	setProject(files) {
		return this.call('resetProject', ROOT, files);
	}
	writeFile(rel, text) {
		return this.call('writeFile', ROOT + '/' + rel, text);
	}
	removeFile(rel) {
		return this.call('remove', ROOT + '/' + rel);
	}
	/** Every project file, {relativePath: text}. */
	files() {
		return this.call('snapshot', ROOT);
	}

	// ---- the controller

	/** Compile the project as it stands and start scanning (replacing a running one). */
	run() {
		return this.call('load', ROOT);
	}
	stop() {
		return this.call('stop');
	}
	stats() {
		return this.call('stats');
	}

	/** One tag-API request; the body is parsed as JSON when it is JSON. */
	async api(method, url, body) {
		const r = await this.call('handle', method, url, { 'Content-Type': 'application/json' }, body === undefined ? null : JSON.stringify(body));
		let json = r.body;
		try {
			json = JSON.parse(r.body);
		} catch {
			/* not JSON: keep the text */
		}
		return { status: r.status, headers: r.headers, body: json };
	}

	/** A fetch()-compatible function for code written against the tag API over HTTP. */
	get fetch() {
		return async (input, init = {}) => {
			const url = typeof input === 'string' ? input : input.url;
			const u = new URL(url, 'http://playground');
			const headers = {};
			new Headers(init.headers || {}).forEach((v, k) => (headers[k] = v));
			const r = await this.call('handle', (init.method || 'GET').toUpperCase(), u.pathname + u.search, headers, init.body == null ? null : String(init.body));
			return new Response(r.body, { status: r.status, headers: r.headers });
		};
	}

	/**
	 * A streaming endpoint's raw text, chunk by chunk as the server flushes
	 * it; onChunk(null) when it ends. Returns the function that stops it.
	 */
	streamRaw(url, onChunk) {
		const sid = ++this.seq;
		this.streams.set(sid, onChunk);
		this.worker.postMessage({ op: 'stream', args: [sid, url] });
		return () => {
			this.streams.delete(sid);
			this.worker.postMessage({ op: 'streamCancel', args: [sid] });
		};
	}

	/**
	 * Server-sent events from a streaming endpoint (GET /api/stream...),
	 * parsed: onEvent({event, data}) per event, onEvent(null) when it ends.
	 * Returns the function that stops it.
	 */
	stream(url, onEvent) {
		const sid = ++this.seq;
		let buf = '';
		this.streams.set(sid, (chunk) => {
			if (chunk === null) {
				onEvent(null);
				return;
			}
			buf += chunk;
			let i;
			while ((i = buf.indexOf('\n\n')) !== -1) {
				const block = buf.slice(0, i);
				buf = buf.slice(i + 2);
				let event = 'message';
				const data = [];
				for (const line of block.split('\n')) {
					if (line.startsWith(':')) continue;
					const c = line.indexOf(':');
					const field = c === -1 ? line : line.slice(0, c);
					const value = c === -1 ? '' : line.slice(c + 1).replace(/^ /, '');
					if (field === 'event') event = value;
					else if (field === 'data') data.push(value);
				}
				if (data.length) onEvent({ event, data: data.join('\n') });
			}
		});
		this.worker.postMessage({ op: 'stream', args: [sid, url] });
		return () => {
			this.streams.delete(sid);
			this.worker.postMessage({ op: 'streamCancel', args: [sid] });
		};
	}

	// ---- editors, language server, tests

	/** A `naut` verb the VS Code extension runs (compose, ld|fbd|sfc graph|edit, test -json|-list). */
	exec(args, stdin, cwd) {
		return this.call('exec', args, stdin, cwd);
	}

	/** `naut <lang> graph` for a diagram source; at is its project-relative path. */
	graph(lang, src, at) {
		return this.call('graph', lang, src, at ? ROOT + '/' + at : '');
	}
	/** `naut <lang> edit`; returns {out, code} as the CLI would. */
	edit(lang, request) {
		const req = { ...request };
		if (req.file) req.file = ROOT + '/' + req.file;
		return this.call('edit', lang, req);
	}
	/** Start the language server; messages arrive on on('lsp'). */
	lspStart() {
		return this.call('lspStart');
	}
	lspSend(msg) {
		this.worker.postMessage({ op: 'lspSend', args: [msg] });
	}
	/**
	 * `naut test --json`, optionally only tests matching pattern: one record
	 * per line on the CLI, an array here. A project that cannot run its
	 * tests (no suites, a compile error) answers [{error}].
	 */
	async test(pattern) {
		const text = await this.call('test', ROOT, pattern || '');
		return text.split('\n').filter((l) => l.trim()).map((l) => JSON.parse(l));
	}

	terminate() {
		this.worker.terminate();
	}
}

/** The file:// URI the language server knows a project file by. */
export function fileUri(rel) {
	return 'file://' + ROOT + '/' + rel;
}
