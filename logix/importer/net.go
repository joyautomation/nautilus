package importer

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
)

// What the import calls carried compiles. Each ladder file is compiled once
// when every file is lowered, which is all an ordinary export pays. For a
// file that does not compile, each of its rungs is tried alone, and the
// export is lowered again with the ones that fail refused from the start, so
// they keep their Logix text and nothing is folded into them (Import).

// rungAt is a rung of the export, by its index in its routine.
type rungAt struct {
	routine *l5x.Routine
	index   int
}

// ladderFile is a ladder file of the project, the Logix routine it came
// from and what was lowered into it.
type ladderFile struct {
	path, owner string
	p           *pou
}

// lowered is what a rung became: its own ladder, then that ladder with each
// later rung folded into it.
type lowered []fold

// fold is the rungs a step took in and the ladder rungs there were after it.
type fold struct {
	rungs  []rungAt
	ladder []outRung
}

// brokenFile is a ladder file that does not compile for a reason no rung of
// it has alone.
type brokenFile struct {
	ladderFile
	err error
}

// notCompiling is the rungs lowered to ladder that does not compile, each
// with its refusal, and the files that do not compile without one. A file
// that needs a library that does not parse is neither: the library's own
// trouble is the block's.
func (im *importer) notCompiling() (bad map[rungAt]*refusal, broken []brokenFile) {
	bad = map[rungAt]*refusal{}
	set := im.librarySet()
	for _, l := range im.ladders {
		src := string(im.proj.Files[l.path])
		libs := set.named(namesIn(fbcatalog.StripComments(src)))
		err := set.compiles(src, libs)
		if err == nil {
			continue
		}
		before := len(bad)
		for _, made := range l.p.lowered {
			im.judge(set, l.p, made, bad)
		}
		if _, unknown := err.(libraryError); !unknown && len(bad) == before {
			broken = append(broken, brokenFile{l, err})
		}
	}
	return bad, broken
}

// judge adds to bad the rungs of made that do not compile: the step that
// first breaks it. A rung whose declarations do not compile without it
// either is not judged, and none is refused twice.
func (im *importer) judge(s *librarySet, p *pou, made lowered, bad map[rungAt]*refusal) {
	fails := func(f fold) error {
		one, libs := s.alone(p, f.ladder...)
		err := s.compiles(string(one.source("")), libs)
		if one.rungs = nil; err != nil && s.compiles(string(one.source("")), libs) != nil {
			return nil
		}
		return err
	}
	if fails(made[len(made)-1]) == nil {
		return
	}
	for _, f := range made {
		if err := fails(f); err != nil {
			for _, r := range f.rungs {
				if im.refused[r] == nil {
					bad[r] = refuse("compile", "nautilus does not run the rung as ladder yet (%s)", compilerSays(err))
				}
			}
			return
		}
	}
}

// compilerSays is the compiler's message without its place in a source the
// check made up.
func compilerSays(err error) string {
	return pouPosRe.ReplaceAllString(srcPosRe.ReplaceAllString(err.Error(), ""), "$1: ")
}

// noteBroken reports the files that do not compile though each rung does:
// their routines are not called carried.
func (im *importer) noteBroken(files []brokenFile) {
	for _, b := range files {
		why := compilerSays(b.err)
		im.proj.note(b.owner, -1, "compile", fmt.Sprintf("%s does not compile, though each of its rungs does alone: %s", b.path, why))
		if b.p.complete {
			im.proj.Complete--
		}
		for i := range im.proj.RoutineResults {
			if r := &im.proj.RoutineResults[i]; r.File == b.path {
				r.Complete = false
				r.Reasons = append(r.Reasons, "it does not compile: "+why)
			}
		}
	}
}
