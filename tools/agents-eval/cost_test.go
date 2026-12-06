package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A reply streamed as several events (one per content block) shares one
// message id and repeats its usage: it is counted once, from the last event.
func TestTranscriptTokensCountEachReplyOnce(t *testing.T) {
	tr := strings.Join([]string{
		`{"type":"assistant","message":{"id":"m1","model":"claude-haiku-4-5","usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":200,"output_tokens":5},"content":[{"type":"text"}]}}`,
		`{"type":"assistant","message":{"id":"m1","model":"claude-haiku-4-5","usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":200,"output_tokens":40},"content":[{"type":"tool_use","name":"Bash","input":{}}]}}`,
		`{"type":"assistant","message":{"id":"m2","model":"claude-haiku-4-5","usage":{"input_tokens":20,"cache_read_input_tokens":1200,"cache_creation_input_tokens":0,"output_tokens":60},"content":[{"type":"text"}]}}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.5,"num_turns":2}`,
	}, "\n")
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(tr), 0o644); err != nil {
		t.Fatal(err)
	}
	var run AgentRun
	parseClaudeTranscript(p, &run)
	want := Tokens{Input: 30, CacheRead: 2200, CacheWrite: 200, Output: 100}
	if run.Tokens != want {
		t.Errorf("tokens %+v, want %+v", run.Tokens, want)
	}
	// 30*1 + 2200*0.1 + 200*1.25 + 100*5 = 1000 µ$ per million
	if got := run.CostCheckUSD; got < 0.00099 || got > 0.00101 {
		t.Errorf("recomputed cost %v, want 0.001", got)
	}
}

func TestCostGap(t *testing.T) {
	for _, c := range []struct {
		rep, re float64
		want    bool
	}{{0.05, 0.04, false}, {0.05, 0.2, true}, {0.5, 0.2, true}, {0.3, 0.2, false}} {
		if got := costGap(c.rep, c.re); got != c.want {
			t.Errorf("costGap(%v, %v) = %v", c.rep, c.re, got)
		}
	}
	if _, ok := recomputeCost("some-other-model", Tokens{Input: 1}); ok {
		t.Error("an unknown model must not be priced")
	}
}

// The report names a trial whose own program drives a tag the hidden plant
// drives, and a trial whose cost does not match its tokens.
func TestReportFlagsPlantModelAndCostGap(t *testing.T) {
	var b strings.Builder
	WriteMarkdown(&b, Summary{Rows: []Row{
		{Task: "tank-level-station", Condition: "with", Trial: 1, WrotePlant: []string{"LT101"}},
		{Task: "tank-level-station", Condition: "with", Trial: 2, CostUSD: 0.04, CostCheckUSD: 0.4, CostGap: true},
		{Task: "tank-level-station", Condition: "with", Trial: 3},
	}}, nil)
	out := b.String()
	for _, want := range []string{"#1: agent wrote a plant model", "assigns LT101", "#2: reported cost $0.04 but its tokens price at $0.40"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(out, "#3: agent wrote") || strings.Contains(out, "#3: reported") {
		t.Error("a clean trial was flagged")
	}
}

func TestAgentWritesPlantTags(t *testing.T) {
	task, err := LoadTask("tasks/tank-level-station")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", "tasks:\n  - program: main.st\n    scan: 100ms\n  - name: sim\n    program: tank.st\n    scan: 100ms\n  - name: plant\n    program: p.st\n    scan: 100ms\n")
	write("main.st", "PROGRAM M\nLCV101_Out := 1.0;\nEND_PROGRAM\n")
	write("p.st", "PROGRAM P\nLT101 := 0.0;\nEND_PROGRAM\n") // the task the overlay replaces
	if got := agentWritesPlantTags(dir, task); len(got) != 0 {
		t.Errorf("flagged %v with only the replaced plant task writing", got)
	}
	write("tank.st", "PROGRAM T\n  lt101 := lt101 + 1.0; LSHH101 := FALSE;\nEND_PROGRAM\n")
	if got := strings.Join(agentWritesPlantTags(dir, task), ","); got != "LSHH101,LT101" {
		t.Errorf("flagged %q", got)
	}
}
