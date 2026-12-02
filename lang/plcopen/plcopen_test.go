package plcopen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func load(t *testing.T, name string) *File {
	t.Helper()
	f, err := ParseFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPlainSTTypesAndPOUs(t *testing.T) {
	f := load(t, "plain_st.xml")
	if f.Content.Name != "PlainST" || f.Header.ProductName != "hand-built" {
		t.Fatalf("headers: %+v %+v", f.Header, f.Content)
	}
	if len(f.DataTypes) != 2 || len(f.POUs) != 3 {
		t.Fatalf("got %d types, %d pous", len(f.DataTypes), len(f.POUs))
	}
	mode := f.DataTypes[0]
	if mode.Name != "Mode" || mode.Base.Kind != "enum" || len(mode.Base.Values) != 3 ||
		mode.Base.Values[2] != (EnumValue{"Manual", "2"}) {
		t.Errorf("enum: %+v", mode)
	}
	motor := f.DataTypes[1]
	if motor.Base.Kind != "struct" || len(motor.Base.Members) != 3 {
		t.Fatalf("struct: %+v", motor)
	}
	if sp := motor.Base.Members[1]; sp.Name != "Speed" || sp.Type.Name != "REAL" || sp.Init == nil || sp.Init.Simple != "0.0" {
		t.Errorf("Speed: %+v", sp)
	}
	hist := motor.Base.Members[2].Type
	if hist.Kind != "array" || len(hist.Dims) != 1 || hist.Dims[0] != (Dim{"0", "3"}) || hist.Base.Name != "INT" {
		t.Errorf("array: %+v", hist)
	}

	scale := f.POUs[0]
	if scale.Kind != "function" || scale.Interface.ReturnType == nil || scale.Interface.ReturnType.Name != "REAL" {
		t.Errorf("function: %+v", scale)
	}
	if scale.Body == nil || scale.Body.Lang != "ST" || !strings.Contains(scale.Body.Text, "INT_TO_REAL(Raw) * Span / 32767.0") {
		t.Errorf("ST body: %+v", scale.Body)
	}
	pulse := f.POUs[1]
	if pulse.Kind != "functionBlock" || len(pulse.Interface.Lists) != 3 {
		t.Fatalf("fb: %+v", pulse.Interface)
	}
	if v := pulse.Interface.Lists[2].Variables[0]; v.Name != "T1" || v.Type.Kind != "derived" || v.Type.Name != "TON" {
		t.Errorf("T1: %+v", v)
	}
	main := f.POUs[2]
	if !main.Interface.Lists[1].Retain || main.Interface.Lists[1].Variables[0].Name != "Total" {
		t.Errorf("retain list: %+v", main.Interface.Lists[1])
	}
	if l := main.Interface.Lists[2]; l.Kind != "externalVars" || !l.Constant {
		t.Errorf("external constant list: %+v", l)
	}
	// ST text keeps its line breaks and CDATA verbatim.
	if !strings.Contains(main.Body.Text, "CASE Cur OF\n  Mode#Off") {
		t.Errorf("ST text lost its layout: %q", main.Body.Text)
	}
}

func TestPlainSTResourceTaskGlobals(t *testing.T) {
	f := load(t, "plain_st.xml")
	if len(f.Configurations) != 1 {
		t.Fatalf("configs: %d", len(f.Configurations))
	}
	res := f.Configurations[0].Resources[0]
	if len(res.Tasks) != 1 {
		t.Fatalf("tasks: %+v", res.Tasks)
	}
	tk := res.Tasks[0]
	if tk.Name != "Fast" || tk.Interval != "T#20ms" || tk.Priority != "1" ||
		len(tk.Instances) != 1 || tk.Instances[0] != (PouInstance{"MainInst", "Main"}) {
		t.Errorf("task: %+v", tk)
	}
	if len(res.GlobalVars) != 2 || res.GlobalVars[0].Variables[1].Name != "Level" ||
		!res.GlobalVars[1].Constant || res.GlobalVars[1].Variables[0].Init.Simple != "1500.0" {
		t.Errorf("globals: %+v", res.GlobalVars)
	}
}

func TestGraphicalBodies(t *testing.T) {
	f := load(t, "plain_graphical.xml")
	by := map[string]POU{}
	for _, p := range f.POUs {
		by[p.Name] = p
	}

	ld := by["Latch"].Body
	if ld.Lang != "LD" || len(ld.Nodes) != 5 {
		t.Fatalf("LD: %+v", ld)
	}
	if c := ld.Nodes[2]; c.Kind != "contact" || c.Variable != "Stop" || c.Attrs["negated"] != "true" ||
		len(c.In) != 1 || c.In[0].RefLocalID != 2 {
		t.Errorf("negated contact: %+v", c)
	}
	if c := ld.Nodes[3]; c.Kind != "coil" || c.Variable != "Run" || c.Attrs["storage"] != "none" {
		t.Errorf("coil: %+v", c)
	}

	fbd := by["Delay"].Body
	var blk Node
	for _, n := range fbd.Nodes {
		if n.Kind == "block" {
			blk = n
		}
	}
	if blk.Attrs["typeName"] != "TON" || blk.Attrs["instanceName"] != "T1" || len(blk.Inputs) != 2 ||
		blk.Inputs[1].FormalParameter != "PT" || blk.Inputs[1].In[0].RefLocalID != 3 || len(blk.Outputs) != 2 {
		t.Errorf("block: %+v", blk)
	}
	var out Node
	for _, n := range fbd.Nodes {
		if n.Kind == "outVariable" {
			out = n
		}
	}
	if out.Expression != "Lamp" || out.In[0].RefLocalID != 2 || out.In[0].FormalParameter != "Q" {
		t.Errorf("outVariable: %+v", out)
	}

	seq := by["Seq"]
	if len(seq.Actions) != 1 || seq.Actions[0].Name != "OpenValve" || seq.Actions[0].Body.Text != "Valve := TRUE;" {
		t.Errorf("actions: %+v", seq.Actions)
	}
	sfc := seq.Body.Nodes
	if len(sfc) != 6 || sfc[0].Kind != "step" || sfc[0].Attrs["initialStep"] != "true" {
		t.Fatalf("SFC: %+v", sfc)
	}
	if tr := sfc[1]; tr.Kind != "transition" || tr.Condition == nil || tr.Condition.Text != "Go" || tr.In[0].RefLocalID != 1 {
		t.Errorf("transition: %+v", tr)
	}
	if ab := sfc[3]; ab.Kind != "actionBlock" || len(ab.Actions) != 1 ||
		ab.Actions[0].Qualifier != "N" || ab.Actions[0].Reference != "OpenValve" {
		t.Errorf("actionBlock: %+v", ab)
	}
	if j := sfc[5]; j.Kind != "jumpStep" || j.Attrs["targetName"] != "Idle" {
		t.Errorf("jump: %+v", j)
	}
}

// AddData is the reader's whole reason to keep bytes: a vendor's own content
// comes back exactly as exported, so a writer can return it.
func TestAddDataKeptVerbatim(t *testing.T) {
	src, err := os.ReadFile("testdata/unknown_adddata.xml")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Content.AddData) != 1 || f.Content.AddData[0].Name != "http://example.invalid/vendor/projectinfo" ||
		f.Content.AddData[0].HandleUnknown != "discard" {
		t.Fatalf("content addData: %+v", f.Content.AddData)
	}
	want := `<data name="http://example.invalid/vendor/projectinfo" handleUnknown="discard">
        <ProjectInfo owner="nobody"/>
      </data>`
	if got := f.Content.AddData[0].Raw; got != want {
		t.Errorf("raw bytes changed:\n got %q\nwant %q", got, want)
	}
	pou := f.POUs[0]
	if len(pou.AddData) != 1 || !strings.HasPrefix(pou.AddData[0].Raw, `<data name="http://example.invalid/vendor/method"`) ||
		!strings.Contains(pou.AddData[0].Raw, `X := FALSE;`) {
		t.Errorf("pou addData: %+v", pou.AddData)
	}
	if len(pou.Interface.AddData) != 1 || !strings.Contains(pou.Interface.AddData[0].Raw, `Name="qualified_only"`) {
		t.Errorf("interface addData: %+v", pou.Interface.AddData)
	}
	// The raw text is a substring of the source: nothing was re-encoded.
	for _, a := range []AddData{f.Content.AddData[0], pou.AddData[0], pou.Interface.AddData[0]} {
		if !strings.Contains(string(src), a.Raw) {
			t.Errorf("raw is not a slice of the export: %q", a.Raw)
		}
	}
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"not xml", "hello", "no root element"},
		{"broken xml", "<project", "not well-formed XML"},
		{"empty", "", "no root element"},
		{"wrong root", `<?xml version="1.0"?><plant xmlns="x"/>`, "root element is <plant>"},
		{"wrong namespace", `<project xmlns="urn:other"/>`, "not a PLCopen TC6 v2.01 document"},
		{"old schema", `<project xmlns="http://www.plcopen.org/xml/tc6"/>`, "unsupported PLCopen schema"},
		{"pou without name", `<project xmlns="` + Namespace + `"><types><pous><pou pouType="program"/></pous></types></project>`, "has no name"},
		{"bad localId", `<project xmlns="` + Namespace + `"><types><pous><pou name="P" pouType="program"><body><LD><contact localId="x"/></LD></body></pou></pous></types></project>`, "not a number"},
		{"missing localId", `<project xmlns="` + Namespace + `"><types><pous><pou name="P" pouType="program"><body><FBD><block/></FBD></body></pou></pous></types></project>`, "has no localId"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.src))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestBOMIsAccepted(t *testing.T) {
	src, _ := os.ReadFile("testdata/unknown_adddata.xml")
	if _, err := Parse(append([]byte("\xef\xbb\xbf"), src...)); err != nil {
		t.Fatal(err)
	}
}

// Real exports are not all in the test data: this runs the reader over a
// directory of them so the corpus stays usable without entering the repo.
//
//	NAUTILUS_PLCOPEN_CORPUS=~/some/dir go test ./lang/plcopen/
func TestCorpus(t *testing.T) {
	dir := os.Getenv("NAUTILUS_PLCOPEN_CORPUS")
	if dir == "" {
		t.Skip("set NAUTILUS_PLCOPEN_CORPUS to a directory of PLCopen .xml exports")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if !strings.EqualFold(filepath.Ext(e.Name()), ".xml") {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			f, err := ParseFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d types, %d pous, %d configurations", len(f.DataTypes), len(f.POUs), len(f.Configurations))
		})
	}
}

func TestTypesAndValuesBeyondTheBasics(t *testing.T) {
	f := load(t, "graph_extras.xml")
	lvl := f.DataTypes[0].Base
	if lvl.Kind != "enum" || lvl.Base == nil || lvl.Base.Name != "INT" {
		t.Errorf("enum base type: %+v", lvl)
	}
	pct := f.DataTypes[1]
	if pct.Base.Kind != "subrange" || pct.Base.Lower != "0" || pct.Base.Upper != "100" || pct.Base.Base.Name != "INT" ||
		pct.Init == nil || pct.Init.Simple != "50" {
		t.Errorf("subrange: %+v", pct)
	}
	if s := f.DataTypes[2].Base; s.Kind != "string" || s.Length != "16" {
		t.Errorf("string: %+v", s)
	}
	cfg := f.DataTypes[3].Base
	gains := cfg.Members[0].Init
	if gains == nil || gains.Kind != "array" || len(gains.Array) != 2 || gains.Array[0].Repeat != 3 ||
		gains.Array[0].Value.Simple != "1.5" || gains.Array[1].Repeat != 1 {
		t.Errorf("arrayValue: %+v", gains)
	}
	lim := cfg.Members[1].Init
	if lim == nil || lim.Kind != "struct" || lim.Members[0].Member != "Lo" || lim.Members[0].Value.Simple != "5" {
		t.Errorf("structValue: %+v", lim)
	}
	if g := f.Configurations[0].GlobalVars[0]; g.Name != "Plant" || g.Variables[0].Name != "Run" {
		t.Errorf("named globalVars: %+v", g)
	}
}

func TestFBDExtras(t *testing.T) {
	f := load(t, "graph_extras.xml")
	nodes := f.POUs[0].Body.Nodes
	byKind := map[string]Node{}
	for _, n := range nodes {
		byKind[n.Kind] = n
	}
	if c := byKind["comment"]; c.Text != "explain this" {
		t.Errorf("comment: %+v", c)
	}
	if n := byKind["inOutVariable"]; n.Expression != "Cnt" || len(n.In) != 1 || n.In[0].RefLocalID != 1 {
		t.Errorf("inOutVariable: %+v", n)
	}
	blk := byKind["block"]
	if blk.Attrs["executionOrderId"] != "1" {
		t.Errorf("block attrs: %+v", blk.Attrs)
	}
	in1, in2 := blk.Inputs[0], blk.Inputs[1]
	if in1.Negated != "true" || in1.Edge != "rising" || in1.Storage != "none" || in1.Hidden != "false" ||
		in1.InExpression != "A" || in2.InExpression != "TRUE" || len(in2.In) != 0 {
		t.Errorf("pins: %+v %+v", in1, in2)
	}
	if blk.Outputs[0].Expression != "B" {
		t.Errorf("output pin: %+v", blk.Outputs[0])
	}
	if k := byKind["connector"]; k.Attrs["name"] != "C1" || k.In[0].FormalParameter != "OUT" {
		t.Errorf("connector: %+v", k)
	}
	if byKind["continuation"].Attrs["name"] != "C1" {
		t.Errorf("continuation: %+v", byKind["continuation"])
	}
	// A vendor element with a localId is a node (kept, not dropped); the
	// graph's own addData is not a node and does not stop the parse.
	if v, ok := byKind["vendorWidget"]; !ok || v.Attrs["kind"] != "x" {
		t.Errorf("unknown node dropped: %+v", nodes)
	}
	for _, n := range nodes {
		if n.Kind == "addData" {
			t.Errorf("addData became a node")
		}
	}
}

func TestSFCExtras(t *testing.T) {
	f := load(t, "graph_extras.xml")
	p := f.POUs[1]
	if len(p.Transitions) != 1 || p.Transitions[0].Name != "ToB" || p.Transitions[0].Body.Text != "Mode = 2" {
		t.Fatalf("transitions: %+v", p.Transitions)
	}
	by := map[int]Node{}
	for _, n := range p.Body.Nodes {
		by[n.LocalID] = n
	}
	div := by[2]
	if div.Kind != "selectionDivergence" || len(div.OutParams) != 2 || div.OutParams[0] != "2" || div.OutParams[1] != "1" {
		t.Errorf("divergence order: %+v", div)
	}
	if by[3].ConditionRef != "ToB" || by[3].Attrs["priority"] != "1" {
		t.Errorf("named transition: %+v", by[3])
	}
	if c := by[4]; len(c.ConditionIn) != 1 || c.ConditionIn[0].RefLocalID != 7 || c.Condition != nil {
		t.Errorf("graphical condition: %+v", c)
	}
	conv := by[8]
	if len(conv.InGroups) != 2 || conv.InGroups[0][0].RefLocalID != 5 || conv.InGroups[1][0].RefLocalID != 6 || len(conv.In) != 2 {
		t.Errorf("convergence groups: %+v", conv)
	}
	if by[10].Condition == nil || by[10].ConditionName != "back" || by[10].Condition.Text != "TRUE" {
		t.Errorf("inline condition: %+v", by[10])
	}
}

// CODESYS writes ST as <xhtml xmlns=...>text</xhtml>; Beremiz as <xhtml:p>.
// Both must read, with nested markup contributing its text.
func TestSTTextXHTMLForms(t *testing.T) {
	doc := func(body string) string {
		return `<project xmlns="` + Namespace + `"><types><pous><pou name="P" pouType="program"><body>` + body + `</body></pou></pous></types></project>`
	}
	for name, c := range map[string]struct{ body, want string }{
		"bare xhtml":    {`<ST><xhtml xmlns="http://www.w3.org/1999/xhtml">A := 1;&#10;B := 2;</xhtml></ST>`, "A := 1;\nB := 2;"},
		"prefixed p":    {`<ST><xhtml:p xmlns:xhtml="http://www.w3.org/1999/xhtml"><![CDATA[A := 1 < 2;]]></xhtml:p></ST>`, "A := 1 < 2;"},
		"nested spans":  {`<ST><xhtml xmlns="http://www.w3.org/1999/xhtml"><p>A := </p><span>1;</span></xhtml></ST>`, "A := 1;"},
		"no wrapper":    {`<IL>LD x</IL>`, "LD x"},
		"empty ST body": {`<ST/>`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := Parse([]byte(doc(c.body)))
			if err != nil {
				t.Fatal(err)
			}
			if got := f.POUs[0].Body.Text; got != c.want {
				t.Errorf("text = %q, want %q", got, c.want)
			}
		})
	}
}

// Raw must be the element's exact bytes whatever is inside it.
func TestAddDataRawShapes(t *testing.T) {
	for name, data := range map[string]string{
		"self-closing": `<data name="u:a" handleUnknown="discard"/>`,
		"cdata":        `<data name="u:b" handleUnknown="implementation"><X><![CDATA[a < b && c]]></X></data>`,
		"entities":     `<data name="u:c" handleUnknown="discard"><X v="&lt;&amp;&quot;">&gt;&#x41;</X></data>`,
		"crlf":         "<data name=\"u:d\" handleUnknown=\"discard\">\r\n  <X/>\r\n</data>",
		"nested same":  `<data name="u:e" handleUnknown="discard"><data name="inner"><X/></data></data>`,
	} {
		t.Run(name, func(t *testing.T) {
			src := `<project xmlns="` + Namespace + `"><fileHeader/><contentHeader name="n"><addData>` + data + `</addData></contentHeader></project>`
			f, err := Parse([]byte(src))
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Content.AddData) != 1 || f.Content.AddData[0].Raw != data {
				t.Fatalf("raw = %q, want %q", f.Content.AddData[0].Raw, data)
			}
		})
	}
}

func TestCountAddDataWalksEveryLevel(t *testing.T) {
	f := load(t, "graph_extras.xml")
	if n := f.CountAddData(); n != 1 {
		t.Errorf("graph_extras has 1 addData (on the FBD body), counted %d", n)
	}
	g := load(t, "unknown_adddata.xml")
	if n := g.CountAddData(); n != 3 {
		t.Errorf("unknown_adddata has 3, counted %d", n)
	}
	// One at every depth the model carries.
	src := `<project xmlns="` + Namespace + `"><types><dataTypes><dataType name="D"><baseType><struct>` +
		`<variable name="m"><type><BOOL/></type><addData><data name="a"/></addData></variable></struct></baseType></dataType></dataTypes>` +
		`<pous><pou name="P" pouType="program"><interface><localVars><addData><data name="b"/></addData>` +
		`<variable name="v"><type><BOOL/></type><addData><data name="c"/></addData></variable></localVars></interface>` +
		`<body><SFC><step localId="1" name="S"><addData><data name="d"/></addData></step></SFC></body></pou></pous></types>` +
		`<instances><configurations><configuration name="C"><resource name="R"><task name="T"><addData><data name="e"/></addData></task>` +
		`</resource></configuration></configurations></instances></project>`
	h, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if n := h.CountAddData(); n != 5 {
		t.Errorf("counted %d, want 5 (member, var list, variable, node, task)", n)
	}
}

func TestNodePositionsAreRead(t *testing.T) {
	f := load(t, "plain_graphical.xml")
	ld := f.POUs[0].Body.Nodes
	if ld[0].X != 0 || ld[1].X != 40 || ld[3].X != 120 || ld[4].X != 160 {
		t.Errorf("x positions: %d %d %d %d", ld[0].X, ld[1].X, ld[3].X, ld[4].X)
	}
	sfc := f.POUs[2].Body.Nodes
	if sfc[1].Y != 20 || sfc[2].Y != 40 || sfc[5].Y != 80 {
		t.Errorf("y positions: %d %d %d", sfc[1].Y, sfc[2].Y, sfc[5].Y)
	}
}
