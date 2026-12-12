package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// Logix FBD math is REAL: a whole number on a DIV pin is 7.0, so DIV(7,2) is
// 3.5. The import keeps the digits as spelled but types them REAL (REAL#7),
// so nautilus computes the same; the writer strips the type, so the literal
// reads back as `7`.
func TestFBDWholeNumberLiteralIntoRealPinComputesInReal(t *testing.T) {
	doc := string(miniL5X([]string{"q:REAL"}))
	i := strings.Index(doc, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(doc[i:], "</Routine>") + i + len("</Routine>")
	fbdBody := `<Routine Name="MainRoutine" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="20" Y="20" Operand="7" HideDesc="false"/>
<IRef ID="1" X="20" Y="60" Operand="2" HideDesc="false"/>
<ORef ID="2" X="400" Y="20" Operand="q" HideDesc="false"/>
<Block Type="DIV" ID="3" X="200" Y="20" Operand="DIV_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="0" ToID="3" ToParam="SourceA"/>
<Wire FromID="1" ToID="3" ToParam="SourceB"/>
<Wire FromID="3" FromParam="Dest" ToID="2"/>
</Sheet>
</FBDContent>
</Routine>`
	f, err := l5x.Parse([]byte(doc[:i] + fbdBody + doc[j:]))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var src string
	for name, raw := range p.Files {
		if strings.HasSuffix(name, ".fbd") {
			src = string(raw)
		}
	}
	if !strings.Contains(src, "DIV(REAL#7, REAL#2)") {
		t.Fatalf("the literals are not typed REAL:\n%s", src)
	}
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan: %s", e)
	}
	got, err := rt.Tags().ReadGlobal("q")
	if err != nil {
		t.Fatal(err)
	}
	if got.F != 3.5 {
		t.Fatalf("DIV(7,2) = %v (%+v), Logix gives 3.5\n%s", got.F, got, src)
	}
	// Written back, the literal is the digits as spelled.
	var res RoutineResult
	for _, r := range p.RoutineResults {
		res = r
	}
	out, diags, err := writer.WriteRoutine(res.File, string(p.Files[res.File]), writer.Options{Controller: "Mini", Program: res.Program, Routine: res.Routine})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if strings.Contains(string(out), "REAL#") || !strings.Contains(string(out), `Operand="7"`) {
		t.Fatalf("written literal:\n%s", out)
	}
}
