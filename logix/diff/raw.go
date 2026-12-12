package diff

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The raw backstop. lang/l5x models only part of an export; whatever it
// does not read, the structured comparison cannot see, and a real
// difference there would read SAME. So every item also gets a canonical
// form of its XML (attributes sorted, whitespace collapsed, volatile export
// stamps pinned) and an item whose structured verdict is SAME or
// EQUIVALENT-TEXT but whose canonical XML differs is CHANGED. Fail closed:
// what the comparison does not examine never reads SAME.
//
// Only an explicit allowlist of parts is dropped from the canonical form:
// descriptions and comments (reported by the structured comparison as
// EQUIVALENT-TEXT), and the rung and ST text that the structured comparison
// reads itself.

type xnode struct {
	name  string
	attrs [][2]string
	text  string
	kids  []*xnode
}

func parseTree(src []byte) (*xnode, error) {
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	root := &xnode{}
	stack := []*xnode{root}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		cur := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xnode{name: t.Name.Local}
			for _, a := range t.Attr {
				n.attrs = append(n.attrs, [2]string{a.Name.Local, a.Value})
			}
			sort.Slice(n.attrs, func(i, j int) bool { return n.attrs[i][0] < n.attrs[j][0] })
			cur.kids = append(cur.kids, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			cur.text += string(t)
		}
	}
	if len(root.kids) == 0 {
		return nil, fmt.Errorf("no XML element")
	}
	return root.kids[0], nil
}

func (n *xnode) attr(name string) string {
	for _, a := range n.attrs {
		if a[0] == name {
			return a[1]
		}
	}
	return ""
}

func (n *xnode) child(name string) *xnode {
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

// cosmetic parts: dropped from the canonical form (compared by the
// structured pass as text).
func cosmetic(parent, n *xnode) bool {
	switch n.name {
	case "Description", "Comment", "Comments":
		return true
	case "Text":
		return parent != nil && parent.name == "Rung"
	case "Line":
		return parent != nil && parent.name == "STContent"
	}
	return false
}

// canon is the canonical text of n, one element per line, minus the
// children named in skip and the cosmetic parts. root's own Name is left
// out (the item is keyed by it).
func canon(n *xnode, skip map[string]bool) string {
	var b strings.Builder
	var walk func(parent, n *xnode, depth int, root bool)
	walk = func(parent, n *xnode, depth int, root bool) {
		b.WriteString(strings.Repeat(" ", depth))
		b.WriteString("<" + n.name)
		for _, a := range n.attrs {
			if root && a[0] == "Name" {
				continue
			}
			fmt.Fprintf(&b, " %s=%q", a[0], a[1])
		}
		b.WriteString(">")
		if t := strings.Join(strings.Fields(n.text), " "); t != "" {
			b.WriteString(" " + t)
		}
		b.WriteString("\n")
		for _, k := range n.kids {
			if cosmetic(n, k) || (root && skip[k.name]) {
				continue
			}
			walk(n, k, depth+1, false)
		}
	}
	walk(nil, n, 0, true)
	return b.String()
}

// rawItems is what an export holds, item by item.
type rawItems struct {
	canon map[string]string // "kind name" (folded) -> canonical text
	// refuse lists items the diff cannot judge, with the reason: an
	// online-edit marker, or source-protected code. Items are
	// {kind, name, reason}.
	refuse []Item
}

func rawOf(xmlSrc []byte) (*rawItems, error) {
	src := l5x.Normalize(xmlSrc, l5x.NormalizeOptions{PinIDs: true})
	root, err := parseTree(src)
	if err != nil {
		return nil, err
	}
	r := &rawItems{canon: map[string]string{}}
	handled := map[*xnode]bool{}
	ctrl := root.child("Controller")
	if ctrl == nil {
		return r, nil
	}
	put := func(kind, name string, n *xnode, skip ...string) {
		sk := map[string]bool{}
		for _, s := range skip {
			sk[s] = true
		}
		r.canon[kind+" "+fold(name)] = canon(n, sk)
	}
	put("controller", ctrl.attr("Name"), ctrl, "Tasks", "Programs", "Tags", "DataTypes", "AddOnInstructionDefinitions", "Modules")
	tags := func(scope string, list *xnode) {
		if list == nil {
			return
		}
		for _, t := range list.kids {
			if t.name == "Tag" || t.name == "LocalTag" {
				put("tag", scopeName(scope, t.attr("Name")), t)
			}
		}
	}
	routines := func(owner string, list *xnode) {
		if list == nil {
			return
		}
		for _, rt := range list.kids {
			name := owner + "/" + rt.attr("Name")
			switch rt.name {
			case "Routine":
				put("routine", name, rt)
				if why := editMarker(rt); why != "" {
					r.refuse = append(r.refuse, Item{Kind: "routine", Name: name, Verdict: Refused, Details: []string{why}})
				}
			case "EncodedData":
				handled[rt] = true
				r.refuse = append(r.refuse, Item{Kind: "routine", Name: name, Verdict: Refused,
					Details: []string{"source-protected (EncodedData): its code cannot be read, so nothing is claimed about it"}})
			}
		}
	}
	if l := ctrl.child("Tasks"); l != nil {
		for _, t := range l.kids {
			if t.name == "Task" {
				put("task", t.attr("Name"), t)
			}
		}
	}
	if l := ctrl.child("Modules"); l != nil {
		for _, m := range l.kids {
			if m.name == "Module" {
				put("module", m.attr("Name"), m)
			}
		}
	}
	if l := ctrl.child("DataTypes"); l != nil {
		for _, d := range l.kids {
			if d.name == "DataType" {
				put("udt", d.attr("Name"), d)
			}
		}
	}
	tags("", ctrl.child("Tags"))
	if l := ctrl.child("AddOnInstructionDefinitions"); l != nil {
		for _, a := range l.kids {
			if a.name != "AddOnInstructionDefinition" {
				continue
			}
			put("aoi", a.attr("Name"), a, "Routines", "LocalTags")
			tags("AOI:"+a.attr("Name"), a.child("LocalTags"))
			routines("AOI:"+a.attr("Name"), a.child("Routines"))
		}
	}
	if l := ctrl.child("Programs"); l != nil {
		for _, p := range l.kids {
			switch p.name {
			case "Program":
				put("program", p.attr("Name"), p, "Tags", "Routines")
				tags(p.attr("Name"), p.child("Tags"))
				routines(p.attr("Name"), p.child("Routines"))
			case "EncodedData":
				handled[p] = true
				r.refuse = append(r.refuse, Item{Kind: "program", Name: p.attr("Name"), Verdict: Refused,
					Details: []string{"source-protected (EncodedData): its code cannot be read, so nothing is claimed about it"}})
			}
		}
	}
	// Source-protected code anywhere else (an AOI, a data type...) is just as
	// unreadable: refuse it as its kind, not skip it.
	kinds := map[string]string{"DataTypes": "udt", "AddOnInstructionDefinitions": "aoi", "Modules": "module",
		"Tasks": "task", "Tags": "tag", "Programs": "program", "Routines": "routine"}
	var walk func(parent, n *xnode)
	walk = func(parent, n *xnode) {
		if n.name == "EncodedData" && parent != nil && !handled[n] {
			kind := kinds[parent.name]
			if kind == "" {
				kind = "encoded"
			}
			r.refuse = append(r.refuse, Item{Kind: kind, Name: n.attr("Name"), Verdict: Refused,
				Details: []string{"source-protected (EncodedData): its code cannot be read, so nothing is claimed about it"}})
		}
		for _, k := range n.kids {
			walk(n, k)
		}
	}
	walk(nil, ctrl)
	return r, nil
}

// editMarker says why a routine is an online-edit in progress: its body
// carries OnlineEditType (pending or test edits next to the original, so
// "the running body" is not what the file says), or a rung is in an edit
// zone. "" when it is a plain routine.
func editMarker(n *xnode) string {
	var why string
	var walk func(*xnode)
	walk = func(n *xnode) {
		if why != "" {
			return
		}
		if v := n.attr("OnlineEditType"); v != "" {
			why = fmt.Sprintf("carries online-edit markers (OnlineEditType=%q): the running body is not the last one in the file, so nothing is claimed about it", v)
			return
		}
		if n.name == "Rung" {
			if t := n.attr("Type"); t != "" && t != "N" {
				why = fmt.Sprintf("has a rung in an online-edit zone (Type=%q): nothing is claimed about it", t)
				return
			}
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(n)
	return why
}

// backstop raises any item the structured pass found SAME or
// EQUIVALENT-TEXT to CHANGED where the canonical XML differs, and adds the
// upload's refused items.
func (c *cmp) backstop(up, pr *rawItems) {
	for _, r := range up.refuse {
		replaced := false
		for i, it := range c.items {
			if it.Kind == r.Kind && fold(it.Name) == fold(r.Name) {
				c.items[i] = r
				replaced = true
			}
		}
		if !replaced {
			c.items = append(c.items, r)
		}
	}
	if pr == nil {
		return
	}
	for i, it := range c.items {
		if it.Verdict >= Changed {
			continue
		}
		if it.Kind == "udt-member" || it.Kind == "aoi-param" {
			continue // examined inside its udt / aoi
		}
		key := it.Kind + " " + fold(it.Name)
		u, uok := up.canon[key]
		p, pok := pr.canon[key]
		if !uok || !pok {
			// A kind the raw pass forgot would otherwise fail open.
			c.items[i].Verdict = Changed
			c.items[i].Details = append(c.items[i].Details, "not examined: no canonical form for it on one side, so it cannot be called the same")
			continue
		}
		if u == p {
			continue
		}
		c.items[i].Verdict = Changed
		c.items[i].Details = append(c.items[i].Details,
			"differs in parts this comparison does not examine: "+firstDifference(u, p))
	}
}

// firstDifference quotes the first canonical line where two items differ.
func firstDifference(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = strings.TrimSpace(al[i])
		}
		if i < len(bl) {
			y = strings.TrimSpace(bl[i])
		}
		if x != y {
			return fmt.Sprintf("upload %s | project %s", clipN(x, 90), clipN(y, 90))
		}
	}
	return "(no line differs)"
}

func clipN(s string, n int) string {
	if s == "" {
		return "(nothing)"
	}
	if len(s) > n {
		return s[:n-3] + "..."
	}
	return s
}
