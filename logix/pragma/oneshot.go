package pragma

import (
	"regexp"
	"strings"
)

// A Logix OSR(st, q) or OSF(st, q) names two tags of the program's own: q,
// TRUE for the one scan of the edge, and st, the storage bit, which holds
// the rung-in after the instruction runs. A program can read either one
// elsewhere, so the importer keeps both: the rung lowers to the edge coil
// and a plain coil on the storage bit,
//
//	RUNG r7 (* @logix OSR st *)
//	  x ( P q ) ( st )
//
// which writes st exactly as the OSR does. Nautilus has no one-shot with a
// storage bit, and an authored ( P q ) ( st ) means the two coils it shows,
// so the rung's header names each storage bit an import carried, one
// marker per one-shot:
//
//	@logix OSR st     ( P q ) ( st ) is OSR(st,q)
//	@logix OSF st     ( N q ) ( st ) is OSF(st,q)
//
// The writer folds the pair back only where the header names st; a pair it
// does not name, or one edited since, is written as the coils it is. Each
// marker takes exactly one word, so words a person writes after it stay
// rung documentation.

// OneShot is one carried one-shot: OSR or OSF, and its storage bit.
type OneShot struct {
	Instr   string // "OSR" or "OSF"
	Storage string
}

var oneShotRe = regexp.MustCompile(`(?i)@logix\s+(OSR|OSF)\s+(\S+)`)

// OneShotMarker is the header-comment text naming the one-shots a rung
// lowered, "" for none.
func OneShotMarker(shots []OneShot) string {
	var out []string
	for _, s := range shots {
		out = append(out, "@logix "+strings.ToUpper(s.Instr)+" "+s.Storage)
	}
	return strings.Join(out, " ")
}

// OneShots reads the one-shots a rung header comment names, in order.
func OneShots(comment string) []OneShot {
	var out []OneShot
	for _, m := range oneShotRe.FindAllStringSubmatch(comment, -1) {
		out = append(out, OneShot{Instr: strings.ToUpper(m[1]), Storage: m[2]})
	}
	return out
}

// StripOneShots is a header comment without its one-shot markers: they are
// notes to the writer, not rung documentation, so they never reach the
// controller.
func StripOneShots(comment string) string {
	if !oneShotRe.MatchString(comment) {
		return comment
	}
	return strings.Join(strings.Fields(oneShotRe.ReplaceAllString(comment, " ")), " ")
}

// EdgeHelper reports whether XIC(x)OSR(st,q) (OSF for osf) is the helper
// rung the Logix writer adds for an edge contact away from a rung's head
// (logix/writer rung.go edge): its storage bit is named rt_… (ft_… for a
// falling edge) and its output bit is the storage's name plus _Q. Only
// that rung folds back into the edge contact; any other names are the
// program's own tags, which the import keeps.
func EdgeHelper(osf bool, st, q string) bool {
	prefix := "rt_"
	if osf {
		prefix = "ft_"
	}
	return GeneratedEdgeTag(st) && strings.HasPrefix(strings.ToLower(st), prefix) && strings.EqualFold(q, st+"_Q")
}

// GeneratedEdgeTag reports a name the Logix writer gives an edge's storage
// or output bit (rt_<rung>_<ref>, ft_…, with _2… for repeats, and _Q for
// an output bit).
func GeneratedEdgeTag(name string) bool {
	l := strings.ToLower(name)
	return (strings.HasPrefix(l, "rt_") || strings.HasPrefix(l, "ft_")) && identOnly.MatchString(name)
}

var identOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
