package deploy

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/logix/diff"
)

// What an online edit of a recorded project left on the controller: its new
// upload against the document it should hold.

// verified is that comparison. Diffs put the edit in doubt; the rest is
// said and does not.
type verified struct {
	diffs []string
	// text are differences in words and spelling only.
	text []OntoItem
	// alarms are alarm tags whose state moved, with what moved.
	alarms []OntoItem
	// unread is what the comparison cannot read and whose bytes could not
	// be found to compare either.
	unread []string
	// protected is the source-protected code both hold with the same clear
	// part. Whether its code is the same nothing can say: the SDK encodes it
	// anew at every export.
	protected []string
	// resized are those of them whose encoded text has another length.
	resized []string
}

// otherLength warns of protected code whose encoded text has another length:
// encoded anew it keeps its length, as far as measured.
func (v *verified) otherLength() []string {
	if len(v.resized) == 0 {
		return nil
	}
	return []string{"source-protected " + strings.Join(v.resized, ", ") + ": its encoded text has another length than before, so its code may have changed"}
}

// notByCode says of protected code how far it was compared, "" for none.
func notByCode(protected []string) string {
	if len(protected) == 0 {
		return ""
	}
	return "source-protected, so compared by name, header and parameters only, not by code: " + strings.Join(protected, ", ")
}

// unreadOf is what the comparison of doc cannot read and finds no bytes of:
// what neither the read-back nor the verify can check. A variable for tests.
var unreadOf = func(doc []byte) ([]string, error) {
	v, err := differsFrom(doc, doc)
	if err != nil {
		return nil, err
	}
	return v.unread, nil
}

// differsFrom compares the controller's new upload with what it should
// hold, tag values and the state of its alarms left out.
func differsFrom(expected, after []byte) (*verified, error) {
	v := &verified{}
	expected, was, err := withoutAlarmState(expected)
	if err != nil {
		return nil, err
	}
	after, now, err := withoutAlarmState(after)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedNames(now) {
		if d := now[name].since(was[name]); len(d) > 0 {
			v.alarms = append(v.alarms, OntoItem{name, d})
		}
	}
	opts := diff.Options{IgnoreValues: true}
	rep, err := diff.CompareXML(after, expected, opts)
	if err != nil {
		return nil, err
	}
	// What the comparison cannot judge (source-protected code, connectors)
	// it refuses against itself too. Of source-protected code the clear part
	// is compared instead, of the rest its bytes.
	self, err := diff.CompareXML(expected, expected, opts)
	if err != nil {
		return nil, err
	}
	blind, names := map[string]bool{}, map[string]string{}
	for _, it := range self.Items {
		if it.Verdict == diff.Refused {
			k := itemKey(it.Kind, it.Name)
			blind[k], names[k] = true, it.Kind+" "+it.Name
		}
	}
	var want, have map[string][]byte
	var wantClear, haveClear map[string]clearPart
	if len(blind) > 0 {
		if wantClear, err = clearParts(expected); err != nil {
			return nil, err
		}
		if haveClear, err = clearParts(after); err != nil {
			return nil, err
		}
		if want, err = itemBytes(expected); err != nil {
			return nil, err
		}
		if have, err = itemBytes(after); err != nil {
			return nil, err
		}
	}
	seen, met := map[string]bool{}, map[string]bool{}
	for _, it := range rep.Items {
		k := itemKey(it.Kind, it.Name)
		met[k] = true
		line := OntoItem{it.Kind + " " + it.Name, it.Details}
		switch {
		case it.Verdict == diff.Refused && blind[k]:
			if seen[k] {
				continue
			}
			seen[k] = true
			w, h := want[k], have[k]
			wc, hc := wantClear[k], haveClear[k]
			switch {
			case wc.sum != "" && wc.sum == hc.sum:
				if wc.empty != hc.empty {
					v.diffs = append(v.diffs, line.Name+": source-protected, and its encoded text is there on one side only")
					continue
				}
				v.protected = append(v.protected, line.Name)
				if wc.sizes != hc.sizes {
					v.resized = append(v.resized, line.Name)
				}
			case wc.sum != "" && hc.sum != "":
				v.diffs = append(v.diffs, line.Name+": source-protected, and what can be read of it (its header, parameters or texts) is another than before")
			case w == nil || h == nil:
				v.unread = append(v.unread, line.Name)
			case !bytes.Equal(w, h):
				v.diffs = append(v.diffs, line.Name+": naut cannot read its code, and the controller's export of it is another than before the edit")
			}
		case it.Verdict == diff.Same:
		case it.Verdict == diff.EquivalentText:
			v.text = append(v.text, line)
		default:
			v.diffs = append(v.diffs, line.String())
		}
	}
	// The comparison says nothing of protected code only expected has.
	for _, k := range sortedNames(blind) {
		if !met[k] {
			v.diffs = append(v.diffs, names[k]+": gone from the controller's export; naut cannot read its code")
		}
	}
	return v, nil
}

// clearPart is what can be compared of a source-protected item: the hash of
// its clear part, the length of its encoded text, and how many have none. A
// name met twice has both.
type clearPart struct {
	sum, sizes string
	empty      int
}

// clearParts are those of an export, by itemKey.
func clearParts(doc []byte) (map[string]clearPart, error) {
	items, err := diff.Protected(doc)
	if err != nil {
		return nil, err
	}
	out := map[string]clearPart{}
	for _, p := range items {
		k := itemKey(p.Kind, p.Name)
		c := out[k]
		c.sum, c.sizes = c.sum+p.Clear, c.sizes+fmt.Sprint(p.Size, " ")
		if p.Size == 0 {
			c.empty++
		}
		out[k] = c
	}
	return out, nil
}

func itemKey(kind, name string) string { return kind + " " + strings.ToLower(name) }

// itemKinds is what the comparison calls an element that stands in one of
// the controller's lists.
var itemKinds = map[string]string{"DataTypes": "udt", "AddOnInstructionDefinitions": "aoi", "Modules": "module",
	"Tasks": "task", "Tags": "tag", "Programs": "program", "Routines": "routine"}

// itemBytes is every item of an export as it stands there, by itemKey. A
// name is the comparison's: "Program/Routine", "Program.Tag", "AOI:Block/
// Routine"; a protected tag (EncodedData) goes by its bare name, and one name
// met twice has both.
func itemBytes(doc []byte) (map[string][]byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(doc))
	type frame struct {
		el, name, scope string // scope of what stands in it
		start           int
	}
	out := map[string][]byte{}
	var stack []frame
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			fr := frame{el: t.Name.Local, name: attrOf(t, "Name"), start: off}
			if len(stack) > 0 {
				fr.scope = stack[len(stack)-1].scope
			}
			switch fr.el {
			case "Program":
				fr.scope = fr.name
			case "AddOnInstructionDefinition":
				fr.scope = "AOI:" + fr.name
			}
			stack = append(stack, fr)
		case xml.EndElement:
			fr := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if fr.name == "" || len(stack) == 0 {
				continue
			}
			up := stack[len(stack)-1]
			kind := itemKinds[up.el]
			if kind == "" {
				continue
			}
			name := fr.name
			switch {
			case up.scope == "":
			case kind == "routine":
				name = up.scope + "/" + name
			case kind == "tag" && fr.el != "EncodedData":
				name = up.scope + "." + name
			}
			k := itemKey(kind, name)
			out[k] = append(slices.Clone(out[k]), doc[fr.start:dec.InputOffset()]...)
		}
	}
}

// alarmState is an alarm instruction's state in an export: what the logic
// and the operators move while it runs. Everything else of it (severity,
// limits, whether it latches, its messages) is its configuration.
var alarmState = []string{
	"EnableIn", "In", "InFault", "ProgTime", "AlarmCountReset",
	"ProgAck", "OperAck", "ProgReset", "OperReset", "ProgAckAll", "OperAckAll",
	"ProgSuppress", "OperSuppress", "ProgUnsuppress", "OperUnsuppress",
	"OperShelve", "ProgUnshelve", "OperUnshelve",
	"ProgDisable", "OperDisable", "ProgEnable", "OperEnable",
	// The analog alarm's, one set for each level.
	"HHProgAck", "HHOperAck", "HProgAck", "HOperAck", "LProgAck", "LOperAck", "LLProgAck", "LLOperAck",
	"ROCPosProgAck", "ROCPosOperAck", "ROCNegProgAck", "ROCNegOperAck",
	"HHOperShelve", "HHOperUnshelve", "HOperShelve", "HOperUnshelve", "LOperShelve", "LOperUnshelve", "LLOperShelve", "LLOperUnshelve",
	"ROCPosOperShelve", "ROCPosOperUnshelve", "ROCNegOperShelve", "ROCNegOperUnshelve",
	"ProgUnshelveAll",
}

var (
	alarmParams  = regexp.MustCompile(`<Alarm(?:Digital|Analog)Parameters\b[^>]*>`)
	alarmStateRe = regexp.MustCompile(`(\s)(` + strings.Join(alarmState, "|") + `)(\s*=\s*)"([^"]*)"`)
)

// alarmValues is one alarm tag's state, attribute by attribute.
type alarmValues map[string]string

// since says what is another than in was.
func (a alarmValues) since(was alarmValues) (out []string) {
	for _, n := range sortedNames(a) {
		if old, ok := was[n]; ok && old != a[n] {
			out = append(out, fmt.Sprintf("%s %s → %s", n, old, a[n]))
		}
	}
	return out
}

// withoutAlarmState is an export with the state of every alarm tag emptied,
// and that state by tag ("tag Program.Name").
func withoutAlarmState(doc []byte) ([]byte, map[string]alarmValues, error) {
	if !bytes.Contains(doc, []byte(`Parameters`)) || !alarmParams.Match(doc) {
		return doc, nil, nil
	}
	spans, err := tagSpans(doc)
	if err != nil {
		return nil, nil, err
	}
	state := map[string]alarmValues{}
	var out bytes.Buffer
	at := 0
	for _, s := range spans {
		for _, d := range s.data {
			if !strings.EqualFold(d.format, "Alarm") {
				continue
			}
			v := alarmValues{}
			raw := alarmParams.ReplaceAllFunc(d.raw, func(el []byte) []byte {
				for _, m := range alarmStateRe.FindAllSubmatch(el, -1) {
					v[string(m[2])] = string(m[4])
				}
				return alarmStateRe.ReplaceAll(el, []byte(`${1}${2}${3}""`))
			})
			state["tag "+s.label] = v
			out.Write(doc[at:d.start])
			out.Write(raw)
			at = d.end
		}
	}
	out.Write(doc[at:])
	return out.Bytes(), state, nil
}
