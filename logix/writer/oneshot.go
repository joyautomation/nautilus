package writer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// carriedOneShot reads a rung whose coils are an edge coil and the plain
// coil on the storage bit an import carried (pragma.OneShots):
// ( P q ) ( st ) is OSR(st,q), ( N q ) ( st ) is OSF(st,q). Both write st
// with the rung condition, and q TRUE for the one scan of its edge. The
// pair folds only when the rung's header names st for that instruction,
// and only as the rung's only coils, where the one-shot sees exactly the
// rung condition; any other ( P q ) ( st ) is written as the coils it is.
func carriedOneShot(coils []ld.Element, header string) (instr string, edge, storage ld.Element, ok bool) {
	if len(coils) != 2 || coils[1].Mode != "" || coils[1].Kind != "coil" || coils[0].Kind != "coil" {
		return "", ld.Element{}, ld.Element{}, false
	}
	switch coils[0].Mode {
	case "P":
		instr = "OSR"
	case "N":
		instr = "OSF"
	default:
		return "", ld.Element{}, ld.Element{}, false
	}
	if norm(coils[0].Ref) == norm(coils[1].Ref) {
		// ( P x ) ( x ): no one-shot has one bit for both
		return "", ld.Element{}, ld.Element{}, false
	}
	for _, s := range pragma.OneShots(header) {
		if s.Instr == instr && norm(s.Storage) == norm(coils[1].Ref) {
			return instr, coils[0], coils[1], true
		}
	}
	return "", ld.Element{}, ld.Element{}, false
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }

// secondWriter names another write of st in self's POU, "" for none: a
// coil (any mode) on st or on the tag or element it is in, an assignment
// to one, a block's output bound to one, a user block given one, or a
// rung kept as Logix text that names the tag. The import carried the
// one-shot only where nothing else wrote its storage bit; a write added
// since parts the two: Logix's one-shot reads st, nautilus's edge coil
// keeps its own memory. Another bit of the very element st is in (flags.1
// beside flags.0) is another bit.
func secondWriter(m *ld.Model, self ld.Rung, st string) string {
	ns := norm(st)
	root := refRoot(ns)
	writes := func(target string) bool {
		nt := norm(target)
		if refRoot(nt) != root {
			return false
		}
		it, is := strings.LastIndexByte(nt, '.'), strings.LastIndexByte(ns, '.')
		otherBit := it > 0 && is > 0 && nt != ns && nt[:it] == ns[:is] && !varIdx.MatchString(ns[:is])
		return !otherBit
	}
	for _, r := range m.Rungs {
		if r.POU != self.POU {
			continue
		}
		where := fmt.Sprintf("rung %s", r.Name)
		if r.Verbatim != nil {
			if verbatimWrites(r.Verbatim, root, writes) {
				return where + " (kept as Logix text)"
			}
			continue
		}
		own := r.Line == self.Line // the storage coil itself is one write
		var found string
		r.EachCoil(func(e ld.Element) {
			if found != "" || e.Ref == "" || !writes(e.Ref) {
				return
			}
			if own && e.Mode == "" && norm(e.Ref) == ns {
				own = false
				return
			}
			found = fmt.Sprintf("( %s )", strings.TrimSpace(e.Mode+" "+e.Ref))
		})
		var walk func([]ld.Element)
		walk = func(elems []ld.Element) {
			for _, e := range elems {
				if found != "" {
					return
				}
				switch e.Kind {
				case "assign":
					for _, a := range strings.Split(e.Text, ";") {
						if lhs, _, ok := strings.Cut(a, ":="); ok && writes(strings.TrimSpace(lhs)) {
							found = "the assignment " + strings.TrimSpace(a)
						}
					}
				case "fb":
					for _, o := range outBinding.FindAllStringSubmatch(e.Args, -1) {
						if writes(o[2]) {
							found = fmt.Sprintf("%s:%s's output %s => %s", e.Inst, e.Type, o[1], strings.TrimSpace(o[2]))
						}
					}
					if found == "" && !fbcatalog.IsStandard(e.Type) && regexp.MustCompile(`(?i)(^|[^a-z0-9_.])`+regexp.QuoteMeta(root)+`($|[^a-z0-9_])`).MatchString(e.Args) {
						found = fmt.Sprintf("%s:%s, which is given %s", e.Inst, e.Type, root)
					}
				}
				for _, leg := range e.Legs {
					walk(leg)
				}
			}
		}
		walk(r.Elements)
		if found != "" {
			return found + " on " + where
		}
	}
	return ""
}

// verbatimWrites reports whether a rung kept as Logix text may write the
// tag root through an operand writes accepts: an instruction other than a
// contact names it (the importer's own rule, importer storageShared). Its
// text names tags by their nautilus names. Text that names root and does
// not parse counts as a write.
func verbatimWrites(v *ld.Verbatim, root string, writes func(string) bool) bool {
	word := regexp.MustCompile(`(?i)(^|[^a-z0-9_.])` + regexp.QuoteMeta(root) + `($|[^a-z0-9_])`)
	if !word.MatchString(v.Text) {
		return false
	}
	terms, err := l5x.ParseRung(strings.TrimSuffix(strings.TrimSpace(v.Text), ";") + ";")
	if err != nil {
		return true
	}
	found := false
	var walk func([]l5x.Term)
	walk = func(ts []l5x.Term) {
		for _, tm := range ts {
			if in := tm.Instr; in != nil && !strings.EqualFold(in.Mnemonic, "XIC") && !strings.EqualFold(in.Mnemonic, "XIO") {
				for _, a := range in.Args {
					// an operand that is an expression may write any tag it names
					found = found || word.MatchString(a) && (!refOnly.MatchString(strings.TrimSpace(a)) || writes(a))
				}
			}
			for _, leg := range tm.Legs {
				walk(leg)
			}
		}
	}
	walk(terms)
	return found
}

// refOnly is an operand that is one reference: tag, member, bit, literal
// index.
var refOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+|\[[0-9, ]+\])*$`)

// refRoot is a normalised reference's tag: flags of flags.0, words of
// words[1].0.
func refRoot(n string) string {
	if i := strings.IndexAny(n, ".["); i >= 0 {
		return n[:i]
	}
	return n
}

var (
	outBinding = regexp.MustCompile(`(\w+)\s*=>\s*([^,()]+)`)
	// varIdx is an index that is not a literal: [i], [n+1].
	varIdx = regexp.MustCompile(`\[[^\]]*[^0-9,\]][^\]]*\]`)
)
