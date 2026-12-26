package facade

import (
	"maps"
	"strings"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/runtime"
)

// The names a project has for what serve serves.
//
// Serve names a tag after the controller's own name (eip.Ident), and so does
// `naut logix import` (l5x.Ident), but not by one rule: the import puts a "_"
// after a name that is an IEC keyword, and serve does so for a structure's
// member only. The controller's `retain` is the project's `retain_`, and a
// tag Speed of a program Retain is its `Retain__Speed`. A write, a
// description and a live test may come with either name.

// names is every tag's binding by the names it goes by.
type names struct {
	served map[string]eip.TagBinding // as serve names it
	// other is the served name by every other spelling, folded: the case is
	// free, as it is on the controller, and the project's name for the tag.
	// "" is a name two tags go by, which names neither.
	other map[string]string
	types map[string]eip.TypeDef
}

func newNames(m eip.Manifest) names {
	n := names{served: map[string]eip.TagBinding{}, other: map[string]string{}, types: map[string]eip.TypeDef{}}
	for _, t := range m.Types {
		n.types[t.Name] = t
	}
	add := func(name, served string) {
		k := fold(name)
		if was, taken := n.other[k]; taken && was != served {
			served = ""
		}
		n.other[k] = served
	}
	for _, b := range m.Tags {
		n.served[b.Name] = b
		add(b.Name, b.Name)
	}
	taken := maps.Clone(n.other)
	for _, b := range m.Tags {
		// A name serve has for another tag stays that tag's.
		if name := projectName(b.Device); taken[fold(name)] == "" {
			add(name, b.Name)
		}
	}
	return n
}

// fold is a name as the controller compares it: without case, and in ASCII
// alone, as its names are. A Unicode fold would take a Kelvin sign for a K
// and write the tag the caller did not name.
func fold(name string) string {
	b := []byte(name)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// projectName is the name `naut logix import` gives the controller's tag.
func projectName(device string) string {
	if scoped, ok := strings.CutPrefix(device, "Program:"); ok {
		if prog, tag, ok := strings.Cut(scoped, "."); ok {
			return l5x.Ident(prog) + "_" + l5x.Ident(tag)
		}
	}
	return l5x.Ident(device)
}

// of is path as serve names it: its tag, and each member, by any name they
// go by. ok is false when no one tag has the name; what follows a member the
// type does not have stays as it was.
func (n names) of(path string) (string, bool) {
	root, rest, dotted := strings.Cut(path, ".")
	tag, idx := splitIndex(root)
	b, ok := n.served[tag]
	if !ok {
		if b, ok = n.served[n.other[fold(tag)]]; !ok {
			return path, false
		}
	}
	out, typ := b.Name+idx, b.Type
	for dotted {
		var seg string
		seg, rest, dotted = strings.Cut(rest, ".")
		member, idx := splitIndex(seg)
		if f, ok := fieldOf(n.types[typ], member); ok {
			member, typ = f.Name, f.Type
		} else {
			typ = ""
		}
		out += "." + member + idx
	}
	return out, true
}

// meta is tag documentation under the names serve serves. A name serve does
// not know stays, and a served name's own entry wins.
func (n names) meta(in map[string]runtime.TagMeta) map[string]runtime.TagMeta {
	if in == nil {
		return nil
	}
	out := map[string]runtime.TagMeta{}
	for name, m := range in {
		if served, ok := n.of(name); ok && served != name {
			if _, own := in[served]; own {
				continue
			}
			name = served
		}
		out[name] = m
	}
	return out
}

// Served is the name the mirror holds a tag, or a member of one, under, for a
// path with any name the tag goes by: the controller's, the project's
// (`retain_` for a tag retain) or the served one. ok is false when the
// controller serves no such tag.
func (f *Facade) Served(path string) (name string, ok bool) { return f.current().names.of(path) }
