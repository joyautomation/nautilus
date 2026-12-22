// The .catch on Astro's prefetch fetch (catch.mjs). No npm install needed:
//
//     node --test website/src/prefetch/catch.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import prefetchCatch, { patchPrefetch } from './catch.mjs';

const source = `export function prefetch(url, headers) {
    fetch(url, { priority: "low", headers });
}`;
const ID = '/x/node_modules/astro/dist/prefetch/index.js';

test('a prefetch that fails is not left unhandled', async () => {
	const code = patchPrefetch(source, '5.0.0').replace('export ', '');
	let caught = false;
	// A thenable stands for the rejected fetch: it records that a handler was attached.
	const fetch = () => ({ catch: (fn) => ((caught = true), fn(new TypeError('Load failed'))) });
	new Function('fetch', `${code}; prefetch('/a/', {});`)(fetch);
	assert.ok(caught);
});

test('a changed Astro fails loudly, naming its version', () => {
	assert.throws(() => patchPrefetch('fetch(url);', '9.9.9'), /found 0 \(Astro 9\.9\.9\)/);
	assert.throws(() => patchPrefetch(source + source, '9.9.9'), /found 2 \(Astro 9\.9\.9\)/);
});

test('the build fails if the prefetch module was never seen', () => {
	const build = (id) => {
		const it = prefetchCatch(() => '9.9.9');
		let plugin;
		it.hooks['astro:config:setup']({ updateConfig: (c) => (plugin = c.vite.plugins[0]) });
		plugin.transform(source, id);
		it.hooks['astro:build:done']();
	};
	assert.throws(() => build('/x/elsewhere.js'), /never built \(Astro 9\.9\.9\)/);
	build(ID);
});
