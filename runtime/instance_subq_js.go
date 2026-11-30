//go:build js

package runtime

import nio "github.com/joyautomation/nautilus/io"

// The playground's drivers say nothing about members below a delivery key
// (instance_subq.go is the controller's).

func saidBelow(map[string]nio.Quality) map[string][]string { return nil }

func (in *instInfo) subsSaid(map[string]nio.Quality, map[string][]string) ([]nio.Quality, []subQ, []string) {
	return nil, nil, nil
}

// withSubs: no subs, so the keys' roll-up.
func (roll instRoll) withSubs(_ string, qs []nio.Quality) nio.Quality {
	q, _ := instanceQuality(qs)
	return q
}
