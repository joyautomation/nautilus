package deploy

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A new program tag made by an online edit of a recorded project.
//
// The routine an online edit sends may name a tag of its own program that
// the controller does not have. The import makes it, with the data the
// partial gives it, before the new code runs; so its type and the language
// of the routine must be measured on a controller first (OntoInput.
// OnlineNew), and what it reads afterwards is compared with what was sent.
// Anything else new (a controller tag, an array, an alias, a constant, a tag
// of another routine) stays NOT sent, and the online edit then refuses it
// for a download.

// newOnline parks a new program tag of the sent routine's program, to be
// decided once the routine is taken (takeOnline). False is a tag the edit
// cannot make whatever the routine says, with why.
func (p *OntoPlan) newOnline(name string) (string, bool) {
	prog, _, scoped := strings.Cut(name, ".")
	only, _, _ := strings.Cut(p.in.Only, "/")
	_, known := p.in.Base.hadTag(name)
	switch {
	case !scoped:
		return "an online edit makes no controller tag", false
	case !strings.EqualFold(prog, only):
		return "", false
	case p.in.Base.sentTag(name):
		return sentAndDeleted, false
	case !known:
		return "this project has no record of the controller's tags at the import: it may have been deleted on the controller", false
	}
	p.parked = append(p.parked, name)
	return "", true
}

// takeOnline moves the parked tags the sent routine names into Tags. One it
// does not name stays NOT sent, as any other routine's new tag.
func (p *OntoPlan) takeOnline() {
	used := names(p.bodies[strings.ToLower(p.in.Only)])
	sent := len(p.Replace) == 1 && strings.EqualFold(p.Replace[0].Name, p.in.Only)
	for _, name := range p.parked {
		_, tag, _ := strings.Cut(name, ".")
		if sent && used[strings.ToLower(tag)] {
			p.Tags = append(p.Tags, OntoItem{Name: name})
			continue
		}
		p.NotSent = append(p.NotSent, OntoItem{"tag " + name, []string{"not on the controller"}})
	}
}

// onlineWhy is why an online edit does not make t, a new tag the routine
// of language lang ("RLL", "ST", "FBD") names: "" when it does.
func (p *OntoPlan) onlineWhy(t *l5x.Tag, lang string) string {
	what := ""
	switch {
	case t == nil:
		what = "naut reads no declaration of it"
	case t.TagType != "Base":
		what = "it is an alias, produced or consumed tag"
	case strings.TrimSpace(t.Dimensions) != "":
		what = "it is an array"
	case t.Constant:
		what = "it is a constant"
	case !p.in.OnlineNew[strings.ToUpper(t.DataType)+"/"+lang]:
		what = fmt.Sprintf("what the import makes of a new %s tag in an %s routine is not measured on a controller yet", t.DataType, lang)
	default:
		return ""
	}
	return "not on the controller, and an online edit does not make it (" + what + "), so a download is needed: naut logix deploy --download sends it"
}

// madeLine is a new tag's line in an online edit's plan: its value, and
// what its first scan does.
func madeLine(t *l5x.Tag, body []byte) []string {
	out := []string{"made by this edit, := " + valueText(t.Value)}
	edge := regexp.MustCompile(`(?i)\b(ONS|OSR|OSF)\(\s*` + regexp.QuoteMeta(t.Name) + `\s*[,)]`)
	if edge.Match(body) {
		out = append(out, "starts at 0: if its condition holds on the first scan, the edge fires")
	}
	return out
}

// valueText is a value as a plan line says it: a structure by its members
// that are not 0.
func valueText(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		if v == nil {
			return "its type's default"
		}
		return scalarText(v)
	}
	var parts []string
	for k, x := range m {
		if s := scalarText(x); s != "0" {
			parts = append(parts, k+" "+s)
		}
	}
	if len(parts) == 0 {
		return "every member 0"
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// spliceMade puts each tag the plan makes, its element whole, data and all,
// in place of the data-less one the writer gave a partial. Every one of them
// must stand in it, and no other tag may carry data.
func spliceMade(partial []byte, made map[string][]byte) ([]byte, error) {
	if len(made) == 0 {
		return partial, nil
	}
	spans, err := tagSpans(partial)
	if err != nil {
		return nil, err
	}
	cut := func(doc []byte, spans []tagSpan, with func(string) []byte) ([]byte, map[string]bool) {
		var out []byte
		at, found := 0, map[string]bool{}
		for _, s := range spans {
			if made[s.key] != nil {
				found[s.key] = true
				out = append(append(out, doc[at:s.start]...), with(s.key)...)
				at = s.end
			}
		}
		return append(out, doc[at:]...), found
	}
	out, found := cut(partial, spans, func(k string) []byte { return withEnding(made[k], lineEnding(partial)) })
	for _, k := range sortedNames(made) {
		name := strings.Replace(strings.TrimPrefix(k, "/"), "/", ".", 1)
		switch {
		case !found[k]:
			return nil, fmt.Errorf("the plan makes tag %s, and the online edit does not name it: not sent", name)
		case !bytes.Contains(made[k], []byte("<Data")):
			// Logix starts it at 0 (Echo, 2026-12-20).
			return nil, fmt.Errorf("tag %s would be made without its data, so at 0: not sent", name)
		}
	}
	if err := presetsAgree(out); err != nil {
		return nil, err
	}
	// What is sent, those tags left out, carries no data at all.
	if spans, err = tagSpans(out); err != nil {
		return nil, err
	}
	rest, _ := cut(out, spans, func(string) []byte { return nil })
	if err := checkOnlineData(rest); err != nil {
		return nil, err
	}
	return out, nil
}

// hidingOnline is what checkHiding cannot see of program prog and says no
// to, for an online edit that makes tag (folded) there: what naut cannot
// read and a MESSAGE tag's configuration that names it. That the routine
// sent read the controller's tag before refuses the plan by itself.
func (p *OntoPlan) hidingOnline(uf *l5x.File, l *layout, made, prog, tag, ctl string) []string {
	var who []string
	for _, pg := range uf.Controller.Programs {
		if !strings.EqualFold(pg.Name, prog) {
			continue
		}
		for _, r := range pg.EncodedRoutines {
			who = append(who, "routine "+pg.Name+"/"+r.Name+" (source-protected: naut cannot read what it names)")
		}
		for _, r := range pg.Routines {
			if t := strings.ToUpper(r.Type); t != "RLL" && t != "ST" && t != "FBD" {
				who = append(who, fmt.Sprintf("routine %s/%s (%s: naut cannot read what it names)", pg.Name, r.Name, r.Type))
			}
		}
		for _, t := range pg.Tags {
			for _, a := range t.Message {
				if names([]byte(`<a AliasFor="` + a.Value + `"/>`))[tag] {
					who = append(who, fmt.Sprintf("MESSAGE tag %s.%s (its %s)", pg.Name, t.Name, a.Name.Local))
				}
			}
		}
	}
	if s, ok := l.routines[strings.ToLower(p.in.Only)]; ok && names(p.in.Upload[s.start:s.end])[tag] {
		p.refuse("routine %s reads the controller's tag %s on the controller now, and this edit makes program tag %s: once it goes, the routine reads the new tag instead. Give the new tag another name, or download", p.in.Only, ctl, made)
	}
	return who
}

// madeValues reads each tag the plan made in the controller's upload after
// the edit. One no routine of its program writes must hold what was sent,
// else bad says what moved; one a routine writes is printed and not
// compared, but for a preset no logic writes. said is what verify prints.
func (p *OntoPlan) madeValues(expected, after []byte) (said, bad []string, err error) {
	if len(p.Tags) == 0 {
		return nil, nil, nil
	}
	ef, err := l5x.Parse(expected)
	if err != nil {
		return nil, nil, err
	}
	af, err := l5x.Parse(after)
	if err != nil {
		return nil, nil, err
	}
	types := newTypeRes(ef, af)
	find := func(f *l5x.File, prog, name string) (*l5x.Tag, *l5x.Program) {
		for _, pg := range f.Controller.Programs {
			for _, t := range pg.Tags {
				if strings.EqualFold(pg.Name, prog) && strings.EqualFold(t.Name, name) {
					return t, pg
				}
			}
		}
		return nil, nil
	}
	for _, it := range p.Tags {
		prog, name, _ := strings.Cut(it.Name, ".")
		want, _ := find(ef, prog, name)
		got, pg := find(af, prog, name)
		if want == nil || got == nil || want.Value == nil || got.Value == nil {
			bad = append(bad, "tag "+it.Name+", made by this edit: naut reads no value of it in what was sent or in what the controller holds")
			continue
		}
		// A tag there already keeps its type and value, and the import
		// says nothing (Echo, 2026-12-20).
		if !strings.EqualFold(shape(want), shape(got)) {
			bad = append(bad, fmt.Sprintf("tag %s, made by this edit, is %s on the controller and was sent as %s: it was there already", it.Name, shape(got), shape(want)))
			continue
		}
		writer, code := "", map[string]*l5x.RoutineLogic{}
		for _, r := range pg.Routines {
			code[r.Name] = &l5x.RoutineLogic{Rungs: r.Rungs, Text: r.Text}
			if writer == "" && routineWrites(r, name) {
				writer = pg.Name + "/" + r.Name
			}
		}
		if writer == "" {
			if !valueCovers(want.Value, got.Value, want.DataType, types) {
				bad = append(bad, fmt.Sprintf("tag %s, made by this edit, does not hold what was sent, and no routine writes it: %s", it.Name, coverDiff(want.Value, got.Value, want.DataType, types)))
				continue
			}
			said = append(said, fmt.Sprintf("tag %s, made by this edit, holds %s, as sent", it.Name, valueText(got.Value)))
			continue
		}
		said = append(said, fmt.Sprintf("tag %s, made by this edit: sent %s, reads %s; not compared, routine %s writes it", it.Name, valueText(want.Value), valueText(got.Value), writer))
		w, _ := want.Value.(map[string]any)
		for k, pre := range w {
			if strings.EqualFold(k, "PRE") && !preWrites(code)[strings.ToLower(name)] && !valueCovers(map[string]any{k: pre}, got.Value, want.DataType, types) {
				bad = append(bad, fmt.Sprintf("tag %s, made by this edit: %s (sent → read), and no logic writes its preset", it.Name, coverDiff(map[string]any{k: pre}, got.Value, want.DataType, types)))
			}
		}
	}
	return said, bad, nil
}

// madeIn is which tags the plan makes doc holds, noted on the plan: an
// import refused halfway may have made them, and they stay.
func (p *OntoPlan) madeIn(doc []byte) []string {
	spans, err := tagSpans(doc)
	if err != nil || len(p.Tags) == 0 {
		return nil
	}
	have := map[string]bool{}
	for _, s := range spans {
		have[s.key] = true
	}
	var out []string
	for _, it := range p.Tags {
		if prog, name, _ := strings.Cut(it.Name, "."); have[tagKey(prog, name)] {
			if p.made == nil {
				p.made = map[string]bool{}
			}
			p.made[strings.ToLower(it.Name)] = true
			out = append(out, it.Name)
		}
	}
	return out
}

// presetsAgree refuses a partial whose rung gives a timer or counter it
// makes another preset in its text than its data: the text's wins (Echo,
// 2026-12-20). Only a made tag carries data.
func presetsAgree(partial []byte) error {
	f, err := l5x.Parse(partial)
	if err != nil {
		return err
	}
	for _, pg := range f.Controller.Programs {
		for _, t := range pg.Tags {
			pre, ok := memberValue(t.Value, "PRE")
			re := regexp.MustCompile(`(?i)\b(?:TON|TOF|RTO|CTU|CTD)\(\s*` + regexp.QuoteMeta(t.Name) + `\s*,\s*([^,)\s]+)`)
			for _, r := range pg.Routines {
				for _, g := range r.Rungs {
					for _, m := range re.FindAllStringSubmatch(g.Text, -1) {
						if ok && m[1] != "?" && m[1] != pre {
							return fmt.Errorf("tag %s.%s is made with PRE %s, and a rung gives it %s in its text: not sent", pg.Name, t.Name, pre, m[1])
						}
					}
				}
			}
		}
	}
	return nil
}
