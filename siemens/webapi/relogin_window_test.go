package webapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/siemens/webapi"
)

// reloginWindow is a fake CPU whose first read is denied (its token is
// revoked), with hooks that force when a re-login happens relative to the
// denied call.
func reloginWindow(t *testing.T, onRead, onFirstPing func(c *webapi.Client)) *webapi.Client {
	t.Helper()
	var (
		mu     sync.Mutex
		tokens = map[string]bool{}
		next   int
		c      *webapi.Client
		reads  int
		pinged bool
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &q)
		tok := r.Header.Get("X-Auth-Token")
		reply := func(res any, code int) {
			out := map[string]any{"jsonrpc": "2.0", "id": q["id"]}
			if code != 0 {
				out["error"] = map[string]any{"code": code, "message": "x"}
			} else {
				out["result"] = res
			}
			json.NewEncoder(w).Encode(out)
		}
		switch q["method"] {
		case "Api.Login":
			mu.Lock()
			next++
			nt := fmt.Sprintf("tok%d", next)
			tokens[nt] = true
			mu.Unlock()
			reply(map[string]string{"token": nt}, 0)
		case "Api.Logout":
			mu.Lock()
			delete(tokens, tok)
			mu.Unlock()
			reply(true, 0)
		case "Api.Ping":
			mu.Lock()
			first := reads > 0 && !pinged
			if first {
				pinged = true
			}
			mu.Unlock()
			if first && onFirstPing != nil {
				onFirstPing(c)
			}
			reply("same-boot", 0)
		case "PlcProgram.Read":
			mu.Lock()
			reads++
			first := reads == 1
			mu.Unlock()
			if first {
				onRead(c)
				mu.Lock()
				delete(tokens, tok) // the CPU no longer knows the old token
				mu.Unlock()
			}
			mu.Lock()
			valid := tokens[tok]
			mu.Unlock()
			if !valid {
				reply(nil, webapi.CodePermissionDenied)
				return
			}
			reply(42, 0)
		}
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	var err error
	c, err = webapi.New(srv.URL, webapi.Options{User: "naut", Password: "pw", CertSHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestDenialWhileTheTokenIsBeingReplacedRetries: a read in flight on token
// A is denied while another caller has dropped A and not yet logged in
// again (no current token). The read must wait for the new token and
// retry on it, not report the old token's denial. This is the window the
// CI flake on #1569 hit.
func TestDenialWhileTheTokenIsBeingReplacedRetries(t *testing.T) {
	ctx := context.Background()
	c := reloginWindow(t, func(c *webapi.Client) {
		if err := c.Logout(ctx); err != nil { // token dropped, no login yet
			t.Error(err)
		}
	}, nil)
	v, err := c.Read(ctx, `"Tags".A`)
	if err != nil || string(v) != "42" {
		t.Fatalf("read while the token is replaced: %s %v", v, err)
	}
}

// TestDenialRetriesWhenAReloginFinishesDuringTheExpiryCheck: the denied
// read sees the old token still current, then, while it asks the CPU
// whether the token is dead (Api.Ping), another caller finishes a
// re-login. The denial belongs to the old token: retry on the new one.
func TestDenialRetriesWhenAReloginFinishesDuringTheExpiryCheck(t *testing.T) {
	ctx := context.Background()
	c := reloginWindow(t, func(*webapi.Client) {}, func(c *webapi.Client) {
		if err := c.Logout(ctx); err != nil {
			t.Error(err)
		}
		if err := c.Login(ctx); err != nil {
			t.Error(err)
		}
	})
	v, err := c.Read(ctx, `"Tags".A`)
	if err != nil || string(v) != "42" {
		t.Fatalf("read across a re-login during the expiry check: %s %v", v, err)
	}
}
