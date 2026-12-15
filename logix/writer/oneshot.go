package writer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// carriedOneShot reads a rung whose coils are an edge coil and the plain
// coil on the storage bit an import carried (pragma.OneShots):
// ( P q ) ( st ) is OSR(st,q), ( N q ) ( st ) is OSF(st,q). Both write st
// with the rung condition, and q TRUE for the one scan of its edge. The
// pair folds only when the rung's header names st for that instruction,
// and only as the rung's only coils, where the one-shot sees exactly the
// rung condition; any other ( P q ) ( st ) is written as the coils it is.
func carriedOneShot(coils []ld.Element, header string) (instr string, edge, storage ld.Element, ok bool) {
	if len(coils) != 2 || coils[1].Mode != "" || coils[1].Kind != "coil" || coils[0].Kind != "coil" {
		return "", ld.Element{}, ld.Element{}, false
	}
	switch coils[0].Mode {
	case "P":
		instr = "OSR"
	case "N":
		instr = "OSF"
	default:
		return "", ld.Element{}, ld.Element{}, false
	}
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	for _, s := range pragma.OneShots(header) {
		if s.Instr == instr && norm(s.Storage) == norm(coils[1].Ref) {
			return instr, coils[0], coils[1], true
		}
	}
	return "", ld.Element{}, ld.Element{}, false
}
