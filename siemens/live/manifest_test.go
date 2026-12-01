package live

import (
	"fmt"
	"strings"
	"testing"
)

func TestLoadManifest(t *testing.T) {
	m, err := ParseManifest([]byte(`tags:
  - name: Level
    symbol: '"Tags".Level'
    type: REAL
    scanclass: fast
    desc: tank level
`))
	if err != nil || len(m.Tags) != 1 || m.Tags[0].ScanClass != "fast" || m.Tags[0].Desc != "tank level" {
		t.Fatalf("%+v %v", m, err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseManifest([]byte("tags:\n  - name: X\n    symbl: '\"T\".X'\n")); err == nil || !strings.Contains(err.Error(), "symbl") {
		t.Fatalf("a typo is an error: %v", err)
	}
	if _, err := ParseManifest(nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
}

func TestManifestValidate(t *testing.T) {
	for _, tc := range []struct {
		tags []Tag
		want string
	}{
		{[]Tag{{Symbol: `"T".X`, Type: "INT"}}, "name is required"},
		{[]Tag{{Name: "X", Symbol: `"T".X`, Type: "INT"}, {Name: "x", Symbol: `"T".Y`, Type: "INT"}}, "name x is already tags[0]"},
		{[]Tag{{Name: "X", Type: "INT"}}, "symbol is required"},
		{[]Tag{{Name: "X", Symbol: `T.X`, Type: "INT"}}, "must start with a quoted"},
		{[]Tag{{Name: "X", Symbol: `"T".X`, Type: "STRING"}}, `type "STRING" is not one the driver reads`},
		{[]Tag{{Name: "X", Symbol: `"T".X`, Type: "int"}}, `type "int"`},
		{[]Tag{{Name: "X", Symbol: `"T".X`, Type: "INT", Writable: true}}, "writes come with the write gate (#1500 PR5)"},
	} {
		err := Manifest{Tags: tc.tags}.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.want, err)
		}
	}
	var many []Tag
	for i := 0; i < 9; i++ {
		many = append(many, Tag{Name: fmt.Sprintf("X%d", i), Symbol: "bad", Type: "INT"})
	}
	if err := (Manifest{Tags: many}).Validate(); err == nil || !strings.HasSuffix(err.Error(), "; and 4 more") {
		t.Fatalf("long lists are cut: %v", err)
	}
}
