package writer

import (
	"encoding/xml"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

const typeInitLib = `TYPE Limits : STRUCT
  Hi : REAL := 90.0;
  Lo : REAL := 10.0;
END_STRUCT; END_TYPE
TYPE Pump : STRUCT
  Running : BOOL;
  Enabled : BOOL := TRUE;
  SpeedSP : REAL := 50.0;
  Offset  : DINT := -3;
  Lim     : Limits;
  Hist    : ARRAY [0..2] OF INT;
  Spare   : ARRAY [0..1] OF Limits;
END_STRUCT; END_TYPE
`

// tagData is a written tag's Decorated data as member path → Value, read
// back from the L5X: the controller tag, else the program tag, of name.
func tagData(t *testing.T, l5x []byte, name string) map[string]string {
	return elemData(t, l5x, "Tag", "Data", name)
}

// elemData is tagData for any element holding Decorated data: a Tag's
// Data, an Add-On Instruction LocalTag's DefaultData.
func elemData(t *testing.T, l5x []byte, elem, data, name string) map[string]string {
	t.Helper()
	at := strings.Index(string(l5x), `<`+elem+` Name="`+name+`"`)
	if at < 0 {
		t.Fatalf("no %s %s in:\n%s", elem, name, l5x)
	}
	rest := string(l5x[at:])
	end := strings.Index(rest, "</"+elem+">")
	var tag dataNode
	if err := xml.Unmarshal([]byte(rest[:end+len("</"+elem+">")]), &tag); err != nil {
		t.Fatalf("%s %s: %v", elem, name, err)
	}
	out := map[string]string{}
	for _, d := range tag.Nodes {
		if d.XMLName.Local == data && d.attr("Format") == "Decorated" {
			flatten(d, "", out)
		}
	}
	return out
}

type dataNode struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Nodes   []dataNode `xml:",any"`
}

func (n dataNode) attr(k string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == k {
			return a.Value
		}
	}
	return ""
}

func flatten(n dataNode, path string, out map[string]string) {
	join := func(p, s string) string {
		if p == "" {
			return s
		}
		return p + "." + s
	}
	for _, c := range n.Nodes {
		switch c.XMLName.Local {
		case "DataValueMember":
			out[join(path, c.attr("Name"))] = c.attr("Value")
		case "StructureMember":
			flatten(c, join(path, c.attr("Name")), out)
		case "ArrayMember":
			flatten(c, join(path, c.attr("Name")), out)
		case "Structure", "Array":
			flatten(c, path, out)
		case "Element":
			p := path + c.attr("Index")
			if v := c.attr("Value"); v != "" {
				out[p] = v
			}
			flatten(c, p, out)
		}
	}
}

// A structure tag starts where nautilus starts it (#1556): every member at
// its TYPE's declared initial value (nested types and arrays of them
// included), a manifest init: over it member by member, on a controller
// tag, a program variable and an array of the type alike. They were all
// written as zero.
func TestStructTagsStartAtTheTypesInitialValues(t *testing.T) {
	src := "PROGRAM main\nVAR_EXTERNAL P101 : Pump; P102 : Pump; Pumps : ARRAY [0..1] OF Pump; END_VAR\nVAR Spare : Pump; c : Ctl; END_VAR\nc(In := TRUE);\nP101.Running := Spare.Running AND P102.Running AND Pumps[0].Running;\nEND_PROGRAM\n"
	// A block's local of the type (an Add-On Instruction LocalTag).
	ctl := "FUNCTION_BLOCK Ctl\nVAR_INPUT In : BOOL; END_VAR\nVAR_OUTPUT Out : BOOL; END_VAR\nVAR S : Pump; END_VAR\nOut := In AND S.Enabled;\nEND_FUNCTION_BLOCK\n"
	out, diags, err := WriteST(src, Options{Libs: []string{typeInitLib + ctl}, Inits: map[string]any{
		"P102":  map[string]any{"SpeedSP": 42.5, "Lim": map[string]any{"Hi": 80}, "Hist": []any{nil, 7}},
		"Pumps": []any{nil, map[string]any{"Offset": 9}},
	}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("err %v, diags %v", err, diags)
	}
	typeStart := map[string]string{
		"Running": "0", "Enabled": "1", "SpeedSP": "50.0", "Offset": "-3",
		"Lim.Hi": "90.0", "Lim.Lo": "10.0",
		"Hist[0]": "0", "Hist[1]": "0", "Hist[2]": "0",
		"Spare[0].Hi": "90.0", "Spare[0].Lo": "10.0", "Spare[1].Hi": "90.0", "Spare[1].Lo": "10.0",
	}
	with := func(prefix string, over map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range typeStart {
			m[prefix+k] = v
		}
		for k, v := range over {
			m[prefix+k] = v
		}
		return m
	}
	for name, want := range map[string]map[string]string{
		"P101":  with("", nil),
		"Spare": with("", nil),
		"P102":  with("", map[string]string{"SpeedSP": "42.5", "Lim.Hi": "80.0", "Hist[1]": "7"}),
	} {
		if got := tagData(t, out, name); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s:\n got %v\nwant %v", name, got, want)
		}
	}
	if got, want := elemData(t, out, "LocalTag", "DefaultData", "S"), with("", nil); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the block's local S:\n got %v\nwant %v", got, want)
	}
	want := with("[0].", nil)
	for k, v := range with("[1].", map[string]string{"Offset": "9"}) {
		want[k] = v
	}
	if got := tagData(t, out, "Pumps"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Pumps:\n got %v\nwant %v", got, want)
	}
}

// A manifest init: the writer cannot spell is refused, naming the tag and
// the member, never written as zero (#1556).
func TestStructInitTheWriterCannotSpellIsRefused(t *testing.T) {
	src := "PROGRAM main\nVAR_EXTERNAL P101 : Pump; END_VAR\nP101.Running := TRUE;\nEND_PROGRAM\n"
	for _, c := range []struct {
		init any
		want string
	}{
		{map[string]any{"SpeedSP": "fast"}, "P101: init: P101.SpeedSP is fast, not a literal a Logix REAL carries"},
		{map[string]any{"Hist": []any{1, 2, 3, 4}}, "P101: init: P101.Hist has 4 values for an array of 3"},
		{map[string]any{"Hist": 5}, "P101: init: P101.Hist is 5, not a list for an array of 3"},
		{map[string]any{"Lim": 5}, "P101: init: P101.Lim is 5, not a structure's members (a map)"},
		{map[string]any{"Offset": map[string]any{"x": 1}}, "P101: init: P101.Offset is map[x:1], not a literal a Logix DINT carries"},
		{map[string]any{"Spare": []any{map[string]any{"Hi": "x"}}}, "P101: init: P101.Spare[0].Hi is x, not a literal a Logix REAL carries"},
	} {
		_, diags, err := WriteST(src, Options{Libs: []string{typeInitLib}, Inits: map[string]any{"P101": c.init}})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			if d.Rule == ruleInit && strings.Contains(d.Message, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("init %v: want a %s diagnostic %q, got %v", c.init, ruleInit, c.want, diags)
		}
	}
}

// Every STRUCT TYPE in the repository's test corpus (examples, conformance
// programs, test data, black-box projects) is written with the data the
// simulator starts a tag of it at (#1556): ir.Zero, which is what the
// runtime seeds (runtime/tagdef.go). A type the Logix subset refuses is
// skipped; the counts guard against the corpus going quietly empty.
func TestCorpusStructDataMatchesTheSimulatorsStart(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	byDir := map[string][]string{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "website", "dist", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".st") {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToUpper(string(b)), "END_STRUCT") {
				byDir[filepath.Dir(p)] = append(byDir[filepath.Dir(p)], string(b))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	compared, withInitials, skipped := 0, 0, 0
	seen := map[string]bool{}
	for _, dir := range dirs {
		// The files of one directory are tried together (a type may nest
		// another file's), then each alone.
		groups := [][]string{byDir[dir]}
		if len(byDir[dir]) > 1 {
			for _, f := range byDir[dir] {
				groups = append(groups, []string{f})
			}
		}
		for _, libs := range groups {
			prog, err := st.Parse(strings.Join(libs, "\n"))
			if err != nil {
				continue
			}
			types, err := st.Types(prog)
			if err != nil {
				continue
			}
			names := make([]string, 0, len(types))
			for k, typ := range types {
				if typ != nil && typ.Kind == ir.TypeStruct {
					names = append(names, k)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				key := dir + "|" + strings.ToLower(name)
				if seen[key] {
					continue
				}
				typ := types[name]
				src := "PROGRAM zcorpus\nVAR_EXTERNAL zTag : " + name + "; END_VAR\nVAR b : BOOL; END_VAR\nb := TRUE;\nEND_PROGRAM\n"
				out, diags, err := WriteST(src, Options{Libs: libs})
				if err != nil || len(diags) > 0 {
					skipped++
					continue
				}
				seen[key] = true
				rel, _ := filepath.Rel(root, dir)
				got := tagData(t, out, "zTag")
				for k := range got {
					if strings.HasSuffix(k, ".DATA") {
						delete(got, k)
					}
				}
				want := map[string]float64{}
				startOf(ir.Zero(typ), "", want)
				if len(got) != len(want) {
					t.Errorf("%s: type %s: %d values written, the simulator has %d:\n got %v\nwant %v", rel, name, len(got), len(want), got, want)
					continue
				}
				for p, w := range want {
					g, err := strconv.ParseFloat(got[p], 64)
					if err != nil || math.Abs(g-w) > 1e-9*math.Max(1, math.Abs(w)) {
						t.Errorf("%s: type %s: %s written %q, the simulator starts it at %v", rel, name, p, got[p], w)
					}
				}
				compared++
				for _, w := range want {
					if w != 0 {
						withInitials++
						break
					}
				}
			}
		}
	}
	t.Logf("corpus: %d struct types compared (%d with a non-zero start), %d outside the Logix subset", compared, withInitials, skipped)
	if compared < 20 || withInitials < 3 {
		t.Fatalf("the corpus compared %d types, %d with a non-zero start value: too few to mean anything", compared, withInitials)
	}
}

// startOf flattens a start value into member path → number, as tagData
// reads the L5X (BOOL as 0/1).
func startOf(v ir.Value, path string, out map[string]float64) {
	join := func(s string) string {
		if path == "" {
			return s
		}
		return path + "." + s
	}
	switch v.Kind {
	case ir.TypeStruct:
		for i, f := range v.Struct.Fields {
			startOf(v.Fld[i], join(f.Name), out)
		}
	case ir.TypeArray:
		for i, e := range v.Arr {
			startOf(e, fmt.Sprintf("%s[%d]", path, i), out)
		}
	case ir.TypeBool:
		if v.B {
			out[path] = 1
		} else {
			out[path] = 0
		}
	case ir.TypeInt, ir.TypeTime: // a TIME is its milliseconds
		out[path] = float64(v.I)
	case ir.TypeReal:
		out[path] = v.F
	case ir.TypeString:
		// A string member is LEN and DATA on Logix (#1842); its length is
		// the number, DATA the text (compared as LEN here).
		out[path+".LEN"] = float64(len(v.S))
	}
}

// A TYPE whose declared initial values the compiler cannot resolve (here
// the library has another TYPE naming an unknown type) is refused rather
// than written with zeros (#1556); one with no initial values is written.
func TestUnresolvedTypeInitialIsRefused(t *testing.T) {
	src := "PROGRAM main\nVAR_EXTERNAL P101 : Pump; END_VAR\nP101.Running := TRUE;\nEND_PROGRAM\n"
	broken := "TYPE Bad : STRUCT X : Nope; END_STRUCT; END_TYPE\n"
	lib := "TYPE Pump : STRUCT\n  Running : BOOL;\n  SpeedSP : REAL := 50.0;\nEND_STRUCT; END_TYPE\n" + broken
	_, diags, err := WriteST(src, Options{Libs: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range diags {
		if d.Rule == ruleInit && strings.Contains(d.Message, "type Pump member SpeedSP: the initial value could not be resolved") {
			found = true
		}
	}
	if !found {
		t.Errorf("no refusal of the unresolved initial: %v", diags)
	}
	plain := "TYPE Pump : STRUCT\n  Running : BOOL;\n  SpeedSP : REAL;\nEND_STRUCT; END_TYPE\n" + broken
	if _, diags, err := WriteST(src, Options{Libs: []string{plain}}); err != nil || len(diags) > 0 {
		t.Errorf("a type with no initial values: %v %v", err, diags)
	}
}

// A type only a block uses is resolved in the block's own scope first:
// its local still starts at the TYPE's initial values (#1556).
func TestABlockOnlyTypeStartsAtItsInitialValues(t *testing.T) {
	ctl := "FUNCTION_BLOCK Ctl\nVAR_INPUT In : BOOL; END_VAR\nVAR_OUTPUT Out : BOOL; END_VAR\nVAR S : Limits; END_VAR\nOut := In AND S.Hi > S.Lo;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM main\nVAR c : Ctl; END_VAR\nc(In := TRUE);\nEND_PROGRAM\n"
	out, diags, err := WriteST(src, Options{Libs: []string{typeInitLib + ctl}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("err %v, diags %v", err, diags)
	}
	if got, want := elemData(t, out, "LocalTag", "DefaultData", "S"), map[string]string{"Hi": "90.0", "Lo": "10.0"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
