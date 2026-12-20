package diff

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// FingerprintVersion is the version of the form a routine's fingerprint is
// taken of. Any change to what Fingerprints hashes bumps it: two
// fingerprints of different versions say nothing about each other.
const FingerprintVersion = 1

// RoutineSum is one program routine's fingerprint.
type RoutineSum struct {
	Name string // "Program/Routine", as the document spells it
	Sum  string // "" when nothing can be claimed about the routine (Why says so)
	Why  string
}

// Fingerprints is the fingerprint of every program routine in an L5X
// document, by folded "program/routine". An Add-On Instruction's routines
// are not here.
//
// Equal fingerprints mean the comparison of the two routines is never
// CHANGED (pinned by a test); different ones mean no more than "look": only
// what a re-export may respell is folded (spacing, the case of names,
// attribute order, FBD numbering, and placement but for a sheet of routine
// calls alone), so a literal in another
// radix, an expression with other parentheses or an edited comment is a
// difference here and EQUIVALENT-TEXT in the comparison. Erring that way is
// the point: the fingerprint says whether somebody touched the routine, and
// a touch it misses is one that gets overwritten.
func Fingerprints(doc []byte) (map[string]RoutineSum, error) {
	f, err := l5x.Parse(doc)
	if err != nil {
		return nil, err
	}
	raw, err := rawOf(doc)
	if err != nil {
		return nil, err
	}
	out := map[string]RoutineSum{}
	for _, it := range raw.refuse {
		if it.Kind == "routine" && !strings.HasPrefix(fold(it.Name), "aoi:") {
			out[fold(it.Name)] = RoutineSum{Name: it.Name, Why: it.Details[0]}
		}
	}
	for _, p := range ctrl(f).Programs {
		for _, r := range p.Routines {
			name := p.Name + "/" + r.Name
			key := "routine " + fold(name)
			s := RoutineSum{Name: name}
			if prev, ok := out[fold(name)]; ok {
				if s.Why = prev.Why; s.Why == "" {
					s.Why = "the document holds two routines of this name"
				}
			}
			if s.Why == "" {
				var body string
				if body, s.Why = routineBody(r); s.Why == "" {
					shell, ok := raw.canon[key]
					if !ok {
						s.Why = "no canonical form for it"
					} else {
						h := sha256.Sum256([]byte(fmt.Sprintf("v%d\n%s\n%s\n%s", FingerprintVersion, shell, raw.cos[key], body)))
						s.Sum = hex.EncodeToString(h[:16])
					}
				}
			}
			out[fold(name)] = s
		}
	}
	return out, nil
}

// routineBody is the routine's code as the structured comparison reads it,
// which the canonical XML leaves out, or why it cannot be read.
func routineBody(r *l5x.Routine) (body, why string) {
	var b strings.Builder
	switch r.Type {
	case "RLL":
		for i, g := range r.Rungs {
			seq, ok := parseRung(g.Text)
			if !ok {
				return "", fmt.Sprintf("rung %d: text not understood", i)
			}
			// The comment with its rung: one moved to another rung is a change.
			fmt.Fprintf(&b, "rung %s %q ", g.Type, strings.Join(strings.Fields(g.Comment), " "))
			writeRung(&b, seq)
			b.WriteString("\n")
		}
	case "ST":
		for _, t := range lexST(r.Text) {
			s := t.text
			switch t.kind {
			case tIdent, tNumber:
				s = fold(s)
			case tComment:
				s = strings.Join(strings.Fields(s), " ")
			}
			fmt.Fprintf(&b, "%d %q\n", t.kind, s)
		}
	case "FBD":
		m, w := fbdOf(r.Raw, true)
		if w != "" {
			return "", w
		}
		for _, part := range [][]string{m.nodes, m.calls, m.refs, m.wires, m.args, m.texts, m.drawing} {
			for _, s := range part {
				fmt.Fprintf(&b, "%q\n", s)
			}
			b.WriteString("--\n")
		}
		if len(m.unordered) > 0 {
			// No wire orders some pair: the comparison claims nothing unless
			// the drawing is the same too, so neither does this.
			b.WriteString(m.layout)
		}
	default:
		return "", fmt.Sprintf("routine Type %q is not one this comparison knows", r.Type)
	}
	return b.String(), ""
}

func writeRung(b *strings.Builder, seq []rungNode) {
	for _, n := range seq {
		if n.br {
			b.WriteString("[")
			for i, l := range n.legs {
				if i > 0 {
					b.WriteString("|")
				}
				writeRung(b, l)
			}
			b.WriteString("]")
			continue
		}
		b.WriteString(fold(n.name) + "(")
		for _, a := range n.args {
			fmt.Fprintf(b, "%q,", normOperand(a))
		}
		b.WriteString(")")
	}
}

// reEdited are the stamps an Add-On Instruction's editor leaves: they say
// when it was touched, not what it is.
var reEdited = regexp.MustCompile(` Edited(?:By|Date)="(?:[^"\\]|\\.)*"`)

// AbsentSum is UploadSum of a module only the project holds: the upload's
// side is that it has none. Only a module: a write onto an export never
// sends one, so keeping it as the controller has it (none) leaves nothing
// a later write sends without what it needs. Any other item only the
// project holds is refused, as before.
const AbsentSum = "absent"

// itemSums fingerprints both sides of every item that is no program
// routine, as Fingerprints does those. The two inputs have their tag values
// cut out and a timer's state masked, so a running controller does not
// change them. What two renders of the project hold differently has none.
func (c *cmp) itemSums(up, pr *rawItems) {
	bodies := func(f *l5x.File) map[string]string {
		out := map[string]string{}
		for _, a := range ctrl(f).AOIs {
			for _, r := range a.Routines {
				if b, why := routineBody(r); why == "" {
					out["routine "+fold("AOI:"+a.Name+"/"+r.Name)] = b
				}
			}
		}
		return out
	}
	ub, pb := bodies(c.uf), bodies(c.pf)
	var sumWith func(r *rawItems, body map[string]string, key, text string) string
	sum := func(r *rawItems, body map[string]string, key string) string {
		return sumWith(r, body, key, body[key])
	}
	sumWith = func(r *rawItems, body map[string]string, key, text string) string {
		form, ok := r.canon[key]
		for _, it := range r.refuse {
			ok = ok && it.Kind+" "+fold(it.Name) != key
		}
		b, read := body[key]
		if text != body[key] {
			b = text
		}
		if !ok || !read && strings.HasPrefix(key, "routine ") {
			return ""
		}
		if strings.HasPrefix(key, "aoi ") {
			form = reEdited.ReplaceAllString(form, "")
		}
		if strings.HasPrefix(key, "controller ") {
			form += r.canon[ctrlIDKey]
		}
		h := sha256.Sum256([]byte(fmt.Sprintf("v%d\n%s\n%s\n%s\n%s", FingerprintVersion, form, r.cos[key], r.rest[key], b)))
		return hex.EncodeToString(h[:16])
	}
	for i, it := range c.items {
		key := it.Kind + " " + fold(it.Name)
		if !it.InUpload && it.InProject && it.Kind == "module" && !c.o.disagree[key] {
			// a module only the project holds (an export with no modules, and
			// the Local module the writer gives every project): the upload's
			// side is that it has none, so a base can record that it differed
			// so at the import, and a change of either side since is one
			if ps := sum(pr, pb, key); ps != "" {
				c.items[i].UploadSum, c.items[i].ProjectSum = AbsentSum, ps
			}
			continue
		}
		if !it.InUpload || !it.InProject || it.Kind == "routine" && !strings.HasPrefix(key, "routine aoi:") || c.o.disagree[key] {
			continue
		}
		c.items[i].UploadSum, c.items[i].ProjectSum = sum(up, ub, key), sum(pr, pb, key)
		// A body the project now sends as its own text, whose older text (the
		// tree's) an older naut recorded in the base: the fingerprint of the
		// project's side as that naut took it.
		if old, ok := c.o.older[strings.TrimPrefix(key, "routine ")]; ok && strings.HasPrefix(key, "routine aoi:") && c.items[i].ProjectSum != "" {
			if b, why := routineBody(&l5x.Routine{Type: "ST", Text: old}); why == "" {
				c.items[i].OlderProjectSum = sumWith(pr, pb, key, b)
			}
		}
	}
}
