//go:build js

package runtime

import (
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// The playground's wasm keeps no retain store, so it saves and loads no
// retained instance members (instance_retain_store.go is the controller's).

func (r *Runtime) retainedMembers(func(string) (ir.Value, error)) (map[string]map[string]retain.Member, map[string]any) {
	return nil, nil
}

func (r *Runtime) applyMembers(map[string]map[string]retain.Member) {}
