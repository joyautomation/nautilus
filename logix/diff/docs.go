package diff

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Documentation is what every program routine in an L5X document says
// beside its code, by folded "program/routine": its description, its rung or
// ST comments, its FBD sheet descriptions and text boxes. Each piece is its
// kind and its text, spacing collapsed, in the routine's order.
//
// A comparison of two routines whose code differs stops at the code, so
// what a replaced routine loses of this is not in its details.
func Documentation(doc []byte) (map[string][]string, error) {
	f, err := l5x.Parse(doc)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, p := range ctrl(f).Programs {
		for _, r := range p.Routines {
			var ds []string
			add := func(kind, text string) {
				if t := strings.Join(strings.Fields(text), " "); t != "" {
					ds = append(ds, kind+" "+t)
				}
			}
			add("description", r.Description)
			switch r.Type {
			case "RLL":
				for _, g := range r.Rungs {
					add("rung comment", g.Comment)
				}
			case "ST":
				for _, t := range lexST(r.Text) {
					if t.kind == tComment {
						add("ST comment", t.text)
					}
				}
			case "FBD":
				if m, _ := fbdOf(r.Raw, true); m != nil {
					for _, t := range m.texts {
						if s, ok := strings.CutPrefix(t, "sheet: "); ok {
							add("sheet description", s)
						} else {
							add("text box", strings.TrimPrefix(t, "textbox: "))
						}
					}
				}
			}
			out[fold(p.Name+"/"+r.Name)] = ds
		}
	}
	return out, nil
}
