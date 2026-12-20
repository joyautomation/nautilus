package deploy

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

// An input the source leaves out, on a controller that was passed a literal
// for it (#1977).
//
// The writer spells an unbound input of an Add-On Instruction call as the
// instance's own parameter, which keeps its value. Before #1977 a ladder
// call was written with the literal 0 there, and the controller stored that
// 0 on every scan. The new rung keeps whatever is stored, so the old rung's
// literal would stand for good: a download keeps the controller's values
// (PlanValues) and an online edit writes none.
//
// A literal a rung stored on every scan is the old program's, not the
// plant's. So a one-program download sends the project's value in its place,
// only when that is certain: every running call of the instance passes the
// same literal there, one of them is scanned every scan (steadyRoutines),
// the stored value is that literal, and the parameter's type is the same.
// Anything else is kept and named, as it is wherever no tag data is written.

// heldInput is one input whose value on the controller is a running rung's
// literal's doing, or may be, while the project's rung keeps it.
type heldInput struct {
	key, label string // the instance's tag (tagKey), "Program.Tag.Param"
	param      string
	// stored and want are the controller's value and the project's, in
	// Decorated spelling.
	stored, want string
	// sets is what the running logic does to the input, for stays.
	sets string
	// served is the input's name in naut logix serve, which a write takes;
	// "" when another tag of the controller may have that name there.
	served string
	// keep is why a download leaves the stored value ("" for one it does
	// not leave).
	keep string
}

func (h heldInput) taken() string {
	return fmt.Sprintf("%s: %s → %s: the running rung passes a literal %s there, and the project's leaves the input at its own value", h.label, h.stored, h.want, h.stored)
}

func (h heldInput) kept() string {
	return fmt.Sprintf("%s stays at the controller's %s, not the project's %s: %s; %s to change it", h.label, h.stored, h.want, h.keep, h.write())
}

// write is how to set the value.
func (h heldInput) write() string {
	if h.served == "" {
		return "write the value"
	}
	return "write the value (" + h.served + " in naut logix serve)"
}

// stays is the line of a write that leaves every tag's data alone. what
// says why, with a %s for how to set the value.
func (h heldInput) stays(what string) string {
	return fmt.Sprintf("%s stays at the controller's %s, not the project's %s: %s, the new one leaves the input at its own value, and "+what, h.label, h.stored, h.want, h.sets, h.write())
}

// After the edit the running rung passes no literal, so a later download
// has nothing to tell the value by and keeps it: the order matters.
const onlineWritesNoData = "an online edit writes no tag data (and a later download keeps the value too): %s, or download instead of editing online"

// onlineWroteNoData is onlineWritesNoData once the edit was sent.
const onlineWroteNoData = "an online edit writes no tag data: %s; a download no longer sets it"

// stayLines is stays for each of hs.
func stayLines(hs []heldInput, what string) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.stays(what))
	}
	return out
}

// heldInputs lists, in tag order, the inputs of have's (the controller's)
// Add-On Instruction instances that a running ladder call passes a literal
// for (or passes nothing that reads), every ladder call in project leaves at
// their own value, and that hold another value than the project's. project is
// the whole written program: an online edit's own document carries no tag
// data.
func heldInputs(have, project *l5x.File) []heldInput {
	ctl, served := map[string]*l5x.Tag{}, map[string]int{}
	for _, t := range scopedTags(have) {
		ctl[t.key] = t.tag
		served[eip.Ident(tagName(t.tag))]++
	}
	var out []heldInput
	for _, pt := range scopedTags(project) {
		c, a := ctl[pt.key], aoiOf(project, pt.tag.DataType)
		if c == nil || a == nil || !strings.EqualFold(c.DataType, pt.tag.DataType) || dims(c.Dimensions) != "" {
			continue
		}
		was, now := inputOperands(have, c), inputOperands(project, pt.tag)
		for i := range a.Parameters {
			p := &a.Parameters[i]
			k := strings.ToLower(p.Name)
			if p.Usage != "Input" || !allOf(now.by[k], func(v string) bool { return strings.EqualFold(v, pt.tag.Name+"."+p.Name) }) {
				continue
			}
			ops, first, sets := was.by[k], "", "the running rung passes a literal there"
			if len(ops) > 0 {
				first = ops[0]
			}
			if len(ops) == 0 && was.other {
				sets = "what the running logic passes there does not read"
			} else if !slices.ContainsFunc(ops, literalRe.MatchString) {
				continue
			}
			want, ok := inputValue(pt.tag.Value, p.Name)
			if !ok {
				continue
			}
			stored, read := inputValue(c.Value, p.Name)
			isReal := strings.EqualFold(p.DataType, "REAL")
			if read && same(stored, want, isReal) {
				continue
			}
			typ := aoiParamType(have, c.DataType, p.Name)
			h := heldInput{key: pt.key, label: tagName(pt.tag) + "." + p.Name, param: p.Name, stored: "value", want: spell(want, p.DataType), sets: sets}
			if id := eip.Ident(tagName(c)); served[id] == 1 {
				h.served = id + "." + p.Name
			}
			lit, litErr := strconv.ParseFloat(first, 64)
			if read {
				h.stored = spell(stored, p.DataType)
			}
			switch {
			case !read:
				h.keep = "the controller's export does not state the value"
			case !strings.EqualFold(typ, p.DataType):
				h.keep = "its type changed, " + typ + " → " + p.DataType
			case len(ops) == 0:
				h.keep = sets
			case was.other || now.other:
				h.keep = "the logic also uses the instance other than in a ladder call of its own"
			case !allOf(ops, func(v string) bool { return v == first }):
				h.keep = "the running calls of the instance pass it different values (" + strings.Join(slices.Compact(slices.Clone(ops)), ", ") + ")"
			case litErr != nil || !same(stored, lit, isReal):
				h.keep = "the running rung passes a literal " + first + ", so something else wrote it"
			case !was.steady:
				h.keep = "the running call may not be scanned every scan"
			}
			out = append(out, h)
		}
	}
	return out
}

// heldStays is stayLines of the ladder routines the plan sends: a write of
// a recorded project leaves the controller's tag data, online or not.
func (p *OntoPlan) heldStays(what string) []string {
	have, err := l5x.Parse(p.in.Upload)
	if err != nil {
		return nil // the plan parsed it: not reached
	}
	var out []string
	for _, pc := range p.in.Pieces {
		if pc.Part != diff.PartAll {
			continue
		}
		f, err := l5x.Parse(pc.XML)
		if err != nil || f.Controller == nil {
			continue
		}
		for _, pr := range f.Controller.Programs {
			pr.Routines = slices.DeleteFunc(pr.Routines, func(r *l5x.Routine) bool {
				return p.bodies[strings.ToLower(pr.Name+"/"+r.Name)] == nil
			})
		}
		for _, l := range stayLines(heldInputs(have, f), what) {
			if !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
	}
	return out
}

var literalRe = regexp.MustCompile(`^[+-]?[0-9.]`)

// operands are what a file's ladder calls of one instance pass each of its
// inputs, by lower-cased name.
type operands struct {
	by map[string][]string
	// other: something but a ladder call of its own names the instance
	// whole (an ST or FBD call, an InOut argument, an alias), so what is
	// passed to its inputs is not all here.
	other bool
	// steady: one of the calls is scanned every scan.
	steady bool
}

func inputOperands(f *l5x.File, t *l5x.Tag) operands {
	out := operands{by: map[string][]string{}}
	a := aoiOf(f, t.DataType)
	if a == nil {
		return out
	}
	for _, o := range scopedTags(f) {
		out.other = out.other || o.tag.TagType == "Alias" && strings.EqualFold(o.tag.AliasFor, t.Name)
	}
	for _, pr := range f.Controller.Programs {
		if t.Scope != "" && !strings.EqualFold(pr.Name, t.Scope) ||
			t.Scope == "" && slices.ContainsFunc(pr.Tags, func(o *l5x.Tag) bool { return strings.EqualFold(o.Name, t.Name) }) {
			continue // the name is another tag's there
		}
		out.scan(a, t.Name, pr.Routines, steadyRoutines(f.Controller, pr))
	}
	return out
}

// scan adds what routines pass name, an instance of a, to out. steady are
// the routines, lower-cased, that run whole on every scan.
func (out *operands) scan(a *l5x.AddOnInstruction, name string, routines []*l5x.Routine, steady []string) {
	var inputs []string // "" for an Output or InOut, whose operand is not a value
	for _, p := range a.CallParams() {
		if p.Usage == "Input" {
			inputs = append(inputs, strings.ToLower(p.Name))
		} else {
			inputs = append(inputs, "")
		}
	}
	// An input with no operand: every call leaves it at its own value.
	left := func() {
		for _, p := range a.Parameters {
			if k := strings.ToLower(p.Name); p.Usage == "Input" && k != "enablein" && !slices.Contains(inputs, k) {
				out.by[k] = append(out.by[k], name+"."+p.Name)
			}
		}
	}
	quoted := regexp.QuoteMeta(name)
	whole := regexp.MustCompile(`(?i)([(,]\s*` + quoted + `\s*[,)]|Operand="` + quoted + `")`)
	ownCall := func(x *l5x.Instr) bool {
		return x != nil && strings.EqualFold(x.Mnemonic, a.Name) && len(x.Args) == len(inputs)+1 && strings.EqualFold(strings.TrimSpace(x.Args[0]), name)
	}
	var walk func([]l5x.Term)
	walk = func(ts []l5x.Term) {
		for _, x := range ts {
			for _, leg := range x.Legs {
				walk(leg)
			}
			if x.Instr == nil {
				continue
			}
			args := x.Instr.Args
			own := ownCall(x.Instr)
			if own {
				left()
			}
			for i, v := range args {
				v = strings.TrimSpace(v)
				if own && i > 0 && inputs[i-1] != "" {
					out.by[inputs[i-1]] = append(out.by[inputs[i-1]], v)
				} else if !own || i > 0 {
					out.other = out.other || strings.EqualFold(v, name)
				}
			}
		}
	}
	for _, r := range routines {
		if r.Type != "RLL" {
			out.other = out.other || whole.MatchString(r.Text) || whole.Match(r.Raw)
			continue
		}
		for _, g := range r.Rungs {
			ts, err := l5x.ParseRung(g.Text)
			if err != nil {
				out.other = out.other || whole.MatchString(g.Text)
				continue
			}
			walk(ts)
			out.steady = out.steady || len(ts) > 0 && ownCall(ts[0].Instr) && slices.Contains(steady, strings.ToLower(r.Name))
		}
	}
}

// steadyRoutines are pr's ladder routines, lower-cased, that are certain to
// run whole on every scan: the main routine, and one it calls by a JSR with
// nothing ahead of it on its rung. None when the program is not scheduled in
// a task that runs by itself. An instruction at the head of a rung there is
// scanned every scan with its rung true, and nothing else is claimed.
func steadyRoutines(c *l5x.Controller, pr *l5x.Program) []string {
	if pr.Disabled || !slices.ContainsFunc(c.Tasks, func(t *l5x.Task) bool {
		return !t.Inhibited && (t.Type == "CONTINUOUS" || t.Type == "PERIODIC") &&
			slices.ContainsFunc(t.Programs, func(n string) bool { return strings.EqualFold(n, pr.Name) })
	}) {
		return nil
	}
	heads, ok := rungHeads(pr, pr.MainRoutineName)
	if !ok {
		return nil
	}
	out := []string{strings.ToLower(pr.MainRoutineName)}
	for _, x := range heads {
		if strings.EqualFold(x.Mnemonic, "JSR") && len(x.Args) > 0 {
			sub := strings.TrimSpace(x.Args[0])
			if _, ok := rungHeads(pr, sub); ok {
				out = append(out, strings.ToLower(sub))
			}
		}
	}
	return out
}

// skipsRe are the instructions that can keep a rung of their routine from
// being scanned, or from being true.
var skipsRe = regexp.MustCompile(`(?i)\b(JMP|TND|MCR|RET|AFI)\b`)

// rungHeads are the instructions at the head of the rungs of pr's routine
// name (none of one that is not ladder). Not ok: no such routine, or one
// that may not run whole.
func rungHeads(pr *l5x.Program, name string) (out []*l5x.Instr, ok bool) {
	i := slices.IndexFunc(pr.Routines, func(r *l5x.Routine) bool { return strings.EqualFold(r.Name, name) })
	if i < 0 || pr.Routines[i].RLLBodies > 1 { // which body runs is not known
		return nil, false
	}
	for _, g := range pr.Routines[i].Rungs {
		ts, err := l5x.ParseRung(g.Text)
		if err != nil || g.Type != "N" || skipsRe.MatchString(g.Text) {
			return nil, false // g.Type: an edit not yet assembled
		}
		if len(ts) > 0 && ts[0].Instr != nil {
			out = append(out, ts[0].Instr)
		}
	}
	return out, true
}

// allOf says every one of vs is f, and that there is one.
func allOf(vs []string, f func(string) bool) bool {
	return len(vs) > 0 && !slices.ContainsFunc(vs, func(v string) bool { return !f(v) })
}

func inputValue(v any, name string) (float64, bool) {
	m, _ := v.(map[string]any)
	for k, x := range m {
		if strings.EqualFold(k, name) {
			return number(x)
		}
	}
	return 0, false
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case int64:
		return float64(x), x > -1<<53 && x < 1<<53 // exact as a float64
	case float64:
		return x, !math.IsNaN(x)
	}
	return 0, false
}

func same(a, b float64, real32 bool) bool {
	if real32 {
		return float32(a) == float32(b)
	}
	return a == b
}

// spell is v as Decorated data spells a parameter of type typ.
func spell(v float64, typ string) string {
	bits := 64
	switch strings.ToUpper(typ) {
	case "REAL":
		bits = 32
	case "LREAL":
	default:
		return strconv.FormatInt(int64(v), 10)
	}
	s := strconv.FormatFloat(v, 'f', -1, bits)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// setHeld puts the project's value of each of hs (one instance's) in data,
// the controller's, and returns hs as the download leaves them: an input
// whose place in the data is not certain is kept, with why.
func setHeld(data []byte, a *l5x.AddOnInstruction, hs []heldInput) ([]byte, []heldInput) {
	out := append([]heldInput{}, hs...)
	for i, h := range out {
		if h.keep != "" {
			continue
		}
		next, err := diff.SetInput(string(data), a, h.param, h.want)
		if err != nil {
			out[i].keep = "its place in the controller's data is not certain (" + err.Error() + ")"
			continue
		}
		data = []byte(next)
	}
	return data, out
}

// heldUnset reads the inputs a download set back from after, the
// controller's upload: a line for each that does not hold its value.
func (p *ValuePlan) heldUnset(after *l5x.File) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, h := range p.held {
		holds := func(t scoped) bool {
			got, ok := inputValue(t.tag.Value, h.param)
			return ok && t.key == h.key && spell(got, aoiParamType(after, t.tag.DataType, h.param)) == h.want
		}
		if !slices.ContainsFunc(scopedTags(after), holds) {
			out = append(out, fmt.Sprintf("%s: %s was sent, and the controller does not hold it", h.label, h.want))
		}
	}
	return out
}

func aoiParamType(f *l5x.File, aoi, param string) string {
	if a := aoiOf(f, aoi); a != nil {
		for _, p := range a.Parameters {
			if strings.EqualFold(p.Name, param) {
				return p.DataType
			}
		}
	}
	return ""
}

// An instance that is a local of another block (logix-stale-zero-nested).
//
// Before #1977 the holding block's ladder body passed it the literal too,
// and its value is in the holder's packed data alone: the Decorated form
// lists the holder's parameters, and LayoutOf refuses a nested instance,
// so naut can neither read nor set it. A download that keeps the holder
// whole keeps that value. The plan names it, for the instances it keeps
// whole: where the controller's body of the holding block passes a literal
// for the input, the project's leaves the input at its own value, and the
// literal is not the project's default for it. A holder whose locals start
// at the new definition (Fresh) or that is reset gets the project's value
// and no line.

// nestedHeld is a sentence for each such input of the blocks stored in a
// tag of type typ, without the tag: "Outer's local inner.Lim may hold 9, …".
func nestedHeld(have, project *l5x.File, typ string) []string {
	var out []string
	storedPairs(have, project, typ, func(ht, pt string) {
		ha, pa := aoiOf(have, ht), aoiOf(project, pt)
		if ha == nil || pa == nil {
			return
		}
		for _, l := range pa.LocalTags {
			i := slices.IndexFunc(ha.LocalTags, func(h *l5x.Tag) bool { return strings.EqualFold(h.Name, l.Name) })
			if i < 0 || dims(l.Dimensions) != "" {
				continue
			}
			hl := ha.LocalTags[i]
			b, hb := aoiOf(project, l.DataType), aoiOf(have, hl.DataType)
			if b == nil || hb == nil {
				continue
			}
			was, now := operands{by: map[string][]string{}}, operands{by: map[string][]string{}}
			was.scan(hb, hl.Name, ha.Routines, nil)
			now.scan(b, l.Name, pa.Routines, nil)
			for _, p := range b.Parameters {
				k := strings.ToLower(p.Name)
				if p.Usage != "Input" || !allOf(now.by[k], func(v string) bool { return strings.EqualFold(v, l.Name+"."+p.Name) }) ||
					writesMember(project, pa.Routines, l.Name, p.Name) {
					continue
				}
				// What the input starts at inside the holder: the holder's
				// own value for its local, where it states one, else the
				// block's default. A literal that is that value left nothing.
				want, ok := inputValue(l.Value, p.Name)
				if !ok {
					want, ok = number(p.Default)
				}
				lits := slices.Compact(slices.Sorted(slices.Values(slices.DeleteFunc(slices.Clone(was.by[k]), func(v string) bool {
					lit, err := strconv.ParseFloat(v, 64)
					return !literalRe.MatchString(v) || ok && err == nil && same(lit, want, strings.EqualFold(p.DataType, "REAL"))
				}))))
				if len(lits) == 0 {
					continue
				}
				w := "the project's value"
				if ok {
					w = "the project's " + spell(want, p.DataType)
				}
				what := "the literal"
				if len(lits) > 1 {
					what = "one of the literals"
				}
				out = append(out, fmt.Sprintf("%s's local %s.%s may hold %s, %s the controller's %s passes there, not %s: the project's %s leaves the input at its own value", pa.Name, l.Name, p.Name, strings.Join(lits, " or "), what, ha.Name, w, pa.Name))
			}
		}
	})
	return out
}

// writesMember says whether routines, a block's body in f, write member
// param of its local instance local on every scan of the body, so that the
// old value cannot outlast the first scan: in a ladder rung of its Logic
// routine, which holds no instruction that can skip a rung (skipsRe), an
// operand that names it, or the instance whole, where an OTE writes, or
// where the instruction at the head of the rung writes (rllWrites, or an
// Output or InOut of a block's call). The line comes once, so anything less
// sure counts as no write: an instruction naut does not know, a write
// behind a contact, a body it does not read.
func writesMember(f *l5x.File, routines []*l5x.Routine, local, param string) bool {
	member := strings.ToLower(local + "." + param)
	names := func(a string) bool {
		a = strings.ToLower(strings.TrimSpace(a))
		rest, ok := strings.CutPrefix(a, member)
		return a == strings.ToLower(local) || ok && (rest == "" || rest[0] == '.' || rest[0] == '[')
	}
	writes := func(in *l5x.Instr, i int) bool {
		if a := aoiOf(f, in.Mnemonic); a != nil {
			ps := a.CallParams()
			return i > 0 && i <= len(ps) && ps[i-1].Usage != "Input" // 0 is the instance its call is
		}
		return slices.Contains(rllWrites[strings.ToUpper(in.Mnemonic)], i)
	}
	found := false
	var walk func(ts []l5x.Term, head *l5x.Instr)
	walk = func(ts []l5x.Term, head *l5x.Instr) {
		for _, t := range ts {
			for _, leg := range t.Legs {
				walk(leg, head)
			}
			if in := t.Instr; in != nil && (in == head || strings.EqualFold(in.Mnemonic, "OTE")) {
				for i, a := range in.Args {
					found = found || names(a) && writes(in, i)
				}
			}
		}
	}
	for _, r := range routines {
		if r.Type != "RLL" || !strings.EqualFold(r.Name, "Logic") || slices.ContainsFunc(r.Rungs, func(g l5x.Rung) bool { return skipsRe.MatchString(g.Text) }) {
			continue
		}
		for _, g := range r.Rungs {
			if ts, err := l5x.ParseRung(g.Text); err == nil && len(ts) > 0 {
				walk(ts, ts[0].Instr)
			}
		}
	}
	return found
}

// nestedLine is the plan's line of one nestedHeld sentence, for the tags
// the download keeps whole that hold it.
func nestedLine(what string, labels []string) string {
	return fmt.Sprintf("%s, and the download keeps %s as the controller has it, where naut cannot read the input, and no later plan shows this: set it in Studio, on the instance, or give the tag a new name, so that the whole instance starts at the project's values and the download removes the old tag", what, strings.Join(labels, ", "))
}
