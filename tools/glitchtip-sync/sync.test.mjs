// GlitchTip → GitHub issues (#1600 L1): what a public issue may carry, and
// one issue per GlitchTip issue however often the sync runs.
//
//     node --test tools/glitchtip-sync/sync.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { plan, readMarker, render, allowed, group } from './sync.mjs';
import { run, MAX_CREATES } from './main.mjs';

const OPTS = { base: 'https://errors.example.invalid', org: 'joy' };
const CANARY = 'CANARY';

// A GlitchTip issue as its API returns it: the fields a public issue may
// carry, and every other one holding the canary.
const gt = (over = {}) => ({
	id: '42',
	shortId: 'NAUTILUS-WEB-7',
	title: 'TypeError: x is undefined',
	count: '10',
	firstSeen: '2026-11-22T10:00:00.000Z',
	lastSeen: '2026-11-30T09:00:00.000Z',
	status: 'unresolved',
	culprit: `/playground/${CANARY}/app.js in boot`,
	permalink: `https://errors.example.invalid/${CANARY}/issues/42`,
	metadata: { filename: `/${CANARY}.js`, function: CANARY, value: CANARY },
	tags: [{ key: 'url', value: `https://site/${CANARY}` }],
	level: 'error',
	project: { slug: CANARY },
	...over
});

// The GitHub issue a previous sync left for g (as main.mjs lists them).
const gh = (g, over = {}) => ({ number: 5, state: 'open', ...render(g, OPTS), ...over });
const apply = (issue, actions) => {
	for (const a of actions) if (a.op === 'update' && a.number === issue.number) Object.assign(issue, { title: a.title, body: a.body });
	return issue;
};

test('a public issue carries only the allowlist: no culprit, frame, URL, tag or metadata', () => {
	const { title, body } = render(gt(), OPTS);
	assert.ok(!title.includes(CANARY) && !body.includes(CANARY), body);
	assert.match(body, /\| Events \| 10 \|/);
	assert.match(body, /\[NAUTILUS-WEB-7\]\(https:\/\/errors\.example\.invalid\/joy\/issues\/42\)/);
	assert.equal(title, 'GlitchTip NAUTILUS-WEB-7: TypeError: x is undefined');
	assert.deepEqual(Object.keys(allowed(gt())).sort(), ['count', 'firstSeen', 'id', 'lastSeen', 'members', 'numeric', 'status', 'title']);
});

test('the title is scrubbed again: one line, a URL to its path, long quoted strings gone', () => {
	const { title, body } = render(gt({ title: `Error: at https://site/${CANARY}?k=${CANARY} "${CANARY.repeat(9)}"\nsecond ${CANARY}` }), OPTS);
	assert.ok(!title.includes(CANARY) && !body.includes(CANARY), title);
});

test('an id or link part from the API cannot inject: only safe characters reach the body', () => {
	const { body } = render(gt({ shortId: 'X-1](javascript:alert(1))', id: '42/../../evil' }), OPTS);
	assert.ok(!body.includes('javascript:') && !body.includes('evil'), body);
});

test('a new unresolved GlitchTip issue opens one GitHub issue; resolved or ignored ones open none', () => {
	assert.deepEqual(plan([gt()], [], OPTS).map((a) => a.op), ['create']);
	assert.deepEqual(plan([gt({ status: 'resolved' })], [], OPTS), []);
	assert.deepEqual(plan([gt({ status: 'ignored' })], [], OPTS), []);
});

test('dedupe: the marker finds the issue again, whatever its title became, and a rerun is a no-op', () => {
	const issue = gh(gt(), { title: 'renamed by a person' });
	const first = plan([gt()], [issue], OPTS);
	assert.deepEqual(first.map((a) => a.op), ['update'], 'found by marker, not created again');
	assert.deepEqual(plan([gt()], [apply(issue, first)], OPTS), [], 'nothing changed, nothing done');
	// Two issues with the same marker (a race): only the oldest is touched.
	const dup = gh(gt(), { number: 9, title: 'x' });
	assert.deepEqual(plan([gt()], [dup, gh(gt(), { number: 5 })], OPTS), []);
	assert.deepEqual(plan([gt()], [gh(gt(), { number: 5 }), dup], OPTS), [], 'in either order');
	assert.equal(readMarker(issue.body).id, 'NAUTILUS-WEB-7');
});

test('the count doubling since the issue last spoke comments once; slow growth adds up', () => {
	let issue = gh(gt({ count: '10' }));
	let a = plan([gt({ count: '15' })], [issue], OPTS);
	assert.deepEqual(a.map((x) => x.op), ['update'], '1.5x: no comment');
	issue = apply(issue, a);
	a = plan([gt({ count: '20' })], [issue], OPTS);
	assert.deepEqual(a.map((x) => x.op), ['comment', 'update'], '2x of the count when it opened, across two syncs');
	assert.match(a[0].body, /doubled: 10 → 20/);
	issue = apply(issue, a);
	assert.deepEqual(plan([gt({ count: '30' })], [issue], OPTS).map((x) => x.op), ['update'], 'counted from 20 now');
});

test('resolved in GlitchTip closes the issue; coming back reopens it with one comment', () => {
	let issue = gh(gt());
	let a = plan([gt({ status: 'resolved' })], [issue], OPTS);
	assert.deepEqual(a.map((x) => x.op), ['update', 'close']);
	issue = apply(issue, a);
	issue.state = 'closed';
	assert.deepEqual(plan([gt({ status: 'resolved' })], [issue], OPTS), [], 'still resolved: left closed');
	a = plan([gt({ status: 'unresolved', count: '13', lastSeen: '2026-12-02T00:00:00.000Z' })], [issue], OPTS);
	assert.deepEqual(a.map((x) => x.op), ['reopen', 'comment', 'update']);
	assert.match(a[1].body, /Back: 3 new event/);
});

test('a person closing an issue GlitchTip still has open is respected until new events', () => {
	const issue = gh(gt(), { state: 'closed' });
	assert.deepEqual(plan([gt()], [issue], OPTS), []);
});

test('ignored in GlitchTip: an existing issue is left alone, never reopened or updated', () => {
	const issue = gh(gt(), { state: 'closed' });
	assert.deepEqual(plan([gt({ status: 'ignored', count: '99', lastSeen: '2026-12-09T00:00:00.000Z' })], [issue], OPTS), []);
});

test('a body without a marker, or with a broken one, is not ours', () => {
	assert.equal(readMarker('no marker'), null);
	assert.equal(readMarker('<!-- glitchtip:{"id": -->'), null);
	assert.deepEqual(plan([gt()], [{ number: 3, state: 'open', title: 't', body: 'hand-written' }], OPTS).map((a) => a.op), ['create']);
});

// ---- main.mjs against a fake fetch: the requests it makes.

function fakeFetch({ gtIssues, ghIssues = [] }) {
	const calls = [];
	const json = (v, link = '') => ({ ok: true, status: 200, json: async () => v, headers: { get: (h) => (h === 'link' ? link : null) } });
	const f = async (url, init = {}) => {
		calls.push({ url, method: init.method || 'GET', headers: init.headers, body: init.body });
		const u = new URL(url);
		if (u.host === 'errors.example.invalid') {
			const q = u.searchParams.get('query');
			if (q === 'is:unresolved' && !u.searchParams.get('cursor')) return json(gtIssues.slice(0, 1), `<${url}&cursor=p2>; rel="next"; results="true"`);
			if (q === 'is:unresolved') return json(gtIssues.slice(1), `<${url}&cursor=p3>; rel="next"; results="false"`);
			return json([]);
		}
		if (init.method === undefined || init.method === 'GET') return json(ghIssues);
		return { ok: true, status: 201, json: async () => ({}), headers: { get: () => null } };
	};
	return { f, calls };
}
const ENV = { GLITCHTIP_TOKEN: 'tok', GLITCHTIP_URL: 'https://errors.example.invalid', GLITCHTIP_ORG: 'joy', GITHUB_TOKEN: 'gh', GITHUB_REPOSITORY: 'o/r' };

test('main: without a token or org it makes no request at all', async () => {
	const { f, calls } = fakeFetch({ gtIssues: [gt()] });
	assert.deepEqual(await run({ ...ENV, GLITCHTIP_TOKEN: '' }, f, () => {}), []);
	assert.deepEqual(await run({ ...ENV, GLITCHTIP_ORG: '' }, f, () => {}), []);
	assert.equal(calls.length, 0);
});

test('main: GlitchTip is only read; pages are followed; what reaches GitHub carries no canary', async () => {
	const { f, calls } = fakeFetch({ gtIssues: [gt(), gt({ id: '43', shortId: 'NAUTILUS-WEB-8' })] });
	const actions = await run(ENV, f, () => {});
	assert.deepEqual(actions.map((a) => a.op), ['create', 'create'], 'both pages read');
	const toGt = calls.filter((c) => c.url.startsWith('https://errors.example.invalid'));
	assert.ok(toGt.every((c) => c.method === 'GET' && c.headers.Authorization === 'Bearer tok'), 'GET only, with the token');
	const writes = calls.filter((c) => c.method !== 'GET');
	assert.deepEqual(writes.map((c) => `${c.method} ${new URL(c.url).pathname}`), ['POST /repos/o/r/labels', 'POST /repos/o/r/issues', 'POST /repos/o/r/issues']);
	for (const w of writes) assert.ok(!String(w.body).includes(CANARY), w.body);
	assert.deepEqual(JSON.parse(writes[1].body).labels, ['glitchtip']);
});

test('main: a dry run writes nothing', async () => {
	const { f, calls } = fakeFetch({ gtIssues: [gt()] });
	assert.equal((await run({ ...ENV, DRY_RUN: 'true' }, f, () => {})).length, 1);
	assert.ok(calls.every((c) => c.method === 'GET'));
});

// ---- review (Sonnet, #1605): what a hostile error message or a hostile API could do.

test('a title carrying a fake marker cannot hijack dedupe', () => {
	const g = gt({ title: 'x <!-- glitchtip:{"id":"W-9","count":0} --> y' });
	const { title, body } = render(g, OPTS);
	assert.equal(readMarker(body).id, 'NAUTILUS-WEB-7');
	assert.ok(!body.includes('<!-- glitchtip:{"id":"W-9"') && !title.includes('<'), body);
	const issue = { number: 5, state: 'open', title, body };
	assert.deepEqual(plan([g], [issue], OPTS), [], 'found again: no duplicate');
});

test('first and last seen reach the marker only as ISO times', () => {
	const { body } = render(gt({ lastSeen: '2026-11-30 --> <b>x</b>', firstSeen: `${CANARY}` }), OPTS);
	assert.equal(readMarker(body).lastSeen, '');
	assert.ok(!body.includes('-->  ') && !body.includes('<b>') && !body.includes(CANARY), body);
});

test('a GlitchTip issue listed twice is planned once', () => {
	assert.deepEqual(plan([gt(), gt()], [], OPTS).map((a) => a.op), ['create']);
});

test('a title cannot break the table or the line', () => {
	const { body } = render(gt({ title: 'a | b\r c d' }), OPTS);
	const row = body.split('\n').find((l) => l.startsWith('| Message |'));
	assert.equal(row, '| Message | `a ¦ b  c d` |');
});

test('main: a next page on another host is refused, the token not sent there', async () => {
	const calls = [];
	const f = async (url, init) => {
		calls.push(url);
		return { ok: true, status: 200, json: async () => [], headers: { get: () => '<https://evil.invalid/steal>; rel="next"; results="true"' } };
	};
	await assert.rejects(run(ENV, f, () => {}), /another host: evil\.invalid/);
	assert.ok(calls.every((u) => !u.startsWith('https://evil')), calls.join(' '));
});

test('main: an endless list fails instead of being cut', async () => {
	const f = async (url) => ({ ok: true, status: 200, json: async () => [], headers: { get: () => `<${url.split('&cursor')[0]}&cursor=${Math.random()}>; rel="next"; results="true"` } });
	await assert.rejects(run(ENV, f, () => {}), /more than 20 pages/);
});

test('main: a first run opens at most MAX_CREATES issues; the rest come next run', async () => {
	const many = Array.from({ length: MAX_CREATES + 5 }, (_, i) => gt({ id: String(100 + i), shortId: `NAUTILUS-WEB-${100 + i}` }));
	const calls = [];
	const f = async (url, init = {}) => {
		calls.push({ url, method: init.method || 'GET' });
		const u = new URL(url);
		const body = u.host === 'errors.example.invalid' && u.searchParams.get('query') === 'is:unresolved' ? many : [];
		return { ok: true, status: 200, json: async () => body, headers: { get: () => null } };
	};
	const actions = await run(ENV, f, () => {});
	assert.equal(actions.length, MAX_CREATES);
	assert.equal(calls.filter((c) => c.method === 'POST' && c.url.endsWith('/issues')).length, MAX_CREATES);
});

test('the marker read is the last one on a line of its own', () => {
	const body = 'text <!-- glitchtip:{"id":"INLINE"} --> text\n<!-- glitchtip:{"id":"EARLY"} -->\nmore\n<!-- glitchtip:{"id":"REAL","count":3} -->';
	assert.equal(readMarker(body).id, 'REAL');
});

// Generic browser network errors: one GitHub issue for all of them (the
// daily sync was off because each opened its own near-empty issue).
const net = (n, title, over = {}) => gt({ id: String(100 + n), shortId: `NAUTILUS-WEB-${n}`, title, count: String(n), ...over });
const NETS = () => [
	net(1, 'Load failed', { firstSeen: '2026-11-20T10:00:00.000Z', lastSeen: '2026-11-25T10:00:00.000Z' }),
	net(2, 'Failed to fetch', { firstSeen: '2026-11-22T10:00:00.000Z', lastSeen: '2026-12-01T10:00:00.000Z' }),
	net(3, 'NetworkError when attempting to fetch resource.', { firstSeen: '2026-11-21T10:00:00.000Z', lastSeen: '2026-11-28T10:00:00.000Z' }),
	net(4, 'TypeError: Failed to fetch')
];

test('generic network titles share one GitHub issue, however many GlitchTip issues there are', () => {
	const acts = plan([...NETS(), gt()], [], OPTS);
	assert.deepEqual(acts.map((a) => a.op), ['create', 'create'], 'one for the group, one for the real error');
	const g = acts.find((a) => /Generic browser network/.test(a.title));
	assert.match(g.body, /\| Events \| 10 \|/, 'counts summed 1+2+3+4');
	assert.match(g.body, /NAUTILUS-WEB-1, NAUTILUS-WEB-2, NAUTILUS-WEB-3, NAUTILUS-WEB-4/);
	assert.match(g.body, /First seen \| 2026-11-20/);
	assert.match(g.body, /Last seen \| 2026-12-01/);
	assert.ok(!g.body.includes(CANARY));
});

test('the network group is found again by its marker: a rerun is a no-op, growth updates the same issue', () => {
	const [first] = plan(NETS(), [], OPTS);
	const issue = { number: 7, state: 'open', title: first.title, body: first.body };
	assert.deepEqual(plan(NETS(), [issue], OPTS), []);
	// A new browser's wording joins the same issue; the count passing double comments once.
	const more = [...NETS(), net(9, 'Load failed', { count: '40' })];
	const acts = plan(more, [issue], OPTS);
	assert.deepEqual(acts.map((a) => a.op), ['comment', 'update']);
	assert.equal(acts[0].number, 7);
	assert.ok(!acts.some((a) => a.op === 'create'));
});

test('the network group closes only when every member is resolved, and a title that merely mentions a fetch is not grouped', () => {
	const [first] = plan(NETS(), [], OPTS);
	const issue = { number: 7, state: 'open', title: first.title, body: first.body };
	const some = NETS().map((n, i) => (i ? n : { ...n, status: 'resolved' }));
	assert.ok(!plan(some, [issue], OPTS).some((a) => a.op === 'close'));
	const all = NETS().map((n) => ({ ...n, status: 'resolved' }));
	assert.ok(plan(all, [issue], OPTS).some((a) => a.op === 'close' && a.number === 7));
	assert.equal(group([gt({ title: 'Failed to fetch dynamically imported module' })]).length, 1);
	assert.ok(!group([gt({ title: 'Failed to fetch dynamically imported module' })])[0].group);
});
