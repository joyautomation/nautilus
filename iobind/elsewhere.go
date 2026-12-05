package iobind

import (
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/lang/ir"
)

// elsewhere resolves a row bound elsewhere, at: X.PATH (design §3.3): X is
// a devices: row or a wiring instance, which keeps its own binding. The
// row is held to the member: it exists (IO002) and is field I/O, read for
// an input and written for an output, of the row's type (IO003); its tag:,
// if given, is the one a program uses for it (IO007). The kind comes from
// the member when the row gives none: an output when the point is written
// (a writable point's read-back is its command's signal), else an input;
// a DI or DO when it is BOOL. No tag is declared, since X declares it.
func (r *resolver) elsewhere(s *iolist.Signal, i int) (Bound, bool) {
	ok := r.inPlant(s)
	x, path, _ := strings.Cut(s.At, ".")
	var b Bound
	found := false
	if r.env.Member != nil {
		b, found = r.env.Member(x, path)
	}
	if !found {
		r.add(s.Line, "IO002", "signal %s: at: %s: %s is no module, devices: row or wiring instance", s.Signal, s.At, x)
		return Bound{}, false
	}
	if b.Member == "" {
		r.add(s.Line, "IO002", "signal %s: at: %s: the %s has no member %s%s", s.Signal, s.At, b.What, path, iolist.Nearest(path, b.Members))
		return Bound{}, false
	}
	if b.NotIO != "" {
		r.add(s.Line, "IO003", "signal %s: at: %s is %s, not field I/O: a row lists a signal the field delivers or receives", s.Signal, s.At, b.NotIO)
		return Bound{}, false
	}
	kind := s.Kind
	if kind == "" {
		switch {
		case b.Type == "":
			r.add(s.Line, "IO003", "signal %s: at: %s is not an elementary value, so give kind: (DI, DO, AI or AO)", s.Signal, s.At)
			return Bound{}, false
		case b.Command != "" && b.Type == "BOOL":
			kind = iolist.DO
		case b.Command != "":
			kind = iolist.AO
		case b.Type == "BOOL":
			kind = iolist.DI
		default:
			kind = iolist.AI
		}
	}
	input := kind == iolist.DI || kind == iolist.AI
	switch {
	case input && b.Read == "":
		r.add(s.Line, "IO003", "signal %s: kind %s, and %s is written only (a command), never read from the field: the row is %s", s.Signal, kind, b.Member, outputOf(kind))
		return Bound{}, false
	case !input && b.Command == "":
		r.add(s.Line, "IO003", "signal %s: kind %s, and %s is read from the field, never written: the row is %s", s.Signal, kind, b.Member, inputOf(kind))
		return Bound{}, false
	case b.Type != "" && (kind == iolist.DI || kind == iolist.DO) != (b.Type == "BOOL"):
		r.add(s.Line, "IO003", "signal %s: kind %s, and %s is %s", s.Signal, kind, b.Member, b.Type)
		return Bound{}, false
	case s.Type != "" && !strings.EqualFold(s.Type, b.Type):
		r.add(s.Line, "IO003", "signal %s: type %s, and %s is %s: give its type, or none", s.Signal, s.Type, b.Member, typeOr(b.Type))
		return Bound{}, false
	}
	if s.Kind == "" {
		// iolist checked fail: only against a given kind.
		if msg := iolist.FailFits(s, kind); msg != "" {
			r.add(s.Line, "IO003", "signal %s: %s (%s is %s %s)", s.Signal, msg, b.Member, an(kind), kind)
			return Bound{}, false
		}
	}
	tag := b.Read
	if !input {
		tag = b.Command
	}
	if s.Tag != "" && !ir.SameName(s.Tag, tag) {
		r.add(s.Line, "IO007", "signal %s: tag: %s, and a program %s %s as %s: a row bound elsewhere takes the name what binds it gives (drop tag:, or write tag: %s)", s.Signal, s.Tag, verbOf(input), b.Member, tag, tag)
		return Bound{}, false
	}
	if !ok {
		return Bound{}, false
	}
	r.set.tag[i] = tag
	r.set.kind[i] = kind
	r.set.bound[i] = &b
	return b, true
}

// BoundElsewhere is how many rows are bound elsewhere (§3.3).
func (s *Set) BoundElsewhere() int {
	n := 0
	for _, b := range s.bound {
		if b != nil {
			n++
		}
	}
	return n
}

func outputOf(kind string) string {
	if kind == iolist.DI {
		return "a DO"
	}
	return "an AO"
}

func inputOf(kind string) string {
	if kind == iolist.DO {
		return "a DI"
	}
	return "an AI"
}

func verbOf(input bool) string {
	if input {
		return "reads"
	}
	return "writes"
}

func typeOr(t string) string {
	if t == "" {
		return "not an elementary type"
	}
	return t
}
