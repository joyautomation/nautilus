package lsp

import (
	"encoding/json"
	"strings"
	"testing"
)

const extendsLSPSrc = `TYPE
  Motor : STRUCT
    Run   : BOOL;
    Speed : REAL;
  END_STRUCT;
  Pump : STRUCT EXTENDS Motor
    Flow : REAL;
  END_STRUCT;
END_TYPE
PROGRAM Main
VAR_EXTERNAL
  P : Pump;
END_VAR
P.Flow := P.Speed;
END_PROGRAM
`

// A member of the base completes and resolves on the extension, base
// first, and a hover on the extension shows the flat list and the base.
func TestStructExtendsMembersAndHover(t *testing.T) {
	a := analyze(extendsLSPSrc, "", 0)
	if len(a.Diags) != 0 {
		t.Fatalf("diagnostics = %+v", a.Diags)
	}
	typ, ok := a.resolveChain("P", nil, 14)
	if !ok {
		t.Fatal("resolveChain(P) failed")
	}
	labels := labelsOf(a.memberCompletions(typ))
	if strings.Join(labels, ",") != "Run,Speed,Flow" {
		t.Errorf("P. completions = %v, want Run,Speed,Flow", labels)
	}
	if dt, ok := a.memberType("Pump", "Speed"); !ok || dt != "REAL" {
		t.Errorf("Pump.Speed type = %q,%v, want REAL", dt, ok)
	}
	def, ok := a.typeExpansion("Pump")
	if !ok {
		t.Fatal("Pump not indexed for hover")
	}
	for _, want := range []string{"Pump : STRUCT EXTENDS Motor", "Run : BOOL;", "Speed : REAL;", "Flow : REAL;"} {
		if !strings.Contains(def, want) {
			t.Errorf("hover missing %q:\n%s", want, def)
		}
	}
	if strings.Index(def, "Run :") > strings.Index(def, "Flow :") {
		t.Errorf("base members must come first:\n%s", def)
	}
}

// The checker's refusals are diagnostics naming both declarations.
func TestStructExtendsDiagnostics(t *testing.T) {
	src := strings.Replace(extendsLSPSrc, "Flow : REAL;", "speed : REAL;", 1)
	a := analyze(src, "", 0)
	if len(a.Diags) == 0 {
		t.Fatal("a repeated member must be a diagnostic")
	}
	msg := a.Diags[0].Message
	for _, w := range []string{"Pump", "speed", "Motor", "Speed"} {
		if !strings.Contains(msg, w) {
			t.Errorf("diagnostic %q does not name %q", msg, w)
		}
	}
}

// The outline lists the extension's own members and says what it extends;
// the base's name is not a field.
func TestStructExtendsOutline(t *testing.T) {
	syms := documentSymbols("file:///p.st", extendsLSPSrc)
	wantOutline(t, syms[:2], `
Motor [23] STRUCT
  Run [8] BOOL
  Speed [8] REAL
Pump [23] STRUCT EXTENDS Motor
  Flow [8] REAL
`)
}

// Go-to-definition on the base's name in the header lands on its TYPE.
func TestStructExtendsGoToBase(t *testing.T) {
	s := startSession(t)
	id := s.send("initialize", map[string]any{}, true)
	s.recvResponse(id)
	s.send("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: "file:///p.st", LanguageID: "iec-st", Version: 1, Text: extendsLSPSrc},
	}, false)
	s.recv() // diagnostics
	id = s.send("textDocument/definition", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: "file:///p.st"},
		Position:     Position{Line: 5, Character: len("  Pump : STRUCT EXTENDS Mo")},
	}, true)
	var loc Location
	if err := json.Unmarshal(s.recvResponse(id), &loc); err != nil {
		t.Fatal(err)
	}
	if loc.Range.Start.Line != 1 || loc.Range.Start.Character != 2 {
		t.Errorf("definition of the base = %+v, want line 1 col 2 (Motor)", loc.Range)
	}
}
