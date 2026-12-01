// naut.wasm stopping while the playground starts (#1600 P0), in a real
// headless Chrome over the built playground (run after scripts/build.sh):
//
//     node --test playground/app/crash.browser.test.mjs
//
// The server hands out a tiny Go program that panics in place of naut.wasm.
// Before the fix the page sat on "Loading…" for good: the worker's 'exit'
// reached nobody and `ready` never settled. Now the splash says the start
// failed, with Go's panic line.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, extname, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Browser } from '../../tools/vscode-iec/webview-ui/gesture-harness/cdp.mjs';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const types = { '.html': 'text/html', '.js': 'text/javascript', '.mjs': 'text/javascript', '.json': 'application/json', '.wasm': 'application/wasm', '.css': 'text/css' };

let server, base, tmp, panicky;
before(async () => {
	// A module's go.mod of its own keeps the panicking program out of the repo's packages.
	tmp = mkdtempSync(join(tmpdir(), 'naut-crash-'));
	writeFileSync(join(tmp, 'go.mod'), 'module crash\n\ngo 1.21\n');
	writeFileSync(join(tmp, 'main.go'), 'package main\n\nfunc main() { panic("engine broke while starting") }\n');
	execFileSync('go', ['build', '-o', join(tmp, 'crash.wasm'), '.'], { cwd: tmp, env: { ...process.env, GOOS: 'js', GOARCH: 'wasm', GOFLAGS: '' } });
	panicky = await readFile(join(tmp, 'crash.wasm'));
	server = createServer(async (req, res) => {
		const path = decodeURIComponent(new URL(req.url, 'http://x').pathname);
		if (path.endsWith('/naut.wasm')) return res.writeHead(200, { 'content-type': 'application/wasm' }).end(panicky);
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
	} finally {
		await b.close();
	}
});
