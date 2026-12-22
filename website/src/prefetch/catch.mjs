// Astro's prefetch (Starlight turns it on for every link) uses fetch() where
// <link rel="prefetch"> is not supported, which is WebKit, and drops the
// promise. Leaving the page mid-prefetch, as a tap on a link does, then ends in
// an unhandled "TypeError: Load failed" with no stack, which the error
// reporter cannot tell from a failure of ours. So the build adds a .catch to
// that one call: a prefetch that did not finish costs nothing.
//
// Proven in Playwright WebKit (iPhone 13): hover a link, hold the response,
// navigate away, and the rejection fires; stay on the page and it does not.
import { createRequire } from 'node:module';

const CALL = 'fetch(url, { priority: "low", headers });';
const MODULE = /\/astro\/dist\/prefetch\/index\.js(\?|$)/;

const astroVersion = () => createRequire(import.meta.url)('astro/package.json').version;

const broken = (what, version) =>
	new Error(
		`prefetch catch: ${what} (Astro ${version}). Astro's prefetch changed: read ` +
			`astro/dist/prefetch/index.js, then update or remove website/src/prefetch/catch.mjs.`
	);

/** Astro's prefetch module with the fetch fallback's rejection caught. */
export function patchPrefetch(code, version) {
	const parts = code.split(CALL);
	if (parts.length !== 2) throw broken(`expected one "${CALL}", found ${parts.length - 1}`, version);
	return parts.join(CALL.replace(/;$/, '.catch(() => {});'));
}

/** The Astro integration: patch at build time, and fail the build if it did not happen. */
export default function prefetchCatch(version = astroVersion) {
	let patched = false;
	const plugin = {
		name: 'nautilus-prefetch-catch',
		transform(code, id) {
			if (!MODULE.test(id)) return null;
			const out = patchPrefetch(code, version());
			patched = true;
			return { code: out, map: null };
		}
	};
	return {
		name: 'nautilus-prefetch-catch',
		hooks: {
			'astro:config:setup': ({ updateConfig }) => updateConfig({ vite: { plugins: [plugin] } }),
			'astro:build:done': () => {
				if (!patched) throw broken('the prefetch module was never built', version());
			}
		}
	};
}
