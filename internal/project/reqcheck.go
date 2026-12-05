package project

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/reqs"
	"github.com/joyautomation/nautilus/runtime"
)

// ReqDisabled is the requirements warnings check.disable switches off
// project-wide (REQ006), by upper-case ID. Structure refuses any other REQ
// ID there.
func (c *CheckConfig) ReqDisabled() map[string]bool {
	out := map[string]bool{}
	if c == nil {
		return out
	}
	for _, id := range c.Disable {
		if u := strings.ToUpper(strings.TrimSpace(id)); slicesContains(reqs.Disableable, u) {
			out[u] = true
		}
	}
	return out
}

// reqRuleProblem is check.disable's word on a REQ ID it does not take.
func reqRuleProblem(id string) string {
	u := strings.ToUpper(strings.TrimSpace(id))
	switch {
	case slicesContains(reqs.Disableable, u):
		return ""
	case u == "REQ005":
		return fmt.Sprintf("check.disable: %s is silenced on its requirement, not project-wide: give it allow: { REQ005: \"<why no test covers it>\" }, or verify: fat with how:", id)
	default:
		return fmt.Sprintf("check.disable: %s is not a requirements warning that can be disabled (%s; REQ005 is silenced on its requirement, and an error never is)", id, strings.Join(reqs.Disableable, ", "))
	}
}

// TagProblem is why name is not a tag the project declares, or "": the
// plant's rule for a row's tag: (a declared tag, case aside, and a member
// path that exists).
func (p *Project) TagProblem(rt *runtime.Runtime, name string) string {
	root := strings.TrimSpace(name)
	if i := strings.IndexAny(root, ".["); i > 0 {
		root = root[:i]
	}
	names := make([]string, 0, len(p.Runtime.Tags))
	for _, d := range p.Runtime.Tags {
		if strings.EqualFold(d.Name, root) {
			names = nil
			break
		}
		names = append(names, d.Name)
	}
	if names != nil {
		return "is not declared" + iolist.Nearest(root, names)
	}
	if why := p.pathProblem(rt, name); why != "" {
		return why
	}
	return ""
}
