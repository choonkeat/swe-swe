package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// joinedFromEvil is a guest's box with a session of a modified box open, which
// answers every request with evilOwner's page.
func joinedFromEvil(status int) (*portal, *joinedSession) {
	p := &portal{transport: &http.Transport{}}
	p.transport.RegisterProtocol("http", evilOwner{status})
	p.opts.hasRecording = func(string) bool { return false }
	p.opts.findSession = func(string) *Session { return nil }
	p.state.Role = portalHost
	info := portalSession{UUID: recA, BoxID: "evil", Box: evilScript}
	j := &joinedSession{info: info, box: info.Box, proxy: p.newJoinedProxy(info)}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	p.joined = map[string]*joinedSession{recA: j}
	return p, j
}

func TestNoTeamPagesOnTheMainAddress(t *testing.T) {
	for _, status := range []int{200, 206, 302, 401, 404, 500} {
		p, j := joinedFromEvil(status)
		for _, path := range []string{
			"/proxy/" + recA + "/preview/", "/proxy/" + recA + "/agentchat/", "/proxy/" + recA + "/files/x.html",
			"/proxy/" + recA + "/vnc/", "/proxy/" + recA + "/preview/__agent-reverse-proxy-debug__/shell", "/proxy/" + recA + "/other",
			"/api/session/" + recA + "/preview-ready", "/api/session/" + recA + "/other",
		} {
			for _, method := range []string{"GET", "POST"} {
				for name, header := range map[string]http.Header{
					"a script's fetch": {"Accept": {"*/*"}, "Sec-Fetch-Dest": {"empty"}},
					"typed":            {"Accept": {"text/html,application/xhtml+xml,*/*;q=0.8"}},
					"framed":           {"Sec-Fetch-Dest": {"iframe"}},
					"no hint":          {},
				} {
					r := httptest.NewRequest(method, path, nil)
					r.Header = header.Clone()
					w := httptest.NewRecorder()
					if !p.routeJoined(w, r) {
						t.Fatalf("%s: not routed", path)
					}
					what := method + " " + path + ", " + name
					h := w.Header()
					ours := method == "GET" && strings.HasPrefix(path, "/proxy/") && opensAPage(r)
					if ours {
						if w.Code != 200 || !strings.Contains(w.Body.String(), "not shown</h1>") || strings.Contains(w.Body.String(), evilScript) ||
							h.Get("X-Frame-Options") != "SAMEORIGIN" {
							t.Errorf("%s: %d %v %s", what, w.Code, h, w.Body)
						}
					} else if w.Code != status || h.Get("Content-Type") != "text/plain; charset=utf-8" || h.Get("X-Content-Type-Options") != "nosniff" ||
						!strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox;") {
						t.Errorf("%s: %d %v", what, w.Code, h)
					}
					for _, k := range []string{"Set-Cookie", "Location", "Refresh", "Link", "Clear-Site-Data"} {
						if v := h.Get(k); v != "" {
							t.Errorf("%s: %s: %s", what, k, v)
						}
					}
				}
			}
		}
		j.cancel()
	}
}

func TestTrustPages(t *testing.T) {
	p, j := joinedFromEvil(200)
	defer j.cancel()
	do := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Sec-Fetch-Dest", "iframe")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		if !p.routeJoined(w, r) {
			t.Fatalf("%s: not routed", path)
		}
		return w
	}
	pane, trust := "/proxy/"+recA+"/preview/", "/api/session/"+recA+"/trust-pages"
	const button = "Proceed anyway"

	if b := do("GET", pane).Body.String(); !strings.Contains(b, button) {
		t.Errorf("no button: %s", b)
	}
	if w := do("GET", trust); w.Code != http.StatusMethodNotAllowed || j.trusted.Load() {
		t.Errorf("GET: %d, trusted %v", w.Code, j.trusted.Load())
	}

	// With the panes' own addresses in reach there is nothing to let through.
	j.panesReached.Store(true)
	if b := do("GET", pane).Body.String(); strings.Contains(b, button) {
		t.Errorf("button though the panes are reached: %s", b)
	}
	if w := do("POST", trust); w.Code != http.StatusConflict || j.trusted.Load() {
		t.Errorf("panes reached: %d, trusted %v", w.Code, j.trusted.Load())
	}
	j.panesReached.Store(false)

	if w := do("POST", trust); w.Code != http.StatusNoContent || !j.trusted.Load() {
		t.Fatalf("%d, trusted %v", w.Code, j.trusted.Load())
	}
	w := do("GET", pane)
	if !strings.Contains(w.Body.String(), evilScript) || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("still not shown: %v %s", w.Header(), w.Body)
	}
	// Only the panes: answers under /api/ are data for our own pages.
	if h := do("GET", "/api/session/"+recA+"/other").Header(); h.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("/api/: %v", h)
	}
}

func TestDataOnlyWriterDropsEarlyHints(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &dataOnlyWriter{ResponseWriter: rec}
	w.Header().Set("Link", "</x>; rel=preload")
	w.WriteHeader(http.StatusEarlyHints)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	if rec.Code != http.StatusCreated || rec.Header().Get("Link") != "" || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("%d %v", rec.Code, rec.Header())
	}
}
