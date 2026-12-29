package writer

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/siemens/importer"
	"github.com/joyautomation/nautilus/siemens/scl"
)

// The way back, naut siemens pull (siemens/importer), is tested here, with
// the goldens' projects and TIA's own exports of them.

// tiaExports are TIA V21's exports of the goldens, by "<fixture>/<file>".
var tiaExports = sync.OnceValues(func() (map[string][]byte, error) {
	f, err := os.Open("../scl/testdata/tia-v21.tar.gz")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if out[h.Name], err = io.ReadAll(r); err != nil {
			return nil, err
		}
	}
})

// pullProject is in as a pull sees it.
func pullProject(in Input) importer.Project {
	p := importer.Project{Prefix: in.BlockPrefix, Tags: "Tags", Files: map[string]string{}}
	for _, q := range in.Programs {
		if path.Ext(q.Path) == ".st" {
			p.Files[q.Path] = q.Source
		}
	}
	p.Write = func(files map[string]string) (*importer.Written, error) {
		in := in
		in.Programs = slices.Clone(in.Programs)
		for i, q := range in.Programs {
			if s, ok := files[q.Path]; ok {
				in.Programs[i].Source = s
			}
		}
		out, diags, err := Write(in)
		if err != nil {
			return nil, err
		}
		if len(diags) > 0 {
			return nil, errors.New(diags[0].String())
		}
		blocks, from := map[string][]byte{}, map[string]importer.Source{}
		for _, f := range out.Files {
			blocks[f.Path] = f.Data
			from[f.Path] = importer.Source(out.Sources[f.Path])
		}
		return importer.Read(blocks, from)
	}
	return p
}

// siemensShaped is what ST never holds after a pull.
var siemensShaped = regexp.MustCompile(`naut_|MOD LINT#|LWORD_TO_LREAL\(16#|_TO_LINT\(\(|%[A-Z]?DB|"\.|#[A-Za-z_"]+\s*(:=|\.)`)

// pulled brings cpu into p, take being the blocks where the two differ, and
// checks what every pull must hold: SCL that is the CPU's, word for word
// but for comments, and ST a person would write.
func pulled(t *testing.T, p importer.Project, cpu map[importer.Key]*scl.Block) (importer.Project, *importer.Pulled, error) {
	t.Helper()
	w, err := p.Write(p.Files)
	if err != nil {
		t.Error(err)
		return p, nil, err
	}
	var take []importer.Key
	for k, c := range cpu {
		if b := w.Blocks[k]; b == nil {
			take = append(take, k)
		} else if _, stop := importer.Same(c, b, p.Prefix); stop != nil {
			take = append(take, k)
		}
	}
	for k := range w.Blocks {
		if cpu[k] == nil {
			take = append(take, k)
		}
	}
	got, err := importer.Pull(p, take, cpu)
	if err != nil {
		var stop *importer.Stop
		if !errors.As(err, &stop) {
			t.Errorf("not a stop: %v", err)
		}
		return p, nil, err
	}
	next := p
	next.Files = maps.Clone(p.Files)
	maps.Copy(next.Files, got.Files)
	for f, s := range got.Files {
		if m := siemensShaped.FindString(s); m != "" && !strings.Contains(p.Files[f], m) {
			t.Errorf("%s holds %q:\n%s", f, m, s)
		}
	}
	return next, got, nil
}

// words is a block's code without comments, and without the ST line numbers
// a fault record is given.
func words(b *scl.Block) string {
	var s strings.Builder
	for _, t := range b.Body {
		if t.Kind != scl.Comment {
			s.WriteString(t.String() + " ")
		}
	}
	return regexp.MustCompile(`(#naut_fault \. line := )\d+`).ReplaceAllString(s.String(), "$1")
}

// pullCounts pins how many statements of each golden a pull takes: gone from
// the CPU (and then new on it), and with another constant. A number that
// falls is a pull that got worse.
var pullCounts = map[string]string{
	"arrays":                   "6 gone, 6 back of 128 statements; 7 of 40 constants",
	"b2":                       "42 gone, 34 back of 99 statements; 63 of 106 constants",
	"bench":                    "16 gone, 12 back of 21 statements; 21 of 23 constants",
	"coverage":                 "29 gone, 17 back of 47 statements; 6 of 15 constants",
	"dt":                       "1 gone, 1 back of 3 statements; 4 of 4 constants",
	"instances":                "27 gone, 12 back of 37 statements; 4 of 4 constants",
	"intwidth":                 "24 gone, 19 back of 113 statements; 17 of 71 constants",
	"partial":                  "42 gone, 40 back of 68 statements; 8 of 49 constants",
	"pid":                      "8 gone, 5 back of 76 statements; 25 of 47 constants",
	"pous":                     "1 gone, 0 back of 32 statements; 6 of 19 constants",
	"sfc/sfc-alt-priority":     "0 gone, 0 back of 52 statements; 0 of 0 constants",
	"sfc/sfc-assoc-forms":      "0 gone, 0 back of 38 statements; 0 of 0 constants",
	"sfc/sfc-final-scan":       "0 gone, 0 back of 16 statements; 0 of 2 constants",
	"sfc/sfc-jump-back":        "0 gone, 0 back of 51 statements; 0 of 2 constants",
	"sfc/sfc-qualifiers":       "0 gone, 0 back of 34 statements; 0 of 4 constants",
	"sfc/sfc-sim-div-conv":     "0 gone, 0 back of 52 statements; 0 of 0 constants",
	"sfc/sfc-step-maxtime":     "0 gone, 0 back of 33 statements; 0 of 0 constants",
	"sfc/sfc-step-t":           "0 gone, 0 back of 22 statements; 0 of 0 constants",
	"sfc/sfc-timed-qualifiers": "0 gone, 0 back of 78 statements; 0 of 2 constants",
	"strings":                  "38 gone, 9 back of 45 statements; 7 of 21 constants",
	"strparse":                 "4 gone, 2 back of 155 statements; 1 of 63 constants",
	"structs":                  "5 gone, 5 back of 9 statements; 4 of 7 constants",
	"tasks":                    "8 gone, 7 back of 30 statements; 13 of 18 constants",
	"times":                    "38 gone, 6 back of 49 statements; 3 of 31 constants",
}

// pullSweep edits a golden's programs on the CPU's side, a statement at a
// time, and pulls each edit. The CPU's side is TIA's own export of the
// golden, or the golden's SCL with that edit.
func pullSweep(t *testing.T, fixture string, in Input, out Output) {
	exports, err := tiaExports()
	if err != nil {
		t.Fatal(err)
	}
	p := pullProject(in)
	before, err := p.Write(p.Files)
	if err != nil {
		t.Fatal(err)
	}
	cpu := map[importer.Key]*scl.Block{}
	for k := range before.Blocks {
		cpu[k] = before.Blocks[k]
	}
	for _, f := range out.Files {
		if xml := exports[fixture+"/"+strings.TrimSuffix(f.Path, path.Ext(f.Path))+".xml"]; xml != nil {
			b, err := scl.ReadXML(xml)
			if err != nil {
				t.Fatal(err)
			}
			cpu[importer.Key{Type: b.Kind == scl.DataType, Name: b.Name}] = b
		}
	}
	if _, got, err := pulled(t, p, cpu); err != nil || len(got.Files) > 0 {
		t.Errorf("%s as exported: %v %+v", fixture, err, got)
	}

	// Each edit is a pull of its own, so they run side by side.
	var gone, back, constants, statements, numbers atomic.Int64
	var wg sync.WaitGroup
	slots := make(chan bool, min(8, runtime.GOMAXPROCS(0)))
	run := func(f func()) {
		wg.Add(1)
		slots <- true
		go func() {
			defer func() { <-slots; wg.Done() }()
			f()
		}()
	}
	stops := func(what string, err error) {
		if testing.Verbose() {
			t.Logf("%s %s: %v", fixture, what, err)
		}
	}
	for _, f := range out.Files {
		if path.Ext(f.Path) != ".scl" || out.Sources[f.Path].Path == "nautilus.yaml" {
			continue
		}
		read := func(lines []string) (importer.Key, *scl.Block) {
			b, err := scl.ReadSource(importer.AsTIAReads([]byte(strings.Join(lines, "\n"))))
			if err != nil {
				return importer.Key{}, nil // the edit is no SCL
			}
			return importer.Key{Name: b.Name}, b
		}
		lines := strings.Split(string(f.Data), "\n")
		begin := slices.Index(lines, "BEGIN")
		for i := begin + 1; i < len(lines); i++ {
			l := strings.TrimSpace(lines[i])
			if !strings.HasSuffix(l, ";") || strings.HasPrefix(l, "END_") || strings.HasPrefix(l, "UNTIL") {
				continue
			}
			// Gone from the CPU, with the mark a task sets beside it.
			to := i + 1
			for strings.Contains(lines[to], ".assigned.") && !strings.Contains(l, ".assigned.") {
				to++
			}
			statements.Add(1)
			run(func() {
				k, b := read(slices.Concat(lines[:i], lines[to:]))
				if b == nil {
					return
				}
				edited := maps.Clone(cpu)
				edited[k] = b
				less, _, err := pulled(t, p, edited)
				if err != nil {
					stops("gone", err)
					return
				}
				gone.Add(1)
				// And typed there again: TIA's export of the golden.
				full, got, err := pulled(t, less, cpu)
				if err != nil {
					stops("back", err)
					return
				}
				for k, l := range got.Lost {
					if len(l) > 0 {
						t.Errorf("%s line %d (%s): %s: %q, and the golden's comments are the writer's own", f.Path, i, lines[i], k.Name, l)
					}
				}
				back.Add(1)
				if w, err := full.Write(full.Files); err != nil || words(w.Blocks[k]) != words(before.Blocks[k]) {
					t.Errorf("%s line %d (%s) came back as other code (%v)", f.Path, i, l, err)
				}
			})
			// Each of its constants, one more.
			for _, at := range regexp.MustCompile(`\b\d+\b`).FindAllStringIndex(lines[i], -1) {
				if strings.HasSuffix(lines[i][:at[0]], "LINT#") {
					continue // the wrap's own
				}
				numbers.Add(1)
				run(func() {
					var n int
					fmt.Sscan(lines[i][at[0]:at[1]], &n)
					k, b := read(slices.Concat(lines[:i], []string{lines[i][:at[0]] + fmt.Sprint(n+1) + lines[i][at[1]:]}, lines[i+1:]))
					if b == nil || words(b) == words(before.Blocks[k]) {
						return
					}
					edited := maps.Clone(cpu)
					edited[k] = b
					next, _, err := pulled(t, p, edited)
					if err != nil {
						stops("constant", err)
						return
					}
					constants.Add(1)
					if w, err := next.Write(next.Files); err != nil || words(w.Blocks[k]) != words(b) {
						t.Errorf("%s line %d (%s): the pull wrote other code than the CPU has (%v)", f.Path, i, l, err)
					}
				})
			}
		}
	}
	wg.Wait()
	got := fmt.Sprintf("%d gone, %d back of %d statements; %d of %d constants", gone.Load(), back.Load(), statements.Load(), constants.Load(), numbers.Load())
	if got != pullCounts[fixture] {
		t.Errorf("pullCounts[%q] = %q, not %q", fixture, got, pullCounts[fixture])
	}
}

const pullLib = `TYPE Pump : STRUCT Run : BOOL; Speed : REAL; END_STRUCT END_TYPE
`

const pullST = `(* the header *)
PROGRAM Main
VAR
    count : INT;
    total : DINT;
    ratio : REAL;
    list : ARRAY[1..4] OF INT;
    dwell : TON;
    exact : LREAL;
END_VAR

(* the first line *)
count := count + 1; (* once a scan *)

(* the timer
   and what it does *)
dwell(IN := Start,
      PT := T#5s);
IF dwell.Q THEN    // done
    total := total + 10;   (* ten *)
    ratio := 1.0;
ELSIF Level > 10.0 AND NOT Start THEN
    P1.Speed := 10.0;
END_IF;

CASE count OF
    1: Start := FALSE; ratio := 2.0;  (* both on one line *)
    2, 3:
        ratio := 3.0;
END_CASE;
list[2] := count;
FOR count := 1 TO 4 DO
    ratio := ratio + 0.5;
END_FOR;
Level := ratio; (* the last *)
END_PROGRAM
`

func handProject() importer.Project {
	return pullProject(Input{
		Programs:    []Program{{Path: "Main.st", Source: pullST, Libs: []string{pullLib}}},
		Globals:     []Global{{Name: "Start", Type: "BOOL"}, {Name: "Level", Type: "REAL"}, {Name: "Mode", Type: "INT"}, {Name: "P1", Type: "Pump"}},
		Tasks:       []Task{{Name: "main", Program: "Main", Interval: 100 * time.Millisecond}},
		BlockPrefix: "naut_",
	})
}

// swap replaces pairs in s, each of which stands there once.
func swap(t *testing.T, s string, pairs []string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if n := strings.Count(s, pairs[i]); n != 1 {
			t.Fatalf("%q is there %d times:\n%s", pairs[i], n, s)
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

// TestPullHandEdits: what people type in TIA's editor, and the ST that
// comes of it, to the byte. An edit with stop is not taken.
func TestPullHandEdits(t *testing.T) {
	p := handProject()
	out, diags, err := Write(Input{
		Programs:    []Program{{Path: "Main.st", Source: pullST, Libs: []string{pullLib}}},
		Globals:     []Global{{Name: "Start", Type: "BOOL"}, {Name: "Level", Type: "REAL"}, {Name: "Mode", Type: "INT"}, {Name: "P1", Type: "Pump"}},
		Tasks:       []Task{{Name: "main", Program: "Main", Interval: 100 * time.Millisecond}},
		BlockPrefix: "naut_",
	})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	var written string
	for _, f := range out.Files {
		if f.Path == "naut_Main.scl" {
			written = string(f.Data)
		}
	}
	const timer = "ET => #naut_dwell_last.ET);\n"
	for _, tc := range []struct {
		name    string
		scl, st []string // old, new, ...
		stop    string
	}{
		{name: "a constant in a call", scl: []string{"T#5s", "T#1m30s"}, st: []string{"T#5s", "T#1m30s"}},
		{name: "one of two equal constants", scl: []string{`"naut_Tags".Level > 10.0`, `"naut_Tags".Level > 12.5`}, st: []string{"Level > 10.0", "Level > 12.5"}},
		{name: "a constant in our arithmetic", scl: []string{"(DINT_TO_LINT(#total) + 10)", "(DINT_TO_LINT(#total) + 20)"}, st: []string{"total + 10", "total + 20"}},
		{name: "a condition", scl: []string{`#naut_dwell_last.Q THEN`, `#naut_dwell_last.Q OR ("naut_Tags".Mode = 2) THEN`}, st: []string{"IF dwell.Q THEN", "IF dwell.Q OR (Mode = 2) THEN"}},
		{name: "a timer's time read directly", scl: []string{`#naut_dwell_last.Q THEN`, `#dwell.ET > T#2s THEN`}, st: []string{"IF dwell.Q THEN", "IF dwell.ET > T#2s THEN"}},
		{name: "plain arithmetic", scl: []string{"\t#ratio := 1.0;", "\t\"naut_Tags\".Mode := \"naut_Tags\".Mode * 2 - #count;"}, st: []string{"    ratio := 1.0;", "    Mode := Mode * 2 - count;"}},
		{name: "a stored value", scl: []string{`"naut_Tags".Level := #ratio;`, `"naut_Tags".Level := (#ratio + 1.5) * "naut_Tags".P1.Speed;`}, st: []string{"Level := ratio;", "Level := (ratio + 1.5) * P1.Speed;"}},
		{name: "new statements", scl: []string{timer, timer + "\t// new here\n\tIF #count >= 3 THEN\n\t\t#list[4] := 7; // seven\n\tELSE\n\t\t\"naut_Tags\".P1.Run := TRUE;\n\tEND_IF;\n\n\t#ratio += 1.0;\n"},
			st: []string{"PT := T#5s);\n", "PT := T#5s);\n// new here\nIF count >= 3 THEN\n    list[4] := 7; // seven\nELSE\n    P1.Run := TRUE;\nEND_IF;\nratio := ratio + 1.0;\n"}},
		{name: "a new CASE", scl: []string{"\t#list[2] := #count;", "\tCASE \"naut_Tags\".Mode OF\n1..3, 5: #ratio := 0.0; ELSE ; #total := 0; END_CASE;\n\t#list[2] := #count;"},
			st: []string{"END_CASE;\n", "END_CASE;\nCASE Mode OF\n    1..3, 5:\n        ratio := 0.0;\nELSE\n    total := 0;\nEND_CASE;\n"}},
		{name: "first of all", scl: []string{"BEGIN\n", "BEGIN\n\t#total := 0;\n"}, st: []string{"(* the first line *)", "total := 0;\n(* the first line *)"}},
		{name: "last of all", scl: []string{"\"naut_Tags\".Level := #ratio;\n", "\"naut_Tags\".Level := #ratio;\n\t#total := 0; // end\n"}, st: []string{"(* the last *)\n", "(* the last *)\ntotal := 0; // end\n"}},
		{name: "between two on one line", scl: []string{"\"naut_Tags\".Start := FALSE;\n", "\"naut_Tags\".Start := FALSE;\n#total := 0;\n"}, st: []string{"Start := FALSE; ratio", "Start := FALSE;\n    total := 0;\n     ratio"}},
		{name: "a new ELSIF, ELSE and arm", scl: []string{"\t\t\"naut_Tags\".P1.Speed := 10.0;\n", "\t\t\"naut_Tags\".P1.Speed := 10.0;\n\tELSIF #count = 9 THEN\n\t\t#total := 9;\n\tELSE\n\t\t#total := 1;\n", "\t\t2, 3:", "\t\t7: #total := 7;\n\t\t2, 3:"},
			st: []string{"    P1.Speed := 10.0;\n", "    P1.Speed := 10.0;\nELSIF count = 9 THEN\n    total := 9;\nELSE\n    total := 1;\n", "    2, 3:", "    7:\n        total := 7;\n    2, 3:"}},
		{name: "a combined assignment of a sum", scl: []string{"\t#ratio := 1.0;", "\t#ratio -= #ratio + 1.0;"}, st: []string{"    ratio := 1.0;", "    ratio := ratio - (ratio + 1.0);"}},
		{name: "a comment behind a statement", scl: []string{"\t#list[2] := #count;", "\t#list[2] := #count; // slot two"}, st: []string{"list[2] := count;", "list[2] := count; // slot two"}},
		{name: "labels", scl: []string{"2, 3:", "2..4:"}, st: []string{"2, 3:", "2..4:"}},
		{name: "in a loop", scl: []string{"#ratio + 0.5", "#ratio + 0.25"}, st: []string{"ratio + 0.5", "ratio + 0.25"}},
		{name: "gone", scl: []string{"\t\t#ratio := 1.0;\n", "", "\t#list[2] := #count;\n", ""}, st: []string{"    ratio := 1.0;\n", "", "list[2] := count;\n", ""}},
		{name: "a comment only", scl: []string{`"naut_Tags".Level := #ratio;`, "// why\n\t\"naut_Tags\".Level := #ratio; // told you"}, st: []string{"Level := ratio; (* the last *)", "// why\nLevel := ratio; (* the last *)\n// told you"}},
		{name: "a comment that is a setting", scl: []string{`"naut_Tags".Level := #ratio;`, `"naut_Tags".Level := #ratio + 1.0; (* @allow siemens/time-range: no *)`}, st: []string{"Level := ratio;", "Level := ratio + 1.0;"}},
		{name: "a comment opened twice", scl: []string{`"naut_Tags".Level := #ratio;`, "(* a (* b *)\n\"naut_Tags\".Level := #ratio;"}, st: []string{"Level := ratio;", "(* a ( * b *)\nLevel := ratio;"}},

		{name: "an arm with a comment is gone", scl: []string{"\tIF #naut_dwell_last.Q THEN\n", "\tIF FALSE THEN\n", "\t\t#total := LINT_TO_DINT((((DINT_TO_LINT(#total) + 10) + LINT#2147483648) MOD LINT#4294967296 + LINT#4294967296) MOD LINT#4294967296 - LINT#2147483648);\n\t\t#ratio := 1.0;\n\tELSIF \"naut_Tags\".Level > 10.0 AND NOT \"naut_Tags\".Start THEN\n\t\t\"naut_Tags\".P1.Speed := 10.0;\n\tEND_IF;", "\tEND_IF;"}, stop: "comment"},
		{name: "a call", scl: []string{"\t#list[2] := #count;", "\t#list[2] := MIN(IN1 := #count, IN2 := 5);"}, stop: "a call of MIN"},
		{name: "a loop", scl: []string{"\t#list[2] := #count;", "\tWHILE FALSE DO #count := 1; END_WHILE;"}, stop: "this kind of statement"},
		{name: "a loop's end", scl: []string{"1 TO 4 DO", "1 TO 3 DO"}, stop: "nautilus would write #count := 4"},
		{name: "in what we generate", scl: []string{"#count := #naut_for_v1;", "#count := 1;"}, stop: "inside what nautilus writes"},
		{name: "our variable", scl: []string{"\t#list[2] := #count;", "\t#naut_dwell_last.Q := FALSE;\n\t#list[2] := #count;"}, stop: "a timer's output"},
		{name: "a comparison TIA computes narrow", scl: []string{"#naut_dwell_last.Q THEN", "#count + 1 > 5 THEN"}, stop: "nautilus would write"},
		{name: "a wider sum", scl: []string{"\t#ratio := 1.0;", "\t#total := #count + \"naut_Tags\".Mode;"}, stop: "nautilus would write"},
		{name: "a division", scl: []string{"\t#ratio := 1.0;", "\t#count := #count / 2;"}, stop: "nautilus would write"},
		{name: "a timer read above its call", scl: []string{"BEGIN\n", "BEGIN\n\t\"naut_Tags\".Start := #dwell.Q;\n"}, stop: "nautilus would write"},
		{name: "a new variable", scl: []string{"      ratio : REAL;", "      ratio : REAL;\n      extra : REAL;"}, stop: "outside its code"},
		{name: "a data block of theirs", scl: []string{"\t#ratio := 1.0;", "\t#ratio := \"Theirs\".Value;"}, stop: "Theirs"},
	} {
		for _, nl := range []string{"\n", "\r\n"} {
			t.Run(tc.name+strings.Trim(fmt.Sprintf("%q", nl), `"`), func(t *testing.T) {
				p := p
				p.Files = map[string]string{"Main.st": strings.ReplaceAll(pullST, "\n", nl)}
				b, err := scl.ReadSource([]byte(swap(t, written, tc.scl)))
				if err != nil {
					t.Fatal(err)
				}
				w, err := p.Write(p.Files)
				if err != nil {
					t.Fatal(err)
				}
				cpu := maps.Clone(w.Blocks)
				k := importer.Key{Name: "naut_Main"}
				cpu[k] = b
				got, err := importer.Pull(p, []importer.Key{k}, cpu)
				if tc.stop != "" {
					if err == nil || !strings.Contains(err.Error(), tc.stop) {
						t.Fatalf("want a stop that says %q, got %v %v", tc.stop, err, got)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want := strings.ReplaceAll(swap(t, pullST, tc.st), "\n", nl)
				if s := got.Files["Main.st"]; s != want {
					t.Errorf("got\n%s\nwant\n%s", s, want)
				}
			})
		}
	}
}

// TestPullComesBackAsWritten: a statement on the CPU that is one of ours
// comes back as the ST it was written from, to the byte: what a pull writes
// is what people write.
func TestPullComesBackAsWritten(t *testing.T) {
	const at = "list[2] := count;"
	for _, st := range []string{
		"total := total MOD count;",
		"total := total / count;",
		"total := total / (count - 1) * 3;",
		"total := total - (count - 1);",
		"total := -(total + count);",
		"ratio := ratio / Level;",
		"ratio := ratio / (Level * 2.0);",
		"ratio := INT_TO_REAL(count) * 0.5;",
		"Start := NOT (Start AND dwell.Q) OR ratio < Level;",
		"Start := count = 1 AND Mode <> 2;",
		"exact := 2.718281828459045 * exact + 0.5;",
		"exact := 1.2345678901234568E-19;",
		"exact := exact * -3.141592653589793;",
		"P1.Run := dwell.ET >= T#1s500ms XOR P1.Run;",
		"IF Start THEN\n    total := 0;\nELSIF P1.Run THEN\n    total := 1;\nELSE\n    total := 2;\nEND_IF;",
		"CASE Mode OF\n    1:\n        total := 0;\n    2, 4..6:\n        total := 1;\nELSE\n    total := 2;\nEND_CASE;",
	} {
		p := handProject()
		want := swap(t, pullST, []string{at, st})
		w, err := p.Write(map[string]string{"Main.st": want})
		if err != nil {
			t.Errorf("%s: %v", st, err)
			continue
		}
		_, got, err := pulled(t, p, w.Blocks)
		if err != nil {
			t.Errorf("%s: %v", st, err)
		} else if s := got.Files["Main.st"]; s != want {
			t.Errorf("%s: got\n%s", st, s)
		}
	}
}

// TestPullCommentInsideAChange: a comment within what changed has no place
// in the new code, so the pull says so.
func TestPullCommentInsideAChange(t *testing.T) {
	p := handProject()
	k := importer.Key{Name: "naut_Main"}
	other, err := p.Write(map[string]string{"Main.st": swap(t, pullST, []string{"Level := ratio;", "Level := ratio * 2.0;"})})
	if err != nil {
		t.Fatal(err)
	}
	p.Files = map[string]string{"Main.st": swap(t, pullST, []string{"Level := ratio;", "Level := ratio (* raw *) + 1.0;"})}
	if _, err := importer.Pull(p, []importer.Key{k}, other.Blocks); err == nil || !strings.Contains(err.Error(), "a comment inside what changed") {
		t.Errorf("got %v", err)
	}
}
