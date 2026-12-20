package importer

import (
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The proof of the self-check's split rule (peelBack) is not the import's
// own splitSafe: a small rung evaluator, here, runs Logix rung text the
// way the controller does, and for random source rungs every written form
// the rule takes runs side by side with the source rung from the same
// random state, scan after scan: every tag must be equal after every scan.

// evalState is the controller's memory for the evaluator: bits, integers,
// and for each scan the bit a timer's or counter's DN takes when it runs.
type evalState struct {
	bits map[string]bool
	ints map[string]int
	dn   map[string]bool // timer or counter -> its DN this scan
}

func (s *evalState) clone() *evalState {
	c := &evalState{bits: map[string]bool{}, ints: map[string]int{}, dn: s.dn}
	for k, v := range s.bits {
		c.bits[k] = v
	}
	for k, v := range s.ints {
		c.ints[k] = v
	}
	return c
}

func (s *evalState) equal(o *evalState) string {
	for k, v := range s.bits {
		if o.bits[k] != v {
			return fmt.Sprintf("%s: %v and %v", k, v, o.bits[k])
		}
	}
	for k, v := range s.ints {
		if o.ints[k] != v {
			return fmt.Sprintf("%s: %d and %d", k, v, o.ints[k])
		}
	}
	return ""
}

func (s *evalState) value(arg string) int {
	if n, err := strconv.Atoi(arg); err == nil {
		return n
	}
	return s.ints[arg]
}

// evalTerms runs terms with rung-in in, in text order, and gives the
// rung-out: a branch gives each leg its rung-in and passes on any leg's.
func (s *evalState) evalTerms(terms []l5x.Term, in bool) bool {
	for _, t := range terms {
		if t.Branch() {
			out := false
			for _, leg := range t.Legs {
				if s.evalTerms(leg, in) {
					out = true
				}
			}
			in = out
			continue
		}
		in = s.evalInstr(t.Instr, in)
	}
	return in
}

func (s *evalState) evalInstr(in *l5x.Instr, cond bool) bool {
	a := in.Args
	switch strings.ToUpper(in.Mnemonic) {
	case "XIC":
		return cond && s.bits[a[0]]
	case "XIO":
		return cond && !s.bits[a[0]]
	case "GT":
		return cond && s.value(a[0]) > s.value(a[1])
	case "NOP":
		return cond
	case "OTE":
		s.bits[a[0]] = cond
	case "OTL":
		if cond {
			s.bits[a[0]] = true
		}
	case "OTU":
		if cond {
			s.bits[a[0]] = false
		}
	case "ONS":
		out := cond && !s.bits[a[0]]
		s.bits[a[0]] = cond
		return out
	case "OSR":
		s.bits[a[1]] = cond && !s.bits[a[0]]
		s.bits[a[0]] = cond
	case "OSF":
		s.bits[a[1]] = !cond && s.bits[a[0]]
		s.bits[a[0]] = cond
	case "MOVE":
		if cond {
			s.ints[a[1]] = s.value(a[0])
		}
	case "ADD":
		if cond {
			s.ints[a[2]] = s.value(a[0]) + s.value(a[1])
		}
	case "TON":
		// condition in, bits out: DN as this scan's draw while enabled
		s.bits[a[0]+".EN"] = cond
		s.bits[a[0]+".DN"] = cond && s.dn[a[0]]
		s.bits[a[0]+".TT"] = cond && !s.dn[a[0]]
	case "CTU":
		s.bits[a[0]+".CU"] = cond
		s.bits[a[0]+".DN"] = s.dn[a[0]]
	default:
		panic("evaluator: no " + in.Mnemonic)
	}
	return cond
}

// rungGen makes random rungs of the evaluator's instructions on a few
// tags, so that reads and writes meet.
type rungGen struct {
	r *rand.Rand
}

var (
	genBits  = []string{"a", "b", "c", "x", "y"}
	genReads = append(slices.Clone(genBits), "t.DN", "t.TT", "k.DN", "s1", "q1")
)

func (g *rungGen) pick(xs []string) string { return xs[g.r.Intn(len(xs))] }

func (g *rungGen) instr() string {
	switch n := g.r.Intn(20); {
	case n < 5:
		return "XIC(" + g.pick(genReads) + ")"
	case n < 7:
		return "XIO(" + g.pick(genReads) + ")"
	case n < 8:
		return "GT(" + g.pick([]string{"n", "m"}) + "," + g.pick([]string{"m", "2"}) + ")"
	case n < 11:
		return "OTE(" + g.pick(genBits) + ")"
	case n < 12:
		return "OTL(" + g.pick(genBits) + ")"
	case n < 13:
		return "OTU(" + g.pick(genBits) + ")"
	case n < 14:
		return "ONS(" + g.pick([]string{"s1", "s2"}) + ")"
	case n < 15:
		return "OSR(" + g.pick([]string{"s1", "s2"}) + "," + g.pick([]string{"q1", "x"}) + ")"
	case n < 16:
		return "OSF(" + g.pick([]string{"s1", "s2"}) + "," + g.pick([]string{"q1", "y"}) + ")"
	case n < 17:
		return "MOVE(" + g.pick([]string{"1", "2", "m"}) + "," + g.pick([]string{"n", "m"}) + ")"
	case n < 18:
		return "ADD(" + g.pick([]string{"n", "m"}) + ",1," + g.pick([]string{"n", "m"}) + ")"
	case n < 19:
		return "TON(t,?,?)"
	default:
		return "CTU(k,?,?)"
	}
}

func (g *rungGen) series(depth int) string {
	var b strings.Builder
	for range 1 + g.r.Intn(4) {
		if depth < 2 && g.r.Intn(4) == 0 {
			legs := make([]string, 2+g.r.Intn(2))
			for i := range legs {
				legs[i] = g.series(depth + 1)
			}
			b.WriteString("[" + strings.Join(legs, ",") + "]")
			continue
		}
		b.WriteString(g.instr())
	}
	return b.String()
}

// peelForms are the written forms of s that taking runs out one by one
// gives (peels), each a list of rungs, s itself first; at most max.
func peelForms(s []l5x.Term, max int) [][]string {
	forms := [][]string{{termsText(s)}}
	var walk func(s []l5x.Term, prefix []string)
	walk = func(s []l5x.Term, prefix []string) {
		peels(s, nil, nil, true, true, true, func(p peel) {
			if len(forms) >= max {
				return
			}
			w := append(slices.Clone(prefix), termsText(slices.Concat(p.path, p.run)))
			rest := trimTail(p.rest)
			if len(rest) == 0 {
				forms = append(forms, w)
				return
			}
			forms = append(forms, append(slices.Clone(w), termsText(rest)))
			walk(rest, w)
		})
	}
	walk(s, nil)
	return forms
}

// evalProof runs the split rule over n random source rungs and returns how
// many written forms it took and how many it refused, failing t for a
// taken form that runs otherwise than its source rung.
func evalProof(t *testing.T, seed int64, n int) (taken, refused int) {
	t.Helper()
	g := &rungGen{r: rand.New(rand.NewSource(seed))}
	rt := &routine{}
	for range n {
		text := g.series(0)
		terms, err := l5x.ParseRung(text + ";")
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		src := (&speller{}).respell(terms)
		for _, form := range peelForms(src, 24)[1:] {
			written := make([]checkRung, len(form))
			wterms := make([][]l5x.Term, len(form))
			for i, w := range form {
				wt, err := l5x.ParseRung(w + ";")
				if err != nil {
					t.Fatalf("%s: written %s: %v", text, w, err)
				}
				wterms[i] = wt
				written[i] = newCheckRung(0, (&speller{}).respell(wt))
			}
			if rt.peelBack(src, written) != len(form) {
				refused++
				continue
			}
			taken++
			if why := evalSame(g.r, terms, wterms); why != "" {
				t.Errorf("%s written as %s: %s", text, strings.Join(form, " / "), why)
				return taken, refused
			}
		}
	}
	return taken, refused
}

// evalSame runs the source rung and the written rungs side by side from 8
// random states for 6 scans each, and says where they part.
func evalSame(r *rand.Rand, src []l5x.Term, written [][]l5x.Term) string {
	for range 8 {
		a := &evalState{bits: map[string]bool{}, ints: map[string]int{}}
		for _, b := range []string{"a", "b", "c", "x", "y", "s1", "s2", "q1", "t.EN", "t.DN", "t.TT", "k.CU", "k.DN"} {
			a.bits[b] = r.Intn(2) == 0
		}
		a.ints["n"], a.ints["m"] = r.Intn(4), r.Intn(4)
		b := a.clone()
		for scan := range 6 {
			dn := map[string]bool{"t": r.Intn(2) == 0, "k": r.Intn(2) == 0}
			a.dn, b.dn = dn, dn
			for _, bit := range []string{"a", "b", "c"} { // inputs change between scans
				v := r.Intn(3) == 0
				if v {
					a.bits[bit], b.bits[bit] = !a.bits[bit], !a.bits[bit]
				}
			}
			a.evalTerms(src, true)
			for _, w := range written {
				b.evalTerms(w, true)
			}
			if why := a.equal(b); why != "" {
				return fmt.Sprintf("scan %d: %s", scan, why)
			}
		}
	}
	return ""
}

func TestSelfCheckSplitRuleRunsTheSame(t *testing.T) {
	taken, refused := evalProof(t, 1, 2000)
	t.Logf("2000 random rungs: %d written forms taken and run the same, %d refused", taken, refused)
	if taken < 1000 || refused < 1000 {
		t.Errorf("the pool is too thin: %d taken, %d refused", taken, refused)
	}
}
