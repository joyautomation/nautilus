package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// Global block instances across an activation (#1661): the programs at a
// commit go in as one group, so a commit may move an instance's call from
// one program to another, or change the block it holds in every program
// that binds it; a dry run says so (the instances it restarts) first.

const agLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; END_VAR
VAR_OUTPUT N : DINT; END_VAR
VAR prev : BOOL; END_VAR
IF IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
END_FUNCTION_BLOCK
`

const (
	agMainCalls = "PROGRAM Test\nVAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR\nMix1(IN := Pulse);\nEND_PROGRAM\n"
	agMainReads = "PROGRAM Test\nVAR_EXTERNAL Mix1 : Cnt; SeenA : DINT; END_VAR\nSeenA := Mix1.N;\nEND_PROGRAM\n"
	agAuxReads  = "PROGRAM Aux\nVAR_EXTERNAL Mix1 : Cnt; Seen : DINT; END_VAR\nSeen := Mix1.N;\nEND_PROGRAM\n"
	agAuxCalls  = "PROGRAM Aux\nVAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; Seen : DINT; END_VAR\nMix1(IN := Pulse);\nSeen := Mix1.N;\nEND_PROGRAM\n"
)

func agServer(t *testing.T, aux string) (*runtime.Runtime, http.Handler, map[string]map[string]string) {
	t.Helper()
	rt, err := runtime.New(runtime.Options{
		Program:   agMainCalls,
		Libraries: []string{agLib},
		Driver:    nio.NewMemory(),
		Tasks:     []runtime.Task{{Name: "aux", Scan: time.Hour, Program: aux, Libraries: []string{agLib}}},
		Tags: []runtime.TagDef{
			{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
			runtime.State("Pulse", false),
			{Name: "Seen", Role: runtime.RoleState, Type: "DINT"},
			{Name: "SeenA", Role: runtime.RoleState, Type: "DINT"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The sources at a commit are composed as boot composes them.
	compose := func(boot, prog, next string) string { return strings.Replace(boot, prog, next, 1) }
	bootMain, bootAux := rt.Program().Source(), rt.TaskProgram("aux").Source()
	lib2 := strings.Replace(agLib, "VAR_OUTPUT N : DINT;", "VAR_OUTPUT X : DINT; N : DINT;", 1)
	sources := map[string]map[string]string{
		// bbbb: the call moved from Test to Aux.
		"bbbb111122223333bbbb111122223333bbbb1111": {
			"main": compose(bootMain, agMainCalls, agMainReads),
			"aux":  compose(bootAux, aux, agAuxCalls),
		},
		// cccc: the block changed, in both programs.
		"cccc111122223333cccc111122223333cccc1111": {
			"main": strings.Replace(bootMain, agLib, lib2, 1),
			"aux":  strings.Replace(bootAux, agLib, lib2, 1),
		},
	}
	h := testHistory()
	h.Commits = append(h.Commits, ProgramCommit{Sha: "cccc111122223333cccc111122223333cccc1111", Short: "cccc111", Subject: "block edit",
		Files: map[string]string{"nautilus.yaml": "m1", "program.st": "b2"}})
	srv := New(rt, Options{
		OnlineEdits: true,
		History:     func() *ProgramHistory { return h },
		SourcesAt: func(sha string) (map[string]string, error) {
			if s, ok := sources[sha]; ok {
				return s, nil
			}
			return nil, fmt.Errorf("no snapshot for %s", sha)
		},
	}).Handler()
	return rt, srv, sources
}

func agPulse(t *testing.T, rt *runtime.Runtime, task string) {
	t.Helper()
	for _, b := range []bool{true, false} {
		rt.Tags().Set("Pulse", b)
		if task == "main" {
			rt.Scan()
		} else if err := rt.ScanTask(task); err != nil {
			t.Fatal(err)
		}
	}
}

func agN(t *testing.T, rt *runtime.Runtime) int64 {
	t.Helper()
	v, err := rt.Tags().ReadGlobal("Mix1")
	if err != nil || v.FB == nil {
		t.Fatalf("Mix1 = %+v, %v", v, err)
	}
	i, _ := v.FB.Def.SlotOf("N")
	return v.FB.Slots[i].I
}

// One activation moves the call from Test to Aux; the count goes on.
func TestActivateMovesAGlobalInstanceCall(t *testing.T) {
	rt, srv, _ := agServer(t, agAuxReads)
	agPulse(t, rt, "main")
	w, body := doJSON(t, srv, "POST", "/api/program/activate", map[string]string{"sha": "bbbb111"})
	if w.Code != http.StatusOK {
		t.Fatalf("activate = %d %v", w.Code, body)
	}
	if _, has := body["instanceResets"]; has {
		t.Errorf("a call move restarted an instance: %v", body)
	}
	agPulse(t, rt, "aux")
	if n := agN(t, rt); n != 2 {
		t.Fatalf("Mix1.N %d after a pulse by Test, the move and one by Aux, want 2", n)
	}
}

// A dry run of an activation that changes the block names the instance it
// would restart and changes nothing; the activation then does.
func TestActivatePreviewNamesTheInstancesItRestarts(t *testing.T) {
	rt, srv, _ := agServer(t, agAuxReads)
	agPulse(t, rt, "main")
	hm, ha := rt.Program().Hash(), rt.TaskProgram("aux").Hash()
	w, body := doJSON(t, srv, "POST", "/api/program/activate", map[string]any{"sha": "cccc111", "dryRun": true})
	if w.Code != http.StatusOK || body["dryRun"] != true {
		t.Fatalf("preview = %d %v", w.Code, body)
	}
	if got := fmt.Sprint(body["instanceResets"]); got != "[Mix1]" {
		t.Fatalf("preview instanceResets %s, want [Mix1]", got)
	}
	if rt.Program().Hash() != hm || rt.TaskProgram("aux").Hash() != ha || agN(t, rt) != 1 {
		t.Fatal("the preview changed a program or the instance")
	}
	_, hist := doJSON(t, srv, "GET", "/api/program/history", nil)
	if a, _ := hist["active"].(string); a != "" {
		t.Fatalf("a preview set the active commit: %q", a)
	}
	w, body = doJSON(t, srv, "POST", "/api/program/activate", map[string]any{"sha": "cccc111"})
	if w.Code != http.StatusOK || fmt.Sprint(body["instanceResets"]) != "[Mix1]" {
		t.Fatalf("activate = %d %v", w.Code, body)
	}
	if agN(t, rt) != 0 {
		t.Fatal("the activation did not restart Mix1")
	}
	if _, hist = doJSON(t, srv, "GET", "/api/program/history", nil); hist["active"] != "cccc111122223333cccc111122223333cccc1111" {
		t.Fatalf("active %v after the activation", hist["active"])
	}

	// A dry run of a PUT names them too, and so does its refusal.
	rt2, srv2, _ := agServer(t, "PROGRAM Aux\nEND_PROGRAM\n")
	lib2 := strings.Replace(rt2.Program().Source(), "VAR_OUTPUT N : DINT;", "VAR_OUTPUT X : DINT; N : DINT;", 1)
	h := rt2.Program().Hash()
	w, body = doJSON(t, srv2, "PUT", "/api/program?task=main", map[string]any{"source": lib2, "dryRun": true})
	if w.Code != http.StatusOK || fmt.Sprint(body["instanceResets"]) != "[Mix1]" || body["dryRun"] != true {
		t.Fatalf("PUT preview = %d %v", w.Code, body)
	}
	if rt2.Program().Hash() != h {
		t.Fatal("the PUT preview changed the program")
	}
	w, body = doJSON(t, srv, "PUT", "/api/program?task=main", map[string]any{"source": rt.Program().Source() + "\n", "dryRun": true})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT preview of a no-op = %d %v", w.Code, body)
	}
	_, base := doJSON(t, srv, "GET", "/api/program?task=main", nil)
	refused := strings.Replace(base["source"].(string), "VAR_OUTPUT X : DINT; N : DINT;", "VAR_OUTPUT X : DINT; Y : DINT; N : DINT;", 1)
	w, body = doJSON(t, srv, "PUT", "/api/program?task=main", map[string]any{"source": refused, "dryRun": true})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(fmt.Sprint(body["error"]), "edit every program that binds Mix1") {
		t.Fatalf("PUT preview of a refused edit = %d %v", w.Code, body)
	}
}
