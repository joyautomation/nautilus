// THE LOGIX-WIDE WRITE RULE, table-driven (naut-lead, after the reviews of
// #1636 and #1642): for every kind of Logix document, every live-write
// entry point resolves to NO tag. A Logix name resolves in its scope (chip
// or word `Count` is MainProgram_Count, or an AOI instance's member), so a
// write by the bare name would reach a namesake — on a running plant.
//
// Both tables are records keyed by type: a new document kind, or a new
// entry point, that is not added to them fails to type-check
// (`npm run check`), and the loops fail if a cell answers a tag. Control
// rows (ordinary nautilus documents) prove each entry point does produce a
// tag where writes belong, so the test cannot pass vacuously.
//
// Not in the table because they issue no live write: the vars panel,
// instance inspector and float editors (source edits only; a Logix panel's
// host refuses `edit`/`ldEdit`, and logix-fbd.test.mjs checks no edit is
// sent), and the Live Values tree (it writes the row's own served name).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fbdNodeTag, ldElementTag, tagContext } from './liveTag.ts';
import { cursorWritable, isLogixDoc, pillWritable } from '../../src/logixRules.ts';
import { activeDiagramTag, readOnlyDiagramMessage } from '../../src/diagramSelection.ts';

type LogixKind =
	| 'L5X ladder, program routine'
	| 'L5X ladder, AOI routine in an instance'
	| 'Logix FBD, program routine'
	| 'Logix FBD, AOI routine in an instance'
	| 'Logix ST, program routine'
	| 'Logix ST, AOI routine in an instance'
	| 'Logix ST switched to iec-st by the user';

type Doc =
	| { view: 'ld'; rung: { scope?: string }; el: { kind: string; ref: string } }
	| { view: 'fbd'; scope?: string; node: { kind: string; label: string } }
	| { view: 'text'; uri: { scheme: string }; languageId: string };

const NAME = 'Count';
const logix: Record<LogixKind, Doc> = {
	'L5X ladder, program routine': { view: 'ld', rung: { scope: 'Program:MainProgram' }, el: { kind: 'contact', ref: NAME } },
	'L5X ladder, AOI routine in an instance': { view: 'ld', rung: { scope: 'AOI:Scaler@MainProgram_TankScale' }, el: { kind: 'coil', ref: NAME } },
	'Logix FBD, program routine': { view: 'fbd', scope: 'Program:MainProgram', node: { kind: 'input', label: NAME } },
	'Logix FBD, AOI routine in an instance': { view: 'fbd', scope: 'AOI:Scaler@FlowScale', node: { kind: 'coil', label: NAME } },
	'Logix ST, program routine': { view: 'text', uri: { scheme: 'nautilus-logix' }, languageId: 'logix-st' },
	'Logix ST, AOI routine in an instance': { view: 'text', uri: { scheme: 'nautilus-logix' }, languageId: 'logix-st' },
	'Logix ST switched to iec-st by the user': { view: 'text', uri: { scheme: 'nautilus-logix' }, languageId: 'iec-st' }
};
// Ordinary nautilus documents: where the same entry points DO give a tag.
const controls: Doc[] = [
	{ view: 'ld', rung: {}, el: { kind: 'contact', ref: NAME } },
	{ view: 'fbd', node: { kind: 'input', label: NAME } },
	{ view: 'text', uri: { scheme: 'file' }, languageId: 'iec-st' }
];

/** A Logix panel's host step for diagram messages: whatever the webview
 * sends, a Logix panel keeps no tag (readOnlyDiagramMessage); an ordinary
 * diagram keeps the tag it was sent. */
function hostTag(doc: Doc, sent: string | undefined): string | undefined {
	const panel = { active: true, onDidDispose: () => ({ dispose() {} }) };
	const isLogix = (doc.view === 'ld' && !!doc.rung.scope) || (doc.view === 'fbd' && !!doc.scope);
	if (isLogix) readOnlyDiagramMessage(panel, { type: 'diagramSelection', tag: sent });
	else return sent;
	const tag = activeDiagramTag();
	readOnlyDiagramMessage(panel, { type: 'diagramSelection' }); // leave no stale focus behind
	panel.active = false;
	return tag;
}

type EntryPoint =
	| 'selection / T (the element tag the webview uses)'
	| 'right-click context (data-vscode-context nautilusTag)'
	| 'host: selection kept for palette commands'
	| 'palette Set value / Force / Toggle with no argument'
	| 'hover Set value / Toggle / Force links';

const elementTag = (d: Doc): string | undefined =>
	d.view === 'ld' ? ldElementTag(d.rung, d.el) : d.view === 'fbd' ? fbdNodeTag(d.node, false, d.scope) : undefined;

const entryPoints: Record<EntryPoint, (d: Doc) => string | undefined> = {
	'selection / T (the element tag the webview uses)': elementTag,
	'right-click context (data-vscode-context nautilusTag)': (d) => {
		const ctx = tagContext(elementTag(d));
		return ctx ? (JSON.parse(ctx).nautilusTag as string | undefined) : undefined;
	},
	// Even were the webview to send the bare name (a regression), the host
	// keeps none for a Logix panel.
	'host: selection kept for palette commands': (d) => (d.view === 'text' ? undefined : hostTag(d, NAME)),
	'palette Set value / Force / Toggle with no argument': (d) =>
		d.view === 'text' ? (cursorWritable(d) ? NAME : undefined) : hostTag(d, elementTag(d)),
	'hover Set value / Toggle / Force links': (d) =>
		// liveValues marks a segment readonly exactly when isLogixDoc(doc).
		d.view === 'text' ? (pillWritable('', isLogixDoc(d), NAME) ? NAME : undefined) : undefined
};

test('every live-write entry point resolves to no tag in every kind of Logix document', () => {
	for (const [kind, doc] of Object.entries(logix)) {
		for (const [entry, resolve] of Object.entries(entryPoints)) {
			assert.equal(resolve(doc), undefined, `${kind} × ${entry}: a write could reach the namesake ${NAME}`);
		}
	}
});

test('the same entry points do give a tag in ordinary nautilus documents (the rule is not vacuous)', () => {
	const gives = (entry: EntryPoint) => controls.some((d) => entryPoints[entry](d) === NAME);
	for (const entry of Object.keys(entryPoints) as EntryPoint[]) {
		assert.ok(gives(entry), `${entry} never gives a tag, even where writes belong: the table proves nothing about it`);
	}
});
