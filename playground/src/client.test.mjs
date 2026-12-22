// The page's handle on the engine when naut.wasm stops (#1600 P0): before
// 'ready' the start must fail with the panic's line (it used to wait on
// "Loading…" for good), after it every waiting and later call must fail.
// A fake worker stands in for worker.js; no browser needed:
//
//     node --test playground/src/client.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Playground, exitMessage, publicExitMessage } from './client.js';

function fake() {
	const posted = [];
	const w = { postMessage: (m) => posted.push(m), terminate() {} };
	const pg = new Playground(w);
	const send = (data) => w.onmessage({ data });
	return { pg, send, posted };
}

// Settles within ms, or fails the test as the hang it would be.
function within(p, ms = 1000) {
	let t;
	return Promise.race([p, new Promise((_, no) => (t = setTimeout(() => no(new Error(`still waiting after ${ms} ms`)), ms)))]).finally(() => clearTimeout(t));
}

test('a panic before ready fails the start with the panic line', async () => {
	const { pg, send } = fake();
	// As memfs.js sends them: whole lines, the last newline dropped.
	send({ event: 'log', fd: 2, text: 'panic: assignment to entry in nil map' });
	send({ event: 'log', fd: 2, text: 'goroutine 1 [running]:' });
	send({ event: 'log', fd: 2, text: 'main.main()\n\t/x/main.go:12 +0x2' });
	send({ event: 'exit', code: 2 });
	await assert.rejects(within(pg.ready), (e) => {
		assert.equal(e.name, 'NautWasmExit');
		assert.equal(e.message, 'naut.wasm stopped (exit code 2): panic: assignment to entry in nil map');
		return true;
	});
});

test('the panic line survives a goroutine dump longer than the tail', async () => {
	const { pg, send } = fake();
	send({ event: 'log', fd: 2, text: 'panic: runtime error: index out of range [3] with length 3' });
	for (let i = 0; i < 200; i++) send({ event: 'log', fd: 2, text: `goroutine ${i} [chan receive]:\n\truntime.gopark(...)` });
	send({ event: 'exit', code: 2 });
	await assert.rejects(within(pg.ready), /: panic: runtime error: index out of range \[3\] with length 3$/);
});

test('a trap with nothing on stderr names the trap', async () => {
	const { pg, send } = fake();
	send({ event: 'exit', code: null, error: 'RuntimeError: unreachable\n    at wasm://wasm/x' });
	await assert.rejects(within(pg.ready), { message: 'naut.wasm stopped: RuntimeError: unreachable' });
});

test('a stop after ready fails waiting and later calls; listeners still hear it', async () => {
	const { pg, send, posted } = fake();
	send({ event: 'ready', version: 'v-test', timing: {} });
	await within(pg.ready);
	const logs = [];
	const exits = [];
	pg.on('log', (m) => logs.push(m.text));
	pg.on('exit', (m) => exits.push(m.code));
	const waiting = pg.stats();
	const ended = [];
	pg.streamRaw('/api/stream', (c) => ended.push(c));
	assert.equal(posted.length, 2);
	send({ event: 'log', fd: 2, text: 'fatal error: all goroutines are asleep - deadlock!' });
	send({ event: 'exit', code: 2 });
	const want = /^naut\.wasm stopped \(exit code 2\): fatal error: all goroutines are asleep - deadlock!$/;
	await assert.rejects(within(waiting), { message: want });
	await assert.rejects(within(pg.run()), { message: want });
	assert.equal(posted.length, 2, 'a call after the stop is not posted to a dead engine');
	assert.deepEqual(ended, [null], 'an open stream ends');
	assert.deepEqual(logs, ['fatal error: all goroutines are asleep - deadlock!']);
	assert.deepEqual(exits, [2]);
	assert.match(pg.exited.message, want);
});

test('stdout is not quoted as the cause', () => {
	const { pg, send } = fake();
	send({ event: 'log', fd: 1, text: 'panic: this is a program printing' });
	assert.equal(pg.stderrTail, '');
});

test('exitMessage: the last stderr line when no panic line, and a bounded cause', () => {
	assert.equal(exitMessage({ code: 1 }, 'starting\nno project\n'), 'naut.wasm stopped (exit code 1): no project');
	assert.equal(exitMessage({ code: 0 }, ''), 'naut.wasm stopped (exit code 0)');
	assert.equal(exitMessage({}, 'panic: ' + 'x'.repeat(500) + '\n').length, 'naut.wasm stopped: '.length + 200);
});

test("the screen builder's failure reaches 'error' listeners (#1600 P1)", async () => {
	const { pg, send } = fake();
	send({ event: 'ready', version: 'v-test', timing: {} });
	await within(pg.ready);
	const heard = [];
	pg.on('error', (m) => heard.push([m.kind, m.error]));
	send({ event: 'error', kind: 'hmi-worker', error: "the screen builder couldn't be started" });
	assert.deepEqual(heard, [['hmi-worker', "the screen builder couldn't be started"]]);
	assert.equal(pg.exited, null, 'the engine itself is still up');
});

test('a report keeps a stop\'s cause only when Go\'s runtime wrote it (#1600)', () => {
	const keep = [
		'naut.wasm stopped (exit code 2): panic: runtime error: index out of range [3] with length 3',
		'naut.wasm stopped (exit code 2): panic: runtime error: invalid memory address or nil pointer dereference',
		'naut.wasm stopped (exit code 2): panic: assignment to entry in nil map',
		'naut.wasm stopped (exit code 2): fatal error: all goroutines are asleep - deadlock!',
		'naut.wasm stopped: RuntimeError: unreachable',
		'naut.wasm stopped (exit code 0)'
	];
	for (const m of keep) assert.equal(publicExitMessage(m), m);
	assert.equal(publicExitMessage('naut.wasm stopped (exit code 2): panic: tag CANARY_PUMP has no driver'), 'naut.wasm stopped (exit code 2): panic withheld (it may name the project)');
	assert.equal(publicExitMessage('naut.wasm stopped (exit code 1): loading /project/CANARY.st'), 'naut.wasm stopped (exit code 1): cause withheld (it may name the project)');
	assert.equal(publicExitMessage('naut.wasm stopped (exit code 2): panic: assignment to entry in nil map CANARY'), 'naut.wasm stopped (exit code 2): panic withheld (it may name the project)');
	assert.equal(publicExitMessage('something else CANARY'), 'naut.wasm stopped');
});

test('a failed call keeps the file-system code the worker sent, and only then', async () => {
	const { pg, send, posted } = fake();
	const missing = pg.call('fsCall', 'stat', '/project/lib');
	send({ id: posted.at(-1).id, ok: false, error: 'ENOENT: /project/lib', code: 'ENOENT' });
	await assert.rejects(within(missing), { message: 'ENOENT: /project/lib', code: 'ENOENT' });
	const other = pg.call('load', '/project');
	send({ id: posted.at(-1).id, ok: false, error: 'boom' });
	await assert.rejects(within(other), (e) => !('code' in e));
});
