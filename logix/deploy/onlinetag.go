package deploy

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/fbdmap"
)

// A new program tag an online edit of a recorded project makes: one of the
// sent routine's program that it names. The import makes it from the
// partial's data before the new code runs, so its type and the routine's
// language must be measured first (OntoInput.OnlineNew), and verify reads
// it back. Any other new tag stays NOT sent, for a download.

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
		} else {
			p.NotSent = append(p.NotSent, OntoItem{"tag " + name, []string{"not on the controller"}})
		}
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
	switch {
	case v == nil:
		return "its type's default"
	case !ok:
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

// spliceMade puts each tag the plan makes, data and all, in place of the
// writer's data-less one; no other tag may carry data.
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
			return nil, fmt.Errorf("the plan makes tag %s, and the online edit does not name it: not sent, a download is needed", name)
		case !bytes.Contains(made[k], []byte("<Data")): // Echo, 2026-12-20
			return nil, fmt.Errorf("tag %s would be made without its data, so at 0: not sent, a download is needed", name)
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

// hidingOnline is what of program prog may mean controller tag tag (folded)
// and checkHiding cannot read; and it refuses the sent routine having read it.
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

// madeValues reads each tag the plan made after the edit: its type as sent,
// and its value unless a routine writes it, but for a preset no logic writes
// and a block's input no wire drives.
// said is what verify prints, bad what puts the edit in doubt.
func (p *OntoPlan) madeValues(expected, after []byte) (said, bad []string, err error) {
	if len(p.Tags) == 0 {
		return nil, nil, nil
	}
	ef, err1 := l5x.Parse(expected)
	af, err2 := l5x.Parse(after)
	if err := errors.Join(err1, err2); err != nil {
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
		// A setting is still compared: a preset no logic writes, and a
		// block's input no wire drives.
		w, _ := want.Value.(map[string]any)
		pins, wired := blockPins(pg, name)
		for _, k := range sortedKeys(w, nil) {
			m, pre := map[string]any{k: w[k]}, strings.EqualFold(k, "PRE")
			why := "no wire drives it"
			switch {
			case wired[strings.ToLower(k)]:
				said = append(said, fmt.Sprintf("tag %s, made by this edit: %s not compared, a wire drives it", it.Name, k))
				continue
			case pre && preWrites(code)[strings.ToLower(name)]:
				continue
			case pre && !pins[strings.ToLower(k)]:
				why = "no logic writes its preset"
			case !pins[strings.ToLower(k)]:
				continue
			}
			if !valueCovers(m, got.Value, want.DataType, types) {
				bad = append(bad, fmt.Sprintf("tag %s, made by this edit: %s (sent → read), and %s", it.Name, coverDiff(m, got.Value, want.DataType, types), why))
			}
		}
	}
	return said, bad, nil
}

// blockPins are the input pins of the FBD blocks tag name backs in pg, and
// those a wire drives, folded.
func blockPins(pg *l5x.Program, name string) (pins, wired map[string]bool) {
	pins, wired = map[string]bool{}, map[string]bool{}
	for _, r := range pg.Routines {
		body, err := l5x.ParseFBD(r)
		if err != nil {
			continue
		}
		for _, sh := range body.Sheets {
			ids := map[string]bool{}
			for _, el := range sh.Elements {
				if el.Kind == "Block" && strings.EqualFold(el.Operand, name) {
					ids[el.ID] = true
					for _, in := range fbdmap.Instrs[strings.ToUpper(el.Type)].Ins {
						pins[strings.ToLower(in)] = true
					}
				}
			}
			for _, w := range sh.Wires {
				if ids[w.ToID] {
					wired[strings.ToLower(w.ToParam)] = true
				}
			}
		}
	}
	return pins, wired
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
			p.made[strings.ToLower(it.Name)] = true
			out = append(out, it.Name)
		}
	}
	return out
}

// presetsAgree refuses a rung that gives a made timer or counter (the only
// tags with data) another preset than its data: the text's wins on Echo.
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
							return fmt.Errorf("tag %s.%s is made with PRE %s, and a rung gives it %s in its text: not sent; give the rung the same preset, or download", pg.Name, t.Name, pre, m[1])
						}
					}
				}
			}
		}
	}
	return nil
}
