package writer

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ld"
)

// RungTexts is the Logix text of every rung the writer makes of src's ladder
// POU: its PROGRAM, or the FUNCTION_BLOCK named block. An error says the
// writer refuses it, with the first rule that does. The importer asks it
// whether a rung it folded goes back as the controller has it.
func RungTexts(src, block string, libs ...string) ([]string, error) {
	opts := Options{Libs: libs, check: true}
	var rungs []rungOut
	var lw *lowered
	if block == "" {
		m, err := ld.Graph(src, libs...)
		if err != nil {
			return nil, err
		}
		lw = lowerSrc(m, src, opts.withDefaults(m.Name))
		rungs = lw.rungs
	} else {
		opts.Libs = append([]string{src}, libs...)
		lw = lowerSrc(&ld.Model{}, "", opts.withDefaults("P"))
		a, ok := lw.resolveAOI(block, 0)
		if !ok && len(lw.diags) == 0 {
			return nil, fmt.Errorf("block %s cannot be written", block)
		}
		if ok {
			rungs = a.Rungs
		}
	}
	if len(lw.diags) > 0 {
		return nil, fmt.Errorf("%s", lw.diags[0].Rule)
	}
	texts := make([]string, len(rungs))
	for i, r := range rungs {
		texts[i] = r.Text + ";"
	}
	return texts, nil
}
