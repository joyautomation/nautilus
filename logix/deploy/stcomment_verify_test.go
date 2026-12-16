package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// Logix gave an emoji in a comment back as the literal text `&#x01F600;`
// (Echo, #1968). A read-back that differs in a comment alone is no
// failure, on every path that reads an ST routine back after sending it;
// one that differs in the code as well still is.
func TestSTReadBackWithAComment_ChangedVerifies(t *testing.T) {
	const src = "PROGRAM Calc\nVAR_EXTERNAL\n  A : DINT;\n  B : DINT;\nEND_VAR\n// note \xf0\x9f\x98\x80 here\nB := A * 2; // gain\nEND_PROGRAM\n"
	emoji := func(raw []byte) []byte {
		out := strings.Replace(string(raw), "\xf0\x9f\x98\x80", "&#x01F600;", 1)
		if out == string(raw) {
			t.Fatal("the emoji is not in what the controller holds")
		}
		return []byte(out)
	}
	both := func(raw []byte) []byte { // the comment and an operator
		return []byte(strings.NewReplacer("B := A * 2;", "B := A * 3;", "B := A * 5;", "B := A * 3;").Replace(string(emoji(raw))))
	}
	same, _, err := writer.WriteST(src, writer.Options{Controller: "DemoLine"})
	if err != nil {
		t.Fatal(err)
	}
	line := ": its comments or layout came back changed (the code is the same)"
	tgt := target()
	tgt.Language = "st"

	t.Run("online edit", func(t *testing.T) {
		for name, c := range map[string]struct {
			back   func([]byte) []byte
			passes bool
		}{"comment only": {emoji, true}, "comment and code": {both, false}} {
			t.Run(name, func(t *testing.T) {
				f, cl := newFakeAgent(t, same)
				f.readBack = c.back
				var logged []string
				s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: tgt, Log: func(format string, a ...any) {
					logged = append(logged, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(format, a...), "\n", " ")))
				}}))
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close(context.Background())
				rep, err := s.Edit(context.Background(), strings.Replace(src, "B := A * 2;", "B := A * 5;", 1))
				var ve *VerifyError
				if c.passes {
					if err != nil || !rep.Verified || !strings.Contains(strings.Join(logged, "\n"), line) {
						t.Fatalf("err=%v verified=%v log=%q", err, rep != nil && rep.Verified, logged)
					}
				} else if !errors.As(err, &ve) {
					t.Fatalf("a changed operator must fail the verify: %v", err)
				}
			})
		}
	})

	t.Run("download", func(t *testing.T) {
		for name, c := range map[string]struct {
			back   func([]byte) []byte
			passes bool
		}{"comment only": {emoji, true}, "comment and code": {both, false}} {
			t.Run(name, func(t *testing.T) {
				f, cl := newFakeAgent(t, nil)
				f.readBack = c.back
				var logged []string
				rep, err := Run(context.Background(), src, Options{Client: cl, Target: tgt, Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine",
					Log: func(format string, a ...any) { logged = append(logged, fmt.Sprintf(format, a...)) }})
				var ve *VerifyError
				if c.passes {
					if err != nil || !rep.Verified || !strings.Contains(strings.Join(logged, "\n"), line) {
						t.Fatalf("err=%v log=%q", err, logged)
					}
				} else if !errors.As(err, &ve) {
					t.Fatalf("a changed operator must fail the verify: %v", err)
				}
			})
		}
	})
}
