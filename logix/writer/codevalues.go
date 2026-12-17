package writer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// CodeValue is a value the program decides that lives only in a tag's
// data, not in its logic text: a timer's or counter's literal preset (the
// rung reads TON(d,?,?)), a MESSAGE tag's parameters (the rung reads
// MSG(rd)). An online edit never writes a tag's data (logix/deploy), so a
// change to one of these cannot go online: logix/deploy compares them
// with the controller's and asks for a download when they differ (#1696).
//
// A literal preset in a ladder FUNCTION_BLOCK's body counts too: it is
// the Add-On Instruction definition's (a local's DefaultData), which no
// online edit changes.
//
// Not here, because the logic text carries them and the logic diff sees
// them: an ST block's preset (t.PRE := 2000;), the preset of a block any
// MOVE writes (a variable preset, a computed index), an Add-On
// Instruction's arguments (operands of the call). An initial value is the
// plant's once downloaded, never code.
type CodeValue struct {
	// Scope is "" for a controller tag, else the program's name; Tag the
	// tag's name, as the controller exports it.
	Scope, Tag string
	// AOI names the Add-On Instruction whose definition holds the value,
	// for a local tag of a ladder FUNCTION_BLOCK's body (its DefaultData;
	// Scope is then ""). An online edit cannot change a definition.
	AOI string
	// Element is the array element, "" for a whole tag: "[3]".
	Element string
	// Member is what the value is: "PRE" for a preset, else the name of
	// a MessageParameters attribute ("RemoteElement", "ConnectionPath").
	Member string
	// Value is the project's value: a preset in milliseconds or counts,
	// a message parameter as the writer writes it.
	Value string
	// Kind is "TIMER", "COUNTER" or "MESSAGE", or SettingKind for an FBD
	// block's stored setting (WriteFBDOnline): Member is then the backing
	// tag's or Add-On Instruction parameter's member, Value its Decorated
	// spelling.
	Kind string
	// Pin is a SettingKind value's name in the source's initializer (PT
	// for a TONR's PRE), for the message that says how to keep the
	// controller's.
	Pin string
	// Time says a SettingKind value is a TIME in the source (T#2S),
	// milliseconds in the data.
	Time bool
	// Call says a SettingKind value is a literal on the call's pin
	// (ADD(A, 5.0), Dly(IN := x, PT := T#2S)), not an initializer's.
	Call bool
}

// CodeValues lists the code values the program at path puts in tag
// data, sorted by tag.
func CodeValues(path, src string, opts Options) ([]CodeValue, error) {
	lw, err := lowerAny(path, src, opts)
	if err != nil {
		return nil, err
	}
	if len(lw.diags) > 0 {
		parts := make([]string, len(lw.diags))
		for i, d := range lw.diags {
			parts[i] = d.String()
		}
		return nil, fmt.Errorf("%d construct(s) outside the Logix v1 subset: %s", len(lw.diags), strings.Join(parts, "; "))
	}
	var out []CodeValue
	tags := append(append([]tagDef{}, lw.ctrlTags...), lw.progTags...)
	out = append(out, codeValuesOf(tags, "", lw.movedPre)...)
	for _, a := range lw.aoiOrder {
		out = append(out, codeValuesOf(a.Locals, a.Name, a.movedPre)...)
	}
	return out, nil
}

// codeValuesOf is the code values of one tag list: a program's, or an
// Add-On Instruction's locals (aoi names it). A block whose preset a MOVE
// in the logic writes is skipped whole: its PRE is the logic's.
func codeValuesOf(tags []tagDef, aoi string, movedPre map[string]bool) []CodeValue {
	var out []CodeValue
	for _, t := range tags {
		switch {
		case t.Message != nil:
			m := t.Message
			for _, a := range [][2]string{
				{"MessageType", m.Type}, {"RemoteElement", m.Remote}, {"RequestedLength", m.Length},
				{"ConnectedFlag", m.Connected}, {"ConnectionPath", m.Path}, {"LocalElement", m.Local},
				{"CacheConnections", m.Cache},
			} {
				if a[1] == "" {
					continue // not written: the controller's default
				}
				out = append(out, CodeValue{Scope: t.Scope, Tag: t.Name, AOI: aoi, Member: a[0], Value: a[1], Kind: "MESSAGE"})
			}
		case t.DataType == "TIMER" || t.DataType == "COUNTER":
			key := strings.ToLower(t.Name)
			if movedPre[key] {
				continue // the logic sets this block's preset
			}
			if t.Dim == 0 {
				if t.PresetLit {
					out = append(out, CodeValue{Scope: t.Scope, Tag: t.Name, AOI: aoi, Member: "PRE", Value: strconv.FormatInt(t.Preset, 10), Kind: t.DataType})
				}
				continue
			}
			idx := make([]int, 0, len(t.Presets))
			for i := range t.Presets {
				idx = append(idx, i)
			}
			sort.Ints(idx)
			for _, i := range idx {
				if movedPre[fmt.Sprintf("%s[%d]", key, i)] {
					continue // this element's preset is a MOVE's
				}
				out = append(out, CodeValue{Scope: t.Scope, Tag: t.Name, AOI: aoi, Element: fmt.Sprintf("[%d]", i), Member: "PRE", Value: strconv.FormatInt(t.Presets[i], 10), Kind: t.DataType})
			}
		}
	}
	return out
}

// AOIPresets is what a program's Add-On Instructions, lowered from source,
// say of each local timer's and counter's preset: the words a kept
// instance's data is read against (logix-kept-packed-presets).
type AOIPresets struct {
	// AOIs are the Add-On Instructions lowered from source, by their own
	// spelling.
	AOIs []string
	// Literal are the literal presets, as CodeValues lists them.
	Literal []CodeValue
	// Logic are the presets the logic sets (a pre-of variable, a MOVE into
	// .PRE): Member is "PRE", Value "". Such a preset has no literal; the
	// instance's data holds what the logic last wrote.
	Logic []CodeValue
}

// AOIPresetsOf is AOIPresets of the program at path.
func AOIPresetsOf(path, src string, opts Options) (*AOIPresets, error) {
	lw, err := lowerAny(path, src, opts)
	if err != nil {
		return nil, err
	}
	if len(lw.diags) > 0 {
		return nil, fmt.Errorf("%s", lw.diags[0].String())
	}
	out := &AOIPresets{}
	for _, a := range lw.aoiOrder {
		out.AOIs = append(out.AOIs, a.Name)
		for _, v := range codeValuesOf(a.Locals, a.Name, a.movedPre) {
			if v.Kind == "TIMER" || v.Kind == "COUNTER" {
				out.Literal = append(out.Literal, v)
			}
		}
		for _, t := range a.Locals {
			if (t.DataType == "TIMER" || t.DataType == "COUNTER") && t.Dim == 0 && a.movedPre[strings.ToLower(t.Name)] {
				out.Logic = append(out.Logic, CodeValue{Tag: t.Name, AOI: a.Name, Member: "PRE", Kind: t.DataType})
			}
		}
	}
	return out, nil
}
