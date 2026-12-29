// The style page: whole-project rows that write style.yaml's global values,
// a board of the symbols drawn with them in dark and light, and what naut
// check says. Run against the production bundle.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Editor, BUNDLE, HEADLESS, recordClips } from './mimic-helpers.mjs';
import { sleepMs, exceptions } from './mimic-helpers.mjs';

recordClips('style-page');

const message = (text, check) => ({
	type: 'mimicStyle',
	facts: { style: 'style.yaml', plant: {}, components: {}, fonts: {}, check },
	text
});

const withPage = async (fn) => {
	const ed = await Editor.open(BUNDLE, {}, { headless: HEADLESS, mode: 'style' });
	try {
		await fn(ed, async (m) => {
			await ed.deliver(m);
			await sleepMs(80);
		});
		assert.deepEqual(exceptions(ed), []);
	} finally {
		await ed.close();
	}
};

const edits = (ed) =>
	ed.b.eval(`JSON.stringify(window.__posted().filter((m) => m && m.type === 'styleEdit'))`).then(JSON.parse);

/** Each half's accent and first pump, and the page's own accent. */
const drawn = (ed) =>
	ed.b
		.eval(`(() => {
			const accent = (el) => getComputedStyle(el).getPropertyValue('--accent').trim();
			const half = (t) => document.querySelector('.board[data-theme="' + t + '"]');
			return JSON.stringify({ dark: accent(half('dark')), light: accent(half('light')), page: accent(document.body),
				pumps: document.querySelectorAll('.board figure[data-symbol="Pump"]').length,
				pump: half('dark').querySelector('figure').innerHTML });
		})()`)
		.then(JSON.parse);

test('one row click writes one global value and keeps the file', async () => {
	await withPage(async (ed, send) => {
		const file = '# the house style\nglobal: { corners: 4 } # tight\n';
		await send(message(file));
		await ed.b.eval(`(() => { const el = document.querySelector('[data-option="spacing"] input'); el.value = '120'; el.dispatchEvent(new Event('change', { bubbles: true })); })()`);
		await sleepMs(80);
		const [edit, ...more] = await edits(ed);
		assert.equal(more.length, 0);
		assert.equal(edit.base, file);
		assert.equal(edit.text, '# the house style\nglobal: { corners: 4, spacing: 120 } # tight\n');
	});
});

test('the board draws the values, dark and light, and leaves the page alone', async () => {
	await withPage(async (ed, send) => {
		await send(message(''));
		const before = await drawn(ed);
		assert.equal(before.pumps, 4);
		await send(message('global:\n  accent: { dark: "#123456", light: "#654321" }\n  outline-width: 6\n'));
		const after = await drawn(ed);
		assert.deepEqual([after.dark, after.light], ['#123456', '#654321']);
		assert.equal(after.page, before.page, 'the page chrome changed');
		assert.notEqual(after.pump, before.pump);
	});
});

test('a font file the project set shows as chosen, and check is listed', async () => {
	await withPage(async (ed, send) => {
		await send(message('global: { font: brand.woff2 }\n', ['global: unknown option "cornres"']));
		assert.equal(await ed.b.eval(`document.querySelector('[data-option="font"] select').value`), 'brand.woff2');
		assert.match(await ed.b.eval(`document.querySelector('.controls ul').textContent`), /cornres/);
	});
});
