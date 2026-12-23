package hmicheck

import (
	"context"
	"fmt"
)

// naut's probes run in an isolated world of the page's frame: the same DOM,
// but globals and prototypes of their own, so what the page's script replaced
// (getComputedStyle, a DOM method) is not what they call. errors.js is the
// exception: it has to hear the page's own errors, so it runs in the page's
// world, before any script of the page's.

// worldOf is naut's isolated world in the document session s shows, made when
// that document has none yet. A new document (a reload, a page that goes on)
// ends its worlds; read forgets the id then.
func (b *browser) worldOf(ctx context.Context, s string) (int, error) {
	b.mu.Lock()
	id := b.worlds[s]
	b.mu.Unlock()
	if id != 0 {
		return id, nil
	}
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := b.call(ctx, s, "Page.getFrameTree", nil, &tree); err != nil {
		return 0, err
	}
	var made struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := b.call(ctx, s, "Page.createIsolatedWorld", map[string]any{"frameId": tree.FrameTree.Frame.ID, "worldName": "naut"}, &made); err != nil {
		return 0, err
	}
	if made.ExecutionContextID == 0 {
		return 0, fmt.Errorf("the browser gave naut no world of its own")
	}
	b.mu.Lock()
	if b.worlds == nil {
		b.worlds = map[string]int{}
	}
	b.worlds[s] = made.ExecutionContextID
	b.mu.Unlock()
	return made.ExecutionContextID, nil
}
