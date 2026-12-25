package importer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// An imported project runs out of the box (#1579). The import writes
// every tag the logic does not write as role: input, and its nautilus.yaml
// has no driver, so nothing delivers those inputs. The runtime leaves an
// input no driver delivers unseeded (a missing local I/O driver must
// fault), so an input the export gave no value for was never in the
// store: the first rung reading it faulted "undefined tag" on every scan,
// and a force on it was refused the same way. The import now starts
// such an input at its type's zero, as the export's value would have.
func TestImportedProjectRunsOnFirstScan(t *testing.T) {
	// No tag carries Data, so none has an export value to start at.
	doc := miniL5X([]string{"a:BOOL", "n:DINT", "r:REAL", "x:BOOL", "y:BOOL"},
		"XIC(a)OTE(x);",
		"GRT(n,5)GRT(r,1.5)OTE(y);")
	p := mustImport(t, doc)
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatalf("the imported project does not load: %v", err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("runtime: %v\ntags/logix.yaml:\n%s", err, p.Files["tags/logix.yaml"])
	}
	read := func(name string) ir.Value {
		t.Helper()
		v, err := rt.Tags().ReadGlobal(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return v
	}
	for range 3 {
		rt.Scan()
		if e := rt.Stats().LastError; e != "" {
			t.Fatalf("scan faulted: %s\ntags/logix.yaml:\n%s", e, p.Files["tags/logix.yaml"])
		}
	}
	for name, want := range map[string]ir.Value{
		"a": {Kind: ir.TypeBool}, "n": {Kind: ir.TypeInt}, "r": {Kind: ir.TypeReal},
		"x": {Kind: ir.TypeBool}, "y": {Kind: ir.TypeBool},
	} {
		if got := read(name); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v after the first scans, want %+v", name, got, want)
		}
	}
	// A force on an input lands, and the logic sees it.
	for name, v := range map[string]any{"a": true, "n": int64(7), "r": 2.5} {
		if err := rt.Tags().Force(name, v); err != nil {
			t.Fatalf("force %s: %v", name, err)
		}
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted after the forces: %s", e)
	}
	if x, y := read("x"), read("y"); !x.B || !y.B {
		t.Errorf("x = %v, y = %v after forcing a, n and r; want both true", x.B, y.B)
	}
}

// The zero start is an import detail, not a value the user set: written
// back by the Logix writer, the imported project's tags are byte for byte
// what they are without it (a tag with no initial value is already
// written as its type's zero), so neither a download nor a comparison of
// code values (writer.CodeValues, #1697: presets and message parameters
// only) sees a difference. A rack point the logic names directly stays
// unseeded: it is the physical point, and a start there would mask a
// missing I/O driver.
func TestImportZeroStartIsNotAUserValue(t *testing.T) {
	doc := miniL5X([]string{"a:BOOL", "n:DINT", "r:REAL", "x:BOOL", "t:TIMER=1500"},
		"XIC(a)TON(t,?,?);",
		"GRT(n,5)GRT(r,1.5)OTE(x);")
	p := mustImport(t, doc)
	tags := string(p.Files["tags/logix.yaml"])
	for _, want := range []string{
		"- { name: a, role: input, type: BOOL, init: false }",
		"- { name: n, role: input, type: DINT, init: 0 }",
		"- { name: r, role: input, type: REAL, init: 0.0 }",
		// An output keeps #698's typed zero, held from the driver until
		// written: no init:.
		"- { name: x, role: output, type: BOOL }",
	} {
		if !strings.Contains(tags, want+"\n") {
			t.Errorf("tags/logix.yaml lacks %q:\n%s", want, tags)
		}
	}
	writeBack(t, p)
}

// An alias gets no start: a controller alias tag (StartPB, typed BOOL
// through its target) and a rack point the logic names directly (an
// alias row the import adds) are the physical point, and a start there
// would mask a missing I/O driver, or go back to Logix as an alias's
// data. So `naut run` still faults reading one until an I/O driver
// delivers it, and the import's notes say which.
func TestImportAliasGetsNoStart(t *testing.T) {
	doc := string(miniL5X([]string{"StartPB:BOOL", "x:BOOL", "y:BOOL"},
		"XIC(StartPB)OTE(x);", "XIC(Local:1:I.Data.4)OTE(y);"))
	base := `<Tag Name="StartPB" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write">`
	if !strings.Contains(doc, base) {
		t.Fatalf("fixture changed: no %s", base)
	}
	doc = strings.Replace(doc, base, `<Tag Name="StartPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.3" ExternalAccess="Read/Write">`, 1)
	p := mustImport(t, []byte(doc))
	tags := string(p.Files["tags/logix.yaml"])
	var aliases []string
	for _, line := range strings.Split(tags, "\n") {
		if strings.HasPrefix(line, "- ") && strings.Contains(line, "alias:") {
			aliases = append(aliases, line)
			if strings.Contains(line, "init:") {
				t.Errorf("an alias row has a start value: %s", line)
			}
		}
	}
	if len(aliases) != 2 || !strings.Contains(aliases[0]+aliases[1], "name: StartPB, role: input, type: BOOL, alias:") {
		t.Fatalf("want the typed StartPB alias and the rack point's row:\n%s", tags)
	} // The import says so, once, naming both: until an I/O driver
	// delivers them, a read faults the scan.
	want := "init: 2 alias input(s) the logic reads have no start value (Local_1_I_Data_4, StartPB)"
	var got []string
	for _, n := range p.Notes {
		got = append(got, n.String())
	}
	if !strings.Contains(strings.Join(got, "\n"), want) {
		t.Errorf("notes lack %q:\n%s", want, strings.Join(got, "\n"))
	}
}

// writeBack writes the imported project with the Logix writer as `naut
// logix write` reads it (the manifest's inits, types and aliases, every
// controller tag), once as imported and once with the zero starts taken
// out, and fails when the two differ: in the L5X a download sends, or in
// the code values an online edit compares with the controller's.
func writeBack(t *testing.T, p *Project) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	m, err := project.ReadManifest(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tasks) != 1 {
		t.Fatalf("%d tasks, want 1", len(m.Tasks))
	}
	path := m.Tasks[0].Program
	src := string(p.Files[path])
	opts := func(zeroStarts bool) writer.Options {
		o := writer.Options{Libs: libsOf(p), AllTags: true, ExportDate: "(pinned)",
			Inits: map[string]any{}, Tags: map[string]string{}, Aliases: map[string]string{}}
		for _, tg := range m.Tags {
			if tg.Type != "" {
				o.Tags[tg.Name] = tg.Type
			}
			if tg.Alias != "" {
				o.Aliases[tg.Name] = tg.Alias
			}
			if tg.Init == nil {
				continue
			}
			if z, ok := elementaryZero(tg.Type); ok && !zeroStarts && tg.Role == "input" && tg.Init == z {
				continue // as the import wrote it before #1579
			}
			if !zeroStarts && tg.Role == "input" && tg.Init == "" {
				continue // and an empty string, before #1754
			}
			o.Inits[tg.Name] = tg.Init
		}
		return o
	}
	with, without := opts(true), opts(false)
	if len(with.Inits) == len(without.Inits) {
		t.Fatalf("no zero start to compare: inits %v", with.Inits)
	}
	a, diags, err := writer.Write(src, with)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back with the zero starts: %v %v", err, diags)
	}
	b, diags, err := writer.Write(src, without)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back without them: %v %v", err, diags)
	}
	if string(a) != string(b) {
		t.Errorf("the zero starts change the written L5X:\nwith:\n%s\nwithout:\n%s", a, b)
	}
	cvA, err := writer.CodeValues(path, src, with)
	if err != nil {
		t.Fatal(err)
	}
	cvB, err := writer.CodeValues(path, src, without)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(cvA) != fmt.Sprint(cvB) {
		t.Errorf("the zero starts change the code values: %v, without them %v", cvA, cvB)
	}
}

// #1754: the manifest carries a commented driver stub naming the alias
// points an I/O driver must deliver; it is all comment, and absent when
// the logic reads no alias.
func TestImportManifestNamesTheAliasPointsADriverMustDeliver(t *testing.T) {
	doc := string(miniL5X([]string{"x:BOOL", "y:BOOL"}, "XIC(Local:1:I.Data.4)OTE(y);", "XIC(x)OTE(y);"))
	p := mustImport(t, []byte(doc))
	m := string(p.Files["nautilus.yaml"])
	if !strings.Contains(m, "#   Local_1_I_Data_4\n") || !strings.Contains(m, "# driver:\n") {
		t.Errorf("manifest lacks the driver stub:\n%s", m)
	}
	for _, line := range strings.Split(m, "\n") {
		if strings.Contains(line, "Local_1_I_Data_4") && !strings.HasPrefix(line, "#") {
			t.Errorf("stub line is not a comment: %q", line)
		}
	}
	plain := mustImport(t, miniL5X([]string{"x:BOOL", "y:BOOL"}, "XIC(x)OTE(y);"))
	if strings.Contains(string(plain.Files["nautilus.yaml"]), "alias points") {
		t.Errorf("a stub without aliases:\n%s", plain.Files["nautilus.yaml"])
	}
}

// A STRING input the export gives no value for starts empty, as a scalar
// starts at zero (#1754): without it the first rung reading it faulted
// "undefined tag" on every scan.
func TestImportedStringInputRunsOnFirstScan(t *testing.T) {
	// A STRING, and a string type of the project's own.
	doc := strings.Replace(string(miniL5X([]string{"s:STRING", "u:STRING12", "n:DINT", "x:BOOL"},
		"EQU(s,s)EQU(u,u)GRT(n,5)OTE(x);")), "<DataTypes/>", `<DataTypes><DataType Name="STRING12" Family="StringFamily" Class="User"><Members>
<Member Name="LEN" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="DATA" DataType="SINT" Dimension="12" Radix="ASCII" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType></DataTypes>`, 1)
	p := mustImport(t, []byte(doc))
	tags := string(p.Files["tags/logix.yaml"])
	for _, want := range []string{
		`- { name: s, role: input, type: STRING, init: "" }`,
		`- { name: u, role: input, type: STRING12, init: "" }`,
	} {
		if !strings.Contains(tags, want+"\n") {
			t.Errorf("tags/logix.yaml lacks %q:\n%s", want, tags)
		}
	}
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatalf("the imported project does not load: %v", err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s\n%s", e, tags)
	}
	writeBack(t, p)
}
