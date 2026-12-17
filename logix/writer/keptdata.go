package writer

// The tags whose data goes back as the import's upload had it: a value the
// project cannot state (an Add-On Instruction's locals and hidden members,
// which the controller exports only in the packed L5K form; the outputs of a
// block the import leaves out; an FBD timer's hidden words). `naut logix
// import` keeps each such tag's <Data> elements, verbatim, in the
// definitions file (target.logix.definitions.tags), and a write puts them in
// place of the project's own, whole, or not at all.
//
// They go only while the tag is as imported: the caller (cmd/naut) checks
// that its declaration and the sources of its type are, and the writer
// checks once more, at the moment it writes the tag, that what it would
// write of it itself is what it wrote at the import (KeptTag.Print). A tag
// that is not as imported gets the project's value, and the writer says so
// by name (Options.Warn).
//
// Which writes carry them is the caller's: a whole-project write, the diff,
// and a download that writes the project's value for a tag. An online
// edit's tags carry no data at all (onlineTags), so it never sends them.

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// KeptTag is one tag whose data goes back as the import's upload had it.
type KeptTag struct {
	// Label names the tag as logix/diff does: "Tag" at controller scope,
	// "Program.Tag" in a program.
	Label string
	// Data is the tag's <Data> elements as the upload has them.
	Data string
	// Print is TagPrint of the writer's own element of the tag at the
	// import: the data goes only while the writer would write the same.
	Print string
	// LogicPresets are the timers and counters of its data whose preset
	// the logic sets (an Add-On Instruction local's pre-of variable or
	// MOVE): no literal states them, so they start at the upload's value
	// too, and a plan says so.
	LogicPresets []string
}

// StartsLine is the plan's line for a kept tag that starts at the upload's
// value; when is " (date)" or "".
func (t KeptTag) StartsLine(when string) string {
	s := "starts at the value of the import's upload" + when
	if len(t.LogicPresets) > 0 {
		s += ", the presets of " + strings.Join(t.LogicPresets, ", ") + " included: its logic sets them, and no literal states them"
	}
	return s
}

// keeper places the kept data of one write, and records the print of each
// tag it writes when the caller asks (Options.TagPrints).
type keeper struct {
	kept   map[string]KeptTag // folded label
	unsent map[string]string  // folded label → why (Carried.Unsent)
	prints map[string]string
	warn   func(string)
}

func (lw *lowered) keeper() *keeper {
	o := lw.opts
	if o.TagPrints == nil && (o.Definitions == nil || len(o.Definitions.Tags)+len(o.Definitions.Unsent) == 0) {
		return nil
	}
	k := &keeper{prints: o.TagPrints, warn: o.Warn}
	if o.Definitions != nil {
		k.kept, k.unsent = map[string]KeptTag{}, map[string]string{}
		for _, t := range o.Definitions.Tags {
			k.kept[strings.ToLower(t.Label)] = t
		}
		for _, u := range o.Definitions.Unsent {
			k.unsent[strings.ToLower(u.Label)] = u.Why
		}
	}
	return k
}

// emit writes t: with the kept data in place of its own when it has some
// and is as imported.
func (k *keeper) emit(b *strings.Builder, t tagDef) {
	if k == nil || t.noData || t.Alias != "" {
		emitTag(b, t)
		return
	}
	var own strings.Builder
	emitTag(&own, t)
	el := own.String()
	label := t.Name
	if t.Scope != "" {
		label = t.Scope + "." + t.Name
	}
	print := TagPrint(el)
	if k.prints != nil {
		k.prints[label] = print
	}
	kt, ok := k.kept[strings.ToLower(label)]
	if !ok {
		if why := k.unsent[strings.ToLower(label)]; why != "" && k.warn != nil {
			k.warn(why) // the write names it, as the plan, check and diff do
		}
		b.WriteString(el)
		return
	}
	if kt.Print != print {
		if k.warn != nil {
			k.warn("tag " + label + " starts at the project's value, not at the import's upload: what the project states of it is not what it stated at the import")
		}
		b.WriteString(el)
		return
	}
	b.WriteString(withData(el, kt.Data))
}

// withData is a tag element the writer wrote, with data in place of its own.
//
// The writer puts each element of a tag on its own line, and a
// description's text inside its own <Description> lines: those are passed
// through whole, so a line of the text that looks like data is never cut.
func withData(el, data string) string {
	lines := strings.SplitAfter(el, "\n")
	var b strings.Builder
	in, desc := false, false
	for i, l := range lines {
		s := strings.TrimSpace(l)
		switch {
		case desc || s == "<Description>":
			desc = s != "</Description>"
		case strings.HasPrefix(s, "<Data ") || s == "<Data>":
			in = !strings.HasSuffix(s, "</Data>") && !strings.HasSuffix(s, "/>")
			continue
		case in:
			in = s != "</Data>"
			continue
		case s == "</Tag>" && i > 0:
			b.WriteString(strings.TrimSpace(data))
			b.WriteByte('\n')
		}
		b.WriteString(l)
	}
	return b.String()
}

// TagPrint is the fingerprint of a tag element the writer wrote: all of it
// but its description, which is no part of its data.
func TagPrint(el string) string {
	var b strings.Builder
	in := false
	for _, l := range strings.Split(strings.ReplaceAll(el, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(l)
		switch {
		case s == "<Description>":
			in = true
			continue
		case in:
			in = s != "</Description>"
			continue
		case s == "":
			continue
		}
		b.WriteString(s)
		b.WriteByte('\n')
	}
	return sum(b.String())
}

// TagElement is one controller- or program-scope tag of an L5X document, as
// the document has it.
type TagElement struct {
	Label string // as KeptTag.Label
	// XML is the whole <Tag> element, Data its <Data> elements alone.
	XML, Data string
}

// TagElements are the controller's and its programs' tags in doc, in its
// order, each as the document spells it (line ends made LF).
func TagElements(doc []byte) ([]TagElement, error) {
	doc = []byte(strings.ReplaceAll(strings.TrimPrefix(string(doc), "\xef\xbb\xbf"), "\r\n", "\n"))
	dec := xml.NewDecoder(bytes.NewReader(doc))
	var stack []string
	program := ""
	var out []TagElement
	var cur *TagElement
	start, dataAt, depth := 0, 0, 0
	var data []string
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch se := tok.(type) {
		case xml.StartElement:
			if cur != nil {
				depth++
				if depth == 1 && se.Name.Local == "Data" {
					dataAt = off
				}
			} else if se.Name.Local == "Tag" && len(stack) >= 2 && stack[len(stack)-1] == "Tags" && (stack[len(stack)-2] == "Controller" || stack[len(stack)-2] == "Program") {
				label := attrValue(se, "Name")
				if stack[len(stack)-2] == "Program" {
					label = program + "." + label
				}
				cur, start, depth, data = &TagElement{Label: label}, off, 0, nil
			}
			if se.Name.Local == "Program" && cur == nil {
				program = attrValue(se, "Name")
			}
			stack = append(stack, se.Name.Local)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if cur == nil {
				continue
			}
			end := int(dec.InputOffset())
			if depth == 0 {
				cur.XML, cur.Data = string(doc[start:end]), strings.Join(data, "\n")
				out = append(out, *cur)
				cur = nil
				continue
			}
			if depth == 1 && se.Name.Local == "Data" {
				data = append(data, string(doc[dataAt:end]))
			}
			depth--
		}
	}
	return out, nil
}

func attrValue(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
