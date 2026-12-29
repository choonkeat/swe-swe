package main

import (
	"fmt"
	"html/template"
	"log"
	"mime"
	"net/http"
	"strings"
)

// The user is logged in on the main address, so a page there can act as them.
// Pages of a teammate's session come from another machine and are only shown on
// the panes' own addresses. On the main address the same paths give data to
// our own pages, which wait there for a pane to be ready, and WebSockets.

// serveTeamData answers a request on the main address for something of a
// joined session. name is the owner's machine.
func (j *joinedSession) serveTeamData(w http.ResponseWriter, r *http.Request, name string) {
	if strings.HasPrefix(r.URL.Path, "/proxy/") && opensAPage(r) {
		serveNoTeamPage(w, name)
		return
	}
	j.forward(&dataOnlyWriter{ResponseWriter: w}, r)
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

func serveNoTeamPage(w http.ResponseWriter, name string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	stampSameOriginFraming(h)
	h.Add("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	if _, err := fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Not shown here</title>
  <style>
    :root { color-scheme: light dark; }
    body { font: 16px/1.5 system-ui, sans-serif; max-width: 32em; margin: 3em auto; padding: 0 1em; }
  </style>
</head>
<body>
  <h1>Only the terminals work here</h1>
  <p>This page comes from <strong>%s</strong>. To keep your login safe, swe-swe shows pages from another machine only on an address of their own.</p>
  <p>Your browser can reach just one address of this swe-swe, so Preview, Agent Chat, Files and Agent View of a teammate's session are not shown. Your own sessions are not affected.</p>
</body>
</html>`, template.HTMLEscapeString(name)); err != nil {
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
