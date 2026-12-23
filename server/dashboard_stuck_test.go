package server

import (
	"os/exec"
	"strings"
	"testing"
)

// The dashboard says which task is not completing its scan, from the frame's
// stuck list, and stops saying it when a frame has none (#2098). The function
// is lifted out of index.html and run in node, as fmt() is.
func TestDashboardSaysATaskIsStuck(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed — skipping dashboard stuck-task check")
	}
	page := string(indexHTML)
	i := strings.Index(page, "// begin:stuck")
	j := strings.Index(page, "// end:stuck")
	if i < 0 || j < i {
		t.Fatal("index.html has no begin:stuck / end:stuck region")
	}
	// The stub above stands in for this element; without it render() throws.
	if !strings.Contains(page, `id="stuck-warn"`) {
		t.Fatal("index.html has no stuck-warn element")
	}
	js := `
const el = { textContent: "", style: { display: "none" } };
const $ = () => el;
` + page[i:j] + `
let bad = 0;
const check = (what, got, want) => {
  if (got !== want) { console.log(what + ": " + JSON.stringify(got) + ", want " + JSON.stringify(want)); bad++; }
};
const since = new Date(2026, 11, 22, 9, 5, 7).getTime();
renderStuck([{ task: "main", sinceMs: since }, { task: "slow", sinceMs: since, late: true }]);
const line = (n) => "Task " + n + " has not finished a scan since 09:05:07. Values it writes are frozen";
check("stuck text", el.textContent, line("main") + ", and inputs and project alarms are not updating.\n" + line("slow") + ".");
check("stuck shown", el.style.display, "");
renderStuck(undefined);
check("cleared text", el.textContent, "");
check("cleared shown", el.style.display, "none");
process.exit(bad ? 1 : 0);
`
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(js)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dashboard stuck banner:\n%s", out)
	}
	if !strings.Contains(page, "renderStuck(frame.stuck)") {
		t.Error("render() does not hand the frame's stuck list to renderStuck")
	}
}
