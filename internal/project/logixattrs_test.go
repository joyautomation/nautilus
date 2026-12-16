package project

import (
	"strings"
	"testing"
)

// A tag's logix: key is checked against the tag's type, and a bad value is
// reported against the file that holds it.
func TestLogixTagAttrsAreCheckedAgainstTheType(t *testing.T) {
	for _, tc := range []struct {
		what, tag string
		wantErr   string // "" loads cleanly
	}{
		{"hex on a DINT", `{ name: M, role: input, type: DINT, logix: { radix: "Hex" } }`, ""},
		{"exponential on an inferred REAL", `{ name: L, role: input, init: 1.5, logix: { radix: "Exponential" } }`, ""},
		{"binary on an array of DINT", `{ name: B, role: input, type: "ARRAY [0..1] OF DINT", init: [1], logix: { radix: "Binary" } }`, ""},
		{"date/time (ns) on a LINT", `{ name: D, role: input, type: LINT, logix: { radix: "Date/Time (ns)" } }`, ""},
		{"read only on a timer", `{ name: T, role: state, type: TON, logix: { external-access: "Read Only" } }`, ""},
		{"hex on a REAL", `{ name: L, role: input, type: REAL, logix: { radix: "Hex" } }`, "takes Float, Exponential"},
		{"float on a DINT", `{ name: M, role: input, type: DINT, logix: { radix: "Float" } }`, "takes Decimal, Hex"},
		{"date/time on a DINT", `{ name: M, role: input, type: DINT, logix: { radix: "Date/Time" } }`, "takes Decimal, Hex"},
		{"a radix on a structure", `{ name: P, role: output, type: Pair, logix: { radix: "Hex" } }`, "no display radix"},
		{"a radix on a timer", `{ name: T, role: state, type: TON, logix: { radix: "Hex" } }`, "no display radix"},
		{"a radix on a string", `{ name: S, role: input, init: "", logix: { radix: "ASCII" } }`, "no display radix"},
		{"a bad external-access", `{ name: M, role: input, type: DINT, logix: { external-access: "Write Only" } }`, "use Read/Write, Read Only or None"},
		{"a DataExchangeId on an alias tag", `{ name: A, role: input, type: BOOL, alias: "Local:1:I.Data.0", logix: { data-exchange-id: "{1A2B3C4D-0000-4111-8222-0123456789AB}" } }`, ""},
		{"a lower-case DataExchangeId", `{ name: A, role: input, type: BOOL, alias: "Local:1:I.Data.0", logix: { data-exchange-id: "{1a2b3c4d-0000-4111-8222-0123456789ab}" } }`, ""},
		{"a DataExchangeId on a base tag", `{ name: B, role: input, type: BOOL, logix: { data-exchange-id: "{1A2B3C4D-0000-4111-8222-0123456789AB}" } }`, "for an alias tag (one with alias:) only"},
		{"a DataExchangeId without braces", `{ name: A, role: input, type: BOOL, alias: "Local:1:I.Data.0", logix: { data-exchange-id: "1A2B3C4D-0000-4111-8222-0123456789AB" } }`, "a GUID in braces"},
		{"a DataExchangeId a digit short", `{ name: A, role: input, type: BOOL, alias: "Local:1:I.Data.0", logix: { data-exchange-id: "{1A2B3C4D-0000-4111-8222-0123456789A}" } }`, "a GUID in braces"},
		{"a carried message", `{ name: M, role: input, logix: { message: "<MessageParameters MessageType=\"CIP Generic\" A=\"b\"/>" } }`, ""},
		{"a message on a typed tag", `{ name: M, role: input, type: DINT, logix: { message: "<MessageParameters A=\"b\"/>" } }`, "is for a MESSAGE tag nautilus has no type for"},
		{"a message on an alias tag", `{ name: M, role: input, alias: "Local:1:I.Data.0", logix: { message: "<MessageParameters A=\"b\"/>" } }`, "is for a MESSAGE tag nautilus has no type for"},
		{"a message that is not the element", `{ name: M, role: input, logix: { message: "MessageType=CIP" } }`, "a <MessageParameters"},
		{"a DataExchangeId with a quote in it", `{ name: A, role: input, type: BOOL, alias: "Local:1:I.Data.0", logix: { data-exchange-id: "{1A2B3C4D-0000-4111-8222-0123456789AB}\" x=\"" } }`, "a GUID in braces"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			_, err := ReadManifest(tagProject(map[string]string{
				"nautilus.yaml":   oneTask + "tag-files: [tags/logix.yaml]\n",
				"tags/logix.yaml": "- " + tc.tag + "\n",
			}), "")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("loaded cleanly; want %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q lacks %q", err, tc.wantErr)
			}
			// The file that holds the value, not the manifest.
			if !strings.HasPrefix(err.Error(), "tags/logix.yaml:") {
				t.Errorf("error %q does not name tags/logix.yaml", err)
			}
		})
	}
	// Date/Time (ns) is a spelling the message offers.
	_, err := ReadManifest(tagProject(map[string]string{
		"nautilus.yaml":   oneTask + "tag-files: [tags/logix.yaml]\n",
		"tags/logix.yaml": "- { name: M, role: input, type: LINT, logix: { radix: \"Bogus\" } }\n",
	}), "")
	if err == nil || !strings.Contains(err.Error(), "Date/Time (ns)") {
		t.Errorf("a LINT's choices omit Date/Time (ns): %v", err)
	}
}

// A moved tag's entry under target.logix.controller-scoped carries its
// ExternalAccess, and a bad one is refused there.
func TestLogixControllerScopedAttrs(t *testing.T) {
	_, err := ReadManifest(tagProject(map[string]string{
		"nautilus.yaml": oneTask + "target:\n  logix:\n    controller: C\n    controller-scoped:\n      - { name: T1, logix: { external-access: \"Nope\" } }\n",
	}), "")
	if err == nil || !strings.Contains(err.Error(), "controller-scoped") {
		t.Fatalf("a bad external-access on a controller-scoped entry loaded: %v", err)
	}
}

// target.logix.controller-attributes takes the four <Controller>
// attributes the writer carries, each with the values Logix has for it,
// and refuses any other key, naming the manifest.
func TestLogixControllerAttributes(t *testing.T) {
	for _, tc := range []struct {
		what, attrs string
		wantErr     string // "" loads cleanly
	}{
		{"all four", `{ AutoDiagsEnabled: "false", WebServerEnabled: "true", InhibitAutomaticFirmwareUpdate: "1", DataExchangeId: "{0A1B2C3D-1111-4222-8333-444455556666}" }`, ""},
		{"unquoted YAML", `{ AutoDiagsEnabled: false, InhibitAutomaticFirmwareUpdate: 1 }`, ""},
		{"another attribute", `{ TimeSlice: "20" }`, `"TimeSlice" is not one the writer carries`},
		{"a key in another case", `{ autodiagsenabled: "true" }`, `"autodiagsenabled" is not one the writer carries`},
		{"AutoDiagsEnabled not a bool", `{ AutoDiagsEnabled: "yes" }`, `AutoDiagsEnabled "yes": use true or false`},
		{"WebServerEnabled capitalized", `{ WebServerEnabled: "True" }`, `WebServerEnabled "True": use true or false`},
		{"InhibitAutomaticFirmwareUpdate 2", `{ InhibitAutomaticFirmwareUpdate: "2" }`, `InhibitAutomaticFirmwareUpdate "2": use 0 or 1`},
		{"a DataExchangeId without braces", `{ DataExchangeId: "0A1B2C3D-1111-4222-8333-444455556666" }`, "DataExchangeId \"0A1B2C3D-1111-4222-8333-444455556666\": a GUID in braces"},
		{"an empty DataExchangeId", `{ DataExchangeId: "" }`, "a GUID in braces"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			m, err := ReadManifest(tagProject(map[string]string{
				"nautilus.yaml": oneTask + "target:\n  logix:\n    controller: C\n    controller-attributes: " + tc.attrs + "\n",
			}), "")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				if tc.what == "unquoted YAML" {
					if a := m.Target.Logix.ControllerAttributes; a["AutoDiagsEnabled"] != "false" || a["InhibitAutomaticFirmwareUpdate"] != "1" {
						t.Errorf("read %v", a)
					}
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "target.logix.controller-attributes") {
				t.Errorf("err %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// target.logix.definitions names its file and the file's hash: without one
// of them a write could not tell the import's file from another.
func TestLogixDefinitionsNameTheirFileAndHash(t *testing.T) {
	for defs, want := range map[string]string{
		"{ file: definitions.L5X, sha256: ab12, sources: { Idle: \"\" } }": "",
		"{ sha256: ab12 }":          "target.logix.definitions: file: is missing",
		"{ file: definitions.L5X }": "target.logix.definitions: sha256: is missing",
	} {
		m, err := ReadManifest(tagProject(map[string]string{
			"nautilus.yaml": oneTask + "target:\n  logix:\n    controller: C\n    definitions: " + defs + "\n",
		}), "")
		switch {
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: %v, want %q", defs, err, want)
		case want == "" && (err != nil || m.Target.Logix.Definitions.File != "definitions.L5X" || len(m.Target.Logix.Definitions.Sources) != 1):
			t.Errorf("%s: %v", defs, err)
		}
	}
}
