package importer

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A controller-scoped Add-On Instruction instance that several routines
// name, and one of them calls, is a nautilus global instance: a state tag
// of the block's type, declared VAR_EXTERNAL by the caller and every
// reader (lang/st/globalinst.go). The caller may use any member; the
// others read it and write its inputs.

// aoiShare is what the export's routines do with such an instance.
type aoiShare struct {
	global  bool
	callers []*l5x.Routine
	// held are the inputs the calls pass the instance's own parameter for
	// (noteHeld), which the tag's init: carries.
	held map[string]bool
}

// globalAOI reports the share of f when it is a global instance for the
// routine of sc, else nil.
func (im *importer) globalAOI(sc *scope, f *found) *aoiShare {
	if s := im.sharedAOI(sc, f); s != nil && s.global {
		return s
	}
	return nil
}

// sharedAOI is the analysis of a controller-scoped block instance that
// routines other than sc's also name, or nil for anything else.
func (im *importer) sharedAOI(sc *scope, f *found) *aoiShare {
	if sc == nil || sc.routine == nil || f == nil || f.tag == nil || f.dims != "" ||
		f.tag.AliasFor != "" || im.ctrl[strings.ToLower(f.tag.Name)] != f.tag {
		return nil
	}
	a := im.aois[strings.ToLower(f.dtype)]
	if a == nil || writer.IsPIDTwin(a) || (im.pidTwin != nil && strings.EqualFold(a.Name, im.pidTwin.Name)) {
		return nil
	}
	if !im.namedElsewhere(sc, f) {
		return nil
	}
	k := strings.ToLower(f.tag.Name)
	if s := im.shares[k]; s != nil {
		return s
	}
	s := im.analyzeShare(f.tag, a)
	if im.shares == nil {
		im.shares = map[string]*aoiShare{}
	}
	im.shares[k] = s
	return s
}

// analyzeShare counts the routines that call t, from their parsed logic.
// Anything that leaves a caller possibly unseen keeps the instance
// refused: any source-protected logic (it may call it), a routine this
// cannot read, a caller --program left out, an alias of
// the tag, and the whole instance handed to a block (which may call it).
// An FBD caller is refused too: its call's settings are lowered into the
// program's own declaration.
func (im *importer) analyzeShare(t *l5x.Tag, a *l5x.AddOnInstruction) *aoiShare {
	s := &aoiShare{held: map[string]bool{}}
	unknown, protected := false, len(im.file.Controller.EncodedPrograms) > 0
	name := strings.ToLower(t.Name)
	re := regexp.MustCompile(`(^|[^a-z0-9_.])` + regexp.QuoteMeta(name) + `($|[^a-z0-9_])`)
	aliases := func(tags []*l5x.Tag) bool {
		return slices.ContainsFunc(tags, func(o *l5x.Tag) bool {
			return o.AliasFor != "" && strings.EqualFold(baseOf(o.AliasFor), t.Name)
		})
	}
	unknown = aliases(im.file.Controller.Tags)
	for _, p := range im.file.Controller.Programs {
		protected = protected || len(p.EncodedRoutines) > 0
		if slices.ContainsFunc(p.Tags, func(o *l5x.Tag) bool { return strings.EqualFold(o.Name, t.Name) }) {
			continue // the program's own tag of that name
		}
		unknown = unknown || aliases(p.Tags)
		for _, r := range p.Routines {
			if !re.MatchString(im.textOf(r)) {
				continue
			}
			calls := false
			switch r.Type {
			case "RLL":
				for _, rg := range r.Rungs {
					terms, err := l5x.ParseRung(rg.Text)
					if err != nil {
						unknown = unknown || re.MatchString(strings.ToLower(rg.Text))
						continue
					}
					walkTerms(terms, func(in *l5x.Instr) {
						b := im.aois[strings.ToLower(in.Mnemonic)]
						if b == nil {
							return
						}
						for i, arg := range in.Args {
							if !strings.EqualFold(arg, t.Name) {
								continue
							}
							if i > 0 || b != a {
								unknown = true
								continue
							}
							calls = true
							for _, pr := range a.Parameters {
								if pr.Usage == "Input" && slices.ContainsFunc(in.Args[1:], func(v string) bool { return ownParam(v, name, &pr) }) {
									s.held[strings.ToLower(pr.Name)] = true
								}
							}
						}
					})
				}
			case "ST":
				rw := &stRewrite{im: im, sc: &scope{}}
				rw.noteHeld(r.Text)
				maps.Copy(s.held, rw.sc.held[name])
				toks, _ := tokens(r.Text)
				for i, tk := range toks {
					if !strings.EqualFold(tk.Literal, t.Name) || (i > 0 && toks[i-1].Type == st.TokenDot) {
						continue
					}
					if i+1 < len(toks) && toks[i+1].Type == st.TokenDot {
						continue // a member
					}
					if i >= 2 && toks[i-1].Type == st.TokenLParen && strings.EqualFold(toks[i-2].Literal, a.Name) {
						calls = true
					} else {
						unknown = true
					}
				}
			case "FBD":
				body, err := l5x.ParseFBD(r)
				if err != nil {
					unknown = true
					break
				}
				for _, sh := range body.Sheets {
					for _, el := range sh.Elements {
						if strings.EqualFold(el.Operand, t.Name) {
							unknown = true // the call, or the whole instance wired on
						}
					}
				}
			default:
				unknown = true
			}
			if calls {
				s.callers = append(s.callers, r)
				unknown = unknown || (len(im.selected) > 0 && !im.selected[strings.ToLower(p.Name)])
			}
		}
	}
	s.global = !unknown && !protected && len(s.callers) <= 1
	return s
}

// sharedWrite refuses a routine that is not the caller of a global
// instance writing anything of it but an input.
func (im *importer) sharedWrite(sc *scope, operand string) *refusal {
	base := baseOf(operand)
	f := sc.lookup(base)
	s := im.globalAOI(sc, f)
	if s == nil || slices.Contains(s.callers, sc.routine) {
		return nil
	}
	who := "no routine calls it"
	if len(s.callers) == 1 {
		who = "only routine " + routineName(s.callers[0]) + ", which calls it, may"
	}
	rest := operand[len(base):]
	if rest == "" {
		return refuse("shared-instance", "%s is used whole outside the routine that calls it (%s); a nautilus instance's members are what others use", f.tag.Name, who)
	}
	member, _, _ := strings.Cut(strings.TrimPrefix(rest, "."), ".")
	for _, pr := range im.aois[strings.ToLower(f.dtype)].Parameters {
		if strings.EqualFold(pr.Name, member) && pr.Usage == "Input" {
			return nil
		}
	}
	if len(s.callers) == 0 {
		return refuse("shared-instance", "%s writes what is not an input of %s, and no routine calls it", operand, f.tag.Name)
	}
	return refuse("shared-instance", "%s writes what is not an input of %s; %s", operand, f.tag.Name, who)
}

// sharedRung is sharedWrite over a rung: what it stores into, and any
// operand that is a whole global instance.
func (rt *routine) sharedRung(terms []l5x.Term) (err *refusal) {
	walkTerms(terms, func(in *l5x.Instr) {
		stores := rt.stores(in)
		for _, arg := range in.Args {
			if err == nil && (arg == baseOf(arg) || slices.Contains(stores, arg)) {
				err = rt.im.sharedWrite(rt.sc, arg)
			}
		}
	})
	return err
}

// stSharedWrite is sharedWrite over what an ST routine stores into name: its
// assignments, and a call's Output and InOut operands.
func (im *importer) stSharedWrite(sc *scope, text, name string) *refusal {
	toks, offs := tokens(text)
	for i := 0; i+1 < len(toks); i++ {
		a := im.aois[strings.ToLower(toks[i].Literal)]
		end := closing(toks, i+1)
		if a == nil || toks[i+1].Type != st.TokenLParen || end < 0 {
			continue
		}
		args, params := splitArgs(text, toks, offs, i+1, end), a.CallParams()
		for j := 1; j < len(args) && j <= len(params); j++ {
			if params[j-1].Usage != "Input" && strings.EqualFold(baseOf(args[j]), name) {
				if err := im.sharedWrite(sc, args[j]); err != nil {
					return err
				}
			}
		}
	}
	for i, tk := range toks {
		if !strings.EqualFold(tk.Literal, name) || (i > 0 && toks[i-1].Type == st.TokenDot) {
			continue
		}
		depth := 0
		for j := i + 1; j < len(toks); j++ {
			switch toks[j].Type {
			case st.TokenLBracket:
				depth++
			case st.TokenRBracket:
				depth--
			case st.TokenDot, st.TokenIdent, st.TokenInt:
			case st.TokenAssign:
				if depth == 0 {
					if err := im.sharedWrite(sc, strings.TrimSpace(text[offs[i]:offs[j]])); err != nil {
						return err
					}
				}
			}
			if depth == 0 && toks[j].Type != st.TokenDot && toks[j].Type != st.TokenIdent &&
				toks[j].Type != st.TokenInt && toks[j].Type != st.TokenRBracket {
				break
			}
		}
	}
	return nil
}

// routineName is Program/Routine.
func routineName(r *l5x.Routine) string { return r.Owner + "/" + r.Name }

// sharedRefusal is the refusal for an operand naming a shared instance.
func (im *importer) sharedRefusal(sc *scope, f *found) *refusal {
	if s := im.sharedAOI(sc, f); s != nil && len(s.callers) > 1 {
		names := make([]string, len(s.callers))
		for i, r := range s.callers {
			names[i] = routineName(r)
		}
		all := "both"
		if len(names) > 2 {
			all = "all"
		}
		last := len(names) - 1
		return refuse("shared-instance", "%s is an Add-On Instruction instance routines %s and %s %s call; a nautilus instance has one caller (call it from one routine and read it in the others)",
			f.tag.Name, strings.Join(names[:last], ", "), names[last], all)
	}
	return sharedRefusal(f)
}

// declareGlobal declares a global instance where a routine names it: the
// tag file holds it (with its init:), and it is written back as the
// controller tag it is.
func (im *importer) declareGlobal(p *pou, f *found, typ string) {
	im.external[strings.ToLower(f.tag.Name)] = true
	p.declare(decl{Name: f.name, Type: typ, Section: "VAR_EXTERNAL"})
}
