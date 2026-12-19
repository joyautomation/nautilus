package facade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/server"
)

// The controller's project as L5X: what the VS Code Logix view reads when
// the controller has no repo file behind it, or none it trusts.
//
// GET /api/logix/l5x answers the last copy uploaded from the controller,
// with an ETag (a quoted sha256 of the bytes), X-Uploaded-At and
// X-Comm-Path; If-None-Match answers 304. An upload takes about 40 s, so
// the routes never wait for one:
//
//   - No copy yet, and none ever tried: the GET starts one upload and
//     answers 503 with Retry-After and {"uploading": true, "since": …}.
//     Every GET while it runs gets the same answer; there is one upload.
//   - No copy, and the last upload failed: 502 with its error, until a
//     refresh. A GET never retries a failed upload by itself: a client
//     polling every Retry-After would otherwise upload from the
//     controller every 30 s for as long as the agent is down.
//   - No copy, none ever tried, and a caller who may read and not edit
//     (with an auth: block): 409 saying who starts the upload. Nothing is
//     started, and there is no Retry-After: nothing is coming.
//   - A copy, and the last refresh failed: 200 with the copy, and
//     X-Upload-Error saying why it is not newer.
//   - A copy and a refresh under way: 200 with the copy, and
//     X-Upload-Started saying a newer one is coming.
//
// POST /api/logix/l5x/refresh starts an upload and answers 202; asked
// during one, it queues one more after it (one, however many ask), since
// the one under way may have read the controller before the change. A
// successful deploy from the editor starts one too, since the copy no
// longer shows what runs.
//
// An upload changes nothing in the controller, but it takes the agent and
// the controller's time, so starting one needs the edit permission, by
// either route; the copy itself needs read. An upload is not journalled.
//
// Each upload's bytes differ even when the logic does not (the export is
// stamped with its date, and carries the tag values of the moment), so the
// ETag changes on every refresh: it says "the copy you have is this copy",
// not "the logic is unchanged".

// L5XSource is where GET /api/logix/l5x gets the controller's project.
type L5XSource struct {
	// Upload reads the controller's project as L5X (logixd UploadL5X in
	// the serve).
	Upload func(ctx context.Context) ([]byte, error)
	// CommPath names the controller on X-Comm-Path.
	CommPath string
	// Timeout bounds one upload (default 10 minutes).
	Timeout time.Duration
}

// retryAfter is what a 503 asks a client to wait: an upload takes about
// 40 s, and a client that comes back sooner just gets another 503.
const retryAfter = 30 * time.Second

type l5xCache struct {
	src L5XSource
	// ctx is the facade's lifetime: an upload outlives the request that
	// started it, and stops when the serve does.
	ctx context.Context

	mu       sync.Mutex
	data     []byte
	etag     string
	at       time.Time
	running  bool
	since    time.Time // when the running upload started
	again    bool      // a refresh asked for one more upload after it
	tried    bool      // an upload has been started at least once
	lastErr  string    // the last upload's failure, "" after a success
	finished chan struct{}
}

func newL5XCache(ctx context.Context, src L5XSource) *l5xCache {
	if src.Timeout == 0 {
		src.Timeout = 10 * time.Minute
	}
	return &l5xCache{src: src, ctx: ctx}
}

// joinLocked starts an upload unless one is under way, and reports when
// the one running started: what a GET with no copy does. Call with mu
// held.
func (c *l5xCache) joinLocked() time.Time {
	if c.running {
		return c.since
	}
	c.running, c.tried, c.since = true, true, time.Now()
	c.finished = make(chan struct{})
	go c.uploads(c.finished)
	return c.since
}

// refresh asks for a copy taken from now on. One under way may have read
// the controller before the change the caller wants seen (a second edit
// 10 s into the upload the first started), so it does not do: exactly
// one more upload is queued behind it, however many refreshes ask.
func (c *l5xCache) refresh() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		c.again = true
		return c.since
	}
	return c.joinLocked()
}

// uploads runs uploads until none is queued, then closes done.
func (c *l5xCache) uploads(done chan struct{}) {
	defer close(done)
	for {
		ctx, cancel := context.WithTimeout(c.ctx, c.src.Timeout)
		raw, err := c.src.Upload(ctx)
		cancel()
		c.mu.Lock()
		if err != nil {
			c.lastErr = err.Error()
		} else {
			sum := sha256.Sum256(raw)
			c.data, c.etag, c.at, c.lastErr = raw, `"`+hex.EncodeToString(sum[:])+`"`, time.Now(), ""
		}
		// A stopping serve uploads nothing more.
		if !c.again || c.ctx.Err() != nil {
			c.running, c.again = false, false
			c.mu.Unlock()
			return
		}
		c.again, c.since = false, time.Now()
		c.mu.Unlock()
	}
}

// wait blocks until the uploads under way, if any, have finished: for
// tests.
func (c *l5xCache) wait() {
	c.mu.Lock()
	ch := c.finished
	c.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

// getRoute is GET /api/logix/l5x. mayUpload says whether the request may
// start an upload (0) or why not; the read itself is the server's gate.
func (c *l5xCache) getRoute(mayUpload func(*http.Request) (int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code, msg := mayUpload(r)
		c.get(w, r, code, msg)
	}
}

// get answers the copy, or why there is none. refused is 0 for a caller
// who may start an upload, else the status and reason a route that needs
// it would refuse with.
func (c *l5xCache) get(w http.ResponseWriter, r *http.Request, refused int, why string) {
	c.mu.Lock()
	if c.data == nil {
		switch {
		case !c.tried && refused != 0:
			c.mu.Unlock()
			w.Header().Set("Cache-Control", "no-store")
			if strings.HasPrefix(why, server.ElevationNeeded) || strings.HasPrefix(why, server.ElevationAtProvider) {
				// They may edit, once they confirm their password: say that.
				server.WriteRefusal(w, refused, why)
				return
			}
			writeAny(w, http.StatusConflict, map[string]any{
				"uploading": false,
				"error": "there is no copy of the project in " + c.where() + " yet: somebody with the edit permission has to start the upload" +
					" (POST /api/logix/l5x/refresh, or this GET)",
			})
		case !c.tried || c.running:
			since := c.joinLocked()
			c.mu.Unlock()
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			w.Header().Set("Cache-Control", "no-store")
			writeAny(w, http.StatusServiceUnavailable, map[string]any{
				"uploading": true, "since": since.UTC().Format(time.RFC3339),
				"message": "uploading the project from " + c.where() + "; this takes about a minute",
			})
		default:
			msg := c.lastErr
			c.mu.Unlock()
			again := " (POST /api/logix/l5x/refresh tries again)"
			if refused != 0 {
				again = " (somebody with the edit permission can try again: POST /api/logix/l5x/refresh)"
			}
			w.Header().Set("Cache-Control", "no-store")
			writeAny(w, http.StatusBadGateway, map[string]any{
				"error": "the upload from " + c.where() + " failed: " + msg + again,
			})
		}
		return
	}
	data, etag, at, lastErr, running, since := c.data, c.etag, c.at, c.lastErr, c.running, c.since
	c.mu.Unlock()

	h := w.Header()
	h.Set("Content-Type", "application/xml")
	h.Set("ETag", etag)
	// Ask again every time: a 304 is cheap, a stale copy is not.
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Uploaded-At", at.UTC().Format(time.RFC3339))
	if c.src.CommPath != "" {
		h.Set("X-Comm-Path", c.src.CommPath)
	}
	if lastErr != "" {
		h.Set("X-Upload-Error", headerSafe(lastErr))
	}
	if running {
		h.Set("X-Upload-Started", since.UTC().Format(time.RFC3339))
	}
	// ServeContent answers If-None-Match (304), HEAD and ranges; the
	// ETag is the one set above.
	http.ServeContent(w, r, "", at, bytes.NewReader(data))
}

func (c *l5xCache) where() string {
	if c.src.CommPath != "" {
		return c.src.CommPath
	}
	return "the controller"
}

// headerSafe keeps an error message short enough for a header (net/http
// itself turns its newlines into spaces).
func headerSafe(s string) string {
	if len(s) > 300 {
		return s[:297] + "..."
	}
	return s
}

// refreshRoute is POST /api/logix/l5x/refresh, refused as every other
// route is when mayUpload says so.
func (c *l5xCache) refreshRoute(mayUpload func(*http.Request) (int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if code, msg := mayUpload(r); code != 0 {
			server.WriteRefusal(w, code, msg)
			return
		}
		since := c.refresh()
		writeAny(w, http.StatusAccepted, map[string]any{
			"uploading": true, "since": since.UTC().Format(time.RFC3339),
		})
	}
}

// noL5X answers the L5X routes on a serve that cannot upload.
func noL5X(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, msgNoL5X)
}

const msgNoL5X = "this `naut logix serve` cannot upload the controller's project: " +
	"restart it with `--comm-path <path>` (or `--project <dir>` with target.logix.comm-path) " +
	"and a logixd agent (--agent or $NAUTILUS_LOGIXD_URL)"
