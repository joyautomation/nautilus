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
//
// An ONS(st) has no output bit: it imports as an edge, +x for
// XIC(x)ONS(st), -x for XIO(x)ONS(st), or as the edge coil ( P y ) for
// <cond>ONS(st)OTE(y). The edge keeps its own memory, so st would be
// dropped and the writer would name a new storage tag. The header names
// st instead, keyed by the edge's tag or the coil's output:
//
//	RUNG r4 (* @logix ONS Run=Os1 *)
//	  +Run ( Out1 )
//
// and the writer gives XIC(Run)ONS(Os1)OTE(Out1) back, with no tag of its
// own. An ONS of a whole condition that drives anything else is an R_TRIG on
// the rung, and the key is its instance:
//
//	RUNG r5 (* @logix ONS Os2_trig=Os2 *)
//	  a b Os2_trig:R_TRIG() { n := 1 }
//
// is XIC(a)XIC(b)ONS(Os2)MOVE(1,n). The controller has no tag for it.

// OneShot is one carried one-shot: OSR, OSF or ONS, and its storage bit.
// Edge is an ONS's key: the tag of the edge +x / -x, the output of the
// edge coil ( P y ) or the R_TRIG instance whose one-shot it is. "" for OSR
// and OSF.
type OneShot struct {
	Instr   string // "OSR", "OSF" or "ONS"
	Storage string
	Edge    string
}

var oneShotRe = regexp.MustCompile(`(?i)@logix\s+(?:(OSR|OSF)\s+(\S+)|ONS\s+([^\s=]+)=(\S+))`)

// onsWordRe finds every ONS marker, well formed or not: one that does not
// read as ONS edge=storage is the writer's to refuse (BadONSMarkers).
var onsWordRe = regexp.MustCompile(`(?i)@logix\s+ONS\b\S*(\s+\S+)?`)

// OneShotMarker is the header-comment text naming the one-shots a rung
// lowered, "" for none.
func OneShotMarker(shots []OneShot) string {
	var out []string
	for _, s := range shots {
		if strings.EqualFold(s.Instr, "ONS") {
			out = append(out, "@logix ONS "+s.Edge+"="+s.Storage)
			continue
		}
		out = append(out, "@logix "+strings.ToUpper(s.Instr)+" "+s.Storage)
	}
	return strings.Join(out, " ")
}

// OneShots reads the one-shots a rung header comment names, in order.
func OneShots(comment string) []OneShot {
	var out []OneShot
	for _, m := range oneShotRe.FindAllStringSubmatch(comment, -1) {
		if m[1] == "" {
			out = append(out, OneShot{Instr: "ONS", Storage: m[4], Edge: m[3]})
			continue
		}
		out = append(out, OneShot{Instr: strings.ToUpper(m[1]), Storage: m[2]})
	}
	return out
}

// BadONSMarkers are the ONS markers of a header comment that do not read
// as @logix ONS edge=storage: a typo the writer must not take for rung
// documentation, since the edge would then get a storage tag of its own.
func BadONSMarkers(comment string) []string {
	var out []string
	for _, m := range onsWordRe.FindAllString(comment, -1) {
		if loc := oneShotRe.FindStringIndex(m); loc == nil || loc[0] != 0 {
			out = append(out, strings.TrimSpace(m))
		}
	}
	return out
}

// StripOneShots is a header comment without its one-shot markers, its
// edge-rung marker and its en-rung marker: they are notes to the writer,
// not rung documentation, so they never reach the controller.
func StripOneShots(comment string) string {
	if !oneShotRe.MatchString(comment) && !edgeRungRe.MatchString(comment) && !enRungRe.MatchString(comment) {
		return comment
	}
	comment = enRungRe.ReplaceAllString(edgeRungRe.ReplaceAllString(oneShotRe.ReplaceAllString(comment, " "), " "), " ")
	return strings.Join(strings.Fields(comment), " ")
}

// The Logix writer names the storage bits of a rung's edges after the
// rung (EdgeStorage). An import names its rungs r<number>, which an export
// the writer made from rungs named otherwise does not match, so the rung's
// header names the rung part the export's bits have,
//
//	RUNG r5 (* @logix edge-rung edges *)
//	  Auto +Local -Remote ( Pulse )
//
// and the writer names them rt_edges_Local and ft_edges_Remote again.
var edgeRungRe = regexp.MustCompile(`(?i)@logix\s+edge-rung\s+([A-Za-z_][A-Za-z0-9_]*)`)

// EdgeRungMarker is the header text naming rung as the rung part of the
// rung's edge storage bits.
func EdgeRungMarker(rung string) string { return "@logix edge-rung " + rung }

// EdgeRung is the rung part a header comment names for its edges' storage
// bits (EdgeRungMarker), "" for none.
func EdgeRung(comment string) string {
	if m := edgeRungRe.FindStringSubmatch(comment); m != nil {
		return m[1]
	}
	return ""
}

// The Logix writer names the enable helper of an Add-On Instruction call
// behind a condition after the rung and the instance, en_<rung>_<inst>
// (logix/writer aoi.go). An import names its rungs r<number>, so the
// header of a call rung whose helper the export names after another rung
// says which,
//
//	RUNG r1 (* @logix en-rung start *)
//	  A B g:Gate(Level := L) g.Pass ( Y )
//
// and the writer names the helper en_start_g again. Its own marker, apart
// from edge-rung: a rung's edges and its call can name two rungs, and an
// edge-rung marker an older import wrote renames no helper.
var enRungRe = regexp.MustCompile(`(?i)@logix\s+en-rung\s+([A-Za-z_][A-Za-z0-9_]*)`)

// EnRungMarker is the header text naming rung as the rung part of the
// rung's enable helpers.
func EnRungMarker(rung string) string { return "@logix en-rung " + rung }

// EnRung is the rung part a header comment names for its enable helpers
// (EnRungMarker), "" for none.
func EnRung(comment string) string {
	if m := enRungRe.FindStringSubmatch(comment); m != nil {
		return m[1]
	}
	return ""
}

// rungMarkerRe finds every edge-rung and en-rung marker of a header, a
// rung name after it or not.
var rungMarkerRe = regexp.MustCompile(`(?i)@logix\s+(edge-rung|en-rung)\b(\s+[A-Za-z_][A-Za-z0-9_]*)?`)

// RungMarkerFault says what keeps the writer from reading the edge-rung and
// en-rung markers of a header as written, "" for nothing: a marker with no
// rung name it can read, or two of one kind, of which it would take the
// first.
func RungMarkerFault(comment string) string {
	seen := map[string]bool{}
	for _, m := range rungMarkerRe.FindAllStringSubmatch(comment, -1) {
		kind := strings.ToLower(m[1])
		if m[2] == "" {
			return "its @logix " + kind + " marker names no rung (a name starts with a letter or _); name one or remove the marker"
		}
		if seen[kind] {
			return "it has two @logix " + kind + " markers; keep one"
		}
		seen[kind] = true
	}
	return ""
}

// EnRungOf is the rung part of h, an enable helper of the writer's shape
// for a call on instance inst, en_<rung>_<inst>, the instance as
// SanitizeIdent spells it, spelled as h spells it. ok is false for a name
// of any other shape.
func EnRungOf(h, inst string) (string, bool) {
	suffix := "_" + strings.ToLower(SanitizeIdent(inst))
	l := strings.ToLower(h)
	if !identOnly.MatchString(h) || !strings.HasPrefix(l, "en_") || !strings.HasSuffix(l, suffix) || len(l) <= len("en_")+len(suffix) {
		return "", false
	}
	return h[len("en_") : len(h)-len(suffix)], true
}

// EdgeRungOf is the rung part of st, a storage bit of the writer's shape
// for an edge on ref (EdgeStorage), spelled as st spells it.
func EdgeRungOf(instr, st, ref string) (string, bool) {
	if !EdgeStorage(instr, st, ref) {
		return "", false
	}
	body := st[3:] // rt_ or ft_
	suffix := "_" + strings.ToLower(SanitizeIdent(ref))
	if m := repeatSuffix.FindStringIndex(body); m != nil && edgeBody(strings.ToLower(body[:m[0]]), suffix) {
		return body[:m[0]-len(suffix)], true
	}
	return body[:len(body)-len(suffix)], true
}

// EdgeHelper reports whether XIC(x)OSR(st,q) (OSF for osf) has the names
// of the helper rung the Logix writer adds for an edge contact away from a
// rung's head (logix/writer rung.go edge): its storage bit is the one the
// writer names for an edge on x (EdgeStorage) and its output bit is the
// storage's name plus _Q. Names alone say only that the writer could have
// written it: the importer also checks that nothing else names either bit.
func EdgeHelper(osf bool, st, q, x string) bool {
	instr := "OSR"
	if osf {
		instr = "OSF"
	}
	return EdgeStorage(instr, st, x) && strings.EqualFold(q, st+"_Q")
}

// EdgeStorage reports whether st has the shape of the storage bit the
// Logix writer names for an edge on ref (rung.go edgeName):
// <kind>_<rung>_<ref>, kind rt for a rising edge (ONS, OSR) and ft for a
// falling one (OSF), the rung and ref as SanitizeIdent spells them, and
// _2, _3… for a repeat in one rung. The rung name is the authored one,
// which an import cannot know, so any non-empty one passes.
func EdgeStorage(instr, st, ref string) bool {
	prefix := "rt_"
	if strings.EqualFold(instr, "OSF") {
		prefix = "ft_"
	}
	l := strings.ToLower(st)
	if !identOnly.MatchString(st) || !strings.HasPrefix(l, prefix) {
		return false
	}
	suffix := "_" + strings.ToLower(SanitizeIdent(ref))
	body := l[len(prefix):]
	if m := repeatSuffix.FindStringIndex(body); m != nil && edgeBody(body[:m[0]], suffix) {
		return true
	}
	return edgeBody(body, suffix)
}

// edgeBody: <rung>_<ref> with a rung part of its own.
func edgeBody(body, suffix string) bool {
	return strings.HasSuffix(body, suffix) && len(body) > len(suffix)
}

var repeatSuffix = regexp.MustCompile(`_[0-9]+$`)

// GeneratedEdgeTag reports a name with the writer's edge prefix (rt_…,
// ft_…). The round-trip comparator uses it on the writer's own output,
// where such a tag is one the writer declared; an import never decides by
// it (EdgeStorage).
func GeneratedEdgeTag(name string) bool {
	l := strings.ToLower(name)
	return (strings.HasPrefix(l, "rt_") || strings.HasPrefix(l, "ft_")) && identOnly.MatchString(name)
}

var identOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SanitizeIdent is a nautilus name as a Logix identifier part: every run of
// characters a tag name cannot hold becomes one underscore, with none at
// either end, "x" for nothing left, and a leading underscore ahead of a
// digit.
func SanitizeIdent(s string) string {
	var b strings.Builder
	prevUnderscore := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := ch == '_' || ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z'
		if !ok {
			ch = '_'
		}
		if ch == '_' {
			if prevUnderscore {
				continue
			}
			prevUnderscore = true
		} else {
			prevUnderscore = false
		}
		b.WriteByte(ch)
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "x"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	return out
}

var (
	leadingZeros = regexp.MustCompile(`(^|[\[.,])0+([0-9])`)
	varIndexRe   = regexp.MustCompile(`\[[^\]]*[^0-9,\]][^\]]*\]`)
)

// normRef is a tag reference as Logix reads it: case folded, no white
// space, no leading zeros in an index or a bit number.
func normRef(s string) string {
	s = strings.ToLower(strings.Join(strings.Fields(s), ""))
	for {
		n := leadingZeros.ReplaceAllString(s, "$1$2")
		if n == s {
			return s
		}
		s = n
	}
}

// SameElement reports whether two coil operands may write the same
// storage: the same reference once case, white space and leading zeros
// are folded, a whole tag and one of its members or elements, or two
// elements of one array when either index is not a constant. When in
// doubt it says yes: a caller uses it to refuse, or to keep rungs apart.
func SameElement(a, b string) bool {
	na, nb := normRef(a), normRef(b)
	if na == nb || strings.HasPrefix(nb, na+".") || strings.HasPrefix(nb, na+"[") ||
		strings.HasPrefix(na, nb+".") || strings.HasPrefix(na, nb+"[") {
		return true
	}
	ia, ib := strings.Index(na, "["), strings.Index(nb, "[")
	return ia > 0 && ia == ib && na[:ia] == nb[:ib] && (varIndexRe.MatchString(na) || varIndexRe.MatchString(nb))
}
