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
			case was.optional:
				h.keep = "the running definition has an input a call may leave out, or an output it passes, so which operand is whose is not certain"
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
	// optional: the definition has an Input a call may leave out, or an
	// Output it must pass, so an operand's place does not say whose it is.
	optional bool
	// steady: one of the calls is scanned every scan.
	steady bool
}

func inputOperands(f *l5x.File, t *l5x.Tag) operands {
	out := operands{by: map[string][]string{}}
	a := aoiOf(f, t.DataType)
	if a == nil {
		return out
	}
	var inputs []string // "" for an InOut, whose operand is not a value
	for _, p := range a.Parameters {
		switch {
		case strings.EqualFold(p.Name, "EnableIn") || strings.EqualFold(p.Name, "EnableOut"):
		case p.Usage == "Input":
			inputs = append(inputs, strings.ToLower(p.Name))
			out.optional = out.optional || !p.Required
		case p.Usage == "Output":
			out.optional = out.optional || p.Required
		case p.Usage == "InOut":
			inputs = append(inputs, "")
		}
	}
	name := regexp.QuoteMeta(t.Name)
	whole := regexp.MustCompile(`(?i)([(,]\s*` + name + `\s*[,)]|Operand="` + name + `")`)
	for _, o := range scopedTags(f) {
		out.other = out.other || o.tag.TagType == "Alias" && strings.EqualFold(o.tag.AliasFor, t.Name)
	}
	ownCall := func(x *l5x.Instr) bool {
		return x != nil && strings.EqualFold(x.Mnemonic, a.Name) && len(x.Args) == len(inputs)+1 && strings.EqualFold(strings.TrimSpace(x.Args[0]), t.Name)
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
			for i, v := range args {
				v = strings.TrimSpace(v)
				if own && i > 0 && inputs[i-1] != "" {
					out.by[inputs[i-1]] = append(out.by[inputs[i-1]], v)
				} else if !own || i > 0 {
					out.other = out.other || strings.EqualFold(v, t.Name)
				}
			}
		}
	}
	for _, pr := range f.Controller.Programs {
		if t.Scope != "" && !strings.EqualFold(pr.Name, t.Scope) ||
			t.Scope == "" && slices.ContainsFunc(pr.Tags, func(o *l5x.Tag) bool { return strings.EqualFold(o.Name, t.Name) }) {
			continue // the name is another tag's there
		}
		steady := steadyRoutines(f.Controller, pr)
		for _, r := range pr.Routines {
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
	return out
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
