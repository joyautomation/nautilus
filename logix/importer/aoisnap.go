package importer

import (
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
)

// An Add-On Instruction's output holds its last result: the export stores
// the value it had when the project was saved. Where the body writes the
// output on every run before anything reads it, and every call runs the
// body (an instance called each scan), that stored value is a snapshot,
// a clock's date from the day of the export, say, and changes nothing
// past the first call. It is not carried as an initializer (logix/init
// noise for a value that means nothing). Anything else keeps it: an
// output the body sets only sometimes (a latch, OTL/OTU, a write under a
// condition), reads before it writes, or that this reader cannot place.

// snapshotOutputs lists (lower-cased) the outputs a's body writes on every
// run before it reads them. It is conservative: an output it cannot prove
// is not listed.
func snapshotOutputs(a *l5x.AddOnInstruction) map[string]bool {
	out := map[string]bool{}
	var logic *l5x.Routine
	for _, r := range a.Routines {
		if strings.EqualFold(r.Name, "Logic") {
			logic = r
		}
	}
	if logic == nil {
		return out
	}
	for _, p := range a.Parameters {
		if p.Usage != "Output" || strings.EqualFold(p.Name, "EnableOut") || strings.EqualFold(p.TagType, "Alias") {
			// An alias output is a local tag's other name: the body can
			// read or latch it under that name, which this reader does
			// not follow.
			continue
		}
		var ok bool
		switch logic.Type {
		case "ST":
			ok = stWritesFirst(logic.Text, p.Name)
		case "RLL":
			ok = rllWritesFirst(logic, p.Name)
		case "FBD":
			ok = fbdWritesFirst(logic, p.Name)
		}
		if ok {
			out[strings.ToLower(p.Name)] = true
		}
	}
	return out
}

var stTokRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*|:=|;|.`)

// stWritesFirst: the first statement that names the output is a top-level
// `Out := expr;` (in no IF, CASE or loop) whose expr does not read it.
func stWritesFirst(text, name string) bool {
	text = stripSTComments(text)
	var toks []string
	for _, t := range stTokRe.FindAllString(text, -1) {
		if strings.TrimSpace(t) != "" {
			toks = append(toks, t)
		}
	}
	for _, t := range toks {
		// A RETURN or TND can end the run before the write.
		if u := strings.ToUpper(t); u == "RETURN" || u == "TND" {
			return false
		}
	}
	depth, start := 0, true
	for i := 0; i < len(toks); i++ {
		t := strings.ToUpper(toks[i])
		switch t {
		case "IF", "CASE", "FOR", "WHILE", "REPEAT":
			depth++
		case "END_IF", "END_CASE", "END_FOR", "END_WHILE", "END_REPEAT":
			depth--
		}
		if !strings.EqualFold(toks[i], name) || (i > 0 && toks[i-1] == ".") {
			start = t == ";"
			continue
		}
		// The first mention: a whole-tag assignment at a statement's
		// start, outside every block, reading nothing of itself.
		if depth != 0 || !start || i+1 >= len(toks) || toks[i+1] != ":=" {
			return false
		}
		for j := i + 2; j < len(toks) && toks[j] != ";"; j++ {
			if strings.EqualFold(toks[j], name) && toks[j-1] != "." {
				return false
			}
		}
		return true
	}
	return false
}

// stripSTComments drops (* *), /* */ and // comments.
func stripSTComments(s string) string {
	s = fbcatalog.StripComments(s)
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i+2:], "*/")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + " " + s[i+2+j+2:]
	}
}

// rllPass are instructions that leave the rung condition as it is, with
// the index of the argument each writes (-1: OTE writes its only one).
var rllPass = map[string]int{"MOV": 1, "MOVE": 1, "ADD": 2, "SUB": 2, "MUL": 2, "DIV": 2, "CPT": 0, "GSV": 3, "CLR": 0, "OTE": 0}

// rllFlow are instructions that change which rungs run, or skip the rest.
var rllFlow = map[string]bool{"JMP": true, "LBL": true, "TND": true, "RET": true, "MCR": true, "AFI": true, "JSR": true, "SBR": true, "FOR": true, "BRK": true}

// rllWritesFirst: no rung before the first that names the output does,
// nothing changes which rungs run, and in that rung the output is written
// whole by an OTE (which writes every scan, true or false), or by a data
// instruction on the rail (only rung-transparent instructions ahead of it,
// none in a branch), with nothing in the rung reading it first.
func rllWritesFirst(r *l5x.Routine, name string) bool {
	var rungs [][]l5x.Term
	for _, rg := range r.Rungs {
		terms, err := l5x.ParseRung(rg.Text)
		if err != nil {
			return false
		}
		rungs = append(rungs, terms)
		flow := false
		walkTerms(terms, func(in *l5x.Instr) { flow = flow || rllFlow[strings.ToUpper(in.Mnemonic)] })
		if flow {
			return false
		}
	}
	for _, terms := range rungs {
		mentioned := false
		walkTerms(terms, func(in *l5x.Instr) {
			for _, a := range in.Args {
				mentioned = mentioned || namesTag(a, name)
			}
		})
		if !mentioned {
			continue
		}
		// An OTE of the whole output, anywhere, and no other mention.
		otes, others := 0, 0
		walkTerms(terms, func(in *l5x.Instr) {
			for _, a := range in.Args {
				if !namesTag(a, name) {
					continue
				}
				if strings.EqualFold(in.Mnemonic, "OTE") && strings.EqualFold(strings.TrimSpace(a), name) {
					otes++
				} else {
					others++
				}
			}
		})
		if otes > 0 && others == 0 {
			return true
		}
		// A data instruction on the rail: top level, every instruction
		// ahead of it rung-transparent and not naming the output.
		for _, t := range terms {
			if t.Branch() {
				return false
			}
			m := strings.ToUpper(t.Instr.Mnemonic)
			dest, pass := rllPass[m]
			if !pass {
				return false
			}
			for k, a := range t.Instr.Args {
				if !namesTag(a, name) {
					continue
				}
				return k == dest && m != "OTE" && strings.EqualFold(strings.TrimSpace(a), name) && !readsLater(t.Instr, k, name)
			}
		}
		return false
	}
	return false
}

// readsLater says whether the instruction names the tag in an argument
// other than k (CPT's expression, a math operand).
func readsLater(in *l5x.Instr, k int, name string) bool {
	for i, a := range in.Args {
		if i != k && namesTag(a, name) {
			return true
		}
	}
	return false
}

// namesTag says whether an operand names the tag, whole or a member,
// bit or element of it.
func namesTag(operand, name string) bool {
	for _, m := range identRe.FindAllStringSubmatch(operand, -1) {
		if strings.EqualFold(m[1], name) {
			return true
		}
	}
	return false
}

// fbdWritesFirst: an ORef writes the output (an FBD routine runs every
// element each run) and no IRef reads it, so no element sees the stored
// value.
func fbdWritesFirst(r *l5x.Routine, name string) bool {
	body, err := l5x.ParseFBD(r)
	if err != nil {
		return false
	}
	written := false
	for _, sh := range body.Sheets {
		for _, el := range sh.Elements {
			switch el.Kind {
			case "ORef":
				written = written || strings.EqualFold(el.Operand, name)
			case "IRef":
				if namesTag(el.Operand, name) {
					return false
				}
			}
		}
	}
	return written
}

// snapshot says whether the stored value of instance el's output pin is a
// snapshot the import leaves out: the routine calls the instance every
// scan (no EnableIn wire reaches it here: the import refuses one), no
// feedback wire reads the pin ahead of the call, and a's body writes it
// before reading it on every run.
func (fl *fbdLowering) snapshot(a *l5x.AddOnInstruction, el *l5x.FBDElement, pin string) bool {
	if !fl.rt.sc.everyScan || fl.body == nil {
		return false
	}
	for _, sh := range fl.body.Sheets {
		for _, w := range sh.Wires {
			if w.Feedback && w.FromID == el.ID && strings.EqualFold(w.FromParam, pin) {
				return false
			}
		}
	}
	im := fl.rt.im
	if im.snaps == nil {
		im.snaps = map[*l5x.AddOnInstruction]map[string]bool{}
	}
	if _, ok := im.snaps[a]; !ok {
		im.snaps[a] = snapshotOutputs(a)
	}
	return im.snaps[a][strings.ToLower(pin)]
}
