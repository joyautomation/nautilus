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
	// ValuesCompared is false when the tags' values were left out
	// (--ignore-values): ok then says nothing of them, which is not enough
	// before a download. ValuesOnly, present only then, is how many tags
	// differ or cannot be compared in their values alone.
	ValuesCompared bool `json:"values_compared"`
	ValuesOnly     *int `json:"values_only,omitempty"`
	// Settings, present only then, are the block settings the project's
	// source states that the upload has at another value; SettingsUnread
	// says where they do not read. Neither is in ok or the exit code.
	Settings       *[]JSONSetting `json:"settings,omitempty"`
	SettingsUnread []string       `json:"settings_unread,omitempty"`
	Cause          string         `json:"cause"` // why part of the project could not be rendered; "" when none
	Items          []JSONItem     `json:"items"`
}

// JSONSetting is one block setting at two values. Upload is "" when the
// upload carries no value for it.
type JSONSetting struct {
	Name    string `json:"name"`
	Routine string `json:"routine"`
	Upload  string `json:"upload"`
	Project string `json:"project"`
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
	out.ValuesCompared = !r.ValuesIgnored
	if r.ValuesIgnored {
		out.ValuesOnly = &r.ValuesOnly
		set := make([]JSONSetting, 0, len(r.Settings))
		for _, s := range r.Settings {
			set = append(set, JSONSetting(s))
		}
		out.Settings, out.SettingsUnread = &set, r.SettingsUnread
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
