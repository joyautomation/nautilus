package project

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/reqs"
)

const reqSchemaPath = "../../tools/vscode-iec/schemas/nautilus-requirements.schema.json"

// The editor's requirements.yaml schema offers exactly the keys, kinds,
// warnings and ID shape the decoder takes (#1730), and check.disable offers
// the requirements warnings it takes and no other REQ ID.
func TestRequirementsSchema(t *testing.T) {
	raw, err := os.ReadFile(reqSchemaPath)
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
	keys := reqs.Keys()
	req := s.Definitions["requirement"].Properties
	for _, c := range []struct {
		what   string
		schema map[string]json.RawMessage
		want   []string
	}{
		{"the file", s.Properties, keys["file"]},
		{"a requirement", req, keys["requirement"]},
		{"allow:", rawProps(req["allow"]).properties(t), reqs.Warnings},
	} {
		want := slices.Sorted(slices.Values(c.want))
		if got := schemaKeys(c.schema); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the schema declares %v, the decoder takes %v\nupdate %s to match", c.what, got, want, reqSchemaPath)
		}
	}
	var kind struct {
		Enum []string `json:"enum"`
	}
	var id struct {
		Pattern string `json:"pattern"`
	}
	if json.Unmarshal(req["kind"], &kind) != nil || !reflect.DeepEqual(kind.Enum, reqs.Kinds) {
		t.Errorf("kind: the schema offers %v, the kinds are %v", kind.Enum, reqs.Kinds)
	}
	if json.Unmarshal(req["id"], &id) != nil || id.Pattern != reqs.IDPattern {
		t.Errorf("id: the schema's pattern is %q, the ID shape is %q", id.Pattern, reqs.IDPattern)
	}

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
	for _, id := range reqs.Disableable {
		if !slices.Contains(disable, id) {
			t.Errorf("check.disable does not offer %s", id)
		}
	}
	for _, id := range disable {
		if strings.HasPrefix(id, "REQ") && !slices.Contains(reqs.Disableable, id) {
			t.Errorf("check.disable offers %s, which the loader refuses", id)
		}
	}
}

// check.disable takes REQ006 and refuses REQ005 (silenced on its
// requirement) and every REQ error.
func TestCheckDisableRequirements(t *testing.T) {
	c := &CheckConfig{Disable: []string{"req006"}}
	if _, err := c.Structure(); err != nil {
		t.Fatal(err)
	}
	if got := c.ReqDisabled(); !got["REQ006"] || len(got) != 1 {
		t.Errorf("ReqDisabled = %v", got)
	}
	for id, want := range map[string]string{
		"REQ005": "is silenced on its requirement, not project-wide",
		"REQ004": "is not a requirements warning that can be disabled",
		"REQ009": "is not a requirements warning that can be disabled",
	} {
		_, err := (&CheckConfig{Disable: []string{id}}).Structure()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("check.disable %s: got %v, want %q", id, err, want)
		}
	}
}

// requirements: is a path inside the project, carried to the project.
func TestRequirementsKey(t *testing.T) {
	for _, c := range []struct{ val, want, err string }{
		{"requirements.yaml", "requirements.yaml", ""},
		{"./docs/../requirements.yaml", "requirements.yaml", ""},
		{"../elsewhere.yaml", "", "outside the project"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(dir+"/nautilus.yaml", []byte("name: x\ntasks: [{ program: main.st }]\ntags: [{ name: A, type: BOOL, role: state }]\nrequirements: "+c.val+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/main.st", []byte("PROGRAM main\nA := NOT A;\nEND_PROGRAM\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := Load(os.DirFS(dir), "nautilus.yaml")
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: got %v, want %q", c.val, err, c.err)
			}
		case err != nil:
			t.Errorf("%s: %v", c.val, err)
		case p.Requirements != c.want:
			t.Errorf("%s: Requirements = %q, want %q", c.val, p.Requirements, c.want)
		}
	}
}
