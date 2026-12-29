package scl

import (
	"fmt"
	"sort"
	"strings"
)

// Difference is one place where two blocks are not the same.
type Difference struct {
	// Where names it: the code, a member's path, a block attribute.
	Where string
	// Line is the line in got's code and WantLine in want's (Token.Line),
	// 0 outside the code.
	Line, WantLine int
	Got, Want      string // "" where one side has nothing
}

func (d Difference) String() string {
	at := d.Where
	if d.Line > 0 {
		at += fmt.Sprintf(" line %d", d.Line)
	}
	return fmt.Sprintf("%s: %s, not %s", at, orNothing(d.Got), orNothing(d.Want))
}

func orNothing(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// Diff lists where got is not want; none means the two are the same block.
// Of the code it gives the first difference only.
//
// These do not count, because TIA does not keep them:
//   - blanks, line breaks and indentation;
//   - a tab in a comment, which is one blank;
//   - the version of a PLC data type;
//   - quotes around a name that needs none;
//   - capitals in keywords, types and constants (T#30s is T#30S). In a name,
//     in text and in a comment they count;
//   - the library version of an instance type, when one side does not say it.
//
// Two more are left out because one side cannot know: Block.Info, and an
// instance DB's members when one side was read from source. Start values set
// in the instance DB itself do count. A cyclic OB's period is in Info, so
// someone who changed only that in TIA is not seen here.
func Diff(got, want *Block) []Difference {
	var out []Difference
	add := func(where, g, w string) {
		if g != w {
			out = append(out, Difference{Where: where, Got: g, Want: w})
		}
	}
	add("kind", string(got.Kind), string(want.Kind))
	add("name", got.Name, want.Name)
	add("version", got.Version, want.Version)
	add("title", got.Title, want.Title)
	add("instance of", got.InstanceOf, want.InstanceOf)
	if got.Kind != InstanceDB || want.Kind != InstanceDB || !got.fromSource && !want.fromSource {
		diffSections(add, got.Sections, want.Sections)
	}
	diffMaps(add, startMap(got), startMap(want))
	diffMaps(add, attrMap(got), attrMap(want))
	for i := 0; i < len(got.Body) || i < len(want.Body); i++ {
		var g, w Token
		if i < len(got.Body) {
			g = got.Body[i]
		}
		if i < len(want.Body) {
			w = want.Body[i]
		}
		if g.Kind != w.Kind || g.Text != w.Text {
			out = append(out, Difference{"code", g.Line, w.Line, show(g), show(w)})
			break
		}
	}
	return out
}

func show(t Token) string {
	if t.Kind == 0 {
		return ""
	}
	return t.String()
}

func startMap(b *Block) map[string]string {
	m := map[string]string{}
	for _, s := range b.Starts {
		m["start value of "+s.Path] = s.Value
	}
	return m
}

func attrMap(b *Block) map[string]string {
	m := map[string]string{}
	for _, a := range b.Attrs {
		m[strings.TrimSpace(a.Path+" attribute "+a.Name)] = fmt.Sprintf("%q", a.Value)
	}
	return m
}

func diffMaps(add func(where, g, w string), got, want map[string]string) {
	keys := map[string]bool{}
	for k := range got {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	var order []string
	for k := range keys {
		order = append(order, k)
	}
	sort.Strings(order)
	for _, k := range order {
		add(k, got[k], want[k])
	}
}

func diffSections(add func(where, g, w string), got, want []Section) {
	names := []string{"Return", "Input", "Output", "InOut", "Static", "Temp", "Constant", "None"}
	members := func(s []Section, name string) []Member {
		for _, x := range s {
			if x.Name == name {
				return x.Members
			}
		}
		return nil
	}
	for _, n := range names {
		diffMembers(add, n, "", members(got, n), members(want, n))
	}
}

func diffMembers(add func(where, g, w string), section, path string, got, want []Member) {
	for i := 0; i < len(got) || i < len(want); i++ {
		var g, w Member
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g.Name != w.Name {
			// The order counts. What follows is shifted, so it is not listed.
			add(strings.TrimSpace(fmt.Sprintf("%s member %d %s", section, i+1, path)), g.Name, w.Name)
			return
		}
		p := join(path, g.Name)
		add("type of "+p, g.Type, w.Type)
		add("retain of "+p, fmt.Sprint(g.Retain), fmt.Sprint(w.Retain))
		add("comment of "+p, g.Comment, w.Comment)
		if g.Version != "" && w.Version != "" {
			add("library version of "+p, g.Version, w.Version)
		}
		diffMembers(add, section, p, g.Members, w.Members)
	}
}
