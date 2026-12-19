package writer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// A one-shot of a whole condition. Logix puts an ONS anywhere on a rung,
// and it fires when the power that reaches it rises; nautilus's edge
// contact sees one tag. What sees the rung's power is the IEC edge block,
// and the header names the storage bit it runs on there:
//
//	RUNG r4 (* @logix ONS Os1_trig=Os1 *)
//	  A B Os1_trig:R_TRIG() { N := 1 }
//
// is XIC(A)XIC(B)ONS(Os1)MOVE(1,N). The instance is nautilus's alone: it
// keeps the edge memory there, as Os1 does on the controller, so it is no
// tag of the project (declare), and nothing but its one call may name it.

// pulseType is the block an ONS of a whole condition is.
const pulseType = "R_TRIG"

// pulseInstance reports whether v is the instance of a marked one-shot: an
// R_TRIG VAR of a ladder program or block whose call on some rung has its
// storage bit named in that rung's header. It has no Logix tag. Any other
// R_TRIG has no Logix form, and the type check says so.
func (lw *lowered) pulseInstance(v ld.VarDecl) bool {
	if lw.st || !strings.EqualFold(v.Section, "VAR") || !strings.EqualFold(strings.TrimSpace(v.Type), pulseType) {
		return false
	}
	for _, r := range lw.model.Rungs {
		if strings.EqualFold(r.POU, v.POU) && pulseMarked(r, v.Name) && callsOf(r.Elements, norm(v.Name)) > 0 {
			return true
		}
	}
	return false
}

// pulseMarked reports whether r's header names a storage bit for inst.
func pulseMarked(r ld.Rung, inst string) bool {
	for _, s := range oneShotsNaming(r.Comment, norm(inst)) {
		if s.Instr == "ONS" && norm(s.Edge) == norm(inst) {
			return true
		}
	}
	return false
}

// callsOf counts the calls of inst (as norm gives it) among elems,
// branches included.
func callsOf(elems []ld.Element, inst string) int {
	n := 0
	for _, e := range elems {
		if e.Kind == "fb" && hasFold(e.Inst, inst) && norm(e.Inst) == inst {
			n++
		}
		for _, leg := range e.Legs {
			n += callsOf(leg, inst)
		}
	}
	return n
}

// pulse writes the call e of a marked R_TRIG as the ONS on the storage bit
// the header names. parts is the rung so far; top and atRail are where the
// call sits. Only the shape an import makes is written: on the rung itself,
// behind a condition, with something to drive, and the rung's one one-shot
// (a user block behind it is refused where it is called, rung.go).
func (c *rungCtx) pulse(e ld.Element, parts []string, top, atRail bool) (string, bool) {
	st, ok := c.takeONS(pulseType, e.Inst)
	if !ok || st == "" {
		return "", false // refused by takeONS, or a second call of it: below
	}
	bad := func(format string, a ...any) (string, bool) {
		c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "%s:%s: "+format, append([]any{e.Inst, e.Type}, a...)...)
		return "", false
	}
	if v, declared := c.lw.vars[strings.ToLower(e.Inst)]; !declared || !c.lw.pulseInstance(v) {
		return bad("a one-shot's instance is declared in this program or block: VAR %s : R_TRIG; END_VAR", e.Inst)
	}
	if strings.TrimSpace(e.Args) != "" {
		return bad("the rung's power drives CLK and leaves from Q, as an ONS's does; don't bind a pin")
	}
	if !top {
		return bad("a one-shot of a whole condition inside a branch leg is not written; put it on the rung itself, or end a rung of its own in ( P x ) and read x in the leg")
	}
	if !c.stopsPower(parts) {
		return bad("nothing ahead of it on the rung can be false: Logix's ONS would never fire, and nautilus's would on the first scan; put the condition ahead of it")
	}
	if atRail {
		return bad("it ends the rung and drives nothing: Logix wants an output instruction at the right rail; put a coil or an assignment after it")
	}
	if other := otherOneShot(c.r, e.Inst); other != "" {
		return bad("%s is a second one-shot on the rung; give one of them a rung of its own", other)
	}
	if w := namedBeside(c.lw.model, c.r, e.Inst); w != "" {
		return bad("%s also names %s: the controller has no tag for it, only the storage bit %s, which holds the condition and not the pulse; read the pulse from a coil on this rung", w, e.Inst, st)
	}
	return "ONS(" + st + ")", true
}

// otherOneShot names a one-shot on r beside the call of inst, "" for none:
// an edge contact, an edge coil, or a call of another edge block.
func otherOneShot(r ld.Rung, inst string) string {
	found := ""
	note := func(e ld.Element) {
		if found != "" {
			return
		}
		switch {
		case e.Kind == "edge":
			found = elemText(e)
		case e.Kind == "coil" && (e.Mode == "P" || e.Mode == "N"):
			found = "( " + e.Mode + " " + e.Ref + " )"
		case e.Kind == "fb" && strings.EqualFold(e.Type, pulseType) && norm(e.Inst) != norm(inst):
			found = e.Inst + ":" + e.Type
		}
	}
	var walk func([]ld.Element)
	walk = func(elems []ld.Element) {
		for _, e := range elems {
			note(e)
			for _, leg := range e.Legs {
				walk(leg)
			}
		}
	}
	walk(r.Elements)
	r.EachCoil(note)
	return found
}

// namedBeside says where self's POU names inst beside its one call on
// self: a pin read (inst.Q), a second call, a rung kept as Logix text. ""
// for nowhere.
func namedBeside(m *ld.Model, self ld.Rung, inst string) string {
	names, key := namer(inst), norm(inst)
	for _, r := range m.Rungs {
		if r.POU != self.POU {
			continue
		}
		where := "rung " + r.Name
		if r.Verbatim != nil {
			if names(r.Verbatim.Text) {
				return where + " (kept as Logix text)"
			}
			continue
		}
		calls := callsOf(r.Elements, key)
		if r.Line == self.Line {
			calls--
		}
		if calls > 0 {
			return "a second call on " + where
		}
		found := false
		var walk func([]ld.Element)
		walk = func(elems []ld.Element) {
			for _, e := range elems {
				found = found || names(e.Ref) || names(e.Args) || names(e.Text)
				for _, leg := range e.Legs {
					walk(leg)
				}
			}
		}
		walk(r.Elements)
		r.EachCoil(func(e ld.Element) { found = found || names(e.Ref) })
		if found {
			return where
		}
	}
	return ""
}

// pulseAlt is what to write instead of an R_TRIG no header names a storage
// bit for.
func pulseAlt(inst string) string {
	return "write the edge of one tag as +Name; for a one-shot of the rung's whole condition, declare " + inst + " VAR and name the BOOL the controller's ONS stores it in on the rung's header: (* @logix ONS " + inst + "=<storage bit> *)"
}
