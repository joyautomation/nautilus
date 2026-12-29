//go:build !js

package hmibuild

import (
	"fmt"
	"sync"
	"testing"

	"github.com/evanw/esbuild/pkg/api"
)

// Each resolve esbuild does for a plugin reads every directory above the
// packs again, so a build asks once for each name, however many files import
// it. A count, not a time: how long one takes is the machine's.
func TestABuildResolvesEachPackImportOnce(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	packResolveHook = func(path string, kind api.ResolveKind) {
		mu.Lock()
		defer mu.Unlock()
		asked[fmt.Sprintf("%s (kind %d)", path, kind)]++
	}
	t.Cleanup(func() { packResolveHook = nil })

	dir := t.TempDir()
	write(t, dir, "screens/pumps.mimic.json", `{"name":"Pumps","equipment":[{"id":"P1","component":"Pump","x":10,"y":10}]}`)
	// one build: two files of the project that import the same package
	for _, f := range []string{"screens/A.svelte", "screens/B.svelte"} {
		write(t, dir, f, "<script>\n  import { onMount } from 'svelte';\n  onMount(() => {});\n</script>\n<div></div>\n")
	}
	if _, err := Build(Options{Project: dir, Title: "g"}); err != nil {
		t.Fatal(err)
	}
	if len(asked) == 0 {
		t.Fatal("no import was resolved from the packs")
	}
	for name, n := range asked {
		if n != 1 {
			t.Errorf("%s was resolved %d times", name, n)
		}
	}
}
