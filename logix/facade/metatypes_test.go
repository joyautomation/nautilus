package facade

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The facade's runtime runs no program, so nothing declares the browsed
// tags' types; /api/meta takes them from the browse. A struct tag (a UDT,
// or an Add-On Instruction instance) is named by its controller type, so
// the editor's instance picker can list the controller's instances of a
// block straight from serve. Elementary tags carry no type there.
func TestMetaNamesABrowsedStructTagsType(t *testing.T) {
	base, _, _ := startFacade(t)
	res, err := http.Get(base + "/api/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var meta struct {
		Tags map[string]struct {
			Type string `json:"type"`
		} `json:"tags"`
	}
	if err := json.NewDecoder(res.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if got := meta.Tags["TRS"].Type; got != "Plt_Type" {
		t.Errorf("TRS type = %q, want Plt_Type (tags %v)", got, meta.Tags)
	}
	if got := meta.Tags["Speed"].Type; got != "" {
		t.Errorf("Speed type = %q, want none (elementary tags are left out)", got)
	}
}
