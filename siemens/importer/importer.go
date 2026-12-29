// Package importer brings a change made on the S7-1500 back into the
// project's ST (docs/design/siemens-ide.md, naut siemens pull).
//
// It does so in three steps. Merge: the CPU's block is compared with the one
// siemens/writer writes for the project, statement by statement, and only
// what differs is put into the ST, in the smallest piece that differs; the
// rest of the file stays byte for byte. Translate: such a piece becomes the
// ST a person would write, `"naut_Tags".Level` is Level and the 64-bit wrap
// of an integer store is count + 1. Prove: the new ST is written to SCL
// again, all of it, and every block must be what the CPU has.
//
// Only the last step is trusted. Merge and translate may be wrong or give
// up; what they made is then not proved and nothing is changed. So the one
// place that must be right is what counts as the same: Same (same.go).
//
// The package knows the SCL reader and the ST lexer, not the writer, which
// the caller hands in.
package importer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// Key names a block or a PLC data type, which may share a name.
type Key struct {
	Type bool
	Name string
}

// Source is where a written block came from: the project's file, and for
// each line below its BEGIN the file's line, 0 for none (siemens/writer's
// Source).
type Source struct {
	Path string
	Body []int
}

// Written is what the writer makes of a project.
type Written struct {
	Blocks  map[Key]*scl.Block
	Sources map[Key]Source
}

// Stop is why a pull stops.
type Stop struct {
	Block string
	Line  int    // of the CPU's block, 0 for none
	Code  string // what is there
	Why   string
}

func (s *Stop) Error() string {
	var b strings.Builder
	if s.Block != "" {
		b.WriteString(s.Block + ": ")
	}
	if s.Line > 0 {
		fmt.Fprintf(&b, "line %d: ", s.Line)
	}
	if s.Code != "" {
		b.WriteString(s.Code + ": ")
	}
	b.WriteString(s.Why)
	return b.String()
}

// AsTIAReads is an SCL source as TIA takes it in: a file without a byte
// order mark is Windows-1252 to it, so ± in a comment becomes Â±. What the
// writer writes is compared with TIA's export only through this.
func AsTIAReads(src []byte) []byte {
	var b strings.Builder
	for _, c := range src {
		r := rune(c)
		if c >= 0x80 && c < 0xA0 {
			if w := cp1252[c-0x80]; w != 0 {
				r = w
			}
		}
		b.WriteRune(r)
	}
	return []byte(b.String())
}

// cp1252 is Windows-1252 from 0x80 to 0x9F, 0 where it has no character.
var cp1252 = [32]rune{
	'€', 0, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0, 'Ž', 0,
	0, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0, 'ž', 'Ÿ',
}

// Read reads the files the writer writes (naut_Main.scl, naut_Tags.db,
// naut_Motor.udt) as TIA has them once it took them in. from holds the
// source of each, by file.
func Read(files map[string][]byte, from map[string]Source) (*Written, error) {
	out := &Written{Blocks: map[Key]*scl.Block{}, Sources: map[Key]Source{}}
	for name, data := range files {
		b, err := scl.ReadSource(AsTIAReads(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		k := Key{b.Kind == scl.DataType, b.Name}
		out.Blocks[k], out.Sources[k] = b, from[name]
	}
	return out, nil
}
