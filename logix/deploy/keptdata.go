package deploy

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/logix/writer"
)

// keptLines names, for a download's plan, each tag whose data the import
// kept as its upload had it (target.logix.definitions.tags) that the
// download does not leave at the controller's value: it starts at the
// upload's value, or, when the tag is no longer as imported, at the
// project's. sent are the documents the download sends (one, or the
// skeleton and the program of a download in two steps): a tag starts at
// the upload's value only when every one of them that has it holds the
// kept data. reset says every tag starts at what it holds (an empty
// controller, --reset-values).
func keptLines(c *writer.Carried, sent [][]byte, values *ValuePlan, reset bool) []string {
	if c == nil || len(c.Tags)+len(c.Unsent) == 0 || len(sent) == 0 {
		return nil
	}
	kept := map[string]bool{}
	if values != nil && !reset {
		for _, l := range values.Kept {
			kept[strings.ToLower(l)] = true
		}
		for _, l := range values.Fresh {
			label, _, _ := strings.Cut(l, ":")
			kept[strings.ToLower(label)] = true
		}
	}
	data := map[string]string{}
	differs := map[string]bool{}
	for _, doc := range sent {
		els, err := writer.TagElements(doc)
		if err != nil {
			return []string{"the tags whose value the import kept: the document sent does not read (" + err.Error() + ")"}
		}
		for _, el := range els {
			k := strings.ToLower(el.Label)
			if d, ok := data[k]; ok && strings.TrimSpace(d) != strings.TrimSpace(el.Data) {
				differs[k] = true
			}
			data[k] = el.Data
		}
	}
	when := ""
	if c.TagsFrom != "" {
		when = " (" + c.TagsFrom + ")"
	}
	var out []string
	for _, t := range c.Tags {
		k := strings.ToLower(t.Label)
		got, ok := data[k]
		if !ok || kept[k] {
			continue // not sent, or at the controller's value
		}
		if !differs[k] && strings.TrimSpace(got) == strings.TrimSpace(t.Data) {
			out = append(out, fmt.Sprintf("%s starts at the value of the import's upload%s", t.Label, when))
			continue
		}
		out = append(out, fmt.Sprintf("%s starts at the project's value, not at the value of the import's upload: what the project states of it is not what it stated at the import", t.Label))
	}
	for _, u := range c.Unsent {
		if _, ok := data[strings.ToLower(u.Label)]; ok && !kept[strings.ToLower(u.Label)] {
			out = append(out, u.Why)
		}
	}
	return out
}

// keptUnsentFBD is what a download of one FBD routine adds to a new tag's
// line when the import kept the tag's data: that routine's write has no
// place for it, so the tag starts at the project's value, and the plan
// says so rather than leave the kept data unsaid.
func keptUnsentFBD(c *writer.Carried, label string) string {
	if c == nil {
		return ""
	}
	for _, t := range c.Tags {
		if strings.EqualFold(t.Label, label) {
			return "; starts at the project's value, not at the value of the import's upload kept in " + c.File + " (a download of one FBD routine does not send it)"
		}
	}
	return ""
}
