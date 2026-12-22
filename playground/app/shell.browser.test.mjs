// The playground's terminal and engine errors, in a real (headless) Chrome
// over the built playground (run after scripts/build.sh):
//
//     node --test playground/app/shell.browser.test.mjs
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { join, extname, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Browser } from '../../tools/vscode-iec/webview-ui/gesture-harness/cdp.mjs';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const types = { '.html': 'text/html', '.js': 'text/javascript', '.mjs': 'text/javascript', '.json': 'application/json', '.wasm': 'application/wasm', '.css': 'text/css', '.svg': 'image/svg+xml' };

let server, base;
before(async () => {
	server = createServer(async (req, res) => {
		const path = decodeURIComponent(new URL(req.url, 'http://x').pathname);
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
after(() => server?.close());

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(b, expression, what, ms = 150000) {
	const end = Date.now() + ms;
	while (Date.now() < end) {
		if (await b.eval(expression).catch(() => false)) return;
		await sleep(250);
	}
	assert.fail(`no ${what} within ${ms / 1000} s`);
}

test('Enter in the terminal raises no error', { timeout: 300000 }, async () => {
	const b = await Browser.launch();
	try {
		const thrown = [];
		b.ws.addEventListener('message', (ev) => {
			const m = JSON.parse(ev.data);
			if (m.method === 'Runtime.exceptionThrown') thrown.push(m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text);
		});
		// The terminal draws to a canvas, so what the shell did is read from what
		// it asks the engine: every message a page's worker is sent is kept.
		await b.send('Page.addScriptToEvaluateOnNewDocument', {
			source: `addEventListener('nautilus-playground-ready', () => (window.__ready = true));
				window.__sent = [];
				const post = Worker.prototype.postMessage;
				Worker.prototype.postMessage = function (m, ...rest) { if (m && m.op === 'handle') window.__sent.push(m.args.join(' ')); return post.call(this, m, ...rest); };`
		});
		await b.navigate(`${base}/app/?example=sealin`);
		await until(b, 'window.__ready === true', 'workbench');
		await until(b, `!!document.querySelector('.terminal-wrapper .xterm-screen')`, 'terminal');
		await sleep(2000);
		const box = JSON.parse(await b.eval(`JSON.stringify(document.querySelector('.terminal-wrapper .xterm-screen').getBoundingClientRect())`));
		for (const type of ['mousePressed', 'mouseReleased']) await b.send('Input.dispatchMouseEvent', { type, x: box.x + 40, y: box.y + 10, button: 'left', clickCount: 1 });
		await sleep(500);
		for (const c of 'set StartPB true') await b.send('Input.dispatchKeyEvent', { type: 'char', text: c });
		const enter = { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 };
		await b.send('Input.dispatchKeyEvent', { type: 'keyDown', ...enter, text: '\r' });
		await b.send('Input.dispatchKeyEvent', { type: 'keyUp', ...enter });
		// The command ran, so the Enter reached VS Code and the shell.
		await until(b, `window.__sent.some((m) => m.startsWith('POST /api/tags') && m.includes('StartPB'))`, 'tag write from the shell', 30000);
		await sleep(8000); // VS Code asks for the cwd about 2 s after Enter
		assert.deepEqual(thrown.filter((t) => /cwd/.test(t)), []);
	} finally {
		await b.close();
	}
});

test('a missing file reaches the page with its code', { timeout: 300000 }, async () => {
	const b = await Browser.launch();
	try {
		await b.navigate(`${base}/engine.json`);
		const code = await b.eval(`import('/client.js').then(async ({ Playground }) => {
			const pg = await Playground.start({ base: '/' });
			const code = await pg.call('fsCall', 'stat', '/project/nope').then(() => 'no error', (e) => String(e.code));
			pg.terminate();
			return code;
		})`);
		assert.equal(code, 'ENOENT');
	} finally {
		await b.close();
	}
});
