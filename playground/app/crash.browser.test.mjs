// naut.wasm stopping while the playground starts (#1600 P0), in a real
// headless Chrome over the built playground (run after scripts/build.sh):
//
//     node --test playground/app/crash.browser.test.mjs
//
// The server hands out a tiny Go program that panics in place of naut.wasm.
// The page also queues each stop for the site's error reporter (P1).
// Before the fix the page sat on "Loading…" for good: the worker's 'exit'
// reached nobody and `ready` never settled. Now the splash says the start
// failed, with Go's panic line.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, extname, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Browser } from '../../tools/vscode-iec/webview-ui/gesture-harness/cdp.mjs';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const types = { '.html': 'text/html', '.js': 'text/javascript', '.mjs': 'text/javascript', '.json': 'application/json', '.wasm': 'application/wasm', '.css': 'text/css' };

// Two engines that panic: one while starting, with a message of its own
// (what naut's own panics may carry: a report withholds it), and one after
// it said it was ready (it sets the version the worker reads), a few
// seconds on, with a Go runtime error (a report keeps that).
const PROGRAMS = {
	starting: 'package main\n\nfunc main() { panic("engine broke while starting") }\n',
	started: `package main

import (
	"syscall/js"
	"time"
)

func main() {
	js.Global().Set("nautilus", js.ValueOf(map[string]any{"version": "crash-test"}))
	js.Global().Call("onNautilusReady")
	time.Sleep(4 * time.Second)
	xs := make([]int, 3)
	i := 3
	xs[i] = 1
}
`
};
let server, base, tmp;
const engines = {};
let serving = 'starting';
before(async () => {
	// A module's go.mod of its own keeps the panicking programs out of the repo's packages.
	tmp = mkdtempSync(join(tmpdir(), 'naut-crash-'));
	for (const [name, src] of Object.entries(PROGRAMS)) {
		const dir = join(tmp, name);
		mkdirSync(dir);
		writeFileSync(join(dir, 'go.mod'), 'module crash\n\ngo 1.21\n');
		writeFileSync(join(dir, 'main.go'), src);
		execFileSync('go', ['build', '-o', join(dir, 'crash.wasm'), '.'], { cwd: dir, env: { ...process.env, GOOS: 'js', GOARCH: 'wasm', GOFLAGS: '' } });
		engines[name] = await readFile(join(dir, 'crash.wasm'));
	}
	server = createServer(async (req, res) => {
		const path = decodeURIComponent(new URL(req.url, 'http://x').pathname);
		if (path.endsWith('/naut.wasm')) return res.writeHead(200, { 'content-type': 'application/wasm' }).end(engines[serving]);
		const file = normalize(join(dist, path.endsWith('/') ? path + 'index.html' : path));
		if (!file.startsWith(dist)) return res.writeHead(403).end();
		try {
			const body = await readFile(file);
			res.writeHead(200, { 'content-type': types[extname(file)] ?? 'application/octet-stream' });
			res.end(body);
		} catch {
			res.writeHead(404).end();
		}
	});
	await new Promise((r) => server.listen(0, '127.0.0.1', r));
	base = `http://127.0.0.1:${server.address().port}`;
});
after(() => {
	server?.close();
	if (tmp) rmSync(tmp, { recursive: true, force: true });
});

test('a panic while naut.wasm starts fails the start with the panic line', { timeout: 180000 }, async () => {
	const b = await Browser.launch();
	try {
		await b.navigate(`${base}/app/?example=lift-station`);
		const splash = `(() => { const s = document.getElementById('splash'); return s ? JSON.stringify({ failed: s.classList.contains('failed'), text: s.querySelector('p').textContent }) : null })()`;
		const deadline = Date.now() + 60000;
		let last = null;
		while (Date.now() < deadline) {
			last = JSON.parse((await b.eval(splash)) || 'null');
			if (last?.failed) break;
			await new Promise((r) => setTimeout(r, 250));
		}
		assert.ok(last?.failed, `the splash never said the start failed: ${JSON.stringify(last)}\nconsole:\n  ${b.consoleLines.slice(-30).join('\n  ')}`);
		assert.equal(last.text, 'The playground could not start: naut.wasm stopped (exit code 2): panic: engine broke while starting');
		// What the site's error reporter would send (#1600): on this host it
		// is not loaded, so the page's list is left as it was pushed.
		// The page shows the panic's own text; a report only says it was one.
		assert.deepEqual(JSON.parse(await b.eval('JSON.stringify(window.nautilusErrors)')), [{ kind: 'wasm-exit', message: 'naut.wasm stopped (exit code 2): panic withheld (it may name the project)' }]);
	} finally {
		await b.close();
	}
});

test('a panic after naut.wasm started is queued for the error reporter', { timeout: 180000 }, async () => {
	serving = 'started';
	const b = await Browser.launch();
	try {
		await b.navigate(`${base}/app/?example=lift-station`);
		const want = { kind: 'wasm-exit', message: 'naut.wasm stopped (exit code 2): panic: runtime error: index out of range [3] with length 3' };
		const deadline = Date.now() + 60000;
		let got = null;
		while (Date.now() < deadline) {
			got = JSON.parse((await b.eval('JSON.stringify(window.nautilusErrors ?? null)')) || 'null');
			if (got?.some((r) => r.kind === 'wasm-exit')) break;
			await new Promise((r) => setTimeout(r, 250));
		}
		assert.deepEqual(got?.find((r) => r.kind === 'wasm-exit'), want, `queued: ${JSON.stringify(got)}\nconsole:\n  ${b.consoleLines.slice(-30).join('\n  ')}`);
		// Once: the calls the stop failed (the start's own among them) do not queue it again.
		await new Promise((r) => setTimeout(r, 3000));
		got = JSON.parse(await b.eval('JSON.stringify(window.nautilusErrors)'));
		assert.equal(got.filter((r) => r.kind === 'wasm-exit').length, 1, `queued once: ${JSON.stringify(got)}`);
	} finally {
		serving = 'starting';
		await b.close();
	}
});

test("a link that names no project fails the start and reports nothing: its text is the visitor's", { timeout: 180000 }, async () => {
	serving = 'started';
	const b = await Browser.launch();
	try {
		await b.navigate(`${base}/app/?example=CANARY-site-pump-station`);
		const splash = `(() => { const s = document.getElementById('splash'); return s ? JSON.stringify({ failed: s.classList.contains('failed'), text: s.querySelector('p').textContent }) : null })()`;
		const deadline = Date.now() + 60000;
		let last = null;
		while (Date.now() < deadline) {
			last = JSON.parse((await b.eval(splash)) || 'null');
			if (last?.failed) break;
			await new Promise((r) => setTimeout(r, 250));
		}
		assert.equal(last?.text, 'The playground could not start: no example named "CANARY-site-pump-station"');
		// Past the engine's own stop too (4 s after it started): the start had
		// already failed, so nothing listens, and nothing is queued.
		await new Promise((r) => setTimeout(r, 6000));
		assert.equal(await b.eval('JSON.stringify(window.nautilusErrors ?? null)'), 'null');
	} finally {
		serving = 'starting';
		await b.close();
	}
});
