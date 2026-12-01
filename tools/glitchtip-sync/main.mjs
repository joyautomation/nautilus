// GlitchTip → GitHub issues (#1600 L1), the part that talks to both:
// reads GlitchTip's issues (GET only, a read-only token), lists the GitHub
// issues labelled `glitchtip`, and applies what sync.mjs plans.
//
// Environment (.github/workflows/glitchtip-sync.yml sets it):
//   GLITCHTIP_TOKEN    project:read + event:read; unset = do nothing, exit 0
//   GLITCHTIP_URL      e.g. https://errors.joyautomation.com
//   GLITCHTIP_ORG      the organization slug; unset = do nothing, exit 0
//   GLITCHTIP_PROJECT  the project slug (nautilus-web)
//   GITHUB_TOKEN, GITHUB_REPOSITORY
//   DRY_RUN=true       print the plan, change nothing
//
//     node tools/glitchtip-sync/main.mjs
import { plan, LABEL } from './sync.mjs';

const MAX_PAGES = 20;
// At most this many new issues a run; the rest come on the next run (the
// sync is idempotent), so a first run stays under GitHub's rate limits.
export const MAX_CREATES = 20;

/** The URL of a Link header's rel="next" page, when it has results. */
function nextPage(link) {
	for (const part of String(link || '').split(',')) {
		const m = /<([^>]+)>;\s*rel="next"(?:;\s*results="(true|false)")?/.exec(part);
		if (m && m[2] !== 'false') return m[1];
	}
	return null;
}

async function pages(fetchImpl, url, headers) {
	const out = [];
	const origin = new URL(url).origin;
	for (let i = 0; url; i++) {
		// A cut list would look like issues gone (or, on GitHub's side, missing
		// ones created again): fail instead.
		if (i === MAX_PAGES) throw new Error(`more than ${MAX_PAGES} pages at ${new URL(url).pathname}`);
		// The token goes only where it was meant to.
		if (new URL(url).origin !== origin) throw new Error(`a next page on another host: ${new URL(url).host}`);
		const r = await fetchImpl(url, { method: 'GET', headers });
		if (!r.ok) throw new Error(`GET ${new URL(url).pathname}: ${r.status}`);
		out.push(...(await r.json()));
		url = nextPage(r.headers.get('link'));
	}
	return out;
}

/** One sync. Returns the actions planned (applied unless DRY_RUN). */
export async function run(env, fetchImpl = fetch, log = console.log) {
	const { GLITCHTIP_TOKEN: token, GLITCHTIP_URL: base, GLITCHTIP_ORG: org, GLITCHTIP_PROJECT: project = 'nautilus-web' } = env;
	if (!token || !org || !base) {
		log('glitchtip-sync: GLITCHTIP_TOKEN, GLITCHTIP_ORG or GLITCHTIP_URL is not set; nothing to do.');
		return [];
	}
	const repo = env.GITHUB_REPOSITORY;
	const dry = env.DRY_RUN === 'true' || env.DRY_RUN === '1';
	const gtHeaders = { Authorization: `Bearer ${token}`, Accept: 'application/json' };
	const gtList = (q) => `${base.replace(/\/+$/, '')}/api/0/projects/${encodeURIComponent(org)}/${encodeURIComponent(project)}/issues/?query=${encodeURIComponent(q)}&limit=100`;
	// Ignored ones are never listed: an issue GlitchTip ignores is left alone.
	const gt = [...(await pages(fetchImpl, gtList('is:unresolved'), gtHeaders)), ...(await pages(fetchImpl, gtList('is:resolved'), gtHeaders))];

	const ghBase = `https://api.github.com/repos/${repo}`;
	const ghHeaders = { Authorization: `Bearer ${env.GITHUB_TOKEN}`, Accept: 'application/vnd.github+json', 'X-GitHub-Api-Version': '2022-11-28' };
	const ghIssues = (await pages(fetchImpl, `${ghBase}/issues?labels=${LABEL}&state=all&per_page=100`, ghHeaders))
		.filter((i) => !i.pull_request)
		.map((i) => ({ number: i.number, state: i.state, title: i.title, body: i.body || '' }));

	let creates = 0;
	const actions = plan(gt, ghIssues, { base, org }).filter((a) => a.op !== 'create' || ++creates <= MAX_CREATES);
	log(`glitchtip-sync: ${gt.length} GlitchTip issue(s), ${ghIssues.length} GitHub issue(s), ${actions.length} action(s)${dry ? ' (dry run)' : ''}`);
	for (const a of actions) log(`  ${a.op}${a.number ? ' #' + a.number : ''}${a.title ? ': ' + a.title : ''}`);
	if (dry || !actions.length) return actions;

	const send = async (method, path, body) => {
		const r = await fetchImpl(ghBase + path, { method, headers: { ...ghHeaders, 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
		if (!r.ok && !(method === 'POST' && path === '/labels' && r.status === 422)) throw new Error(`${method} ${path}: ${r.status}`);
	};
	await send('POST', '/labels', { name: LABEL, color: 'b60205', description: 'An error reported to our GlitchTip (#1600)' });
	for (const a of actions) {
		if (a.op === 'create') await send('POST', '/issues', { title: a.title, body: a.body, labels: [LABEL] });
		else if (a.op === 'update') await send('PATCH', `/issues/${a.number}`, { title: a.title, body: a.body });
		else if (a.op === 'comment') await send('POST', `/issues/${a.number}/comments`, { body: a.body });
		else if (a.op === 'close') await send('PATCH', `/issues/${a.number}`, { state: 'closed', state_reason: 'completed' });
		else if (a.op === 'reopen') await send('PATCH', `/issues/${a.number}`, { state: 'open' });
	}
	return actions;
}

if (import.meta.url === `file://${process.argv[1]}`) {
	run(process.env).catch((e) => {
		console.error('glitchtip-sync:', e.message);
		process.exit(1);
	});
}
