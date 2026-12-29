package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func forgetMainAddresses(t *testing.T) {
	t.Helper()
	reset := func() {
		mainAddresses.Lock()
		mainAddresses.hosts = map[string]bool{}
		mainAddresses.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func pageRequest(method, target, host string, headers ...string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return r
}

func TestMainListenerHearsOnlyItsOwnPages(t *testing.T) {
	forgetMainAddresses(t)
	h := ownPagesOnly("", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	const box, app = "box:1977", "/proxy/u/preview/save"
	for _, tc := range []struct {
		name string
		r    *http.Request
		want int
	}{
		{"own page", pageRequest("POST", "/api/session/new", box, "Origin", "http://box:1977"), 200},
		{"own page, browser says so", pageRequest("POST", "/api/session/new", "box", "Origin", "https://box:8443", "Sec-Fetch-Site", "same-origin"), 200},
		{"https without a port", pageRequest("POST", "/api/session/new", "box", "Origin", "https://box"), 200},
		{"proxy that rewrites Host", pageRequest("POST", "/api/session/new", "127.0.0.1:1977", "Origin", "https://box", "X-Forwarded-Host", "box"), 200},
		{"no browser", pageRequest("POST", "/mcp", box), 200},
		{"another port", pageRequest("POST", "/api/session/new", box, "Origin", "http://box:3000"), 403},
		{"another port, no Origin", pageRequest("POST", "/api/session/new", box, "Sec-Fetch-Site", "same-site"), 403},
		{"tunnel neighbour", pageRequest("POST", "/api/fork/x", "me.tunnel", "Origin", "https://23000.me.tunnel"), 403},
		{"sandboxed page", pageRequest("POST", "/api/fork/x", box, "Origin", "null"), 403},
		{"DELETE", pageRequest("DELETE", "/api/x", box, "Origin", "http://box:3000"), 403},
		{"websocket", pageRequest("GET", "/ws/x", box, "Origin", "http://box:3000", "Upgrade", "websocket"), 403},
		{"own websocket", pageRequest("GET", "/ws/x", box, "Origin", "http://box:1977", "Upgrade", "websocket"), 200},
		{"a link", pageRequest("GET", "/session/x", box, "Sec-Fetch-Site", "cross-site"), 200},
		{"app in Preview", pageRequest("POST", app, box, "Origin", "http://box:3000"), 200},
		{"Preview's controls", pageRequest("POST", "/proxy/u/preview/__agent-reverse-proxy-debug__/vhost-pin", box, "Origin", "http://box:3000"), 403},
		{"Preview's agent endpoint", pageRequest("POST", "/proxy/u/preview/mcp", box, "Origin", "http://box:3000"), 403},
		{"out of Preview", pageRequest("POST", "/proxy/u/preview/../agentchat/upload", box, "Origin", "http://box:3000"), 403},
		{"out of Preview, encoded", pageRequest("POST", "/proxy/u/preview/%2e%2e/agentchat/upload", box, "Origin", "http://box:3000"), 403},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, tc.r)
		if w.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, w.Code, tc.want)
		}
	}
}

func TestMainAddressIsLearnedFromALoginOnly(t *testing.T) {
	forgetMainAddresses(t)
	const secret = "s"
	h := ownPagesOnly(secret, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	ask := func(host string, cookie bool, headers ...string) {
		r := pageRequest("GET", "/", host, headers...)
		if cookie {
			r.AddCookie(authedCookie(secret))
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	ask("evil.example", false)
	ask("sub.example", true, "Origin", "http://other.example")
	ask("Box:443", true)
	for host, want := range map[string]bool{"evil.example": false, "sub.example": false, "box": true, "": false} {
		if isMainAddress(host) != want {
			t.Errorf("isMainAddress(%q) = %v", host, !want)
		}
	}
}

func TestPanePortsHearOnlySwesweAndThemselves(t *testing.T) {
	forgetMainAddresses(t)
	learnMainAddress(pageRequest("GET", "/", "box:1977"), "")
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	chat, preview := corsWrapper(ok), previewCORS(ok)
	const main, own, other = "http://box:1977", "http://box:24000", "http://box:3000"
	for _, tc := range []struct {
		name     string
		h        http.Handler
		r        *http.Request
		want     int
		readable bool
	}{
		{"chat, own page", chat, pageRequest("POST", "/upload", "box:24000", "Origin", own), 200, true},
		{"chat, swe-swe", chat, pageRequest("GET", "/", "box:24000", "Origin", main), 200, true},
		{"chat, another page reads", chat, pageRequest("GET", "/api/export", "box:24000", "Origin", other), 200, false},
		{"chat, another page writes", chat, pageRequest("POST", "/upload", "box:24000", "Origin", other), 403, false},
		{"chat, another page's websocket", chat, pageRequest("GET", "/ws", "box:24000", "Origin", other, "Upgrade", "websocket"), 403, false},
		{"chat, shown in a frame", chat, pageRequest("GET", "/", "box:24000", "Sec-Fetch-Site", "same-site"), 200, false},
		{"chat, preflight", chat, pageRequest("OPTIONS", "/upload", "box:24000", "Origin", other), 204, false},
		{"probe", chat, pageRequest("GET", "/__probe__", "box:24000", "Origin", other), 200, true},
		{"app, another app", preview, pageRequest("POST", "/save", "box:23000", "Origin", other), 200, true},
		{"app's websocket, another app", preview, pageRequest("GET", "/live", "box:23000", "Origin", other, "Upgrade", "websocket"), 200, true},
		{"pin, swe-swe", preview, pageRequest("POST", previewVhostPinPath, "box:23000", "Origin", main), 200, true},
		{"pin, another page", preview, pageRequest("POST", previewVhostPinPath, "box:23000", "Origin", other), 403, false},
		{"open, link on another page", preview, pageRequest("GET", "/__agent-reverse-proxy-debug__/open", "box:23000", "Sec-Fetch-Site", "cross-site"), 403, false},
		{"open, no browser", preview, pageRequest("GET", "/__agent-reverse-proxy-debug__/open", "box:23000"), 200, true},
		{"shell in a frame", preview, pageRequest("GET", "/__agent-reverse-proxy-debug__/shell", "box:23000", "Sec-Fetch-Site", "same-site"), 200, false},
		{"debug websocket, swe-swe", preview, pageRequest("GET", "/__agent-reverse-proxy-debug__/ui", "box:23000", "Origin", main, "Upgrade", "websocket"), 200, true},
		{"debug websocket, another page", preview, pageRequest("GET", "/__agent-reverse-proxy-debug__/ui", "box:23000", "Origin", other, "Upgrade", "websocket"), 403, false},
	} {
		w := httptest.NewRecorder()
		tc.h.ServeHTTP(w, tc.r)
		if w.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, w.Code, tc.want)
		}
		if got := w.Header().Get("Access-Control-Allow-Credentials") != ""; got != tc.readable {
			t.Errorf("%s: readable = %v, want %v", tc.name, got, tc.readable)
		}
	}
}

func TestChatProxyKeepsPagesFromTheAgentEndpoints(t *testing.T) {
	asked := ""
	up := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked = r.URL.Path }))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	for _, p := range []string{"/mcp", "/mcp/", "/mcp/orchestrator", "//mcp", "/x/../mcp"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", nil)
		r.URL.Path = p
		r.Header.Set("Origin", "http://"+r.Host)
		agentChatProxyHandler(target).ServeHTTP(w, r)
		if w.Code != 404 || asked != "" {
			t.Errorf("%s: %d, agent-chat was asked %q", p, w.Code, asked)
		}
	}
	agentChatProxyHandler(target).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/mcp", nil))
	if asked != "/mcp" {
		t.Error("a client that is not a page was refused")
	}
}

// A recorded message comes from anybody who was in the chat, and the replay
// page is on swe-swe's main address.
func TestReplayFiltersTheHTMLItRenders(t *testing.T) {
	js, err := agentChatDistFS.ReadFile("agent-chat-dist/app.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(js), "\nfunction renderMarkdown(")
	body, _, ok2 := strings.Cut(body, "\n}\n")
	if !ok || !ok2 || !strings.HasSuffix(body, "return sanitizeHTML(html);") {
		t.Error("renderMarkdown must return its HTML through sanitizeHTML")
	}
}
