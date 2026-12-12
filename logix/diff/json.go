package diff

import (
	"encoding/json"
	"io"
)

// JSONSchema is the version of the object `naut logix diff --json` prints.
// Additive changes keep it; removing or renaming a field, or changing a
// type, bumps it.
const JSONSchema = 1

// JSONSummary is the count of items per verdict.
type JSONSummary struct {
	Same           int `json:"same"`
	EquivalentText int `json:"equivalent_text"`
	Changed        int `json:"changed"`
	Refused        int `json:"refused"`
	NotCarried     int `json:"not_carried"`
}

// JSONItem is one compared thing. Verdict is Verdict.String(). Details are
// human sentences and are not part of the contract.
type JSONItem struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Verdict string   `json:"verdict"`
	Details []string `json:"details"`
}

// JSONReport is the whole `naut logix diff --json` output.
type JSONReport struct {
	Schema   int         `json:"schema"`
	OK       bool        `json:"ok"`       // true exactly when the exit code is 0
	Complete bool        `json:"complete"` // false when anything is REFUSED or NOT-CARRIED
	Summary  JSONSummary `json:"summary"`
	Cause    string      `json:"cause"` // why part of the project could not be rendered; "" when none
	Items    []JSONItem  `json:"items"`
}

// JSON builds the machine-readable report. It lists every item, SAME
// included. cause is the project-wide reason some items could not be
// rendered, "" when there is none.
func (r *Report) JSON(cause string) JSONReport {
	c := r.Counts()
	out := JSONReport{
		Schema:   JSONSchema,
		OK:       r.ExitCode() == ExitSame,
		Complete: c[Refused]+c[NotCarried] == 0,
		Summary: JSONSummary{Same: c[Same], EquivalentText: c[EquivalentText], Changed: c[Changed],
			Refused: c[Refused], NotCarried: c[NotCarried]},
		Cause: cause,
		Items: make([]JSONItem, 0, len(r.Items)),
	}
	for _, it := range r.Items {
		d := it.Details
		if d == nil {
			d = []string{}
		}
		out.Items = append(out.Items, JSONItem{Kind: it.Kind, Name: it.Name, Verdict: it.Verdict.String(), Details: d})
	}
	return out
}

// WriteJSON prints JSON(cause) as one indented object.
func (r *Report) WriteJSON(w io.Writer, cause string) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r.JSON(cause))
}
