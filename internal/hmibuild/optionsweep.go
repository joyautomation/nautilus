package hmibuild

import (
	"encoding/json"
	"fmt"
	"strings"
)

// OptionsRoute is the page naut check --render adds (Options.OptionSweep):
// each project component with style options, drawn with each option at each
// end of it in each example state. The page compares what was drawn and lists
// the options whose every value draws the same ([data-nx-dead], which the
// check's probe reads).
const OptionsRoute = "/components/options"

// addOptionSweep adds OptionsRoute when the project has a component of its own
// whose {Name}.component.json lists options.
func (a *appSource) addOptionSweep(project string, inside func(string) bool) {
	for _, r := range a.routes {
		if r.ID == OptionsRoute {
			return
		}
	}
	sidecars, _ := sidecarFiles(project, inside) // build says what is refused
	var imports, entries []string
	for _, g := range projectGallery(project, inside) {
		var sc struct {
			Options  json.RawMessage `json:"options"`
			Examples json.RawMessage `json:"examples"`
			Preview  json.RawMessage `json:"preview"`
		}
		if json.Unmarshal(sidecars[g.name], &sc) != nil || len(sc.Options) == 0 {
			continue
		}
		keep, err := json.Marshal(map[string]json.RawMessage{"options": sc.Options, "examples": sc.Examples, "preview": sc.Preview})
		if err != nil {
			continue
		}
		i := len(imports)
		imports = append(imports, fmt.Sprintf("\timport C%d from %s;", i, jsq(g.src)))
		entries = append(entries, fmt.Sprintf("\t\t{ name: %s, C: C%d, sidecar: %s }", jsq(g.name), i, keep))
	}
	if len(entries) == 0 {
		return
	}
	const mod = "nx:options.svelte"
	if a.virtual == nil {
		a.virtual = map[string]vmod{}
	}
	a.virtual[mod] = vmod{kind: component, text: fmt.Sprintf(optionSweepText, strings.Join(imports, "\n"), strings.Join(entries, ",\n"))}
	r, _ := routeFor(OptionsRoute[1:])
	r.Page = mod
	a.routes = append(a.routes, r)
	a.generate()
}

const optionSweepText = `<script>
	import { onMount, tick } from 'svelte';
	import { resolveOptions } from '@joyautomation/nautilus-hmi';
%s
	const comps = [
%s
	];
	const statesOf = (sc) => {
		if (sc.examples && Object.keys(sc.examples).length > 0) return Object.values(sc.examples);
		if (sc.preview) return [sc.preview.props ?? sc.preview];
		return [{}];
	};
	const endsOf = (o) => {
		if (o.ui === 'slider') return typeof o.min === 'number' && typeof o.max === 'number' ? [o.min, o.max] : [];
		if (o.ui === 'switch') return [true, false];
		if (o.ui === 'choice') return (o.of ?? []).length > 1 ? o.of : [];
		if (o.ui === 'colour') return ['s1', 's2'];
		return [];
	};
	const cells = [];
	for (const c of comps) {
		for (const o of c.sidecar.options) {
			const data = { global: {}, components: { [c.name]: c.sidecar.options } };
			statesOf(c.sidecar).forEach((state, s) => {
				endsOf(o).forEach((value) => {
					const options = resolveOptions({ ...data, global: { [o.id]: value } }, c.name);
					cells.push({ C: c.C, component: c.name, option: o, state: s, props: { ...state, look: o.look ?? 'isa101', options } });
				});
			});
		}
	}
	const write = async () => 'The options page writes nothing';
	let boxes = [];
	let dead = $state([]);
	// ids are made up per instance, so a reference is compared by the place in
	// the box of what it names: two gradients stay two. A form control's state
	// is not in the markup.
	const same = (el) => {
		const ids = new Map([...el.querySelectorAll('[id]')].map((n, i) => [n.id, i]));
		const controls = [...el.querySelectorAll('input, select, textarea')].map((n) => n.value + ':' + n.checked);
		return (
			el.innerHTML
				.replace(/<!--[\s\S]*?-->/g, '')
				.replace(/\s(id|aria-labelledby|aria-describedby)="[^"]*"/g, '')
				.replace(/(url\(|href=)(&quot;|")?#([^")&]*)/g, (m, head, quote, id) => head + '#' + (ids.get(id) ?? '')) +
			JSON.stringify(controls)
		);
	};
	onMount(async () => {
		await tick();
		await new Promise((done) => setTimeout(done, 200));
		const seen = new Map();
		cells.forEach((cell, i) => {
			if (!boxes[i]) return;
			const key = cell.component + '\n' + cell.option.id;
			const at = seen.get(key) ?? { component: cell.component, option: cell.option, states: new Map(), differs: false };
			const drawn = same(boxes[i]);
			const first = at.states.get(cell.state);
			if (first === undefined) at.states.set(cell.state, drawn);
			else if (first !== drawn) at.differs = true;
			seen.set(key, at);
		});
		dead = [...seen.values()].filter((v) => !v.differs);
	});
</script>

<p>The style options of this project's components, at each end.</p>
<div style="visibility: hidden" aria-hidden="true">
	{#each cells as cell, i (i)}
		{@const C = cell.C}
		<div bind:this={boxes[i]}><C {...cell.props} {write} /></div>
	{/each}
</div>
{#each dead as d (d.component + d.option.id)}
	<span hidden data-nx-dead={d.component} data-option={d.option.id} data-name={d.option.name ?? d.option.id}></span>
{/each}
`
