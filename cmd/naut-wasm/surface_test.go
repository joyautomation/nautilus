//go:build js && wasm

package main

import (
	"syscall/js"
	"testing"
	"time"
)

// The wasm diet moved the users file's wiring, Web Push and the TLS
// certificate source behind !js with stand-ins (server/users_wire_js.go,
// push_js.go, tls_js.go). The playground never had any of them, so what it
// answers must not move: the core routes answer, the controller-only ones
// are not mounted, and a request with no sign-in is anonymous, not an error.
func TestPlaygroundAnswersWithoutUsersPushOrTLS(t *testing.T) {
	if _, err := load(sealin(t)); err != nil {
		t.Fatal(err)
	}
	defer stop()
	get := func(method, path string) int {
		status := make(chan int, 1)
		then := js.FuncOf(func(_ js.Value, args []js.Value) any {
			status <- args[0].Get("status").Int()
			return nil
		})
		defer then.Release()
		headers := js.ValueOf(map[string]any{"accept": "application/json"})
		jsHandle(js.Null(), []js.Value{js.ValueOf(method), js.ValueOf(path), headers, js.Null()}).(js.Value).Call("then", then)
		select {
		case s := <-status:
			return s
		case <-time.After(3 * time.Second):
			t.Fatalf("%s %s: no answer", method, path)
			return 0
		}
	}
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/state", 200},
		{"GET", "/api/me", 200}, // nobody signed in: anonymous, no users file to read
		{"GET", "/api/push/key", 404},
		{"GET", "/api/push/health", 404},
		{"POST", "/api/signin", 404},
		{"GET", "/auth/oidc/start", 404},
	} {
		if got := get(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, got, c.want)
		}
	}
}
