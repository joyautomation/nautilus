package docs

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/internal/reqs"
)

// FAT renders the factory acceptance test procedure: the trace of
// requirements to tests, then for each requirement what to do and what to
// see, with result, initials and date left blank; the I/O checkout; and a
// sign-off page. A requirement no test covers is printed as NOT COVERED, so a
// gap in the customer's document is visible, not hidden.
func FAT(p Project) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# FAT procedure: %s\n\n", p.mdName())
	b.WriteString(mdFront(p.Meta))
	b.WriteString("In the test steps, the Do column sets inputs by simulation or by force on the test bench.\n\n")
	cites := map[string][]Test{}
	for _, t := range p.Tests {
		for _, id := range reqs.Cited(t.Name) {
			cites[id] = append(cites[id], t)
		}
	}
	b.WriteString("## Requirements\n\n")
	if p.Reqs == nil || len(p.Reqs.Reqs) == 0 {
		b.WriteString(none + "\n\n")
	} else {
		trace(&b, p, cites)
		for _, r := range p.Reqs.Reqs {
			if r.Live() {
				fatReq(&b, p, r, cites[r.ID])
			}
		}
	}
	b.WriteString("## I/O checkout\n\n")
	if len(p.Checkout) == 0 {
		b.WriteString(none + "\n\n")
	} else {
		if p.CheckoutTitle != "" {
			b.WriteString(p.CheckoutTitle + "\n\n")
		}
		row(&b, "Point", "Tag", "Device", "Address", "Kind", "Method", "Expected", "Result", "Initials", "Date")
		sep(&b, 10)
		for _, pt := range p.Checkout {
			row(&b, pt.ID, pt.Tag, pt.Device, pt.Address, pt.Kind, pt.Method, pt.Expect, "", "", "")
		}
		b.WriteString("\n")
	}
	b.WriteString("## Sign-off\n\n")
	row(&b, "Role", "Name", "Signature", "Date")
	sep(&b, 4)
	for _, role := range []string{"Tested by", "Witnessed by", "Accepted by"} {
		row(&b, role, "", "", "")
	}
	return b.String()
}

// trace is the table of each leaf, how it is verified and by what.
func trace(b *strings.Builder, p Project, cites map[string][]Test) {
	b.WriteString("### Trace\n\n")
	row(b, "Requirement", "Title", "Verified by", "Tests")
	sep(b, 4)
	for _, r := range p.Reqs.Reqs {
		if !r.Live() || !p.Reqs.Leaf(r) {
			continue
		}
		by, n := "test", activeTests(cites[r.ID])
		switch {
		case r.Method() == reqs.FAT:
			by = "FAT, by hand"
		case n == 0 && r.Allow["REQ005"] != "":
			by = "covered through other requirements"
		case n == 0:
			by = "NOT COVERED"
		}
		row(b, r.ID, r.Title, by, fmt.Sprint(n))
	}
	b.WriteString("\n")
}

func activeTests(ts []Test) int {
	n := 0
	for _, t := range ts {
		if !t.Skipped {
			n++
		}
	}
	return n
}

func fatReq(b *strings.Builder, p Project, r *reqs.Req, tests []Test) {
	if !p.Reqs.Leaf(r) {
		fmt.Fprintf(b, "### %s %s\n\n", r.ID, r.Title)
		return
	}
	fmt.Fprintf(b, "#### %s %s\n\n", r.ID, r.Title)
	if t := strings.TrimSpace(r.Text); t != "" {
		b.WriteString(t + "\n\n")
	}
	switch {
	case r.Method() == reqs.FAT:
		b.WriteString("Verified by hand:\n\n")
		for _, line := range strings.Split(strings.TrimSpace(r.How), "\n") {
			b.WriteString("- " + strings.TrimSpace(line) + "\n")
		}
		b.WriteString("\n")
		resultLine(b)
	case activeTests(tests) == 0 && r.Allow["REQ005"] != "":
		fmt.Fprintf(b, "Covered through other requirements: %s\n\n", r.Allow["REQ005"])
	case activeTests(tests) == 0:
		b.WriteString("**NOT COVERED.** No acceptance test cites this requirement. Verify it by hand and record the result.\n\n")
		resultLine(b)
	}
	for _, t := range tests {
		if t.Skipped {
			fmt.Fprintf(b, "Test \"%s\" is skipped and does not cover this requirement.\n\n", t.Name)
			continue
		}
		fmt.Fprintf(b, "Test: %s\n\n", t.Name)
		row(b, "Step", "Do", "Expected", "Result", "Initials", "Date")
		sep(b, 6)
		for i, s := range t.Steps {
			row(b, fmt.Sprint(i+1), strings.Join(s.Do, "; "), strings.Join(s.Expect, "; "), "", "", "")
		}
		b.WriteString("\n")
	}
}

func resultLine(b *strings.Builder) {
	row(b, "Result", "Initials", "Date", "Notes")
	sep(b, 4)
	row(b, "", "", "", "")
	b.WriteString("\n")
}
