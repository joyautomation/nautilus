// Server-renders a kit component in node, for the tests that compare what a
// symbol draws. esbuild bundles it with a two-hook Svelte plugin (no test
// runner, no DOM: the same approach as tests/harness.ts).
import { build, transform } from 'esbuild';
import { compile, compileModule } from 'svelte/compiler';
import { readFile, mkdir } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');

const svelte = {
	name: 'svelte-ssr',
	setup(b) {
		b.onLoad({ filter: /\.svelte$/ }, async (a) => ({
			contents: compile(await readFile(a.path, 'utf8'), { generate: 'server', filename: a.path }).js.code,
			loader: 'js',
			resolveDir: dirname(a.path)
		}));
		b.onLoad({ filter: /\.svelte\.ts$/ }, async (a) => {
			const js = (await transform(await readFile(a.path, 'utf8'), { loader: 'ts' })).code;
			return { contents: compileModule(js, { generate: 'server', filename: a.path }).js.code, loader: 'js', resolveDir: dirname(a.path) };
		});
		b.onResolve({ filter: /\.svelte\.js$/ }, (a) => ({ path: resolve(a.resolveDir, a.path.replace(/\.js$/, '.ts')) }));
	}
};

let stubbedBuilds = 0; // a file each: import() keeps the first one it read

/** render(component)(props) is the component's server-rendered markup. */
export async function renderer(component, stubs = {}) {
	// stubs: a child component's file name to the source that replaces it, so a
	// test sees what the parent hands it.
	const stubbed = {
		name: 'stubs',
		setup(b) {
			for (const [file, src] of Object.entries(stubs)) {
				const filter = new RegExp(`/${file.replace('.', '\\.')}$`);
				b.onLoad({ filter }, () => ({ contents: compile(src, { generate: 'server', filename: file }).js.code, loader: 'js', resolveDir: resolve(root, 'src/lib/components') }));
			}
		}
	};
	const out = resolve(root, '.svelte-kit/tests', `render-${component}${Object.keys(stubs).length ? `-stubbed${++stubbedBuilds}` : ''}.mjs`);
	await mkdir(dirname(out), { recursive: true });
	await build({
		stdin: {
			contents: `import { render } from 'svelte/server';
import C from './src/lib/components/${component}.svelte';
export default (props) => render(C, { props }).body;
export { C as component };
export { resolveOptions, setStyle } from './src/lib/style.ts';
export { sampleTag } from './src/lib/taghistory.svelte.ts';`,
			resolveDir: root
		},
		bundle: true,
		format: 'esm',
		platform: 'node',
		plugins: [stubbed, svelte],
		external: ['svelte', 'svelte/*'],
		outfile: out,
		logLevel: 'warning'
	});
	const mod = await import(pathToFileURL(out).href);
	return Object.assign(mod.default, { resolveOptions: mod.resolveOptions, setStyle: mod.setStyle, sampleTag: mod.sampleTag, component: mod.component });
}

/** Markup with what differs from run to run, and a role's fallback colour,
 * taken out: `var(--s1, #3987e5)` and `var(--s1)` draw the same in the kit. */
export function normalize(html) {
	return html
		// One rule, at a word boundary: a random suffix can spell another
		// prefix ("tankamilp3-" holds "lp").
		.replace(/\b(tank|pmp|ppm|vlv|mtr|htr|cnv|lp)[a-z0-9]{1,6}-/g, '$1X-')
		.replace(/svelte-[a-z0-9]+/g, 'svelte-X')
		.replace(/<!--[^>]*-->/g, '')
		.replace(/(var\(--[a-z0-9-]+), #[0-9a-f]+\)/gi, '$1)');
}
