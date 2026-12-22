package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHandlePreviewReadyAPI -- the Preview pane asks this whether the app is
// listening on the session's PORT, so it can reload itself when the app comes
// up. It cannot rely on the proxy's own "start your app" page doing that: a
// gateway in front may swap that page (status 502) for one of its own, which
// never reloads, and the pane's readiness probe gives up after 10 tries.
func TestHandlePreviewReadyAPI(t *testing.T) {
	const uuid = "preview-ready-test"

	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	upPort := ln.Addr().(*net.TCPAddr).Port
	defer ln.Close()

	ln2, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	downPort := ln2.Addr().(*net.TCPAddr).Port
	ln2.Close()

	get := func(path string) int {
		w := httptest.NewRecorder()
		handlePreviewReadyAPI(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}

	if code := get("/api/session/nope/preview-ready"); code != http.StatusNotFound {
		t.Errorf("unknown session: got %d, want 404", code)
	}

	registerTestSession(t, uuid, &Session{UUID: uuid, PreviewPort: downPort})
	if code := get("/api/session/" + uuid + "/preview-ready"); code != http.StatusServiceUnavailable {
		t.Errorf("app down: got %d, want 503", code)
	}

	registerTestSession(t, uuid, &Session{UUID: uuid, PreviewPort: upPort})
	if code := get("/api/session/" + uuid + "/preview-ready"); code != http.StatusOK {
		t.Errorf("app up: got %d, want 200", code)
	}
}

// TestLiveSessionsPreviewReady -- a homepage card offers its Preview link only
// while the session's app is listening, and never while it is being torn down.
func TestLiveSessionsPreviewReady(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	upPort := ln.Addr().(*net.TCPAddr).Port

	ln2, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	downPort := ln2.Addr().(*net.TCPAddr).Port
	ln2.Close()

	swapSessions(t, map[string]*Session{
		"up":     {UUID: "up", PreviewPort: upPort},
		"down":   {UUID: "down", PreviewPort: downPort},
		"ending": {UUID: "ending", PreviewPort: upPort, ending: true},
		"noport": {UUID: "noport"},
	})

	type entry struct {
		UUID             string `json:"uuid"`
		PreviewReady     bool   `json:"previewReady"`
		PreviewProxyPort int    `json:"previewProxyPort"`
	}
	get := func() map[string]entry {
		w := httptest.NewRecorder()
		handleLiveSessionsAPI(w, httptest.NewRequest(http.MethodGet, "/api/sessions/live", nil))
		var resp struct {
			Sessions []entry `json:"sessions"`
		}
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		got := map[string]entry{}
		for _, s := range resp.Sessions {
			got[s.UUID] = s
		}
		return got
	}

	got := get()
	for uuid, want := range map[string]bool{"up": true, "down": false, "ending": false, "noport": false} {
		if e, ok := got[uuid]; !ok || e.PreviewReady != want {
			t.Errorf("%s: listed=%v previewReady=%v, want listed and %v", uuid, ok, e.PreviewReady, want)
		}
	}
	if p := got["up"].PreviewProxyPort; p != previewProxyPort(upPort) {
		t.Errorf("previewProxyPort = %d, want %d", p, previewProxyPort(upPort))
	}

	defer func(v bool) { singlePortMode = v }(singlePortMode)
	singlePortMode = true
	if p := get()["up"].PreviewProxyPort; p != 0 {
		t.Errorf("single-port mode advertised previewProxyPort %d, want none", p)
	}
}
