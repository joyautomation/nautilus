package project

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/iobind"
)

const ioSchemaPath = "../../tools/vscode-iec/schemas/nautilus-io.schema.json"

// The editor's io.yaml schema offers exactly the keys the decoder takes:
// the list's own, and the driver columns iobind hands it (#1706 slice 1b).
// A key the schema offers and the decoder refuses is a squiggle-free error
// at load; one the decoder takes and the schema lacks is a squiggle on a
// good file.
func TestIOListSchemaKeys(t *testing.T) {
	raw, err := os.ReadFile(ioSchemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties  map[string]json.RawMessage `json:"properties"`
		Definitions map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"definitions"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	keys, v := iolist.Keys(), iobind.Vocab()
	union := func(lists ...[]string) []string {
		var out []string
		for _, l := range lists {
			for _, k := range l {
				if !slices.Contains(out, k) {
					out = append(out, k)
				}
			}
		}
		slices.Sort(out)
		return out
	}
	for _, c := range []struct {
		what   string
		schema map[string]json.RawMessage
		want   []string
	}{
		{"the file", s.Properties, union(keys["file"])},
		{"a module", s.Definitions["module"].Properties, union(keys["module"], keys["rack"], v.Module)},
		{"a group", s.Definitions["group"].Properties, union(keys["group"], v.Group)},
		{"a signal", s.Definitions["signal"].Properties, union(keys["signal"], v.Row)},
	} {
		if got := schemaKeys(c.schema); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: the schema declares %v, the decoder takes %v\nupdate %s to match", c.what, got, c.want, ioSchemaPath)
		}
	}
	if got := schemaKeys(rawProps(s.Definitions["module"].Properties["groups"]).properties(t)); !reflect.DeepEqual(got, union(iolist.Kinds)) {
		t.Errorf("groups: the schema offers %v, the kinds are %v", got, iolist.Kinds)
	}
	if got := schemaKeys(rawProps(s.Definitions["signal"].Properties["allow"]).properties(t)); !reflect.DeepEqual(got, union(iolist.Warnings)) {
		t.Errorf("allow: the schema offers %v, the row's warnings are %v", got, iolist.Warnings)
	}

	// Durations are the manifest's, whose pattern is held to ParseDuration.
	for _, at := range []struct{ def, key string }{{"group", "rewrite"}, {"signal", "rewrite"}, {"module", "timeout"}} {
		var p struct {
			Ref string `json:"$ref"`
		}
		if err := json.Unmarshal(s.Definitions[at.def].Properties[at.key], &p); err != nil || p.Ref != "nautilus.schema.json#/definitions/duration" {
			t.Errorf("%s.%s is %q, want $ref nautilus.schema.json#/definitions/duration", at.def, at.key, p.Ref)
		}
	}

	// check.disable offers the I/O list warnings it takes, and not IO020.
	var check struct {
		Properties struct {
			Disable struct {
				Items struct {
					Enum []string `json:"enum"`
				} `json:"items"`
			} `json:"disable"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(loadSchema(t).Properties["check"], &check); err != nil {
		t.Fatal(err)
	}
	disable := check.Properties.Disable.Items.Enum
	if len(disable) == 0 {
		t.Fatal("the schema offers no check.disable enum: did it move?")
	}
	for _, id := range iobind.Disableable {
		if !slices.Contains(disable, id) {
			t.Errorf("check.disable does not offer %s", id)
		}
	}
	for _, id := range disable {
		if strings.HasPrefix(id, "IO") && !slices.Contains(iobind.Disableable, id) {
			t.Errorf("check.disable offers %s, which the loader refuses", id)
		}
	}
}

type rawProps json.RawMessage

func (r rawProps) properties(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	var n struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(r, &n); err != nil {
		t.Fatal(err)
	}
	return n.Properties
}

// check.disable takes IO010 and IO012 and refuses IO020 (silenced on its
// row) and every IO error, as it refuses any ID it does not know.
func TestCheckDisableIOList(t *testing.T) {
	c := &CheckConfig{Disable: []string{"LD005", "IO010", "io012"}}
	cfg, err := c.Structure()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Disabled["LD005"] || len(cfg.Disabled) != 1 {
		t.Errorf("structure disabled %v, want LD005 only", cfg.Disabled)
	}
	if got := c.IODisabled(); !got["IO010"] || !got["IO012"] || len(got) != 2 {
		t.Errorf("IODisabled = %v", got)
	}
	for id, want := range map[string]string{
		"IO020": "is silenced on its row, not project-wide",
		"IO021": "is not an I/O list warning that can be disabled",
		"IO005": "is not an I/O list warning that can be disabled",
	} {
		if _, err := (&CheckConfig{Disable: []string{id}}).Structure(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", id, err, want)
		}
	}
}
