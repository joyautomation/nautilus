package writer

import (
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// The FBD routine's online edit (logix/deploy).
//
// An online edit sends the routine and the tags it names as context, and
// never a value: Studio ignores a context tag's data for a tag it has and
// creates a tag it does not have WITH the data (measured on Echo,
// 2026-12-02), and deploy creates none. So the partial carries each tag as
// a name and a shape only, and what the routine keeps in tag data, a
// block's stored settings, is listed for deploy to compare with the
// controller: an online edit cannot change them.

// SettingKind is a CodeValue's Kind for an FBD stored setting.
const SettingKind = "SETTING"

// WriteFBDOnline lowers an FBD program to its online edit: the
// Routine-target partial with every context tag without its data, and
// the stored settings the source states (a block's or Add-On Instruction
// instance's initializer, a global instance's manifest init:), as
// CodeValues of Kind SettingKind. A setting on a pin a wire drives is
// left out: the wire writes that member every scan, and its data is the
// last value, not a setting.
func WriteFBDOnline(src string, opts Options) ([]byte, []CodeValue, []Diag, error) {
	if err := refuseIncomplete(src); err != nil {
		return nil, nil, nil, err
	}
	w, err := lowerFBD(src, opts)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(w.diags) > 0 {
		sort.SliceStable(w.diags, func(i, j int) bool { return w.diags[i].Line < w.diags[j].Line })
		return nil, nil, w.diags, nil
	}
	wired := w.wiredPins()
	var vals []CodeValue
	for _, k := range w.tagOrder {
		t := w.tags[k]
		for _, s := range t.set {
			if wired[k+"."+strings.ToLower(s.member)] {
				continue
			}
			vals = append(vals, CodeValue{Scope: t.scope, Tag: t.name, Member: s.member, Value: s.value, Kind: SettingKind, Pin: s.pin, Time: s.time, Call: s.call})
		}
	}
	return w.routine(true), vals, nil, nil
}

// wiredPins is every block or instance pin a line drives, as
// "<instance>.<pin>", lower-case, by the source's instance name.
func (w *fbdWriter) wiredPins() map[string]bool {
	out := map[string]bool{}
	for _, p := range w.pages {
		for _, l := range p.lines {
			if l.to != nil && (l.to.kind == "Block" || l.to.kind == "AddOnInstruction") {
				out[strings.ToLower(l.to.operand)+"."+strings.ToLower(l.toParam)] = true
			}
		}
	}
	return out
}

// aoiSettings is what an Add-On Instruction instance's source states:
// the parameters its initializer names (a global instance: its manifest
// init:), with the values its data carries.
func aoiSettings(data []aoiMember, init string, external bool, name string, inits map[string]any) []fbdSetting {
	var named map[string]string
	switch {
	case strings.TrimSpace(init) != "":
		named, _ = ParseInit(init)
	case external:
		iv, _, _ := ir.Lookup(inits, name)
		named, _ = manifestInit(iv)
	}
	var out []fbdSetting
	for _, m := range data {
		for n := range named {
			if strings.EqualFold(n, m.Name) {
				out = append(out, fbdSetting{member: m.Name, pin: n, value: m.Value})
			}
		}
	}
	return out
}
