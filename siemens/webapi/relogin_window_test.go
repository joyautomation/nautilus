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
	"time"

	"github.com/joyautomation/nautilus/siemens/webapi"
)

// windowCPU is a fake CPU for the re-login windows of Client.Do. The
// first write on a token is answered PermissionDenied because the CPU
// has forgotten that token (unless denyAll, a user without rights, in
// which case every write is denied). Hooks run inside the CPU's handler,
// so a test places another caller's Logout/Login at an exact point of
// the denied call.
type windowCPU struct {
	mu       sync.Mutex
	tokens   map[string]bool
	next     int
	writes   int // writes received
	applied  int // writes the CPU executed
	logins   int
	pings    int
	denyAll  bool
	failNext bool // the next Api.Login is refused
	c        *webapi.Client
	// onWrite runs on the first write, onPing on the first Api.Ping
	// after it (the client's expiry check).
	onWrite func()
	onPing  func()
	pinged  bool
}

func newWindowCPU(t *testing.T) *windowCPU {
	f := &windowCPU{tokens: map[string]bool{}}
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
			f.mu.Lock()
			if f.failNext {
				f.failNext = false
				f.mu.Unlock()
				reply(nil, 3)
				return
			}
			f.next++
			f.logins++
			nt := fmt.Sprintf("tok%d", f.next)
			f.tokens[nt] = true
			f.mu.Unlock()
			reply(map[string]string{"token": nt}, 0)
		case "Api.Logout":
			f.mu.Lock()
			delete(f.tokens, tok)
			f.mu.Unlock()
			reply(true, 0)
		case "Api.Ping":
			f.mu.Lock()
			first := f.writes > 0 && !f.pinged
			f.pings++
			if first {
				f.pinged = true
			}
			f.mu.Unlock()
			if first && f.onPing != nil {
				f.onPing()
			}
			reply("same-boot", 0)
		case "PlcProgram.Write":
			f.mu.Lock()
			f.writes++
			first := f.writes == 1
			f.mu.Unlock()
			if first {
				if f.onWrite != nil {
					f.onWrite()
				}
				f.mu.Lock()
				delete(f.tokens, tok) // the CPU no longer knows this token
				f.mu.Unlock()
			}
			f.mu.Lock()
			valid := f.tokens[tok] && !f.denyAll
			if valid {
				f.applied++
			}
			f.mu.Unlock()
			if !valid {
				reply(nil, webapi.CodePermissionDenied)
				return
			}
			reply(true, 0)
		}
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, err := webapi.New(srv.URL, webapi.Options{User: "naut", Password: "pw", CertSHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	f.c = c
	return f
}

// window names a way another caller changes the token around a denied call.
type window struct {
	name string
	// set installs the hooks on f.
	set func(f *windowCPU)
}

var windows = []window{
	// Another caller dropped the token and has not logged in yet.
	{"token dropped before the denial", func(f *windowCPU) {
		f.onWrite = func() { webapi.DropCurrentToken(f.c) }
	}},
	// Another caller finishes a re-login while the denied call asks the
	// CPU whether the token is dead (its Api.Ping).
	{"re-login finishes during the expiry check", func(f *windowCPU) {
		ctx := context.Background()
		f.onPing = func() {
			f.c.Logout(ctx)
			f.c.Login(ctx)
		}
	}},
}

// A write denied on a token another caller replaced is retried on the new
// token and executed exactly once, in every window.
func TestWriteAcrossReloginWindowsAppliesOnce(t *testing.T) {
	for _, w := range windows {
		t.Run(w.name, func(t *testing.T) {
			f := newWindowCPU(t)
			w.set(f)
			if err := f.c.Write(context.Background(), `"Tags".A`, 1); err != nil {
				t.Fatalf("write: %v", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.applied != 1 || f.writes != 2 {
				t.Fatalf("applied %d times from %d writes, want 1 from 2", f.applied, f.writes)
			}
		})
	}
}

// A user without rights, with the token changing around the denial, gets
// code 2 after exactly two attempts: the retry is bounded.
func TestGenuineDenialAcrossReloginWindowsIsBounded(t *testing.T) {
	for _, w := range windows {
		t.Run(w.name, func(t *testing.T) {
			f := newWindowCPU(t)
			f.denyAll = true
			w.set(f)
			err := f.c.Write(context.Background(), `"Tags".A`, 1)
			if webapi.Code(err) != webapi.CodePermissionDenied {
				t.Fatalf("err = %v, want permission denied", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.writes != 2 || f.applied != 0 {
				t.Fatalf("%d writes, %d applied; want 2 attempts, none applied", f.writes, f.applied)
			}
		})
	}
}

// When the login that replaces the token fails, that failure is returned,
// not the old token's permission denial.
func TestFailedReloginIsNotReportedAsPermissionDenied(t *testing.T) {
	f := newWindowCPU(t)
	f.onWrite = func() {
		webapi.DropCurrentToken(f.c)
		f.mu.Lock()
		f.failNext = true
		f.mu.Unlock()
	}
	err := f.c.Write(context.Background(), `"Tags".A`, 1)
	if err == nil || webapi.Code(err) == webapi.CodePermissionDenied {
		t.Fatalf("err = %v, want the login's failure", err)
	}
	if webapi.Code(err) != 3 {
		t.Fatalf("err = %v, want code 3 from the refused login", err)
	}
}

// A caller waiting for another caller's login stops when its own context
// ends, instead of waiting out the other login.
func TestCallWaitingForALoginHonoursItsContext(t *testing.T) {
	f := newWindowCPU(t)
	ctx, cancel := context.WithCancel(context.Background())
	var release func()
	f.onWrite = func() {
		webapi.DropCurrentToken(f.c)
		release = webapi.HoldLogin(f.c) // another caller's login is under way
	}
	// The expiry check's Ping runs with the call's context: cancel there,
	// so the call reaches the login wait with a dead context.
	f.onPing = func() { cancel() }
	done := make(chan error, 1)
	go func() { done <- f.c.Write(ctx, `"Tags".A`, 1) }()
	select {
	case err := <-done:
		if err == nil || ctx.Err() == nil {
			t.Fatalf("err = %v, want the context's error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call is still waiting for the other login after its context ended")
	}
	release()
}

// An explicit Logout while a call is in flight is not undone: the call
// reports its denial, sends nothing again and leaves no session behind.
func TestLogoutDuringACallIsNotUndone(t *testing.T) {
	ctx := context.Background()
	f := newWindowCPU(t)
	f.onWrite = func() { f.c.Logout(ctx) }
	err := f.c.Write(ctx, `"Tags".A`, 1)
	if webapi.Code(err) != webapi.CodePermissionDenied {
		t.Fatalf("err = %v, want the denial", err)
	}
	f.mu.Lock()
	if f.writes != 1 || f.applied != 0 || f.logins != 1 || len(f.tokens) != 0 {
		t.Fatalf("writes %d applied %d logins %d live sessions %d; want 1, 0, 1, 0", f.writes, f.applied, f.logins, len(f.tokens))
	}
	f.mu.Unlock()
	// A later call logs in again as usual.
	if err := f.c.Write(ctx, `"Tags".A`, 1); err != nil {
		t.Fatalf("write after Logout: %v", err)
	}
}
