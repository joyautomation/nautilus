//go:build !js

package hw

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// What `naut snmp|redfish|prometheus import -wiring` emits (#1458 slice
// 15c): the same manifest tags as struct wiring instead of tag bindings. An
// instance fills one manifest tag (fill: {from, tag}) and is named after it,
// so SW1_Port03 stays SW1_Port03; a tag with commands gets a generated
// extension of its hw type with a Cmd group, one member per command the
// manifest's writes: declare.
//
// Writes stay opt-in: with no writes: in the manifest there is no Cmd group
// and no to: member. A write the manifest declares is wired as declared
// (an action is an event: BOOL member, a setting a level member of the type
// the device takes), and the scalar command tag it had stops sending once
// the wiring is used: one write path per action.

// WiringTag is a struct tag of a manifest.
type WiringTag struct{ Name, Type string }

// WiringWrite is one write the manifest declares, as the importer reads it.
type WiringWrite struct {
	Name   string
	Tag    string
	Member string // the hw member it acts on ("" for none)
	// Setting: kind: setting (SNMP), a level the device holds. Any other
	// write is an action.
	Setting bool
	// Redfish: a ComputerSystem.Reset. Value is the reset its manifest fixes
	// (0: not fixed, so one member per reset).
	Redfish bool
	Value   int64
	// Set is an SNMP write's set: map.
	Set map[string]int64
}

// WiringCommand is a manifest write a Cmd member takes over.
type WiringCommand struct {
	Write    string // the manifest write
	Member   string // "Cmd.PowerOn"
	Instance string // the instance whose member it is
}

// WiringResult is what an import with -wiring adds.
type WiringResult struct {
	// TypesST is appended to the generated types: the Cmd groups and the
	// extensions that hold them.
	TypesST string
	// YAML is a file of wirings: and instances:, composed with
	// wiring-files:.
	YAML []byte
	// Commands are the writes the Cmd members claim: the scalar command tag
	// of each stops sending once the wiring is used.
	Commands []WiringCommand
	// Notes name what was left out and why (a write that cannot be a
	// member): said in the import's report.
	Notes []string
}

// the reset each Redfish value sends, and the Cmd member that sends it.
var redfishResets = []struct {
	Value  int64
	Member string
}{{1, "PowerOn"}, {2, "GracefulOff"}, {3, "ForceOff"}, {4, "Restart"}}

// cmdMember is one member of a Cmd group.
type cmdMember struct {
	Name     string
	Type     string // IEC type of the member
	Value    *int64 // value: of an action
	Event    bool
	Readback string
	write    WiringWrite
}

// group is the tags that share a hw type and the same set of command
// members; they share a wiring.
type group struct {
	typ     string
	members []cmdMember
	tags    []string
	// writes[tag][member] is the manifest write the tag's member names.
	writes map[string]map[string]string
}

func (g group) sig() string {
	var b strings.Builder
	b.WriteString(g.typ)
	for _, m := range g.members {
		fmt.Fprintf(&b, "|%s:%s:%v:%v:%s", m.Name, m.Type, m.Event, ptrVal(m.Value), m.Readback)
	}
	return b.String()
}

func ptrVal(p *int64) any {
	if p == nil {
		return "-"
	}
	return *p
}

// Wiring builds the wiring files for a manifest's tags and writes. proto is
// "snmp", "redfish" or "prometheus"; driver is the project's drivers: entry
// the wiring's source names (the protocol's own name when "").
func Wiring(proto, driver string, tags []WiringTag, writes []WiringWrite) (WiringResult, error) {
	if driver == "" {
		driver = proto
	}
	taken := map[string]bool{}
	for _, t := range Types {
		taken[strings.ToLower(t.Name)] = true
	}
	tags = append([]WiringTag(nil), tags...)
	sort.Slice(tags, func(i, j int) bool { return tags[i].Name < tags[j].Name })
	byTag := map[string]WiringTag{}
	for _, t := range tags {
		ht, ok := TypeByName(t.Type)
		if !ok {
			return WiringResult{}, fmt.Errorf("tag %s is a %s, which is no type of the hw contract set (%s)", t.Name, t.Type, TypeNames())
		}
		for _, f := range ht.Fields {
			if strings.EqualFold(f.Name, "Cmd") {
				return WiringResult{}, fmt.Errorf("type %s has a member named Cmd, which the wiring's command group takes: rename that member", t.Type)
			}
		}
		byTag[t.Name] = t
	}

	var res WiringResult
	perTag := map[string][]cmdMember{}
	perTagWrites := map[string]map[string]string{}
	for _, w := range writes {
		t, ok := byTag[w.Tag]
		if !ok {
			return WiringResult{}, fmt.Errorf("write %s acts on tag %s, which this import has no struct tag of: re-import the device it was for, or remove the write", w.Name, w.Tag)
		}
		ms, note := commandMembers(t.Type, w)
		if note != "" {
			res.Notes = append(res.Notes, note)
			continue
		}
		for _, m := range ms {
			for _, have := range perTag[w.Tag] {
				if strings.EqualFold(have.Name, m.Name) {
					return WiringResult{}, fmt.Errorf("writes %s and %s of tag %s both make the command member Cmd.%s: one member per write and value, so drop one or rename it", have.write.Name, w.Name, w.Tag, m.Name)
				}
			}
			perTag[w.Tag] = append(perTag[w.Tag], m)
			if perTagWrites[w.Tag] == nil {
				perTagWrites[w.Tag] = map[string]string{}
			}
			perTagWrites[w.Tag][m.Name] = w.Name
		}
	}

	// Group the tags: a hw type and a command set make one wiring.
	var groups []*group
	bySig := map[string]*group{}
	for _, t := range tags {
		ms := append([]cmdMember(nil), perTag[t.Name]...)
		sort.Slice(ms, func(i, j int) bool { return ms[i].Name < ms[j].Name })
		g := &group{typ: t.Type, members: ms}
		if have, ok := bySig[g.sig()]; ok {
			g = have
		} else {
			g.writes = map[string]map[string]string{}
			bySig[g.sig()] = g
			groups = append(groups, g)
		}
		g.tags = append(g.tags, t.Name)
		g.writes[t.Name] = perTagWrites[t.Name]
	}
	// One wiring per group, and one generated type for it: an instance's
	// type must extend the hw type its tag is a value of, so the type has
	// to exist even when it holds nothing. A hw type in more than one shape
	// numbers them (PDUOutletWired1, PDUOutletWired2).
	perType := map[string]int{}
	for _, g := range groups {
		perType[g.typ]++
	}
	seen := map[string]int{}
	var st, y strings.Builder
	var typeBlocks []string
	y.WriteString("# Generated by `naut " + proto + " import -wiring`: one wiring per hardware type\n")
	y.WriteString("# and an instance for each struct tag of the manifest, named after the tag.\n")
	y.WriteString("# Compose it with `wiring-files: [<this file>]`, in place of the tag file\n")
	y.WriteString("# (an instance fills the tag the tag file would have bound).\n")
	y.WriteString("wirings:\n")
	var inst strings.Builder
	inst.WriteString("instances:\n")
	for _, g := range groups {
		seen[g.typ]++
		n := ""
		if perType[g.typ] > 1 {
			n = fmt.Sprint(seen[g.typ])
		}
		typeName := claimName(g.typ+"Wired"+n, taken)
		var b strings.Builder
		if len(g.members) > 0 {
			cmd := claimName(g.typ+"Cmd"+n, taken)
			fmt.Fprintf(&b, "  %s : STRUCT\n", cmd)
			for _, m := range g.members {
				fmt.Fprintf(&b, "    %s : %s;\n", m.Name, m.Type)
			}
			b.WriteString("  END_STRUCT;\n")
			fmt.Fprintf(&b, "  %s : STRUCT EXTENDS %s\n    Cmd : %s;\n  END_STRUCT;\n", typeName, g.typ, cmd)
		} else {
			fmt.Fprintf(&b, "  %s : STRUCT EXTENDS %s\n  END_STRUCT;\n", typeName, g.typ)
		}
		typeBlocks = append(typeBlocks, b.String())
		fmt.Fprintf(&y, "  - type: %s\n", typeName)
		y.WriteString("    params:\n      tag: null\n")
		for _, m := range g.members {
			fmt.Fprintf(&y, "      %s: null\n", writeParam(m.Name))
		}
		fmt.Fprintf(&y, "    sources: { %s: { driver: %s } }\n", proto, scalar(driver))
		fmt.Fprintf(&y, "    fill: { from: %s, tag: \"{tag}\" }\n", proto)
		if len(g.members) > 0 {
			y.WriteString("    members:\n")
			for _, m := range g.members {
				fmt.Fprintf(&y, "      Cmd.%s: { to: %s, write: \"{%s}\"", m.Name, proto, writeParam(m.Name))
				if m.Value != nil {
					fmt.Fprintf(&y, ", value: %d", *m.Value)
				}
				if m.Event {
					y.WriteString(", event: true")
				}
				if m.Readback != "" {
					fmt.Fprintf(&y, ", readback: %s", m.Readback)
				}
				y.WriteString(" }\n")
			}
		}
		for _, tn := range g.tags {
			fmt.Fprintf(&inst, "  - { name: %s, type: %s, params: { tag: %s", scalar(tn), typeName, scalar(tn))
			for _, m := range g.members {
				fmt.Fprintf(&inst, ", %s: %s", writeParam(m.Name), scalar(g.writes[tn][m.Name]))
				res.Commands = append(res.Commands, WiringCommand{Write: g.writes[tn][m.Name], Member: "Cmd." + m.Name, Instance: tn})
			}
			inst.WriteString(" } }\n")
		}
	}
	y.WriteString(inst.String())
	st.WriteString("(* The types the wiring fills: each hw type a tag of the manifest has, extended\n")
	st.WriteString("   with a Cmd group for the writes the manifest declares. Generated; put the\n")
	st.WriteString("   program's own members in a type that EXTENDS these. *)\nTYPE\n")
	for _, b := range typeBlocks {
		st.WriteString(b)
	}
	st.WriteString("END_TYPE\n")
	res.TypesST = st.String()
	res.YAML = []byte(y.String())
	sort.Slice(res.Commands, func(i, j int) bool {
		if res.Commands[i].Instance != res.Commands[j].Instance {
			return res.Commands[i].Instance < res.Commands[j].Instance
		}
		return res.Commands[i].Member < res.Commands[j].Member
	})
	return res, nil
}

// writeParam is the wiring param that names a member's manifest write.
func writeParam(member string) string { return "write_" + member }

// commandMembers are the Cmd members one manifest write makes, or a note why
// it makes none.
func commandMembers(typ string, w WiringWrite) ([]cmdMember, string) {
	switch {
	case w.Redfish:
		var out []cmdMember
		for _, r := range redfishResets {
			if w.Value != 0 && w.Value != r.Value {
				continue
			}
			v := r.Value
			m := cmdMember{Name: r.Member, Type: "BOOL", Value: &v, Event: true, Readback: readbackOf(typ, w.Member), write: w}
			out = append(out, m)
		}
		if len(out) == 0 {
			return nil, fmt.Sprintf("write %s fixes value: %d, which is no ComputerSystem.Reset (1 On, 2 GracefulShutdown, 3 ForceOff, 4 GracefulRestart): no command member for it", w.Name, w.Value)
		}
		return out, ""
	case w.Setting:
		name := w.Member
		if name == "" {
			return nil, fmt.Sprintf("write %s names no member: no command member for it", w.Name)
		}
		_, f, ok := FieldOf(typ, w.Member)
		if !ok {
			return nil, fmt.Sprintf("write %s acts on %s.%s, which type %s has no member of: no command member for it", w.Name, w.Tag, w.Member, typ)
		}
		var ty string
		switch f.Kind {
		case ir.TypeBool:
			ty = "BOOL"
			_, t := w.Set["true"]
			_, fa := w.Set["false"]
			if !t || !fa {
				return nil, fmt.Sprintf("write %s is a setting on a BOOL member and its set: does not name true: and false: (SNMP has no boolean): no command member for it, add them", w.Name)
			}
		case ir.TypeInt:
			ty = "DINT"
		default:
			return nil, fmt.Sprintf("write %s acts on %s.%s, a %s: a setting is a BOOL or an integer, so no command member for it", w.Name, w.Tag, w.Member, f.Kind)
		}
		return []cmdMember{{Name: name, Type: ty, Readback: readbackOf(typ, w.Member), write: w}}, ""
	default:
		name := w.Member
		if name == "" {
			return nil, fmt.Sprintf("write %s names no member: no command member for it", w.Name)
		}
		if _, ok := w.Set["true"]; !ok {
			return nil, fmt.Sprintf("write %s is an action with no set: true: entry, so a press has no integer to send: no command member for it (add set: { true: N }, or kind: setting)", w.Name)
		}
		return []cmdMember{{Name: name, Type: "BOOL", Event: true, Readback: readbackOf(typ, w.Member), write: w}}, ""
	}
}

// readbackOf is the member a command reads back, when the type has it.
func readbackOf(typ, member string) string {
	if _, _, ok := FieldOf(typ, member); ok {
		return member
	}
	return ""
}

// claimName is want, or want with a number, not yet in taken; it marks it.
func claimName(want string, taken map[string]bool) string {
	name := want
	for i := 2; taken[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("%s%d", want, i)
	}
	taken[strings.ToLower(name)] = true
	return name
}

// scalar is v as a YAML flow scalar: bare when it is a plain word.
func scalar(v string) string {
	plain := v != ""
	for i, c := range v {
		ok := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && (c >= '0' && c <= '9' || c == '-' || c == '.')
		if !ok {
			plain = false
		}
	}
	switch strings.ToLower(v) {
	case "null", "true", "false", "yes", "no", "on", "off", "y", "n", "~":
		plain = false
	}
	if plain {
		return v
	}
	return strconv.Quote(v)
}
