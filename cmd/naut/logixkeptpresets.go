package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The presets in a kept tag's data (logix-kept-packed-presets).
//
// A tag whose type holds a timer or a counter keeps its data only when
// every preset in it is the project's: a literal preset is code (#273), so
// the kept data never speaks for one. Each preset is read from the data
// (logix/diff packedpresets.go, which reads nothing it cannot prove) and
// compared with what the project's sources say of it:
//
//   - a literal (TON(PT := T#5S) in an Add-On Instruction's body, the
//     literal an FBD line wires to a timer's PT, an FBD timer's stored
//     setting): the data's PRE must be it;
//   - set by the logic (an Add-On Instruction local's pre-of variable, a
//     MOVE into its .PRE): no literal states it, so the data's PRE is the
//     logic's last value, and goes with the rest (ruling, naut-king
//     2026-12-17). The plan names such presets. A pre-of variable's seed
//     the user edits is an edit of the type's source: the tag's sum no
//     longer matches, and the project's value goes;
//   - anything else (a reference that drives an FBD timer's PT, a type
//     whose layout is not measured, a CONTROL, an Add-On Instruction not
//     written from source): not kept, by name.
//
// The comparison runs at the import and again at every write. For an FBD
// timer that adds cover: the literal is in a routine, not in the tag's sum.
// For an Add-On Instruction it repeats the import's result: the literal is
// in the block's own source, which the sum holds.

// presetWords is what the project's sources say of presets.
type presetWords struct {
	// aois are the Add-On Instructions lowered from source, folded.
	aois map[string]bool
	// literal and logic are by folded "aoi.local".
	literal map[string]int64
	logic   map[string]bool
	// fbd is an FBD_TIMER's PRE by folded label: its literal, "" for one a
	// reference drives.
	fbd map[string]string
	// layouts are the written Add-On Instructions' packed layouts, by
	// folded name; layoutWhy why one has none.
	layouts   map[string]*diff.AOILayout
	layoutWhy map[string]string
}

// logixWriteFiles are the program files a write of the whole project
// renders, and the scan they take; why is set when there are none.
func logixWriteFiles(m *project.Manifest) (files []string, scan project.Duration, why string) {
	tgt := m.Target.Logix
	for _, rp := range tgt.Programs {
		for _, rr := range rp.Routines {
			files = append(files, rr.File)
		}
	}
	if len(tgt.Programs) == 0 && len(m.Tasks) == 1 {
		files = []string{m.Tasks[0].Program}
	}
	if len(files) == 0 {
		return nil, 0, project.ManifestName + ": " + severalTasks
	}
	if len(m.Tasks) > 0 {
		scan = m.Tasks[0].Scan
	}
	return files, scan, ""
}

// projectPresets reads what the sources of the project in dir say of
// presets, with the layouts of the Add-On Instructions pieces write; why
// is set when they do not read.
func projectPresets(dir string, m *project.Manifest, pieces []diff.Piece) (*presetWords, string) {
	w := &presetWords{aois: map[string]bool{}, literal: map[string]int64{}, logic: map[string]bool{}, fbd: map[string]string{}}
	files, scan, why := logixWriteFiles(m)
	if why != "" {
		return nil, why
	}
	addAOIs := func(ap *writer.AOIPresets) {
		for _, a := range ap.AOIs {
			w.aois[strings.ToLower(a)] = true
		}
		for _, v := range ap.Literal {
			if n, err := strconv.ParseInt(v.Value, 10, 64); err == nil && v.Element == "" {
				w.literal[strings.ToLower(v.AOI+"."+v.Tag)] = n
			}
		}
		for _, v := range ap.Logic {
			w.logic[strings.ToLower(v.AOI+"."+v.Tag)] = true
		}
	}
	for _, f := range files {
		p, err := loadLogixProjectFile(dir, m, f, scan)
		if err != nil {
			return nil, f + ": " + err.Error()
		}
		wopts := logixWriterOptions(p, p.target.Program, p.target.Routine, nil, &diff.Options{Refuse: map[string]string{}})
		src, path := p.source, p.program
		if p.target.Language == "fbd" {
			vals, err := writer.FBDTimerPresets(p.source, wopts)
			if err != nil {
				return nil, f + ": its timers' presets do not read: " + err.Error()
			}
			for _, v := range vals {
				label := v.Tag
				if v.Scope != "" {
					label = v.Scope + "." + v.Tag
				}
				w.fbd[strings.ToLower(label)] = v.Value
			}
			decl, ok := fbdDeclarations(p.source)
			if !ok {
				continue
			}
			src, path = decl, "decls.st"
		}
		ap, err := writer.AOIPresetsOf(path, src, wopts)
		if err != nil {
			return nil, f + ": its blocks' presets do not read: " + err.Error()
		}
		addAOIs(ap)
	}
	w.layouts, w.layoutWhy = aoiLayouts(pieces)
	return w, ""
}

// aoiLayouts are the packed layouts (diff.LayoutOf) of the Add-On
// Instructions in pieces, by folded name, and why one has none.
func aoiLayouts(pieces []diff.Piece) (map[string]*diff.AOILayout, map[string]string) {
	return aoiLayoutsBy(pieces, diff.LayoutOf)
}

// aoiLayoutsBy is of under each Add-On Instruction of pieces, by folded
// name, and why one has none.
func aoiLayoutsBy(pieces []diff.Piece, of func(*l5x.AddOnInstruction) (*diff.AOILayout, error)) (map[string]*diff.AOILayout, map[string]string) {
	out, why := map[string]*diff.AOILayout{}, map[string]string{}
	for _, pc := range pieces {
		f, err := l5x.Parse(pc.XML)
		if err != nil || f.Controller == nil {
			continue
		}
		for _, a := range f.Controller.AOIs {
			k := strings.ToLower(a.Name)
			if out[k] != nil || why[k] != "" {
				continue
			}
			if l, err := of(a); err != nil {
				why[k] = err.Error()
			} else {
				out[k] = l
			}
		}
	}
	return out, why
}

// aoiShapes is how the Add-On Instructions of some pieces hold an
// instance's data, by folded name: their member order (diff.MemberOrder),
// and their packed positions (diff.PositionsOf), or why those are not known.
type aoiShapes struct {
	order  map[string]string
	pos    map[string]*diff.AOILayout
	posWhy map[string]string
}

func aoiShapesOf(pieces []diff.Piece) aoiShapes {
	sh := aoiShapes{order: map[string]string{}}
	sh.pos, sh.posWhy = aoiLayoutsBy(pieces, diff.PositionsOf)
	for _, pc := range pieces {
		f, err := l5x.Parse(pc.XML)
		if err != nil || f.Controller == nil {
			continue
		}
		for _, a := range f.Controller.AOIs {
			if k := strings.ToLower(a.Name); sh.order[k] == "" {
				sh.order[k] = diff.MemberOrder(a)
			}
		}
	}
	return sh
}

// samePositions is why the tag of type typ, holding data, cannot keep it
// at the import, "" when it can. The import may declare a block's members
// in another order than the upload, and an instance's data is read by the
// definition the write sends. Every Add-On Instruction the type reaches
// that the project writes declares its members as the upload's does; or,
// by the packed layout (diff.PositionsOf), the tag's own type reads data
// alike (each member the same value where it puts it as where the
// upload's puts it), and any other holds each member where the upload's
// does. One kept as uploaded is the upload's. The member order is also in
// the tag's sum (tagSums), so a write after the import holds to it.
func samePositions(typ, data string, byName map[string]writer.Definition, render, up aoiShapes) string {
	for _, d := range reach(typ, byName) {
		if !d.AOI {
			continue
		}
		k := strings.ToLower(d.Name)
		if render.order[k] == "" || render.order[k] == up.order[k] {
			continue
		}
		if w := render.posWhy[k]; w != "" {
			return "where the project's " + d.Name + " holds an instance's data is not known: " + w
		}
		alike := render.pos[k].Equal(up.pos[k])
		if strings.EqualFold(d.Name, typ) {
			alike = render.pos[k].ReadsAlike(up.pos[k], data)
		}
		if !alike {
			return fmt.Sprintf("the project's %s holds an instance's data in other places than the upload's (its members are declared in another order), and the kept data would give members other values", d.Name)
		}
	}
	return ""
}

// checkPresets says whether the kept data of the tag label, of type typ,
// may go as far as its presets go: why is set when it may not, and logic
// lists the presets the logic sets (named on the plan's line).
func checkPresets(label, typ, data string, w *presetWords, byName map[string]writer.Definition) (logic []string, why string) {
	if !timing(typ, byName) {
		return nil, ""
	}
	if w == nil {
		return nil, "its type holds a timer or a counter, and the project's presets do not read"
	}
	k := strings.ToLower(typ)
	switch {
	case strings.EqualFold(typ, "FBD_TIMER"):
		pre, err := diff.FBDTimerPreset(data)
		if err != nil {
			return nil, "its timer's preset in the kept data does not read: " + err.Error()
		}
		lit, ok := w.fbd[strings.ToLower(label)]
		switch {
		case !ok:
			return nil, "no FBD routine of the project writes this timer, so no literal states its preset"
		case lit == "":
			return nil, "a reference drives its timer's PT, so no literal states its preset"
		case lit != strconv.FormatInt(pre, 10):
			return nil, fmt.Sprintf("its timer's preset is %d in the kept data and %s in the project: a literal preset is code, and the project's goes", pre, lit)
		}
		return nil, ""
	case w.layouts[k] != nil:
		if !w.aois[k] {
			return nil, fmt.Sprintf("%s is not written from the project's source, so no literal states its timers' presets", typ)
		}
		timers, err := diff.AOITimers(data, w.layouts[k])
		if err != nil {
			return nil, "its timers' presets in the kept data do not read: " + err.Error()
		}
		for _, t := range timers {
			key := strings.ToLower(typ + "." + t.Local)
			lit, isLit := w.literal[key]
			switch {
			case isLit && lit != t.Pre:
				return nil, fmt.Sprintf("its %s %s's preset is %d in the kept data and %d in %s: a literal preset is code, and the project's goes", strings.ToLower(t.Kind), t.Local, t.Pre, lit, typ)
			case isLit:
			case w.logic[key]:
				logic = append(logic, t.Local)
			default:
				return nil, fmt.Sprintf("%s's %s %s has no literal preset in the project, and its logic does not set one", typ, strings.ToLower(t.Kind), t.Local)
			}
		}
		return logic, ""
	case w.layoutWhy[k] != "":
		return nil, "its timers' presets in the kept data cannot be read with certainty: " + w.layoutWhy[k]
	}
	return nil, fmt.Sprintf("its type %s holds a timer, a counter or a control whose preset in the kept data is not read", typ)
}
