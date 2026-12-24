//go:build !js

package server

import (
	"net/http"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth"
)

// CamerasOff serves a project's cameras as switched off (naut run --sim-only):
// the list says that they are there, and a picture is refused with the reason.
// It is not a setting of CameraOptions, so that nothing here can reach a
// camera: there is no address in it, no credential and no fetcher.
//
// Experimental: it may change in any release, as sim-only does.
type CamerasOff struct {
	Cameras []CameraOff
	Reason  string
}

// CameraOff is what is known of a camera that is off. Experimental, as
// CamerasOff is.
type CameraOff struct{ ID, Label, Asset string }

// Install adds the routes to the server's options.
func (co CamerasOff) Install(o *Options) {
	o.Mounts = append(o.Mounts, co.mount)
	o.ShownPermissions = append(o.ShownPermissions, auth.Camera)
}

// mount has the routes that show something. What moves a camera and what keeps
// pictures of alarms is not there, as on a controller with no cameras.
func (co CamerasOff) mount(s *Server, mux *http.ServeMux) {
	a := &cameraAPI{s: s} // for mayView
	mux.HandleFunc("GET /api/cameras", func(w http.ResponseWriter, r *http.Request) {
		out := []cameraOffView{}
		for _, c := range co.Cameras {
			out = append(out, cameraOffView{ID: c.ID, Label: c.Label, Asset: c.Asset, View: a.mayView(r), Off: true, Reason: co.Reason})
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"cameras": out})
	})
	refuse := func(w http.ResponseWriter, r *http.Request) {
		code, msg := http.StatusNotFound, "no such camera"
		for _, c := range co.Cameras {
			if c.ID != r.PathValue("id") {
				continue
			}
			// journalled as the live view of a real camera that is refused, or
			// that cannot start
			if !a.mayView(r) {
				code, msg = http.StatusForbidden, noView
				if asksLive(r) {
					s.journalNoView(r, c.ID, c.Asset)
				}
				break
			}
			code, msg = http.StatusServiceUnavailable, "this camera is "+co.Reason
			if asksLive(r) {
				s.audit.record(audit.Entry{Action: "camera.view", Target: c.ID, User: s.principalOf(r), Source: audit.SourceHMI, Result: audit.ResultError,
					From: s.clientAddr(r), Session: s.sessionOfEntry(r), Detail: map[string]any{"event": "start", "asset": c.Asset, "error": msg}})
			}
			break
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, code, map[string]string{"error": msg})
	}
	mux.HandleFunc("GET /api/cameras/{id}/snapshot", refuse)
	mux.HandleFunc("GET /api/cameras/{id}/stream", refuse)
	mux.HandleFunc("GET /api/cameras/{id}/hls/{name}", refuse)
}

// cameraOffView is a cameraView of a camera that is off. It says nothing of
// what the camera could do, so a page asks for no picture.
type cameraOffView struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Asset  string `json:"asset"`
	View   bool   `json:"view"`
	Off    bool   `json:"off"`
	Reason string `json:"reason"`
}
