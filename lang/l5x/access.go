package l5x

import (
	"regexp"
	"strings"
)

// accessNone is the ExternalAccess value that hides a tag (or a member) from
// every client outside the controller: it has no served value.
const accessNone = "None"

// operandPath is one operand as a rung writes it: a tag's name with its
// members and element indexes (`P_Level.EU`, `Arr[2].Val`), whole. It is
// the same shape the ladder view keys its live values by.
var operandPath = regexp.MustCompile(`'(?:\$.|[^'$])*'|"(?:\$.|[^"$])*"|[A-Za-z_][A-Za-z0-9_]*#-?[A-Za-z0-9_.:]*|\d[\w.#]*|[A-Za-z_][A-Za-z0-9_]*:[A-Za-z0-9_:.\[\]]*|([A-Za-z_][A-Za-z0-9_]*(?:\s*\[[^\][]*\]|\.[A-Za-z_][A-Za-z0-9_]*|\.\d+)*)(?:[A-Za-z0-9_]|\s*\(|:)?`)

// NoAccessOperands lists, once each and spelled as the rung writes them,
// the operands of one rung that read External Access None: what an HMI or
// any other client cannot read, so a live view has no value to show for
// them. scope is the routine's ("Program:<name>"); a routine inside an
// Add-On Instruction ("AOI:<name>") resolves its operands against the
// definition's locals, which this does not model, so it lists none.
func NoAccessOperands(f *File, scope, rungText string) []string {
	if f == nil || f.Controller == nil || !strings.HasPrefix(scope, "Program:") {
		return nil
	}
	terms, err := ParseRung(rungText)
	if err != nil {
		return nil
	}
	prog := strings.TrimPrefix(scope, "Program:")
	var out []string
	seen := map[string]bool{}
	var walk func([]Term)
	walk = func(ts []Term) {
		for _, t := range ts {
			for _, leg := range t.Legs {
				walk(leg)
			}
			if t.Instr == nil {
				continue
			}
			skip := notTag[strings.ToUpper(t.Instr.Mnemonic)]
			for i, a := range t.Instr.Args {
				if containsInt(skip, i) {
					continue
				}
				for _, m := range operandPath.FindAllStringSubmatch(a, -1) {
					p := strings.Join(strings.Fields(m[1]), "")
					if p == "" || exprWords[strings.ToUpper(p)] || seen[strings.ToLower(p)] {
						continue
					}
					if strings.HasSuffix(m[0], "(") || strings.HasSuffix(strings.TrimRight(m[0], " "), "(") {
						continue // a rack point, a status flag or a call
					}
					if accessIsNone(f.Controller, prog, p, 0) {
						seen[strings.ToLower(p)] = true
						out = append(out, p)
					}
				}
			}
		}
	}
	walk(terms)
	return out
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// accessIsNone reads what the operand really reads. A program's tag shadows
// a controller tag of the same name. An alias's own stated ExternalAccess
// governs (Logix keeps one on each alias); one the export does not state
// follows the tag it names. A member counts when the tag's data type — a
// UDT's member, an Add-On Instruction's parameter — says None, even though
// the tag itself is Read/Write.
func accessIsNone(c *Controller, prog, path string, depth int) bool {
	if depth > 8 {
		return false
	}
	base, members := splitPath(path)
	t := findTag(c, prog, base)
	if t == nil {
		return false
	}
	if t.TagType == "Alias" && t.AliasFor != "" {
		// A controller tag's alias names a controller tag: a program tag of
		// the target's name does not shadow it from there.
		tprog := prog
		if t.Scope == "" {
			tprog = ""
		}
		if t.ExternalAccess == "" {
			return accessIsNone(c, tprog, t.AliasFor+members, depth+1)
		}
		if t.ExternalAccess == accessNone {
			return true
		}
		// An alias carries no data type of its own: its members are the
		// target's, and a member the type hides stays hidden.
		return memberNone(c, aliasType(c, tprog, t, 0), members)
	}
	if t.ExternalAccess == accessNone {
		return true
	}
	return memberNone(c, t.DataType, members)
}

// aliasType is the data type an alias's target has ("" when unknown).
func aliasType(c *Controller, prog string, t *Tag, depth int) string {
	if t.DataType != "" || depth > 8 {
		return t.DataType
	}
	base, members := splitPath(t.AliasFor)
	tt := findTag(c, prog, base)
	if tt == nil || members != "" {
		return "" // an alias of a member: its type is not walked
	}
	return aliasType(c, prog, tt, depth+1)
}

// splitPath cuts `Name[3].A.B[1]` into its base name and the rest.
func splitPath(p string) (base, rest string) {
	i := strings.IndexAny(p, ".[")
	if i < 0 {
		return p, ""
	}
	return p[:i], p[i:]
}

func findTag(c *Controller, prog, name string) *Tag {
	for _, p := range c.Programs {
		if strings.EqualFold(p.Name, prog) {
			for _, t := range p.Tags {
				if strings.EqualFold(t.Name, name) {
					return t
				}
			}
		}
	}
	for _, t := range c.Tags {
		if strings.EqualFold(t.Name, name) {
			return t
		}
	}
	return nil
}

// memberNone walks members (`.A[2].B`, index and bit parts skipped) down
// from data type dt, and reports whether any step is External Access None.
func memberNone(c *Controller, dt, members string) bool {
	for len(members) > 0 {
		if members[0] == '[' {
			j := strings.IndexByte(members, ']')
			if j < 0 {
				return false
			}
			members = members[j+1:]
			continue
		}
		if members[0] != '.' {
			return false
		}
		members = members[1:]
		j := strings.IndexAny(members, ".[")
		name := members
		if j >= 0 {
			name, members = members[:j], members[j:]
		} else {
			members = ""
		}
		next, none, ok := memberOf(c, dt, name)
		if !ok {
			return false
		}
		if none {
			return true
		}
		dt = next
	}
	return false
}

// memberOf finds member name of data type dt: a UDT's member or an AOI's
// parameter. It gives the member's own data type and whether it is None.
func memberOf(c *Controller, dt, name string) (next string, none, ok bool) {
	for _, d := range c.DataTypes {
		if strings.EqualFold(d.Name, dt) {
			for _, m := range d.Members {
				if strings.EqualFold(m.Name, name) {
					return m.DataType, m.ExternalAccess == accessNone, true
				}
			}
		}
	}
	for _, a := range c.AOIs {
		if strings.EqualFold(a.Name, dt) {
			for _, p := range a.Parameters {
				if strings.EqualFold(p.Name, name) {
					return p.DataType, p.ExternalAccess == accessNone, true
				}
			}
		}
	}
	return "", false, false
}

// NoAccessLabels is NoAccessOperands for a list of operand paths a diagram
// names (an FBD routine's input and output chips): the ones at External
// Access None, as given, once each.
func NoAccessLabels(f *File, scope string, labels []string) []string {
	if f == nil || f.Controller == nil || !strings.HasPrefix(scope, "Program:") {
		return nil
	}
	prog := strings.TrimPrefix(scope, "Program:")
	var out []string
	seen := map[string]bool{}
	for _, l := range labels {
		p := strings.Join(strings.Fields(l), "")
		if p == "" || seen[strings.ToLower(p)] || !accessIsNone(f.Controller, prog, p, 0) {
			continue
		}
		seen[strings.ToLower(p)] = true
		out = append(out, l)
	}
	return out
}
