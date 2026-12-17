package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// A refused import's log as Logix writes it: every item the partial
// carried as a Collision, then what went wrong, then the counts.
func refusedImportLog() []any {
	return append([]any{map[string]any{"kind": "status", "source": "Import", "message": "Partial Import From Xml File started"}},
		logEvents(`<?xml version="1.0" encoding="UTF-16"?>`, `<ImportLog`, `    Version = "RSLogix 5000 v38.01">`,
			`<Collision Resolution="Overwritten">`, `RSLogix5000Content/Controller/Tags/Tag[@Name="Lamp"]`, `</Collision>`,
			`<Exception Severity='Error' Mnemonic='XMLSrv_E_SOMETHING'>`, `<Text>`, `<![CDATA[Tag 'Pump_9' could not be created.]]>`, `</Text>`, `</Exception>`,
			`<Exception Severity='Warning' Mnemonic='XMLSrv_W_OTHER'>`, `<![CDATA[Routine 'Fill' was renamed.]]>`, `</Exception>`,
			`<Summary Warnings="1" Errors="1"/>`, `</ImportLog>`)...)
}

func TestImportFailedCarriesLogixsReasonNotTheCollisions(t *testing.T) {
	cause := &logixd.Error{Kind: "operation_failed", Message: "import failed"}
	err := importFailed("SDK import (routine)", cause, events(refusedImportLog()))
	msg := err.Error()
	for _, want := range []string{"SDK import (routine): ", "import failed", "1 error(s), 1 warning(s)",
		"error: Tag 'Pump_9' could not be created. (XMLSrv_E_SOMETHING)", "warning: Routine 'Fill' was renamed. (XMLSrv_W_OTHER)"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
	for _, not := range []string{"Collision", "Lamp", "Partial Import From Xml File started"} {
		if strings.Contains(msg, not) {
			t.Errorf("error carries %q, which is no reason:\n%s", not, msg)
		}
	}
	var le *logixd.Error
	if !errors.As(err, &le) {
		t.Error("the agent's error is no longer in the chain")
	}
}

func TestImportReasonOfACleanLogIsTheSummaryOnly(t *testing.T) {
	got := importReason(events(logEvents(`<ImportLog>`, `<Collision Resolution="Overwritten">`, `RSLogix5000Content/Controller/Tags/Tag[@Name="Lamp"]`, `</Collision>`, `<Summary Warnings="0" Errors="0"/>`, `</ImportLog>`)))
	if got != "0 error(s), 0 warning(s)" {
		t.Errorf("reason = %q", got)
	}
	if got := importReason(nil); got != "" {
		t.Errorf("no log: reason = %q, want none", got)
	}
}

// An online edit the SDK refuses says why, in Logix's words.
func TestRefusedOnlineImportSaysLogixsReason(t *testing.T) {
	f, c := newFakeAgent(t, fbdRunning(t, fbdSrc))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: fbdTarget()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	f.importErr = map[string]any{"kind": "operation_failed", "message": "sheet 1 does not verify", "fatal": false}
	f.importLog = map[string][]any{"import": refusedImportLog()}
	edited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	_, err = s.Edit(context.Background(), edited)
	if err == nil {
		t.Fatal("the refused import reported success")
	}
	if !strings.Contains(err.Error(), "Tag 'Pump_9' could not be created.") || strings.Contains(err.Error(), "Collision") {
		t.Errorf("refusal does not carry Logix's reason alone:\n%v", err)
	}
}
