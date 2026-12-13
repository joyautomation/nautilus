package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// #1759: the Logix Designer SDK service can die under a call (on Echo,
// 2026-12-06, twice). An online import it answers that way may have
// taken: every online-import path reports it as OUTCOME UNKNOWN, never as
// the SDK's refusal, and never imports again.

// sdkDownAnswers are the agent's answers for a service or channel that
// broke under the import: what logixd says since #1759 (the kinds, fatal),
// a kind whose fatal flag is missing, and what an older logixd said for
// the 2026-12-06 crash (operation_failed, not fatal).
var sdkDownAnswers = map[string]map[string]any{
	"service stopped": {"kind": "sdk_service_stopped", "fatal": true, "type": "OperationNotPerformedException",
		"message": `the Logix Designer SDK service (LdSdkService) is not running. SDK: Unable to complete connection to LdSdkService (C:\work\DemoLine.ACD)`},
	"aborted": {"kind": "sdk_aborted", "fatal": true, "type": "OperationFailedException",
		"message": `the call to the Logix Designer SDK service broke off before it answered. SDK: The request was aborted. (C:\work\DemoLine.ACD)`},
	"service stopped, fatal unset": {"kind": "sdk_service_stopped",
		"message": "the Logix Designer SDK service (LdSdkService) is not running"},
	"older agent, aborted": {"kind": "operation_failed", "fatal": false, "type": "OperationFailedException",
		"message": `The request was aborted. (C:\work\DemoLine.ACD)`},
	"older agent, unreachable": {"kind": "operation_failed", "fatal": false,
		"message": `Could not reach LdSdkService (C:\work\DemoLine.ACD)`},
}

// onlineImportPaths are the four places an online import is made: the
// ladder and FBD of `naut logix deploy --online`, and the ladder and FBD
// of the editor's session (`naut logix serve`). Each returns its error
// and the count of import calls the agent saw.
func onlineImportPaths(t *testing.T) map[string]func(c *logixd.Client) error {
	ld := demoSource(t)
	ldEdited := strings.Replace(ld, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	fbdEdited := strings.Replace(fbdSrc, "Dly(IN := Start)", "Dly(IN := Stop)", 1)
	session := func(c *logixd.Client, tg Target, src string) error {
		s, err := connect(context.Background(), Options{Client: c, Target: tg})
		if err != nil {
			return fmt.Errorf("connect: %w", err)
		}
		defer s.Close(context.Background())
		_, err = s.Edit(context.Background(), src)
		return err
	}
	return map[string]func(c *logixd.Client) error{
		"deploy --online, ladder": func(c *logixd.Client) error {
			_, err := Run(context.Background(), ldEdited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
			return err
		},
		"deploy --online, fbd": func(c *logixd.Client) error {
			_, err := Run(context.Background(), fbdEdited, Options{Client: c, Target: fbdTarget(), Mode: Online, Writes: WritesAllowed})
			return err
		},
		"session, ladder": func(c *logixd.Client) error { return session(c, target(), ldEdited) },
		"session, fbd":    func(c *logixd.Client) error { return session(c, fbdTarget(), fbdEdited) },
	}
}

func TestSDKServiceDownMidImportIsInDoubt(t *testing.T) {
	ldRunning, _, _ := writer.Write(demoSource(t), writer.Options{Controller: "DemoLine"})
	for path, run := range onlineImportPaths(t) {
		for name, answer := range sdkDownAnswers {
			t.Run(path+": "+name, func(t *testing.T) {
				running := ldRunning
				if strings.Contains(path, "fbd") {
					running = fbdRunning(t, fbdSrc)
				}
				f, c := newFakeAgent(t, running)
				f.importErr = answer
				err := run(c)
				var ou *OutcomeUnknownError
				if !errors.As(err, &ou) || !strings.Contains(ou.Step, "online") || !strings.Contains(ou.Step, "import") {
					t.Fatalf("err = %v; want OUTCOME UNKNOWN at the online import", err)
				}
				if msg := answer["message"].(string); !strings.Contains(err.Error(), msg) {
					t.Errorf("the error does not carry the agent's words %q: %v", msg, err)
				}
				// Never imported again: a second import after one that may
				// have taken would stack an edit on an unknown state.
				if n := called(f, "/import-rungs") + called(f, "/partial-import-with-target"); n != 1 {
					t.Errorf("%d import calls; want exactly 1: %v", n, f.calls)
				}
			})
		}
	}
}

// The SDK's own refusals stay "did not take": each is the SDK's or the
// controller's answer before anything changed (measured on Echo for
// #1759: the first and third came back as a bare OperationFailedException
// with nothing under it while the service ran).
func TestSDKRefusalsAreSettled(t *testing.T) {
	for _, e := range []*logixd.Error{
		{Kind: "operation_failed", Message: `RxE_INVALID_START_STATE - Invalid start state.  Internal error. (C:\work\DemoLine.ACD)`},
		{Kind: "operation_failed", Message: "rung 1 does not verify"},
		{Kind: "operation_failed", Message: `RxCL_E_CHANGE_LOG_HAS_WRAPPED - Too many online changes have been made (C:\work\DemoLine.ACD)`},
		{Kind: "conflict", Message: "session S1 is closed"},
		{Kind: "not_found", Message: "no session S1"},
		{Kind: "unauthorized", Fatal: true},
	} {
		if unsettled(e) {
			t.Errorf("unsettled(%s: %s) = true; a refusal changed nothing", e.Kind, e.Message)
		}
	}
	for _, e := range []*logixd.Error{
		{Kind: "sdk_service_stopped"},
		{Kind: "sdk_aborted"},
		{Kind: "operation_not_performed", Fatal: true, Message: "Unable to complete connection to LdSdkService"},
		{Kind: "operation_failed", Message: "The request was aborted. (x.ACD)"},
		{Kind: "operation_failed", Message: "THE REQUEST WAS ABORTED"},
		{Kind: "operation_failed", Message: "Error reading next message. HttpIOException: The response ended prematurely."},
		{Kind: "unknown", Message: "HTTP 500"}, // ok:false with no error object
	} {
		if !unsettled(e) {
			t.Errorf("unsettled(%s: %s) = false; the call may have taken", e.Kind, e.Message)
		}
	}
}

// A plain download whose answer is that the service died is in doubt,
// even when the message quotes the SDK's refusal of a download in Run
// (Fable on #1766): the kind decides before the text.
func TestDownloadServiceDownQuotingTheRefusalIsInDoubt(t *testing.T) {
	f, c := newFakeAgent(t, nil)
	f.downloadErr = map[string]any{"kind": "sdk_service_stopped", "fatal": true, "type": "OperationFailedException",
		"message": `the Logix Designer SDK service (LdSdkService) is not running. SDK: RxE_INVALID_START_STATE - Invalid start state. (C:\work\DemoLine.ACD)`}
	_, err := Run(context.Background(), demoSource(t), Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed})
	var ou *OutcomeUnknownError
	var se *StartStateError
	if !errors.As(err, &ou) || ou.Step != "download" || errors.As(err, &se) {
		t.Fatalf("err = %v (%T); want OUTCOME UNKNOWN at the download, not the start-state refusal", err, err)
	}
}
