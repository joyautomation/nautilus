package deploy

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Keeping a module's I/O data across a download (#1893).
//
// A module's connections carry an input and an output tag, and an export
// holds their data: the module's I/O image as of the export. It is scan
// state, so neither naut logix diff nor the plan compares it
// (logix/diff/moduleconfig.go). A project's hardware file is an export, so
// the writer would send the image the controller had when that file was
// exported: an old output image, over the controller's own. So the
// download keeps the controller's: each module connection's InputTag and
// OutputTag data is copied from the controller's upload into what is sent,
// as a tag's value is (values.go), whatever --reset-values says (that is
// about the project's tags, and the project states no I/O image).
//
// The controller's data is kept for a tag of a module the controller has
// with the same identity (name, catalog, place, vendor, product, major
// revision), the same connection and the same tag, when its Decorated
// data is of the same type as the one sent. Anywhere else (no upload, a
// new module, another module in its place, a tag the controller exports
// without data) the writer's data is sent, as before.

// ModuleIOPlan is which modules' I/O data a download keeps from the
// controller.
type ModuleIOPlan struct {
	// Kept are the tags whose data is the controller's, "Module connection
	// C InputTag", sorted.
	Kept []string
	data map[string]ioData
}

type ioData struct {
	raw []byte // the controller's <Data> elements
	typ string // the Decorated data's type, "" for none
}

// reDecoratedType is a Decorated <Data>'s own type: its first element's.
var reDecoratedType = regexp.MustCompile(`(?s)<Data\s+Format="Decorated"\s*>\s*<\w+\s[^>]*?\bDataType="([^"]*)"`)

func decoratedType(data []dataElem) string {
	for _, d := range data {
		if d.format == "Decorated" {
			if m := reDecoratedType.FindSubmatch(d.raw); m != nil {
				return string(m[1])
			}
			return "?"
		}
	}
	return ""
}

// moduleIdentity is what makes a module's I/O data lay out the same.
func moduleIdentity(m *l5x.Module) string {
	return moduleKey(m) + "|" + m.Vendor + "|" + m.ProductType + "|" + m.ProductCode + "|" + m.Major
}

// PlanModuleIO works out which of the controller's module I/O data the
// download keeps: gen and genRaw are what the writer sends, before and
// beforeRaw the controller's upload.
func PlanModuleIO(gen, before *l5x.File, genRaw, beforeRaw []byte) (*ModuleIOPlan, error) {
	p := &ModuleIOPlan{data: map[string]ioData{}}
	if beforeRaw == nil || gen == nil || gen.Controller == nil || before == nil || before.Controller == nil {
		return p, nil
	}
	same := map[string]bool{}
	ids := map[string]string{}
	for _, m := range before.Controller.Modules {
		ids[strings.ToLower(m.Name)] = moduleIdentity(m)
	}
	for _, m := range gen.Controller.Modules {
		if id, ok := ids[strings.ToLower(m.Name)]; ok && id == moduleIdentity(m) {
			same[strings.ToLower(m.Name)] = true
		}
	}
	have, err := moduleIOSpans(beforeRaw)
	if err != nil {
		return nil, fmt.Errorf("the controller's export: %w", err)
	}
	sent, err := moduleIOSpans(genRaw)
	if err != nil {
		return nil, fmt.Errorf("the project's L5X: %w", err)
	}
	want := map[string]string{}
	for _, s := range sent {
		want[s.key] = decoratedType(s.data)
	}
	for _, s := range have {
		typ, ok := want[s.key]
		if !ok || len(s.data) == 0 || !same[strings.SplitN(s.key, "|", 2)[0]] || decoratedType(s.data) != typ {
			continue
		}
		p.data[s.key] = ioData{raw: joinData(s.data), typ: typ}
		p.Kept = append(p.Kept, s.label)
	}
	sort.Strings(p.Kept)
	return p, nil
}

// Apply writes the kept I/O data into one L5X document of the project
// (the whole project or a skeleton; a document without modules is left
// as it is).
func (p *ModuleIOPlan) Apply(doc []byte) ([]byte, error) {
	if p == nil || len(p.data) == 0 {
		return doc, nil
	}
	spans, err := moduleIOSpans(doc)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	at := 0
	for _, s := range spans {
		d, ok := p.data[s.key]
		if !ok || decoratedType(s.data) != d.typ {
			continue
		}
		switch {
		case len(s.data) > 0:
			out.Write(doc[at:s.data[0].start])
			out.Write(d.raw)
			at = s.data[len(s.data)-1].end
		case s.selfClosing:
			out.Write(doc[at : s.close-2])
			out.WriteString(">\n")
			out.Write(d.raw)
			out.WriteString("\n</" + s.elem + ">")
			at = s.close
		default:
			out.Write(doc[at:s.close])
			out.Write(d.raw)
			out.WriteString("\n")
			at = s.close
		}
	}
	out.Write(doc[at:])
	return out.Bytes(), nil
}

// ioSpan is a module connection's InputTag or OutputTag in a document.
type ioSpan struct {
	tagSpan
	elem  string // InputTag or OutputTag
	label string // "Module connection C InputTag"
}

// moduleIOSpans finds every module connection's InputTag and OutputTag by
// byte offset, keyed "module|connection|InputTag" (folded), as tagSpans
// finds tags.
func moduleIOSpans(doc []byte) ([]ioSpan, error) {
	bom := 0
	if bytes.HasPrefix(doc, []byte("\xef\xbb\xbf")) {
		bom = 3
	}
	dec := xml.NewDecoder(bytes.NewReader(doc[bom:]))
	dec.Strict = false
	type frame struct{ name, attr string }
	var stack []frame
	var out []ioSpan
	var cur *ioSpan
	depth := 0
	for {
		off := int(dec.InputOffset()) + bom
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch se := tok.(type) {
		case xml.StartElement:
			fr := frame{name: se.Name.Local, attr: attrOf(se, "Name")}
			if cur != nil {
				depth++
				if depth == 1 && fr.name == "Data" {
					cur.data = append(cur.data, dataElem{format: attrOf(se, "Format"), start: off})
				}
			} else if (fr.name == "InputTag" || fr.name == "OutputTag") && len(stack) >= 4 &&
				stack[len(stack)-1].name == "Connection" && stack[len(stack)-2].name == "Connections" &&
				stack[len(stack)-3].name == "Communications" && stack[len(stack)-4].name == "Module" {
				mod, conn := stack[len(stack)-4].attr, stack[len(stack)-1].attr
				cur = &ioSpan{elem: fr.name, label: mod + " connection " + conn + " " + fr.name}
				cur.key = strings.ToLower(mod) + "|" + strings.ToLower(conn) + "|" + fr.name
				cur.start = off
				depth = 0
			}
			stack = append(stack, fr)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			if cur == nil {
				continue
			}
			end := int(dec.InputOffset()) + bom
			if depth == 0 {
				cur.close, cur.end = off, end
				cur.selfClosing = end == off
				out = append(out, *cur)
				cur = nil
				continue
			}
			if depth == 1 && se.Name.Local == "Data" && len(cur.data) > 0 {
				d := &cur.data[len(cur.data)-1]
				d.end = end
				d.raw = doc[d.start:d.end]
			}
			depth--
		}
	}
	return out, nil
}
