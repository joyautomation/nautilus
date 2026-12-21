package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The tasks an assistant runs for a Logix project read the controller and
// print a plan; none may carry a flag that sends to it.
func TestLogixTasksCarryNoSendFlag(t *testing.T) {
	var f struct {
		Tasks []struct{ Label, Command string } `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(embeddedText("agents/logix-tasks.json")), &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Tasks) != 3 {
		t.Fatalf("want pull, diff and deploy plan, got %d tasks", len(f.Tasks))
	}
	for _, task := range f.Tasks {
		for _, bad := range []string{"--online", "--download", "--yes", "--confirm", "--plan"} {
			if strings.Contains(task.Command, bad) {
				t.Errorf("task %q sends or takes a token: %s", task.Label, task.Command)
			}
		}
	}
	if !strings.Contains(f.Tasks[2].Command, "logix deploy") {
		t.Errorf("third task is not the deploy plan: %s", f.Tasks[2].Command)
	}
}

func TestLogixTasksNeverOverwriteAUsersFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".vscode", "tasks.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := `{"version":"2.0.0","tasks":[]}`
	os.WriteFile(p, []byte(mine), 0o644)
	line, err := logixTasksWrite(dir)
	if err != nil || !strings.Contains(line, "kept") {
		t.Fatalf("line %q err %v", line, err)
	}
	if b, _ := os.ReadFile(p); string(b) != mine {
		t.Fatalf("user's tasks.json was changed: %s", b)
	}
	dir2 := t.TempDir()
	if line, err = logixTasksWrite(dir2); err != nil || !strings.Contains(line, "written") {
		t.Fatalf("line %q err %v", line, err)
	}
	if _, err := os.Stat(filepath.Join(dir2, ".vscode", "tasks.json")); err != nil {
		t.Fatal(err)
	}
}

func TestLogixGuidanceNamesTheChain(t *testing.T) {
	text := agentsText(agentsFeatures{ST: true, Target: "logix"})
	if !strings.Contains(text, "pull -> check/diff -> plan") || !strings.Contains(text, "Never** add `--online`") {
		t.Error("Logix guidance does not name the read-only chain")
	}
}

// agentsWrite is the one place the tasks file is written: a Logix project
// gets it, any other project does not.
func TestAgentsWriteAddsTasksOnlyForLogix(t *testing.T) {
	for _, tc := range []struct {
		manifest string
		want     bool
	}{{logixManifest, true}, {"name: t\n", false}} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(tc.manifest), 0o644)
		os.WriteFile(filepath.Join(dir, "main.st"), []byte("PROGRAM main\nEND_PROGRAM\n"), 0o644)
		if _, err := agentsWrite(dir, agentsRefuse); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(dir, ".vscode", "tasks.json"))
		if (err == nil) != tc.want {
			t.Errorf("manifest %q: tasks.json present = %v, want %v", tc.manifest, err == nil, tc.want)
		}
	}
}

// The diff task leaves a whole controller export in the project: it must be
// cwd-relative and ignored by git.
func TestLogixDiffTaskExportIsIgnored(t *testing.T) {
	if !strings.Contains(embeddedText("agents/logix-tasks.json"), "-o .naut-controller.L5X") || strings.Contains(embeddedText("agents/logix-tasks.json"), "workspaceFolder}/.naut") {
		t.Error("the diff task must write a cwd-relative .naut-controller.L5X")
	}
	if !strings.Contains(embeddedText("gitignore.tmpl"), "\n/.naut-controller.L5X\n") {
		t.Error("the new-project .gitignore must ignore .naut-controller.L5X")
	}
}
