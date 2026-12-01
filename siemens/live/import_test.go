package live

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/webapi"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// importCPU is a CPU shaped like the bench 1510SP's top level (#1500 PR4):
// tag-table tags with areas, a global DB with nesting, an array and a
// type the driver does not read, an empty instance DB, and a DB whose
// names need quoting and sanitizing.
func importCPU(t *testing.T) (*webapitest.Server, *webapi.Client) {
	t.Helper()
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value"}}
	put := func(sym string, v webapitest.Var) { s.Put(sym, &v) }
	put(`"DC_Bus_Volts"`, webapitest.Var{Datatype: "real", Area: "I", Address: "%ID0"})
	put(`"FirstScan"`, webapitest.Var{Datatype: "bool", Area: "M", Address: "%M1.0"})
	put(`"Banner"`, webapitest.Var{Datatype: "string", Area: "M", Address: "%MB10"})
	put(`"Tags"`, webapitest.Var{Datatype: "struct", DBNumber: 1})
	put(`"Tags".Level`, webapitest.Var{Datatype: "real"})
	put(`"Tags".Pump`, webapitest.Var{Datatype: "bool"})
	put(`"Tags".Count`, webapitest.Var{Datatype: "int"})
	put(`"Tags".Motor`, webapitest.Var{Datatype: "struct"})
	put(`"Tags".Motor.Speed`, webapitest.Var{Datatype: "real"})
	put(`"Tags".Motor.Run`, webapitest.Var{Datatype: "bool"})
	put(`"Tags".Arr`, webapitest.Var{Datatype: "int", Dims: []int{4}})
	put(`"Tags".Text`, webapitest.Var{Datatype: "string"})
	put(`"Tags".Spare`, webapitest.Var{Datatype: "struct"}) // an FB instance with no members: the CPU answers 202
	put(`"Main_DB"`, webapitest.Var{Datatype: "struct", DBNumber: 2})
	put(`"Line 2"`, webapitest.Var{Datatype: "struct", DBNumber: 3})
	put(`"Line 2"."Flow rate"`, webapitest.Var{Datatype: "real"})
	url, cert := s.Start(t)
	c, err := webapi.New(url, webapi.Options{User: "naut", Password: "pw", CertSHA256: cert})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Logout(context.Background()) })
	return s, c
}

func names(m Manifest) []string {
	var out []string
	for _, t := range m.Tags {
		out = append(out, t.Name)
	}
	return out
}

// The fake answers a top-level browse as the bench CPU did: a data block
// as "datablock" with its number, has_children only with members, a tag
// with its area and address.
func TestFakeTopLevelBrowseIsTheCPUs(t *testing.T) {
	_, c := importCPU(t)
	top, err := c.Browse(context.Background(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]webapi.Var{}
	for _, v := range top {
		by[v.Name] = v
	}
	if v := by["Tags"]; v.Datatype != "datablock" || v.DBNumber != 1 || !v.HasChildren {
		t.Errorf("Tags = %+v, want datablock 1 with children", v)
	}
	if v := by["Main_DB"]; v.Datatype != "datablock" || v.DBNumber != 2 || v.HasChildren {
		t.Errorf("Main_DB = %+v, want an empty datablock 2 without has_children", v)
	}
	if v := by["DC_Bus_Volts"]; v.Area != "I" || v.Address != "%ID0" || v.Datatype != "real" {
		t.Errorf("DC_Bus_Volts = %+v, want area I at %%ID0", v)
	}
	if len(top) != 6 {
		t.Errorf("top level lists %d entries, want 6 (3 tags, 3 DBs; members only below)", len(top))
	}
}

// By default only the tag-table tags are imported: nothing tells an
// instance DB from a global one, so every DB is listed, not imported.
func TestImportTakesTagTableTagsAndListsDataBlocks(t *testing.T) {
	s, c := importCPU(t)
	res, err := Import(context.Background(), c, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(res.Manifest), []string{"DC_Bus_Volts", "FirstScan"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	if res.TagTable != 3 {
		t.Errorf("TagTable %d, want 3", res.TagTable)
	}
	wantDBs := []DB{{Name: "Line 2", Number: 3, Members: 1}, {Name: "Main_DB", Number: 2, Members: 0}, {Name: "Tags", Number: 1, Members: 7}}
	if !reflect.DeepEqual(res.DBs, wantDBs) {
		t.Errorf("DBs\n got %+v\nwant %+v", res.DBs, wantDBs)
	}
	if got := res.Manifest.Tags[0]; got.Symbol != `"DC_Bus_Volts"` || got.Type != "REAL" || got.Area != "I" || got.Desc != "PLC tag %ID0" || got.Writable || got.ScanClass != "" {
		t.Errorf("DC_Bus_Volts bound as %+v", got)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"Banner: type string is not read by the driver yet"}) {
		t.Errorf("skipped %q", res.Skipped)
	}
	if n := s.MaxInFlight(); n != 1 {
		t.Errorf("%d requests in flight at once, want one at a time", n)
	}
}

func TestImportRootWalksTheNamedBlock(t *testing.T) {
	_, c := importCPU(t)
	res, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Tags"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"DC_Bus_Volts", "FirstScan", "Tags_Count", "Tags_Level", "Tags_Motor_Run", "Tags_Motor_Speed", "Tags_Pump"}
	if got := names(res.Manifest); !reflect.DeepEqual(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	for _, tg := range res.Manifest.Tags {
		if tg.Name == "Tags_Motor_Speed" && (tg.Symbol != `"Tags".Motor.Speed` || tg.Type != "REAL" || tg.Area != "DB" || tg.Desc != "") {
			t.Errorf("Tags_Motor_Speed bound as %+v", tg)
		}
	}
	wantSkipped := []string{
		"Banner: type string is not read by the driver yet",
		"Tags.Arr: arrays are not imported yet",
		"Tags.Text: type string is not read by the driver yet",
	}
	if !reflect.DeepEqual(res.Skipped, wantSkipped) {
		t.Errorf("skipped\n got %q\nwant %q", res.Skipped, wantSkipped)
	}
	for _, db := range res.DBs {
		if db.Imported != (db.Name == "Tags") {
			t.Errorf("DB %s imported = %v", db.Name, db.Imported)
		}
	}
}

func TestImportAllDBsQuotesAndSanitizes(t *testing.T) {
	_, c := importCPU(t)
	res, err := Import(context.Background(), c, ImportOptions{AllDBs: true})
	if err != nil {
		t.Fatal(err)
	}
	var flow *Tag
	for i, tg := range res.Manifest.Tags {
		if tg.Name == "Line_2_Flow_rate" {
			flow = &res.Manifest.Tags[i]
		}
	}
	if flow == nil || flow.Symbol != `"Line 2"."Flow rate"` {
		t.Fatalf("Line 2.Flow rate bound as %+v in %v", flow, names(res.Manifest))
	}
	if len(res.Manifest.Tags) != 8 {
		t.Errorf("%d tags, want 8: %v", len(res.Manifest.Tags), names(res.Manifest))
	}
	for _, db := range res.DBs {
		if !db.Imported {
			t.Errorf("DB %s not imported under AllDBs", db.Name)
		}
	}
}

func TestImportRootTheCPUDoesNotHave(t *testing.T) {
	_, c := importCPU(t)
	_, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Tags", "Nope"}})
	if err == nil || !strings.Contains(err.Error(), "--root Nope") || !strings.Contains(err.Error(), "Line 2, Main_DB, Tags") {
		t.Fatalf("err = %v, want it to name the root and the blocks there are", err)
	}
}

// A block that refuses to browse: fatal when named, skipped under
// AllDBs (one protected block must not make --all-dbs unusable), listed
// when neither.
func TestImportRefusedBlock(t *testing.T) {
	t.Run("named", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags"`, webapi.CodePermissionDenied)
		if _, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Tags"}}); err == nil || !strings.Contains(err.Error(), "browse data block Tags") {
			t.Fatalf("err = %v, want the named block's refusal to fail the import", err)
		}
	})
	t.Run("all", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags"`, webapi.CodePermissionDenied)
		res, err := Import(context.Background(), c, ImportOptions{AllDBs: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := names(res.Manifest); !reflect.DeepEqual(got, []string{"DC_Bus_Volts", "FirstScan", "Line_2_Flow_rate"}) {
			t.Errorf("tags %v", got)
		}
		if !strings.Contains(strings.Join(res.Skipped, "\n"), "Tags: the data block refused to browse") {
			t.Errorf("skipped %q, want the refusal", res.Skipped)
		}
		for _, db := range res.DBs {
			if db.Name == "Tags" && (db.Imported || db.Members != -1 || db.Refused == "") {
				t.Errorf("Tags listed as %+v", db)
			}
		}
	})
	t.Run("listed", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags"`, webapi.CodePermissionDenied)
		res, err := Import(context.Background(), c, ImportOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.DBs[2].Name != "Tags" || res.DBs[2].Refused == "" || len(res.Skipped) != 1 {
			t.Errorf("DBs %+v skipped %q", res.DBs, res.Skipped)
		}
	})
	t.Run("busy is not a refusal", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags"`, webapi.CodeSystemIsBusy)
		if _, err := Import(context.Background(), c, ImportOptions{AllDBs: true}); err == nil {
			t.Fatal("a busy CPU's answer was taken as a refusal: the import would drop a block it could read on a re-run")
		}
	})
}

// Any failure below a block fails closed, under AllDBs too: a manifest
// missing a struct's members would silently drop bindings.
func TestImportNestedFailureFailsClosed(t *testing.T) {
	for _, o := range []ImportOptions{{Roots: []string{"Tags"}}, {AllDBs: true}} {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags".Motor`, webapi.CodePermissionDenied)
		if _, err := Import(context.Background(), c, o); err == nil || !strings.Contains(err.Error(), `"Tags".Motor`) {
			t.Errorf("%+v: err = %v, want the nested failure to fail the import", o, err)
		}
	}
}

func TestImportTopLevelFailure(t *testing.T) {
	s, c := importCPU(t)
	s.FailBrowse(webapi.CodePermissionDenied)
	if _, err := Import(context.Background(), c, ImportOptions{}); err == nil {
		t.Fatal("no error")
	}
}

func TestImportNameCollision(t *testing.T) {
	s, c := importCPU(t)
	s.Put(`"tags_level"`, &webapitest.Var{Datatype: "real", Area: "M", Address: "%MD20"})
	_, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Tags"}})
	if err == nil || !strings.Contains(err.Error(), `"tags_level"`) || !strings.Contains(err.Error(), `"Tags".Level`) {
		t.Fatalf("err = %v, want the case-folded collision named", err)
	}
	// Leaving one out resolves it.
	if _, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Tags"}, Patterns: []string{"Tags_*"}}); err != nil {
		t.Fatal(err)
	}
}

func TestImportPatternsPrefixIdent(t *testing.T) {
	_, c := importCPU(t)
	res, err := Import(context.Background(), c, ImportOptions{
		Roots: []string{"Tags"}, Prefix: "S7_", Patterns: []string{"S7_Tags_Motor_*", "S7_FirstScan_"},
		Ident: func(s string) string {
			if s == "S7_FirstScan" {
				return s + "_"
			}
			return s
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(res.Manifest), []string{"S7_FirstScan_", "S7_Tags_Motor_Run", "S7_Tags_Motor_Speed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	if res.Filtered != 4 {
		t.Errorf("Filtered %d, want 4", res.Filtered)
	}
}

func TestImportDepthIsBounded(t *testing.T) {
	s, c := importCPU(t)
	sym := `"Deep"`
	s.Put(sym, &webapitest.Var{Datatype: "struct", DBNumber: 9})
	for i := 0; i < maxImportDepth+1; i++ {
		sym += ".s"
		s.Put(sym, &webapitest.Var{Datatype: "struct"})
	}
	s.Put(sym+".x", &webapitest.Var{Datatype: "bool"})
	res, err := Import(context.Background(), c, ImportOptions{Roots: []string{"Deep"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Skipped, "\n"), "nested deeper than 16 levels") {
		t.Errorf("skipped %q", res.Skipped)
	}
}

func TestTagName(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"Tags", "Level"}, "Tags_Level"},
		{[]string{"Line 2", "Flow rate"}, "Line_2_Flow_rate"},
		{[]string{"1st"}, "_1st"},
		{[]string{"a__b", "_c_"}, "a_b_c"},
		{[]string{"Füll"}, "F_ll"},
		{[]string{"%"}, "_"},
	} {
		if got := TagName(c.in); got != c.want {
			t.Errorf("TagName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The rendered manifest loads back as itself, validates, and is the same
// bytes every time.
func TestManifestYAMLRoundTrips(t *testing.T) {
	_, c := importCPU(t)
	res, err := Import(context.Background(), c, ImportOptions{AllDBs: true})
	if err != nil {
		t.Fatal(err)
	}
	hdr := []string{"Generated by `naut siemens import`.", "", "Do not edit."}
	raw, err := res.Manifest.YAML(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("# Generated by `naut siemens import`.\n#\n# Do not edit.\ntags:\n  - {name: DC_Bus_Volts, symbol: '\"DC_Bus_Volts\"', type: REAL, area: I, desc: PLC tag %ID0}\n")) {
		t.Errorf("rendered:\n%s", raw)
	}
	back, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, res.Manifest) {
		t.Errorf("round trip\n got %+v\nwant %+v", back, res.Manifest)
	}
	if err := back.Validate(); err != nil {
		t.Error(err)
	}
	again, _ := res.Manifest.YAML(hdr)
	if !bytes.Equal(raw, again) {
		t.Error("two renders differ")
	}
	full := Manifest{Tags: []Tag{{Name: "B", Symbol: `"T".b`, Type: "BOOL", Writable: true, ScanClass: "slow"}, {Name: "A", Symbol: `"T".a`, Type: "INT"}}}
	raw, _ = full.YAML(nil)
	back, err = ParseManifest(raw)
	if err != nil || len(back.Tags) != 2 || back.Tags[0].Name != "A" || !back.Tags[1].Writable || back.Tags[1].ScanClass != "slow" {
		t.Errorf("%s -> %+v, %v", raw, back, err)
	}
	empty, _ := Manifest{}.YAML(nil)
	if m, err := ParseManifest(empty); err != nil || len(m.Tags) != 0 {
		t.Errorf("empty: %s -> %+v %v", empty, m, err)
	}
}

// Fable on PR4: only a no to that block is a refusal. An internal error,
// or a session that dies mid-walk (every browse after it denied), fails
// the import under AllDBs instead of writing a manifest cut short.
func TestImportAllDBsRefusalIsThatBlocksOnly(t *testing.T) {
	t.Run("internal error", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Main_DB"`, webapi.CodeInternalError)
		if _, err := Import(context.Background(), c, ImportOptions{AllDBs: true}); err == nil {
			t.Fatal("an internal error was taken as a refusal")
		}
	})
	t.Run("session dies", func(t *testing.T) {
		s, c := importCPU(t)
		dead := false
		s.OnBrowse(func(sym string) int {
			if sym == `"Line 2"` {
				dead = true
			}
			if dead {
				return webapi.CodePermissionDenied
			}
			return 0
		})
		_, err := Import(context.Background(), c, ImportOptions{AllDBs: true})
		if err == nil || !strings.Contains(err.Error(), "then the top level did too") {
			t.Fatalf("err = %v, want the dead session to fail the import", err)
		}
	})
	t.Run("listed block with members answering 202", func(t *testing.T) {
		s, c := importCPU(t)
		s.FailBrowseOf(`"Tags"`, webapi.CodeNotAStructure)
		for _, o := range []ImportOptions{{Roots: []string{"Tags"}}, {AllDBs: true}} {
			if _, err := Import(context.Background(), c, o); err == nil {
				t.Errorf("%+v: a block listed with children that answers 'not a structure' imported as empty", o)
			}
		}
	})
}

func TestImportRefusesBadOptions(t *testing.T) {
	_, c := importCPU(t)
	for _, o := range []ImportOptions{{Prefix: "1x"}, {Prefix: "a-b"}, {Patterns: []string{"[x"}}} {
		if _, err := Import(context.Background(), c, o); err == nil {
			t.Errorf("%+v accepted", o)
		}
	}
	res, err := Import(context.Background(), c, ImportOptions{Prefix: "S7__"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range res.Manifest.Tags {
		if strings.Contains(tg.Name, "__") {
			t.Errorf("%s: a prefix made a double underscore, a companion's mark", tg.Name)
		}
	}
	if got := res.Manifest.Tags[0].Name; got != "S7_DC_Bus_Volts" {
		t.Errorf("first name %s", got)
	}
}

func TestIsDataBlock(t *testing.T) {
	for _, c := range []struct {
		v    webapi.Var
		want bool
	}{
		{webapi.Var{Datatype: "datablock", DBNumber: 1}, true},
		{webapi.Var{Datatype: "DataBlock"}, true},
		{webapi.Var{Datatype: "struct", DBNumber: 3}, true}, // another firmware's spelling, with its number
		{webapi.Var{Datatype: "real", Area: "I", Address: "%ID0"}, false},
	} {
		if got := isDataBlock(c.v); got != c.want {
			t.Errorf("isDataBlock(%+v) = %v", c.v, got)
		}
	}
}

// A name YAML would read as null or a bool is quoted (Fable on PR4).
func TestManifestYAMLQuotesWordsYAMLReads(t *testing.T) {
	m := Manifest{Tags: []Tag{
		{Name: "null", Symbol: `"null"`, Type: "BOOL", Area: "M"},
		{Name: "True", Symbol: `"True"`, Type: "BOOL", Area: "M"},
		{Name: "No", Symbol: `"T".No`, Type: "INT", Area: "DB", Desc: "~"},
	}}
	raw, err := m.YAML(nil)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := Manifest{Tags: []Tag{m.Tags[2], m.Tags[1], m.Tags[0]}}
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("%s read back as %+v", raw, back)
	}
}
