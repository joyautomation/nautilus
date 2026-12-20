package deploy

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The alias tags of a routine partial (projectdownload.go).
//
// What an overwrite import does to them, measured with the SDK (v38,
// 2026-12-20) and, for the first line, by a download to an emulated 5580:
//
//   - an alias that stands whole, behind its target, stays as it is, and so
//     does its target's value; a new one is made as stated;
//   - one with another target is RETARGETED, without a warning;
//   - one whose target is in the partial loses the comments it has of its own
//     (on a bit or a member) when it is left out or stands ahead of it, and in
//     another program even when it is carried;
//   - one whose target does not exist is taken, and the build then fails.
//
// So an alias goes as the controller has it, behind its target, with every
// other alias that reaches a tag of the partial; and what cannot be carried,
// or was not measured, is refused by name.

// aliasInstead is the way out of a refusal.
const aliasInstead = "change the routine in Studio, or write the whole project onto an upload (naut logix write --onto) and download that"

// aliasMap follows the alias tags of one document.
type aliasMap struct {
	tags  map[string]*l5x.Tag // tagKey → the tag
	usage map[string]string   // tagKey → its Usage, a program parameter's
	names []string            // the keys of the aliases, sorted
	added map[string]bool     // the keys of the tags the plan adds
	types *typeRes
	aois  map[string]bool // folded names, the encoded ones too
	hw    *writer.Hardware
}

func newAliasMap(ef *l5x.File, doc []byte, span map[string]tagSpan, added map[string][]byte, aois map[string]bool) (*aliasMap, error) {
	m := &aliasMap{tags: map[string]*l5x.Tag{}, usage: map[string]string{}, added: map[string]bool{}, types: newTypeRes(ef), aois: aois,
		hw: &writer.Hardware{File: "the controller's project", Modules: ef.Controller.Modules}}
	for _, t := range scopedTags(ef) {
		m.tags[t.key] = t.tag
		if t.tag.TagType == "Alias" {
			m.names = append(m.names, t.key)
		}
		if s, ok := span[t.key]; ok && t.tag.Scope != "" {
			open, _, err := openTag(doc[s.start:s.end])
			if err != nil {
				return nil, err
			}
			m.usage[t.key] = attrOf(open, "Usage")
		}
	}
	slices.Sort(m.names)
	for k := range added {
		m.added[k] = true
	}
	return m, nil
}

func (m *aliasMap) is(key string) bool { return m.tags[key] != nil && m.tags[key].TagType == "Alias" }

// next is the tag an alias names, "" for an I/O point and for one that is
// not there: seen from a program, its own tag before the controller's.
func (m *aliasMap) next(t *l5x.Tag) string {
	to := strings.TrimSpace(t.AliasFor)
	if strings.Contains(to, ":") {
		return ""
	}
	if rest, ok := strings.CutPrefix(to, `\`); ok { // by its program: \P.R
		prog, tag, _ := strings.Cut(rest, ".")
		if i := strings.IndexAny(tag, ".["); i >= 0 {
			tag = tag[:i]
		}
		if k := tagKey(strings.TrimSpace(prog), strings.TrimSpace(tag)); m.tags[k] != nil {
			return k
		}
		return ""
	}
	if i := strings.IndexAny(to, ".["); i >= 0 {
		to = to[:i]
	}
	to = strings.TrimSpace(to)
	for _, scope := range []string{t.Scope, ""} {
		if k := tagKey(scope, to); m.tags[k] != nil {
			return k
		}
	}
	return ""
}

// chain is every tag the alias key reaches, the one it names first, and the
// alias tag at its end when that names no tag (an I/O point, or nothing).
func (m *aliasMap) chain(key string) (keys []string, last *l5x.Tag) {
	seen := map[string]bool{}
	for m.is(key) && !seen[key] {
		seen[key] = true
		n := m.next(m.tags[key])
		if n == "" {
			return keys, m.tags[key]
		}
		keys = append(keys, n)
		key = n
	}
	return keys, nil
}

// withNewTargets is keys and every new tag one of them is an alias for: the
// controller does not have it yet.
func (m *aliasMap) withNewTargets(keys []string) []string {
	out := slices.Clone(keys)
	for _, k := range keys {
		reached, _ := m.chain(k)
		for _, to := range reached {
			if m.added[to] && !slices.Contains(out, to) {
				out = append(out, to)
			}
		}
	}
	return out
}

// context is what the partial of a routine of program carries, for the tags
// it names: those tags, and every other alias that reaches one of them; each
// alias behind its target. why are refusals.
func (m *aliasMap) context(routine, program string, named []string) (keys, why []string) {
	keys = slices.Clone(named)
	in := map[string]bool{}
	for _, k := range named {
		in[k] = true
	}
	for _, k := range m.names {
		reached, _ := m.chain(k)
		t := m.tags[k]
		at := slices.IndexFunc(reached, func(to string) bool { return in[to] })
		switch kind := m.unmeasured(k); {
		case in[k] && m.added[k] && m.missing(k) != "":
			why = append(why, fmt.Sprintf("new alias tag %s (for %s): %s, and the import would take it without a word; correct the alias, or add what it names first", tagName(t), t.AliasFor, m.missing(k)))
		case in[k] && kind != "":
			why = append(why, fmt.Sprintf("alias tag %s (for %s): routine %s names it, and what an import does to an alias of %s is not measured; %s", tagName(t), t.AliasFor, routine, kind, aliasInstead))
		case in[k] || at < 0:
		case t.Scope != "" && !strings.EqualFold(t.Scope, program):
			// Only its own comments are at risk, and carrying it does not
			// save them.
			if len(t.Comments) > 0 {
				why = append(why, fmt.Sprintf("alias tag %s (for %s) of another program has comments of its own, and an import of routine %s, which names %s, loses them; %s", tagName(t), t.AliasFor, routine, tagName(m.tags[reached[at]]), aliasInstead))
			}
		case kind != "":
			// The same: without comments it stays as it is when left out (one of
			// a block or a produced tag: measured with the SDK).
			if len(t.Comments) > 0 {
				why = append(why, fmt.Sprintf("alias tag %s (for %s) has comments of its own and goes with routine %s, which names %s; what an import does to an alias of %s is not measured; %s", tagName(t), t.AliasFor, routine, tagName(m.tags[reached[at]]), kind, aliasInstead))
			}
		default:
			keys = append(keys, k)
		}
	}
	depth := func(k string) int {
		if !m.is(k) {
			return 0
		}
		reached, _ := m.chain(k)
		return 1 + len(reached)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(depth(a), depth(b)), cmp.Compare(a, b))
	})
	return keys, why
}

// missing says what a new alias names that will not be there.
func (m *aliasMap) missing(key string) string {
	_, last := m.chain(key)
	if last == nil {
		return ""
	}
	to := strings.TrimSpace(last.AliasFor)
	if _, _, ok := writer.RackPoint(to); ok {
		for _, p := range writer.AliasProblems(m.hw, map[string]string{last.Name: to}) {
			if p.Rule == writer.IOModuleRule {
				return "the controller has no module for " + to
			}
		}
		return ""
	}
	return "the controller has no " + to + ", and this download does not add it"
}

// unmeasured names what an alias is of when nobody measured what an import
// does to such an alias, "" when somebody did.
func (m *aliasMap) unmeasured(key string) string {
	reached, last := m.chain(key)
	for _, k := range append([]string{key}, reached...) {
		if u := m.usage[k]; u != "" && !strings.EqualFold(u, "Local") {
			return "a program parameter (" + tagName(m.tags[k]) + ")"
		}
	}
	if last != nil {
		switch {
		case !strings.Contains(last.AliasFor, ":"):
			return "something that is not in the controller's export (" + last.AliasFor + ")"
		case len(m.tags[key].Comments) > 0:
			return "an I/O point, with comments of its own,"
		}
		return ""
	}
	for _, k := range append([]string{key}, reached...) {
		if m.is(k) && strings.HasPrefix(strings.TrimSpace(m.tags[k].AliasFor), `\`) {
			return "a tag named with its program (" + m.tags[k].AliasFor + ")"
		}
	}
	if len(reached) == 0 || m.is(reached[len(reached)-1]) {
		return "itself"
	}
	end := m.tags[reached[len(reached)-1]]
	if end.TagType != "Base" {
		return "a " + strings.ToLower(end.TagType) + " tag (" + tagName(end) + ")"
	}
	if kind := m.typeKind(end.DataType, nil); kind != "" {
		return kind + " (" + tagName(end) + ")"
	}
	return ""
}

// measuredAlias are the built-in types an alias of which was measured, whole
// or by a member, a bit or an element.
var measuredAlias = map[string]bool{
	"bool": true, "bit": true, "sint": true, "int": true, "dint": true, "lint": true, "real": true, "lreal": true,
	"timer": true, "counter": true, "control": true, "string": true,
}

// typeKind names what stands in the way of a tag of type dt, or of one it is
// built of; "" for none.
func (m *aliasMap) typeKind(dt string, seen []string) string {
	k := strings.ToLower(dt)
	d := m.types.dts[k]
	switch {
	case measuredAlias[k] || slices.Contains(seen, k):
		return ""
	case m.aois[k]:
		return "an instance of " + dt
	case d == nil:
		return "a " + dt + " tag"
	}
	for _, mb := range d.Members {
		if kind := m.typeKind(mb.DataType, append(seen, k)); kind != "" {
			return kind
		}
	}
	return ""
}
