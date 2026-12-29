package importer

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// Project is the project a change is brought into.
type Project struct {
	// Prefix is its block prefix, and Tags the name of its tags' data
	// block without it.
	Prefix, Tags string
	// Files are its .st files, by the name Source.Path gives them.
	Files map[string]string
	// Write writes the project with files in place of its own. An error is
	// why the writer refuses it.
	Write func(files map[string]string) (*Written, error)
}

// Pulled is what a pull makes: nothing is written by this package.
type Pulled struct {
	Files map[string]string // the files that change
	Did   map[Key][]string  // by block, what was done
	Notes map[Key][]Note    // by block, the forms taken for the same
	Lost  map[Key][]string  // by block, comments that are not brought in
	// Written is what the new ST writes.
	Written *Written
}

// Pull brings the CPU's side of the blocks in take into the project's ST.
// cpu holds them as the CPU has them, nil for one it has no more. On an
// error nothing is to be changed; a *Stop says where in the CPU's block.
func Pull(p Project, take []Key, cpu map[Key]*scl.Block) (*Pulled, error) {
	before, err := p.Write(p.Files)
	if err != nil {
		return nil, fmt.Errorf("the project as it is does not write: %w", err)
	}
	out := &Pulled{Files: map[string]string{}, Did: map[Key][]string{}, Notes: map[Key][]Note{}, Lost: map[Key][]string{}}
	edits := map[string][]edit{}
	for _, k := range take {
		c, w := cpu[k], before.Blocks[k]
		if c == nil || w == nil {
			continue // the proof says whether that can be
		}
		if _, stop := Same(c, w, p.Prefix); stop == nil && len(commentsOf(c)) == 0 {
			continue
		}
		m, err := p.merge(k, w, c, before.Sources[k])
		if err != nil {
			if s, ok := err.(*Stop); ok {
				s.Block = k.Name
				return nil, s
			}
			return nil, &Stop{Block: k.Name, Why: err.Error()}
		}
		path := before.Sources[k].Path
		edits[path] = append(edits[path], m.edits...)
		out.Did[k], out.Lost[k] = m.did, m.lost
	}
	files := maps.Clone(p.Files)
	for path, es := range edits {
		if len(es) == 0 {
			continue
		}
		s, err := apply(p.Files[path], es)
		if err != nil {
			return nil, &Stop{Why: err.Error()}
		}
		if err := commentsKept(p.Files[path], s); err != nil {
			return nil, err
		}
		files[path], out.Files[path] = s, s
	}

	// The proof.
	after, err := p.Write(files)
	if err != nil {
		return nil, &Stop{Why: "with the CPU's change in it the project does not build: " + err.Error()}
	}
	taken := map[Key]bool{}
	for _, k := range take {
		taken[k] = true
	}
	all := maps.Clone(before.Blocks)
	maps.Copy(all, after.Blocks)
	for _, k := range take {
		all[k] = nil
	}
	for _, k := range sorted(all) {
		w := after.Blocks[k]
		switch {
		case !taken[k]:
			if b := before.Blocks[k]; w == nil || b == nil || Sum(w, p.Prefix) != Sum(b, p.Prefix) {
				return nil, &Stop{Block: k.Name, Why: "the change would alter this block too, which the CPU has not changed"}
			}
		case w == nil && cpu[k] == nil:
		case w == nil:
			return nil, &Stop{Block: k.Name, Why: "the CPU has this block, and the project has nothing that makes it"}
		case cpu[k] == nil:
			return nil, &Stop{Block: k.Name, Why: "gone from the CPU, and the project makes it"}
		default:
			notes, stop := Same(cpu[k], w, p.Prefix)
			if stop != nil {
				return nil, stop
			}
			out.Notes[k] = notes
		}
	}
	out.Written = after
	return out, nil
}

func sorted(m map[Key]*scl.Block) []Key {
	return slices.SortedFunc(maps.Keys(m), func(a, b Key) int {
		if a.Type != b.Type {
			if a.Type {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

func commentsOf(b *scl.Block) []scl.Token {
	return slices.DeleteFunc(slices.Clone(b.Body), func(t scl.Token) bool { return t.Kind != scl.Comment })
}

// merge finds the edits that bring the ST of block k, written as w, to c.
func (p Project) merge(k Key, w, c *scl.Block, from Source) (*merger, error) {
	if d := declarations(c, w); len(d) > 0 {
		return nil, &Stop{Why: "changed outside its code, which a pull does not take yet: " + strings.Join(d, "; ")}
	}
	src, ok := p.Files[from.Path]
	switch {
	case w.Kind != scl.FunctionBlock && w.Kind != scl.Function:
		return nil, &Stop{Why: "nautilus generates this block: a change in it has no place in your program"}
	case !ok:
		return nil, &Stop{Why: "it is written in " + from.Path + ", and a pull changes only .st files"}
	case !slices.ContainsFunc(from.Body, func(l int) bool { return l > 0 }):
		return nil, &Stop{Why: "it is a block of the project's library, or one nautilus adds: a pull does not change those yet"}
	}
	name := strings.TrimPrefix(k.Name, p.Prefix)
	f, err := readST(src)
	if err != nil {
		return nil, err
	}
	stmts, start, err := f.body(name)
	if err != nil {
		return nil, err
	}
	// Which statement each written line is of: from the file written once
	// more with every statement on a line of its own.
	spread, owner := f.spread(stmts)
	files := maps.Clone(p.Files)
	files[from.Path] = spread
	again, err := p.Write(files)
	if err != nil {
		return nil, fmt.Errorf("the file with a statement a line does not write: %w", err)
	}
	b := again.Blocks[k]
	if b == nil || Sum(b, p.Prefix) != Sum(w, p.Prefix) {
		return nil, fmt.Errorf("the file with a statement a line is not the same program")
	}
	return mergeBlock(f, stmts, start, owner, again.Sources[k].Body, b, c, p.Prefix, p.Tags)
}

// commentsKept makes sure that every comment of the old ST is in the new
// one, in its order: the proof does not see comments.
func commentsKept(old, new string) error {
	a, err := readST(old)
	if err != nil {
		return err
	}
	b, err := readST(new)
	if err != nil {
		return &Stop{Why: "with the CPU's change in it the ST does not read: " + err.Error()}
	}
	at := 0
	for _, c := range a.comments {
		for at < len(b.comments) && new[b.comments[at].from:b.comments[at].to] != old[c.from:c.to] {
			at++
		}
		if at == len(b.comments) {
			return &Stop{Why: "a comment of the ST would be lost with what is gone from the CPU: " + firstLine(old[c.from:c.to])}
		}
		at++
	}
	return nil
}
