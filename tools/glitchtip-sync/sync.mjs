// GlitchTip → GitHub issues (#1600 L1): the errors the docs site and the
// playground report to our own GlitchTip reach the issue list naut-lead
// reads, one GitHub issue per GlitchTip issue, labelled
// `glitchtip`. This file is the pure part: what to do, given both lists.
// main.mjs fetches them and applies the result.
//
// The public issue is built from an ALLOWLIST: the title (scrubbed again
// with the reporter's own cleanText), the short id, the event count, first
// and last seen, the status, and a link built from our own base URL and the
// numeric id. Never the culprit, stack frames, URLs, tags, metadata or an
// event body: GlitchTip is login-only, and the detail stays there.
//
// Each issue is found again by a hidden marker carrying what the last sync
// recorded: <!-- glitchtip:{"id":"…","count":N,"lastSeen":"…","noted":M} -->,
// noted being the count when the issue last said something (opened, came
// back, doubled), so slow growth still adds up to a "doubled" comment.
import { cleanText } from '../../website/src/errors/scrub.mjs';

export const LABEL = 'glitchtip';
// A line of its own, and the LAST such line: the title sits above it, and
// allowed() leaves no < or > in a title anyway.
const MARKER = /^<!-- glitchtip:(\{[^\n<>]*\}) -->$/gm;

/** What the last sync recorded in a GitHub issue's body, or null. */
export function readMarker(body) {
	const all = [...String(body || '').matchAll(MARKER)];
	const m = all[all.length - 1];
	if (!m) return null;
	try {
		const v = JSON.parse(m[1]);
		return typeof v.id === 'string' ? { id: v.id, count: Number(v.count) || 0, lastSeen: String(v.lastSeen || ''), noted: Number(v.noted) || 0 } : null;
	} catch {
		return null;
	}
}

// An ISO time as GlitchTip writes it, or '': nothing else reaches the marker.
const iso = (t) => (typeof t === 'string' && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/.test(t) ? t : '');
const day = (t) => (typeof t === 'string' && /^\d{4}-\d{2}-\d{2}/.test(t) ? t.slice(0, 10) : 'unknown');
const shortId = (s) => String(s).replace(/[^A-Za-z0-9-]/g, '').slice(0, 40);

// The browser's own words for "the network failed" carry no information: one
// per page, per browser, per flaky connection. Each used to open its own
// near-empty issue; they all share one (GROUP_ID) that keeps the totals.
const GENERIC = /^(?:(?:Type)?Error:\s*)?(?:load failed|failed to fetch|networkerror when attempting to fetch resource\.?)$/i;
export const GROUP_ID = 'GENERIC-NETWORK';
const isGeneric = (g) => GENERIC.test(String(g.title ?? '').trim());

/** The GlitchTip issues with every generic network one folded into a single
 * entry (count summed, earliest first seen, latest last seen, unresolved while
 * any member is), in the place of the first member. */
export function group(gt) {
	const members = gt.filter(isGeneric);
	if (!members.length) return gt;
	const times = (k) => members.map((m) => iso(m[k])).filter(Boolean).sort();
	const folded = {
		id: '',
		shortId: GROUP_ID,
		group: [...new Set(members.map((m) => shortId(m.shortId)).filter(Boolean))].sort(),
		title: 'Generic browser network errors (Load failed, Failed to fetch, NetworkError)',
		count: members.reduce((n, m) => n + (Number(m.count) || 0), 0),
		firstSeen: times('firstSeen')[0] || '',
		lastSeen: times('lastSeen').at(-1) || '',
		status: members.some((m) => m.status === 'unresolved') ? 'unresolved' : 'resolved'
	};
	let placed = false;
	return gt.flatMap((g) => (!isGeneric(g) ? [g] : placed ? [] : ((placed = true), [folded])));
}

/** The fields a public issue may carry, and nothing else. */
export function allowed(g) {
	return {
		id: shortId(g.shortId),
		numeric: String(g.id).replace(/\D/g, ''),
		members: Array.isArray(g.group) ? g.group.map(shortId) : null,
		// cleanText keeps a URL's path (GlitchTip is private); a public issue
		// keeps no URL. No < or > (an HTML comment, a fake marker), no | (a
		// table cell), no line or paragraph separators.
		title: (cleanText(String(g.title ?? '')) || '(no message)')
			.replace(/\b[a-z][a-z0-9+.-]*:\/\/\S+/gi, '[url]')
			.replace(/</g, '‹')
			.replace(/>/g, '›')
			.replace(/\|/g, '¦')
			.replace(/[\r\n\u2028\u2029]/g, ' '),
		count: Number(g.count) || 0,
		firstSeen: iso(g.firstSeen),
		lastSeen: iso(g.lastSeen),
		status: ['unresolved', 'resolved', 'ignored'].includes(g.status) ? g.status : 'unresolved'
	};
}

/** The GitHub issue's title and body for a GlitchTip issue; noted is the
 * count when the issue last said something (default: now). */
export function render(g, { base, org }, noted) {
	const a = allowed(g);
	const link = `${base.replace(/\/+$/, '')}/${encodeURIComponent(org)}/issues/${a.numeric}`;
	const title = a.members ? `GlitchTip: ${a.title}` : `GlitchTip ${a.id}: ${a.title}`.slice(0, 250);
	const marker = `<!-- glitchtip:${JSON.stringify({ id: a.id, count: a.count, lastSeen: a.lastSeen, noted: noted ?? a.count })} -->`;
	const body = [
		`An error the docs site or the playground reported to our GlitchTip (#1600). The stack, browser and page path are in GlitchTip (login only); this issue carries none of them.`,
		'',
		`| | |`,
		`|---|---|`,
		a.members ? `| GlitchTip | ${a.members.length ? a.members.join(', ') : 'none listed'} (all generic network errors, grouped here) |` : `| GlitchTip | [${a.id}](${link}) |`,
		`| Message | \`${a.title.replace(/`/g, "'")}\` |`,
		`| Events | ${a.count} |`,
		`| First seen | ${day(a.firstSeen)} |`,
		`| Last seen | ${day(a.lastSeen)} |`,
		`| Status in GlitchTip | ${a.status} |`,
		'',
		'Kept up to date daily by `.github/workflows/glitchtip-sync.yml`. Triage it in GlitchTip: resolve it there and this issue closes; mark it ignored there and it is left alone.',
		'',
		marker
	].join('\n');
	return { title, body };
}

/**
 * What to do. gt: GlitchTip issues ({id, shortId, title, count, firstSeen,
 * lastSeen, status, ...}); gh: GitHub issues labelled `glitchtip`
 * ({number, state: 'open'|'closed', body}). Returns actions:
 *   {op: 'create', title, body}
 *   {op: 'update', number, title, body}
 *   {op: 'comment', number, body}
 *   {op: 'close', number}  {op: 'reopen', number}
 */
export function plan(gt, gh, opts) {
	gt = group(gt);
	const byId = new Map();
	for (const i of gh) {
		const m = readMarker(i.body);
		// The oldest issue with a marker wins; a duplicate is left alone.
		if (m && (!byId.has(m.id) || byId.get(m.id).issue.number > i.number)) byId.set(m.id, { issue: i, marker: m });
	}
	const out = [];
	const seen = new Set();
	for (const g of gt) {
		const a = allowed(g);
		// Listed twice (a page shift while paging): planned once.
		if (!a.id || seen.has(a.id)) continue;
		seen.add(a.id);
		const have = byId.get(a.id);
		// Ignored in GlitchTip: not ours to track, and never re-opened.
		if (a.status === 'ignored') continue;
		if (!have) {
			if (a.status === 'unresolved') out.push({ op: 'create', ...render(g, opts) });
			continue;
		}
		const { issue, marker } = have;
		const newer = a.lastSeen > marker.lastSeen;
		let noted = marker.noted || marker.count;
		if (issue.state === 'closed' && a.status === 'unresolved' && newer) {
			out.push({ op: 'reopen', number: issue.number });
			out.push({ op: 'comment', number: issue.number, body: `Back: ${a.count - marker.count} new event(s), last seen ${day(a.lastSeen)}.` });
			noted = a.count;
		} else if (issue.state === 'open' && noted > 0 && a.count >= 2 * noted) {
			out.push({ op: 'comment', number: issue.number, body: `Event count doubled: ${noted} → ${a.count} (last seen ${day(a.lastSeen)}).` });
			noted = a.count;
		}
		const { title, body } = render(g, opts, noted);
		if (issue.body !== body || issue.title !== title) out.push({ op: 'update', number: issue.number, title, body });
		if (issue.state === 'open' && a.status === 'resolved') out.push({ op: 'close', number: issue.number });
	}
	return out;
}
