package writer

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ld"
)

// RungTexts is the Logix text of every rung the writer makes of src's ladder
// POU: its PROGRAM, or the FUNCTION_BLOCK named block. An error says the
// writer refuses it, with the first rule that does. The importer asks it
// whether a rung it folded goes back as the controller has it, so the names
// are the controller's too (namesForLogix); own is the tags of the Logix
// program the POU is a routine of (Options.ProgramTags), nil for none.
func RungTexts(src, block, program string, own map[string]ProgramTag, libs ...string) ([]string, error) {
	rungs, diags, err := WrittenRungs(src, block, program, own, libs...)
	if err != nil {
		return nil, err
	}
	if len(diags) > 0 {
		return nil, fmt.Errorf("%s", diags[0].Rule)
	}
	texts := make([]string, len(rungs))
	for i, r := range rungs {
		texts[i] = r.Text + ";"
	}
	return texts, nil
}

// WrittenRung is one rung the writer makes: its Logix text, with no ';',
// and the name of the nautilus rung it came from (a rung the writer adds
// for one, a preset's MOVE or an Add-On Instruction's enable, has that
// rung's name). Comment is its rung comment, and Line the line of the
// nautilus rung's header.
type WrittenRung struct {
	Text, Source, Comment string
	Line                  int
}

// WrittenRungs is RungTexts with each rung's source, and the writer's
// refusal as its diagnostics. With diagnostics the rungs are those the
// writer made besides them: all of them when every one is a declaration's
// (Diag.Rung ""), none for a block it could not lower. err is a source the
// writer cannot read, or a block it cannot find.
func WrittenRungs(src, block, program string, own map[string]ProgramTag, libs ...string) ([]WrittenRung, []Diag, error) {
	opts := Options{Libs: libs, Program: program, ProgramTags: own, check: true}
	var rungs []rungOut
	var lw *lowered
	if block == "" {
		m, err := ld.Graph(src, libs...)
		if err != nil {
			return nil, nil, err
		}
		lw = lowerSrc(m, src, opts.withDefaults(m.Name))
		rungs = lw.rungs
	} else {
		if src != "" {
			opts.Libs = append([]string{src}, libs...)
		}
		lw = lowerSrc(&ld.Model{}, "", opts.withDefaults("P"))
		a, ok := lw.resolveAOI(block, 0)
		if !ok && len(lw.diags) == 0 {
			return nil, nil, fmt.Errorf("block %s cannot be written", block)
		}
		if ok {
			lw.namesForLogix() // the block was lowered after lowerSrc's own pass
			rungs = a.Rungs
		}
	}
	if len(lw.diags) > 0 {
		return written(rungs), lw.diags, nil
	}
	return written(rungs), nil, nil
}

func written(rungs []rungOut) []WrittenRung {
	if len(rungs) == 0 {
		return nil
	}
	out := make([]WrittenRung, len(rungs))
	for i, r := range rungs {
		out[i] = WrittenRung{Text: r.Text, Source: r.Source, Comment: r.Comment, Line: r.Line}
	}
	return out
}

// BlockWrite is what the writer makes of one FUNCTION_BLOCK: its rungs,
// or its refusal (Diags), or an error, as WrittenRungs gives them.
type BlockWrite struct {
	Rungs []WrittenRung
	Diags []Diag
	Err   error
}

// BlockRungs is WrittenRungs for each ladder FUNCTION_BLOCK named in blocks,
// declared in the library sources libs, all lowered in one pass: the
// libraries are read once, where a call per block reads them all again
// (35 ms a block on a real export). Each block has its own refusal. One
// whose refusal the pass cannot tell apart from another's (a block refused
// for a block it is built on, a name no block owns) is written alone, as
// WrittenRungs writes it.
func BlockRungs(blocks []string, libs ...string) map[string]BlockWrite {
	out := make(map[string]BlockWrite, len(blocks))
	alone := func(b string) {
		rungs, diags, err := WrittenRungs("", b, "", nil, libs...)
		out[b] = BlockWrite{Rungs: rungs, Diags: diags, Err: err}
	}
	opts := Options{Libs: libs, check: true}
	lw := lowerSrc(&ld.Model{}, "", opts.withDefaults("P"))
	if len(lw.diags) > 0 {
		for _, b := range blocks {
			alone(b)
		}
		return out
	}
	defs := map[string]*aoiDef{}
	for _, b := range blocks {
		n := len(lw.diags)
		a, ok := lw.resolveAOI(b, 0)
		if len(lw.diags) > n {
			out[b] = BlockWrite{Diags: lw.diags[n:len(lw.diags):len(lw.diags)]}
		}
		switch {
		case ok:
			defs[b] = a
		case len(lw.diags) == n:
			alone(b)
		}
	}
	n := len(lw.diags)
	lw.namesForLogix()
	for b, a := range defs {
		if len(lw.diags) > n {
			alone(b) // a name refused: whose, the pass does not say
			continue
		}
		out[b] = BlockWrite{Rungs: written(a.Rungs), Diags: out[b].Diags}
	}
	return out
}
