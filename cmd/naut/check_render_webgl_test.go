package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// A screen with the 3D kit's view, on a browser that gives no WebGL context,
// is the error hmi/no-webgl (#2124): the kit says so in place of the view and
// the rest of the page stays; nothing throws.
func TestCheckRenderNoWebGLIsTheMachines(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	// Both pages have a HUD button: a placeholder or a list of errors drawn
	// over it would be a warning of its own, and fail here.
	fx := writeFxProject(t, map[string]string{"bad/+page.svelte": `<script lang="ts">
	import { SceneView } from '@joyautomation/nautilus-hmi-3d';
	const rt = { frame: null, connected: false, onFrame: () => () => {}, quality: () => 'good', isGood: () => true };
	const doc = { version: 1, name: 'Pump room with a mistake in its scene', nodes: [{ id: 'x', kind: 'no-such-kind' }] };
</script>
<SceneView {doc} rt={rt as any}>
	{#snippet hud()}<button>Look: lit</button>{/snippet}
</SceneView>
`, "+page.svelte": `<script module>
	const get = HTMLCanvasElement.prototype.getContext;
	HTMLCanvasElement.prototype.getContext = function (kind, ...rest) {
		return kind.startsWith('webgl') ? null : get.call(this, kind, ...rest);
	};
</script>
<script lang="ts">
	import { SceneView } from '@joyautomation/nautilus-hmi-3d';
	const rt = { frame: null, connected: false, onFrame: () => () => {}, quality: () => 'good', isGood: () => true };
	const doc = { version: 1, name: 'Pump room', nodes: [] };
</script>
<h1>Pump room screen</h1>
<SceneView {doc} rt={rt as any}>
	{#snippet hud()}<button>Look: lit</button>{/snippet}
</SceneView>
`})
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", fx}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 1 {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	n := 0
	for _, d := range r.Diagnostics {
		switch {
		case d.ID == "hmi/no-webgl" && d.Severity == "error" && strings.Contains(d.Message, "the 3D view was not drawn"):
			n++
		case strings.HasPrefix(d.ID, "hmi/"):
			t.Errorf("also %s %s: %s", d.ID, d.Severity, d.Message)
		}
	}
	if n == 0 {
		t.Errorf("no hmi/no-webgl: %s", out)
	}
}
