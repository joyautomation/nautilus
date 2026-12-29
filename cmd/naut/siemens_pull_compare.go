package main

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// Verdicts of naut siemens pull, beside SAME, ADDED and STOPPED as
// naut logix pull has them.
const (
	siemensSame    = "SAME"
	siemensChanged = "CHANGED"
	siemensAdded   = "ADDED"
	siemensStopped = "STOPPED"
	siemensTaken   = "TAKEN"
	siemensKept    = "KEPT"
	// siemensOutside is a block without the project's block prefix: named
	// when it differs, never read and never pulled.
	siemensOutside = "OUTSIDE"
)

// siemensObject is one block or PLC data type of a TIA export.
type siemensObject struct {
	isType bool
	name   string
}

// siemensObjects keys an export's files (path below its directory → XML) by
// what they hold. A file under types/ is a PLC data type, any other a
// block; its name is the file's, which TIA's export escapes. twice holds the
// ones more than one file names.
func siemensObjects(files map[string][]byte) (out map[siemensObject][]byte, twice map[siemensObject]bool) {
	out, twice = map[siemensObject][]byte{}, map[siemensObject]bool{}
	for p, data := range files {
		if path.Ext(p) != ".xml" {
			continue
		}
		name := strings.TrimSuffix(path.Base(p), ".xml")
		if n, err := url.PathUnescape(name); err == nil {
			name = n
		}
		k := siemensObject{strings.HasPrefix(p, "types/"), name}
		if _, ok := out[k]; ok {
			twice[k] = true
		}
		out[k] = data
	}
	return out, twice
}

// exportStamp is when an export was made: all that differs between two
// exports of the same object.
var exportStamp = regexp.MustCompile(`<Created>[^<]*</Created>`)

func sameExport(a, b []byte) bool {
	return bytes.Equal(exportStamp.ReplaceAll(a, nil), exportStamp.ReplaceAll(b, nil))
}

// compareSiemensExports judges the CPU's export against the export of what
// the last deploy loaded. Both are TIA's own XML, so what TIA respells
// (capitals in constants, a comment's characters it read as Windows-1252)
// is on both sides. Only the blocks named with prefix are read.
func compareSiemensExports(prefix string, deployed, cpu map[string][]byte) []pullItem {
	was, wasTwice := siemensObjects(deployed)
	now, nowTwice := siemensObjects(cpu)
	var keys []siemensObject
	for k := range was {
		keys = append(keys, k)
	}
	for k := range now {
		if _, ok := was[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].name != keys[j].name {
			return keys[i].name < keys[j].name
		}
		return !keys[i].isType && keys[j].isType
	})
	items := []pullItem{}
	for _, k := range keys {
		a, inWas := was[k]
		b, inNow := now[k]
		kind := "block"
		if k.isType {
			kind = "type"
		}
		add := func(verdict string, details ...string) {
			if details == nil {
				details = []string{}
			}
			items = append(items, pullItem{kind, k.name, verdict, details})
		}
		if !strings.HasPrefix(k.name, prefix) {
			switch {
			case !inNow:
				add(siemensOutside, "no longer on the CPU")
			case !inWas:
				add(siemensOutside, "new on the CPU")
			case !sameExport(a, b):
				add(siemensOutside, "changed on the CPU")
			}
			continue
		}
		if wasTwice[k] || nowTwice[k] {
			add(siemensStopped, "two files of the export have this name")
			continue
		}
		var x, y *scl.Block
		var err error
		if inWas {
			if x, err = scl.ReadXML(a); err != nil {
				add(siemensStopped, "as deployed: "+err.Error())
				continue
			}
			kind = strings.ToLower(string(x.Kind))
		}
		if inNow {
			if y, err = scl.ReadXML(b); err != nil {
				add(siemensStopped, "on the CPU: "+err.Error())
				continue
			}
			kind = strings.ToLower(string(y.Kind))
		}
		switch {
		case !inNow:
			add(siemensChanged, "no longer on the CPU")
		case !inWas:
			add(siemensAdded, "new on the CPU")
		default:
			d := siemensBlockDiff(x, y)
			// SAME takes TIA's two exports being the same: the diff says
			// what differs only as far as the reader holds it.
			if len(d) == 0 && !sameExport(a, b) {
				d = []string{"the exports differ in what this check does not show (a block's number, an OB's priority, ...): compare in TIA Portal"}
			}
			if len(d) > 0 {
				add(siemensChanged, d...)
			} else {
				add(siemensSame)
			}
		}
	}
	return items
}

// cycleInfo is what SCL cannot say of an OB and TIA can change on its own:
// scl.Diff leaves Block.Info out.
var cycleInfo = []string{"CyclicTime", "PhaseOffset", "SecondaryType", "Number"}

// siemensBlockDiff says how the CPU's block differs from the deployed one:
// declarations and attributes one line each, then the code as a line diff.
// None means they are the same block.
func siemensBlockDiff(deployed, cpu *scl.Block) []string {
	var out []string
	code := false
	for _, d := range scl.Diff(cpu, deployed) {
		if d.Where == "code" {
			code = true // the first difference only: the line diff has all
			continue
		}
		out = append(out, d.String())
	}
	if deployed.Kind == scl.Organization {
		for _, k := range cycleInfo {
			if was, now := deployed.Info[k], cpu.Info[k]; was != now {
				note := ""
				if k == "CyclicTime" {
					note = " (microseconds)"
				}
				out = append(out, fmt.Sprintf("%s%s: %s, not %s", k, note, orNone(now), orNone(was)))
			}
		}
	}
	if code {
		d := unifiedDiff("deployed", "cpu", sclLines(deployed.Body), sclLines(cpu.Body))
		lines := strings.Split(strings.TrimSuffix(d, "\n"), "\n")
		if len(lines) > 2 {
			lines = lines[2:] // the two file names
		}
		out = append(out, lines...)
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// sclLines writes a block's code line by line, one blank between the words.
// The export keeps no layout the reader holds, so this is for reading, not
// for TIA.
func sclLines(body []scl.Token) string {
	var b strings.Builder
	line, prev := 0, ""
	for i, t := range body {
		s := t.String()
		switch {
		case i == 0:
		case t.Line != line:
			b.WriteByte('\n')
		case !slices.Contains([]string{".", "[", "]", ")", ",", ";"}, s) && !slices.Contains([]string{".", "[", "("}, prev):
			b.WriteByte(' ')
		}
		b.WriteString(s)
		line, prev = t.Line, s
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	return b.String()
}
