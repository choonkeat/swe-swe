package main

import (
	"html/template"
	"log"
	"mime"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// The user is logged in on the main address, so a page there can act as them.
// Pages of a teammate's session come from another machine and are only shown on
// the panes' own addresses. On the main address the same paths give data to
// our own pages, which wait there for a pane to be ready, and WebSockets.
//
// Where a browser reaches only the main address, the user may let one session's
// pages through anyway, knowing what that means: joinedSession.trusted.

// serveTeamData answers a request on the main address for something of a
// joined session. name is the owner's machine.
func (j *joinedSession) serveTeamData(w http.ResponseWriter, r *http.Request, name string) {
	if strings.HasPrefix(r.URL.Path, "/proxy/") {
		if j.trusted.Load() {
			j.forward(&sameOriginFrameWriter{ResponseWriter: w}, r)
			return
		}
		if opensAPage(r) {
			j.serveNoTeamPage(w, r, name)
			return
		}
	}
	j.forward(&dataOnlyWriter{ResponseWriter: w}, r)
}

// handleTrust is POST /api/session/{uuid}/trust-pages, from the button on the
// page of serveNoTeamPage. ownPagesOnly has made sure it is a page of ours.
func (j *joinedSession) handleTrust(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if j.panesReached.Load() {
		http.Error(w, "the panes of this session can be reached on their own addresses", http.StatusConflict)
		return
	}
	j.trusted.Store(true)
	log.Printf("team portal: the user lets pages of session %s of %q act on this machine", j.info.UUID, name)
	w.WriteHeader(http.StatusNoContent)
}

// noteReached remembers that a browser got to a pane's own address: this is no
// setup with one address, so there is nothing to let through on the main one.
func (j *joinedSession) noteReached(r *http.Request) {
	if sentByPage(r) {
		j.panesReached.Store(true)
	}
}

// opensAPage is true when the browser would show the answer. It only decides
// who gets the explanation: an answer that slips past it is still no page.
func opensAPage(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "iframe", "frame", "embed", "object":
		return true
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

var noTeamPage = template.Must(template.ParseFS(pageTemplatesFS, "page-templates/team-page-blocked.html"))

func (j *joinedSession) serveNoTeamPage(w http.ResponseWriter, r *http.Request, name string) {
	d := struct {
		Theme, Box, TrustURL, Nonce string
		SinglePort                  bool // or else something blocks the other ports
	}{Theme: "dark", Box: name, Nonce: uuid.NewString(), SinglePort: singlePortMode}
	if c, err := r.Cookie("swe-swe-theme"); err == nil && c.Value == "light" {
		d.Theme = "light"
	}
	if !j.panesReached.Load() {
		d.TrustURL = "/api/session/" + j.info.UUID + "/trust-pages"
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	stampSameOriginFraming(h)
	h.Add("Content-Security-Policy", "default-src 'none'; style-src 'self'; connect-src 'self'; script-src 'nonce-"+d.Nonce+"'")
	if err := noTeamPage.Execute(w, d); err != nil {
		log.Printf("team portal: sending the explanation failed: %v", err)
	}
}

// dataOnlyWriter lets an answer from another machine through as data: whatever
// it says it is, no browser runs it, and of its headers only these are kept.
type dataOnlyWriter struct {
	http.ResponseWriter
	wrote bool
}

var dataOnlyHeaders = map[string]bool{
	"Content-Length": true, "Content-Range": true, "Accept-Ranges": true, "Content-Encoding": true,
	"Last-Modified": true, "Etag": true, "Cache-Control": true, "Retry-After": true,
	"X-Agent-Reverse-Proxy": true, // our pages wait for it
}

func (w *dataOnlyWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 || w.wrote {
		return // early hints are headers too; a WebSocket does not come this way
	}
	w.wrote = true
	h := w.Header()
	contentType := "text/plain; charset=utf-8"
	if t, _, err := mime.ParseMediaType(h.Get("Content-Type")); err == nil && t == "application/json" {
		contentType = t
	}
	for k := range h {
		if !dataOnlyHeaders[k] {
			delete(h, k)
		}
	}
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.ResponseWriter.WriteHeader(code)
}

func (w *dataOnlyWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

func (w *dataOnlyWriter) Flush() {
	w.WriteHeader(http.StatusOK)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets the proxy take over the connection for a WebSocket.
func (w *dataOnlyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
