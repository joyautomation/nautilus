package importer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
)

// An Add-On Instruction called from an ST routine. Logix writes the call
// as an instruction, instance first, then one operand per Required Input,
// InOut and Required Output parameter in the definition's order (a call
// binds no other, measured on a v38 controller):
//
//	Pump(p1, Go, 5, n);       p1(Start := Go, Speed := 5, Total => n);
//
// nautilus calls an instance with named arguments; the writer
// (logix/writer/stwriter.go aoiCall) puts the Logix form back, in the
// same order, so the two are inverses. The routine keeps its lines.
//
// An operand is carried only as a tag, a member or element of one, or a
// plain decimal number (a BOOL parameter takes 1 or 0, spelled TRUE and
// FALSE here and written back as 1 and 0). A number is carried only
// when the writer spells it exactly as it is, so 16#FF, 1_000 and the
// like are refused. Anything else is refused by line and the text is
// left as written: the routine is then incomplete and says why.

var (
	// stOperandRef is the writer's aoiOperand for a tag.
	stOperandRef = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+|\[([A-Za-z_][A-Za-z0-9_]*|[0-9]+)\])*$`)
	// stOperandNum is a decimal number the writer respells unchanged.
	stOperandNum = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)
	stInstance   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// aoiPass rewrites each AOI call statement. resolve maps a name in the
// text to the Logix tag name the lookup knows it by.
func (rw *stRewrite) aoiPass(text string, resolve func(string) string) string {
	if len(rw.im.aois) == 0 {
		return text
	}
	toks, offs := tokens(text)
	var edits []textEdit
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Type != st.TokenIdent || toks[i+1].Type != st.TokenLParen {
			continue
		}
		if i > 0 && toks[i-1].Type == st.TokenDot {
			continue
		}
		a := rw.im.aois[strings.ToLower(toks[i].Literal)]
		if a == nil {
			continue
		}
		line := toks[i].Line
		end := closing(toks, i+1)
		if !statementStart(toks, i-1) || end < 0 || toks[end+1].Type != st.TokenSemicolon {
			rw.refuse("line %d: %s is an Add-On Instruction, called as a statement of its own; here it is not, which nautilus has no form for", line, a.Name)
			continue
		}
		args := splitArgs(text, toks, offs, i+1, end)
		out, why := rw.aoiStatement(a, args, resolve)
		if why != "" {
			rw.refuse("line %d: %s(%s): %s", line, a.Name, strings.Join(args, ", "), why)
			continue
		}
		// The statement keeps its lines, so a message still names the line
		// the export has.
		out += strings.Repeat("\n", strings.Count(text[offs[i]:offs[end+1]+1], "\n"))
		edits = append(edits, textEdit{offs[i], offs[end+1] + 1, out})
	}
	return splice(text, edits)
}

func (rw *stRewrite) aoiStatement(a *l5x.AddOnInstruction, args []string, resolve func(string) string) (string, string) {
	var params []*l5x.Parameter
	for i := range a.Parameters {
		p := &a.Parameters[i]
		if strings.EqualFold(p.Name, "EnableIn") || strings.EqualFold(p.Name, "EnableOut") {
			continue
		}
		// A Logix ST call binds only the Required parameters (measured on a
		// v38 controller): Inputs and Outputs that are, and every InOut, in
		// the definition's order. The others keep the instance's own value.
		if p.Usage == "InOut" || (p.Usage == "Input" || p.Usage == "Output") && p.Required {
			params = append(params, p)
		}
	}
	if len(args) != len(params)+1 {
		return "", fmt.Sprintf("%d operands for an instance and %d parameters", len(args), len(params))
	}
	inst := args[0]
	if !stInstance.MatchString(inst) {
		return "", "the instance operand " + inst + " is not a plain tag"
	}
	f := rw.sc.lookup(resolve(inst))
	if f == nil {
		return "", "tag " + inst + " is not in scope"
	}
	if !strings.EqualFold(f.dtype, a.Name) || f.dims != "" {
		return "", fmt.Sprintf("%s is a %s, not one %s", inst, f.dtype, a.Name)
	}
	var binds []string
	for i, p := range params {
		v := args[i+1]
		if strings.EqualFold(v, "TRUE") || strings.EqualFold(v, "FALSE") {
			return "", fmt.Sprintf("operand %s would be read as a tag here and written back as 1 or 0", v)
		}
		isBool := strings.EqualFold(p.DataType, "BOOL") && p.Dimension == 0
		switch {
		case stOperandNum.MatchString(v):
			if p.Usage != "Input" {
				return "", fmt.Sprintf("%s is an %s parameter and %s is a number", p.Name, p.Usage, v)
			}
			if isBool {
				switch v {
				case "1":
					v = "TRUE"
				case "0":
					v = "FALSE"
				default:
					return "", fmt.Sprintf("%s is a BOOL and %s is not 0 or 1", p.Name, v)
				}
			}
		case stOperandRef.MatchString(v):
		default:
			return "", fmt.Sprintf("operand %s is not a tag or a plain decimal number (nautilus would spell it differently or not at all)", v)
		}
		if p.Usage == "Output" {
			binds = append(binds, l5x.Ident(p.Name)+" => "+v)
			continue
		}
		binds = append(binds, l5x.Ident(p.Name)+" := "+v)
	}
	return inst + "(" + strings.Join(binds, ", ") + ");", ""
}
