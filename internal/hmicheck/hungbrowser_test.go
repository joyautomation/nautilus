package hmicheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"os/exec"

	"github.com/gorilla/websocket"
)

// A browser that stops answering doesn't hang the check: what tidies up after
// a look, and what shuts the browser down, give up.
func TestHungBrowserDoesNotHangTheTidyUp(t *testing.T) {
	old := tidyTimeout
	tidyTimeout = 200 * time.Millisecond
	defer func() { tidyTimeout = old }()

	// answers the new context, fails the new page, then says nothing more
	devtools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			var m message
			if ws.ReadJSON(&m) != nil {
				return
			}
			switch m.Method {
			case "Target.createBrowserContext":
				_ = ws.WriteJSON(map[string]any{"id": m.ID, "result": map[string]any{"browserContextId": "c"}})
			case "Target.createTarget":
				_ = ws.WriteJSON(map[string]any{"id": m.ID, "error": map[string]any{"message": "no"}})
			}
		}
	}))
	defer devtools.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(devtools.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{ws: ws, cmd: exec.Command("unstarted"), pending: map[int]chan message{}, events: map[string]func(message){}, closed: make(chan struct{})}
	go b.read()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := b.look(context.Background(), "about:blank", Page{ID: "/"}, views[0]); err == nil {
			t.Error("want the look's error")
		}
		b.close()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the browser after 5 s")
	}
}
