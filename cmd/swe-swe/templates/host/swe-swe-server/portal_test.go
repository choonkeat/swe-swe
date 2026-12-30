package main

// Two or more portals in one process, talking over real HTTP servers wrapped in
// the real login check.

import (
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const portalTestPassword = "login-password"

// fastPortalOptions shortens every wait and gives the portal its own limiter.
func fastPortalOptions() portalOptions {
	o := defaultPortalOptions()
	o.retryMin, o.retryMax = 5*time.Millisecond, 20*time.Millisecond
	o.refreshEvery = 5 * time.Millisecond
	o.limiter = &authRateLimiter{attempts: map[string][]time.Time{}}
	// recordingsDir is swapped by many tests; see readsRecordings.
	o.listRecordings = func(*portal) []portalRecording { return nil }
	return o
}

func openTestPortal(t *testing.T, path string, opts portalOptions) *portal {
	t.Helper()
	p := openPortal(path, opts)
	t.Cleanup(func() { p.leave() })
	return p
}

func newTestPortal(t *testing.T, tweak ...func(*portalOptions)) *portal {
	t.Helper()
	opts := fastPortalOptions()
	for _, f := range tweak {
		f(&opts)
	}
	return openTestPortal(t, filepath.Join(t.TempDir(), "portal", "state.json"), opts)
}

// portalTestMux routes as main() does, behind the login check.
func portalTestMux(p *portal) http.Handler {
	return authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.route(w, r) {
			io.WriteString(w, "page")
		}
	}), portalTestPassword)
}

func hostTestPortal(t *testing.T, name string, tweak ...func(*portalOptions)) (*portal, *httptest.Server) {
	t.Helper()
	p := newTestPortal(t, tweak...)
	srv := httptest.NewServer(portalTestMux(p))
	t.Cleanup(srv.Close)
	if err := p.host(srv.URL, name); err != nil {
		t.Fatal(err)
	}
	return p, srv
}

func joinTestPortal(t *testing.T, p *portal, link, name string) {
	t.Helper()
	address, key, err := parsePortalJoinLink(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.join(address, key, name); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func boxNames(p *portal) string {
	var names []string
	for _, b := range p.status().Boxes {
		names = append(names, b.Name)
	}
	return strings.Join(names, ",")
}

func dropLinks(p *portal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.links {
		go l.mux.close()
	}
}

func TestPortalJoinDropReconnect(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann, ben := newTestPortal(t), newTestPortal(t)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	joinTestPortal(t, ben, host.status().JoinLink, "Ben")
	eventually(t, "both boxes listed", func() bool { return boxNames(host) == "Ann,Ben" })
	eventually(t, "Ann sees the host", func() bool { return boxNames(ann) == "Hub" })
	st := ann.status()
	if st.Status != portalConnected || st.JoinLink != "" || st.Hostname != host.status().Hostname {
		t.Errorf("member status = %+v", st)
	}
	if b := host.status().Boxes[0]; b.Version != Version || b.Protocol != portalProtocol || b.BoxID == "" {
		t.Errorf("introduction = %+v", b)
	}

	before := host.status().Boxes[0].Since
	dropLinks(host)
	eventually(t, "Ann reconnects by herself", func() bool {
		b := host.status().Boxes
		return len(b) == 2 && b[0].Since.After(before)
	})

	if err := ben.leave(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ben is gone", func() bool { return boxNames(host) == "Ann" })
	if st := ben.status(); st.Role != portalOff || st.Address != "" {
		t.Errorf("after leaving: %+v", st)
	}
}

// A new name reaches everyone over the links that are already up.
func TestPortalRenameKeepsLinks(t *testing.T) {
	var hub, ann, ben fakeShared
	host, _ := hostTestPortal(t, "Hub", hub.opt)
	a, b := newTestPortal(t, ann.opt), newTestPortal(t, ben.opt)
	hub.set("h1")
	ann.set("a1")
	joinTestPortal(t, a, host.status().JoinLink, "Ann")
	joinTestPortal(t, b, host.status().JoinLink, "Ben")
	eventually(t, "all listed", func() bool { return teamList(b) == "Ann:a1 Hub:h1" && boxNames(host) == "Ann,Ben" })
	before := host.status().Boxes
	hubSince := a.status().Boxes[0].Since

	for _, r := range []struct {
		p    *portal
		name string
	}{{a, "Ann's laptop"}, {host, "Office"}} {
		if err := r.p.rename(r.name); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "new names everywhere", func() bool {
		return teamList(b) == "Ann's laptop:a1 Office:h1" && teamList(host) == "Ann's laptop:a1" &&
			teamList(a) == "Office:h1" && boxNames(host) == "Ann's laptop,Ben" && boxNames(a) == "Office"
	})
	for i, box := range host.status().Boxes {
		if !box.Since.Equal(before[i].Since) || box.BoxID != before[i].BoxID {
			t.Errorf("%s was disconnected", box.Name)
		}
	}
	if !a.status().Boxes[0].Since.Equal(hubSince) {
		t.Error("renaming the host disconnected Ann")
	}

	dropLinks(host)
	eventually(t, "reconnected", func() bool {
		now := host.status().Boxes
		return len(now) == 2 && now[0].Since.After(before[0].Since)
	})
	if got := boxNames(host); got != "Ann's laptop,Ben" {
		t.Errorf("after reconnecting: %s", got)
	}
	if st, err := loadPortalState(a.path); err != nil || st.Name != "Ann's laptop" {
		t.Errorf("saved: %+v %v", st, err)
	}
}

// A box that predates renaming sends no name with its list.
func TestPortalListWithoutNameKeepsTheIntroduction(t *testing.T) {
	p := newTestPortal(t)
	l := &portalLink{peer: portalPeer{BoxID: "b", Name: "Old"}}
	p.receive(l, tunnelControl{Op: "sessions"})
	if l.peer.Name != "Old" {
		t.Errorf("name = %q", l.peer.Name)
	}
	p.receive(l, tunnelControl{Op: "sessions", Name: "New\n"})
	if l.peer.Name != "New" {
		t.Errorf("name = %q", l.peer.Name)
	}
}

func TestPortalLostLinkIsToldInPlainWords(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t, func(o *portalOptions) { o.retryMin, o.retryMax = time.Minute, time.Minute })
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" && boxNames(ann) == "Hub" })
	dropLinks(host)
	eventually(t, "Ann notices", func() bool { return ann.status().Status == portalReconnecting })
	if got := ann.status().Error; got != "the connection was lost" {
		t.Errorf("Ann is told %q", got)
	}
}

func TestPortalSurvivesHostRestart(t *testing.T) {
	host := newTestPortal(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	srv := &http.Server{Handler: portalTestMux(host)}
	go srv.Serve(ln)
	host.host("http://"+addr, "Hub")
	ann := newTestPortal(t)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" })

	srv.Close()
	dropLinks(host)
	eventually(t, "Ann notices", func() bool { return ann.status().Status == portalReconnecting })
	if ann.status().Error == "" || len(ann.status().Boxes) != 0 {
		t.Errorf("while the host is away: %+v", ann.status())
	}

	// A new server process: same file, same address.
	host2 := openTestPortal(t, host.path, fastPortalOptions())
	ln, err = net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &http.Server{Handler: portalTestMux(host2)}
	go srv2.Serve(ln)
	t.Cleanup(func() { srv2.Close() })
	eventually(t, "Ann is back", func() bool {
		return boxNames(host2) == "Ann" && ann.status().Status == portalConnected
	})

	// And a joined box that restarts connects again from its file.
	ann2 := openTestPortal(t, ann.path, fastPortalOptions())
	eventually(t, "restarted Ann connects", func() bool { return ann2.status().Status == portalConnected })
}

func TestPortalSameBoxReplacesOldLink(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	key, identity := host.state.Key, portalIdentity("ann", "")
	dial := func() *portalConn {
		ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(host.state.Address, "http")+portalConnectPath,
			http.Header{"Authorization": {"Bearer " + key}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		c := newPortalConn(ws, 5*time.Second)
		if _, err := c.handshake(portalPeer{BoxID: portalBoxID(identity), Name: "Ann", Protocol: portalProtocol},
			signPortalChallenge(identity, resp.Header.Get(portalChallengeHeader))); err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := dial()
	eventually(t, "first link", func() bool { return boxNames(host) == "Ann" })
	since := host.status().Boxes[0].Since
	dial()
	for { // session lists may still arrive before the end
		if _, _, err := first.ReadMessage(); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Error("the first link is still open")
			}
			break
		}
	}
	eventually(t, "second link takes over", func() bool {
		b := host.status().Boxes
		return len(b) == 1 && b[0].Since.After(since)
	})
	time.Sleep(20 * time.Millisecond) // the first link's cleanup must not remove the second
	if got := boxNames(host); got != "Ann" {
		t.Errorf("boxes = %q", got)
	}
}

// captureLog is what the server logged during the test.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var sb strings.Builder
	old := log.Writer()
	log.SetOutput(writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return sb.Write(b)
	}))
	t.Cleanup(func() { log.SetOutput(old) })
	return func() string { mu.Lock(); defer mu.Unlock(); return sb.String() }
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestPortalConnectRefusals(t *testing.T) {
	logged := captureLog(t)
	host, srv := hostTestPortal(t, "Hub")
	get := func(path, auth string) *http.Response {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	for name, auth := range map[string]string{
		"no key":         "",
		"wrong key":      "Bearer " + newPortalKey(),
		"login password": "Bearer " + portalTestPassword,
		"empty key":      "Bearer ",
	} {
		if resp := get(portalConnectPath, auth); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %s", name, resp.Status)
		}
	}
	// Only the exact path skips the login page, even with the right key.
	for _, path := range []string{"/swe-swe-portal/connectX", "/swe-swe-portal/", "/swe-swe-portal", portalConnectPath + "/", "/api/portal", "/"} {
		resp := get(path, "Bearer "+host.state.Key)
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/swe-swe-auth/login") {
			t.Errorf("%s: %s, want the login page", path, resp.Status)
		}
	}

	// The team key is not a login.
	form := url.Values{"password": {host.state.Key}}
	req := httptest.NewRequest("POST", "/swe-swe-auth/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	authLoginPostHandler(rec, req, portalTestPassword)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("logging in with the team key: %d", rec.Code)
	}

	// Guessing is limited, without locking anyone out of the login page.
	for i := 0; i < authRateLimitMax; i++ {
		get(portalConnectPath, "Bearer nope")
	}
	if resp := get(portalConnectPath, "Bearer nope"); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("after many wrong keys: %s", resp.Status)
	}
	if !host.opts.limiter.allow("127.0.0.1") {
		t.Error("wrong team keys used up the login page's attempts")
	}
	if strings.Contains(logged(), host.state.Key) {
		t.Error("the team key was logged")
	}
}

func TestPortalOffIsNotThere(t *testing.T) {
	p := newTestPortal(t)
	rec := httptest.NewRecorder()
	portalTestMux(p).ServeHTTP(rec, httptest.NewRequest("GET", portalConnectPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("connect with no portal: %d, want 404", rec.Code)
	}
	if p.member != nil {
		t.Error("a box with no portal dials out")
	}
	p.leave()
	if m, _ := filepath.Glob(filepath.Dir(p.path) + "/*"); len(m) != 0 {
		t.Errorf("a box with no portal wrote %v", m)
	}
}

func TestPortalWrongKeyStopsRetrying(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" })

	// A new link shuts out everyone with the old one.
	old := host.status().JoinLink
	if err := host.regenerate(); err != nil {
		t.Fatal(err)
	}
	if host.status().JoinLink == old {
		t.Error("regenerating kept the old key")
	}
	eventually(t, "Ann is refused", func() bool { return ann.status().Status == portalWrongKey })
	if ann.status().Error == "" {
		t.Error("no explanation for the user")
	}
	attempts := func() int {
		host.opts.limiter.mu.Lock()
		defer host.opts.limiter.mu.Unlock()
		return len(host.opts.limiter.attempts["portal:127.0.0.1"])
	}
	n := attempts()
	time.Sleep(10 * ann.opts.retryMax)
	if attempts() != n {
		t.Error("still retrying a key that can never work")
	}
}

// The link only changes when someone asks for a new one.
func TestPortalLinkStaysTheSame(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t)
	link := host.status().JoinLink
	joinTestPortal(t, ann, link, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" })
	since := host.status().Boxes[0].Since

	// Saving the host settings again does not even interrupt anyone.
	if err := host.host(host.state.Address, "Hub 2"); err != nil {
		t.Fatal(err)
	}
	if st := host.status(); st.JoinLink != link || len(st.Boxes) != 1 || !st.Boxes[0].Since.Equal(since) {
		t.Errorf("hosting again: %+v", st)
	}

	// Stop hosting, join someone else, restart, host again: same link, and Ann
	// comes back by herself.
	address := host.state.Address
	if err := host.leave(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ann waits", func() bool { return ann.status().Status == portalReconnecting })
	other, _ := hostTestPortal(t, "Other")
	joinTestPortal(t, host, other.status().JoinLink, "")
	if st, err := loadPortalState(host.path); err != nil || portalJoinLink(address, st.HostKey) != link {
		t.Errorf("the link was not kept on disk: %v", err)
	}
	if err := host.host(address, ""); err != nil {
		t.Fatal(err)
	}
	if got := host.status().JoinLink; got != link {
		t.Errorf("the link changed after a pause")
	}
	eventually(t, "Ann is back", func() bool { return boxNames(host) == "Ann" })
}

func TestPortalMemberExplainsProblems(t *testing.T) {
	reply := func(code int, header, body string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if header != "" {
				w.Header().Set("Location", header)
			}
			w.WriteHeader(code)
			io.WriteString(w, body)
		})
	}
	for name, tc := range map[string]struct {
		handler http.Handler
		tls     bool
		want    string
	}{
		"not hosting":         {handler: reply(404, "", ""), want: "not hosting a team portal"},
		"older swe-swe":       {handler: reply(302, "/swe-swe-auth/login", ""), want: "newer swe-swe"},
		"Traefik login check": {handler: reply(401, "", "<html>Log in</html>"), want: "newer swe-swe"},
		"untrusted cert":      {handler: reply(200, "", ""), tls: true, want: "does not trust the host's certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(tc.handler)
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			if tc.tls {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			ann := newTestPortal(t)
			joinTestPortal(t, ann, portalJoinLink(srv.URL, newPortalKey()), "Ann")
			eventually(t, tc.want, func() bool {
				st := ann.status()
				return st.Status == portalReconnecting && strings.Contains(st.Error, tc.want)
			})
		})
	}
}

func TestPortalMemberUsesHTTPProxy(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	var viaProxy atomic.Int32
	// Forwards CONNECT, which is how a WebSocket goes through a proxy.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			(&httputil.ReverseProxy{Director: func(*http.Request) {}}).ServeHTTP(w, r)
			return
		}
		viaProxy.Add(1)
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		down, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			up.Close()
			return
		}
		tunnelPipe(up, down)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	ann := newTestPortal(t, func(o *portalOptions) { o.proxy = http.ProxyURL(proxyURL) })
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins through the proxy", func() bool { return boxNames(host) == "Ann" })
	if viaProxy.Load() == 0 {
		t.Error("the proxy was bypassed")
	}
	ann.leave()
}

func TestPortalPingKeepsQuietLinkAlive(t *testing.T) {
	quick := func(o *portalOptions) { o.pingEvery, o.deadAfter = 50*time.Millisecond, 500*time.Millisecond }
	host, _ := hostTestPortal(t, "Hub", quick)
	ann := newTestPortal(t, quick)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" && boxNames(ann) == "Hub" })
	since := host.status().Boxes[0].Since
	time.Sleep(3 * ann.opts.deadAfter)
	if b := host.status().Boxes; len(b) != 1 || !b[0].Since.Equal(since) {
		t.Errorf("a quiet link was dropped: %+v", b)
	}

	// A box that goes silent is noticed.
	ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(host.state.Address, "http")+portalConnectPath,
		http.Header{"Authorization": {"Bearer " + host.state.Key}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	identity := portalIdentity("silent", "")
	proof := signPortalChallenge(identity, resp.Header.Get(portalChallengeHeader))
	if _, err := newPortalConn(ws, time.Minute).handshake(portalPeer{BoxID: portalBoxID(identity), Name: "Silent", Protocol: portalProtocol}, proof); err != nil {
		t.Fatal(err)
	}
	eventually(t, "silent box listed", func() bool { return boxNames(host) == "Ann,Silent" })
	eventually(t, "silent box dropped", func() bool { return boxNames(host) == "Ann" })
}

func TestPortalLinkCarriesStreams(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(ann) == "Hub" })
	_, _, l := ann.member.snapshot()
	s, err := l.mux.openTarget("anything")
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is shared yet, so the far end refuses rather than hangs.
	if _, err := s.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("read = %v, want EOF", err)
	}
}

func TestPortalAPI(t *testing.T) {
	t.Setenv("SWE_SWE_PASSWORD", portalTestPassword)
	p := newTestPortal(t)
	h := portalTestMux(p)
	call := func(method, path, body, cookie string) (int, portalStatus, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: authCookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var st portalStatus
		raw := rec.Body.String()
		json.Unmarshal([]byte(raw), &st)
		return rec.Code, st, raw
	}
	user := authSignCookie(portalTestPassword)
	guest := oldGuestCookie(portalTestPassword, "sess-1")

	if code, st, _ := call("GET", "/api/portal", "", user); code != 200 || st.Role != portalOff || st.JoinLink != "" {
		t.Errorf("fresh box: %d %+v", code, st)
	}
	code, st, _ := call("POST", "/api/portal/host", `{"address":"team.example.com","name":"Hub"}`, user)
	if code != 200 || st.Role != portalHost || st.Hostname != "team.example.com" || st.Name != "Hub" ||
		!strings.HasPrefix(st.JoinLink, "https://team.example.com"+portalConnectPath+"#") {
		t.Fatalf("host: %d %+v", code, st)
	}
	key := p.state.Key

	for _, path := range []string{"/api/portal", "/api/portal/host", "/api/portal/join", "/api/portal/name", "/api/portal/leave", "/api/portal/regenerate"} {
		for _, method := range []string{"GET", "POST"} {
			if code, _, raw := call(method, path, `{}`, guest); code != http.StatusFound || strings.Contains(raw, key) {
				t.Errorf("old guest cookie %s %s: %d %s", method, path, code, raw)
			}
			if code, _, _ := call(method, path, `{}`, ""); code != http.StatusFound {
				t.Errorf("not logged in, %s %s: %d", method, path, code)
			}
		}
	}

	for _, bad := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/api/portal/host", "", 405},
		{"POST", "/api/portal", "{}", 405},
		{"POST", "/api/portal/host", "nope", 400},
		{"POST", "/api/portal/host", `{"address":""}`, 400},
		{"POST", "/api/portal/join", `{"link":"https://x.example"}`, 400},
		{"POST", "/api/portal/join", `{"link":"` + st.JoinLink + `"}`, 400}, // its own link
		{"POST", "/api/portal/other", "{}", 404},
		{"GET", "/api/portal/name", "", 405},
		{"POST", "/api/portal/name", `{"name":" "}`, 400},
	} {
		if code, _, raw := call(bad.method, bad.path, bad.body, user); code != bad.code || !strings.Contains(raw, `"error"`) {
			t.Errorf("%s %s %s: %d %s", bad.method, bad.path, bad.body, code, raw)
		}
	}
	if p.state.Role != portalHost || p.state.Key != key {
		t.Error("a refused request changed the settings")
	}

	if code, st, _ := call("POST", "/api/portal/name", `{"name":"Hub 2"}`, user); code != 200 || st.Name != "Hub 2" || st.Role != portalHost {
		t.Errorf("rename: %d %+v", code, st)
	}
	call("POST", "/api/portal/name", `{"name":"Hub"}`, user)

	oldLink := st.JoinLink
	if code, st, _ := call("POST", "/api/portal/regenerate", "", user); code != 200 || st.Role != portalHost || st.JoinLink == oldLink || st.JoinLink == "" {
		t.Errorf("regenerate: %d %+v", code, st)
	}
	if code, st, _ := call("POST", "/api/portal/leave", "", user); code != 200 || st.Role != portalOff || st.JoinLink != "" {
		t.Errorf("leave: %d %+v", code, st)
	}
	if code, _, _ := call("POST", "/api/portal/name", `{"name":"x"}`, user); code != http.StatusConflict {
		t.Errorf("rename with no portal: %d", code)
	}
	if code, _, _ := call("POST", "/api/portal/regenerate", "", user); code != http.StatusConflict {
		t.Errorf("regenerate while not hosting: %d", code)
	}
	other, _ := hostTestPortal(t, "Other")
	code, st, _ = call("POST", "/api/portal/join", `{"link":"`+other.status().JoinLink+`"}`, user)
	if code != 200 || st.Role != portalMember || st.Name != "Hub" {
		t.Errorf("join: %d %+v", code, st)
	}
	eventually(t, "joined through the API", func() bool { return boxNames(other) == "Hub" })
	if _, _, raw := call("GET", "/api/portal", "", user); strings.Contains(raw, other.state.Key) {
		t.Error("a joined box repeats the team key")
	}
}
