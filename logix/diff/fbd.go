package diff

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// An FBD routine is a graph: blocks, Add-On Instruction instances, operand
// references and JSRs, joined by wires. Where things sit (X, Y), their
// numbering (ID), the sheet they are on, and how many pins are drawn are
// layout: not compared. Behaviour is the elements, what each names, the
// wires between them (by the element's meaning, not its ID), and the order
// of the elements that execute (blocks, instances, JSRs), because a diagram
// without a stated order runs them in the order the file lists them.
//
// Fail closed: only the elements and attributes below are known. Anything
// else in the body (a connector, a sequencer, an attachment, an attribute
// this code has never seen) makes the routine REFUSED, never SAME.

var fbdAttrs = map[string]map[string]bool{
	"IRef":             set("ID", "X", "Y", "Operand", "HideDesc"),
	"ORef":             set("ID", "X", "Y", "Operand", "HideDesc"),
	"Block":            set("Type", "ID", "X", "Y", "Operand", "VisiblePins", "HideDesc"),
	"AddOnInstruction": set("Name", "ID", "X", "Y", "Operand", "VisiblePins", "HideDesc"),
	"JSR":              set("ID", "X", "Y", "Routine"),
	"Wire":             set("FromID", "FromParam", "ToID", "ToParam"),
	"TextBox":          set("ID", "X", "Y", "Width", "Height"),
}

func set(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range s {
		m[x] = true
	}
	return m
}

type fbdModel struct {
	nodes []string // element keys of the elements that execute, in file order
	refs  []string // operand references, sorted
	wires []string // sorted
	args  []string // an instance's InOut arguments, "<instance> .<param> = <operand>", sorted
	spell []string // every operand, argument and type as written, sorted
	texts []string // descriptions and text boxes, sorted (cosmetic)
}

// fbdOf reads the FBDContent element's XML. why is non-empty for a body it
// does not understand.
func fbdOf(raw []byte) (*fbdModel, string) {
	root, err := parseTree(raw)
	if err != nil {
		return nil, "the FBD body does not parse: " + err.Error()
	}
	if root.name != "FBDContent" {
		return nil, fmt.Sprintf("the FBD body is a %s element, not FBDContent", root.name)
	}
	m := &fbdModel{}
	type endpoint struct{ key string }
	keyOf := map[string]string{} // ID -> element key
	var sheets []*xnode
	for _, k := range root.kids {
		if k.name != "Sheet" {
			return nil, fmt.Sprintf("FBDContent holds a %s element, which is not compared", k.name)
		}
		sheets = append(sheets, k)
	}
	sort.SliceStable(sheets, func(i, j int) bool {
		x, ex := strconv.Atoi(sheets[i].attr("Number"))
		y, ey := strconv.Atoi(sheets[j].attr("Number"))
		return ex == nil && ey == nil && x < y
	})
	var wires []*xnode
	for _, sh := range sheets {
		for _, a := range sh.attrs {
			if a[0] != "Number" {
				return nil, fmt.Sprintf("Sheet attribute %s is not compared", a[0])
			}
		}
		for _, e := range sh.kids {
			if e.name == "Description" {
				if len(e.kids) > 0 {
					return nil, "a sheet description holds elements, which are not compared"
				}
				m.texts = append(m.texts, "sheet: "+strings.TrimSpace(e.text))
				continue
			}
			allowed, ok := fbdAttrs[e.name]
			if !ok {
				return nil, fmt.Sprintf("FBD element %s is not compared", e.name)
			}
			for _, a := range e.attrs {
				if !allowed[a[0]] {
					return nil, fmt.Sprintf("%s attribute %s is not compared", e.name, a[0])
				}
			}
			if e.name == "TextBox" {
				for _, k := range e.kids {
					if k.name != "Text" || len(k.kids) > 0 {
						return nil, "a text box holds " + k.name + ", which is not compared"
					}
					m.texts = append(m.texts, "textbox: "+strings.TrimSpace(k.text))
				}
				continue
			}
			var inouts []*xnode
			for _, k := range e.kids {
				if e.name != "AddOnInstruction" || k.name != "InOutParameter" || len(k.kids) > 0 {
					return nil, fmt.Sprintf("%s holds %s, which is not compared", e.name, k.name)
				}
				for _, a := range k.attrs {
					if a[0] != "Name" && a[0] != "Argument" {
						return nil, fmt.Sprintf("InOutParameter attribute %s is not compared", a[0])
					}
				}
				inouts = append(inouts, k)
			}
			if e.name == "Wire" {
				wires = append(wires, e)
				continue
			}
			var key string
			switch e.name {
			case "IRef":
				key = "in " + operandKey(e.attr("Operand"))
			case "ORef":
				key = "out " + operandKey(e.attr("Operand"))
			case "Block":
				key = "block " + fold(e.attr("Type")) + " " + operandKey(e.attr("Operand"))
			case "AddOnInstruction":
				key = "aoi " + fold(e.attr("Name")) + " " + operandKey(e.attr("Operand"))
			case "JSR":
				key = "jsr " + fold(e.attr("Routine"))
			}
			m.spell = append(m.spell, e.name+" "+e.attr("Type")+"|"+e.attr("Name")+"|"+e.attr("Operand"))
			for _, k := range inouts {
				m.spell = append(m.spell, "arg "+k.attr("Name")+"|"+k.attr("Argument"))
			}
			id := e.attr("ID")
			if id == "" {
				return nil, e.name + " without an ID"
			}
			if _, dup := keyOf[id]; dup {
				return nil, "two FBD elements share ID " + id
			}
			keyOf[id] = key
			for _, k := range inouts {
				m.args = append(m.args, fmt.Sprintf("%s .%s = %s", key, fold(k.attr("Name")), operandKey(k.attr("Argument"))))
			}
			if e.name == "IRef" || e.name == "ORef" {
				m.refs = append(m.refs, key)
			} else {
				m.nodes = append(m.nodes, key)
			}
		}
	}
	for _, w := range wires {
		f, okf := keyOf[w.attr("FromID")]
		t, okt := keyOf[w.attr("ToID")]
		if !okf || !okt {
			return nil, "a wire joins an ID no element has"
		}
		m.wires = append(m.wires, fmt.Sprintf("%s.%s -> %s.%s", f, fold(w.attr("FromParam")), t, fold(w.attr("ToParam"))))
	}
	sort.Strings(m.refs)
	sort.Strings(m.wires)
	sort.Strings(m.args)
	sort.Strings(m.texts)
	sort.Strings(m.spell)
	return m, ""
}

// compareFBD compares two FBD bodies (their FBDContent XML).
func compareFBD(u, p []byte, a *acc) {
	um, why := fbdOf(u)
	if why != "" {
		a.add(Refused, "upload FBD: %s", why)
		return
	}
	pm, why := fbdOf(p)
	if why != "" {
		a.add(Refused, "project FBD: %s", why)
		return
	}
	multisetDiff(a, "FBD element", um.nodes, pm.nodes, true)
	multisetDiff(a, "FBD operand reference", um.refs, pm.refs, false)
	multisetDiff(a, "FBD wire", um.wires, pm.wires, false)
	multisetDiff(a, "FBD InOut argument", um.args, pm.args, false)
	if a.v < Changed && !equalStrings(um.spell, pm.spell) {
		a.add(EquivalentText, "FBD operands are spelled differently (case, spacing or radix) with the same meaning")
	}
	if !equalStrings(um.texts, pm.texts) {
		a.add(EquivalentText, "FBD sheet descriptions or text boxes differ")
	}
}

// multisetDiff reports what one side has and the other lacks; if the two
// hold the same things and ordered is set, a different order is CHANGED.
func multisetDiff(a *acc, what string, u, p []string, ordered bool) {
	count := map[string]int{}
	for _, x := range u {
		count[x]++
	}
	for _, x := range p {
		count[x]--
	}
	var keys []string
	for k, n := range count {
		if n != 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if count[k] > 0 {
			a.add(Changed, "%s in the upload only: %s", what, k)
		} else {
			a.add(Changed, "%s in the project only: %s", what, k)
		}
	}
	if len(keys) == 0 && ordered && !equalStrings(u, p) {
		a.add(Changed, "%ss are listed in a different order (execution order)", what)
	}
}

// operandKey is an operand's identity: a numeric literal by value and
// type, anything else by its name with case and spacing folded.
func operandKey(s string) string {
	if l, ok := parseLiteral(strings.TrimSpace(s)); ok {
		if l.real {
			return "real " + strconv.FormatFloat(l.f, 'g', -1, 64)
		}
		return "int " + new(big.Int).Set(l.i).String()
	}
	return normOperand(s)
}
