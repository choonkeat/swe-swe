package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Up to v2.46.0 a session could be shared by link and password. The guest got a
// cookie for that one session, "timestamp|session|signature", good for 7 days.
// Link sharing is gone; these tests keep those cookies, and the old links, from
// letting anybody in.

// oldGuestCookie is such a cookie, as those servers signed it.
func oldGuestCookie(secret, sessionUUID string) string {
	signed := fmt.Sprintf("%d", time.Now().Unix()) + authCookieDelimiter + sessionUUID
	return signed + authCookieDelimiter + authComputeHMAC(signed, secret)
}

// registerTestSession inserts sess into the global registry under uuid and
// removes it when the test ends.
func registerTestSession(t *testing.T, uuid string, sess *Session) {
	t.Helper()
	sess.UUID = uuid
	sessionsMu.Lock()
	sessions[uuid] = sess
	sessionsMu.Unlock()
	t.Cleanup(func() {
		sessionsMu.Lock()
		delete(sessions, uuid)
		sessionsMu.Unlock()
	})
}

func TestOldGuestCookieIsNoLogin(t *testing.T) {
	const secret = "master"
	const id = "guest-1"
	registerTestSession(t, id, &Session{Assistant: "claude"})

	old := oldGuestCookie(secret, id)
	parts := strings.Split(old, authCookieDelimiter)
	timestamp, signature := parts[0], parts[2]
	bad := map[string]string{
		"as issued":            old,
		"without its session":  timestamp + "|" + signature,
		"empty session":        oldGuestCookie(secret, ""),
		"session moved":        id + "|" + timestamp + "|" + signature,
		"escaped delimiter":    timestamp + "%7C" + id + "|" + signature,
		"only the signed part": timestamp + "|" + id,
		"no cookie":            "",
	}
	// A cookie as an earlier server signed it for a full login, spelled out
	// here so that a changed format fails and does not log everybody out.
	day := fmt.Sprintf("%d", time.Now().Add(-24*time.Hour).Unix())
	good := map[string]string{
		"new":            authSignCookie(secret),
		"from yesterday": day + "|" + authComputeHMAC(day, secret),
	}

	reached := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	ask := func(h http.Handler, path, cookie string) int {
		reached = false
		r := httptest.NewRequest("GET", path, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: authCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	verify := func(uri, cookie string) int {
		r := httptest.NewRequest("GET", "/swe-swe-auth/verify", nil)
		r.Header.Set("X-Forwarded-Uri", uri)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: authCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		authVerifyHandler(secret)(w, r)
		return w.Code
	}

	site := authMiddleware(inner, secret)
	port := requireAuthCookie(secret, inner)
	paths := []string{
		"/", "/session/" + id, "/session/other", "/ws/" + id, "/ws/other",
		"/proxy/" + id + "/preview/", "/proxy/" + id + "/agentchat/", "/proxy/" + id + "/vnc/", "/proxy/" + id + "/files/", "/proxy/starter/agentchat/",
		"/api/session/new", "/api/session/" + id + "/end", "/api/session/" + id + "/aside", "/api/session/" + id + "/share",
		"/api/fork/" + id, "/api/worktrees", "/api/worktree/check", "/api/repos", "/api/repo/prepare", "/api/repo/branches",
		"/api/server/shutdown", "/api/server/reboot", "/api/server/tunnel", "/api/server/env",
		"/api/homepage/assistant", "/api/homepage/assistant/input", "/api/homepage/assistant/complete",
		"/api/portal", "/api/portal/share", "/recording/" + id, "/api/recording/" + id, "/terminal-ui.js",
	}
	for name, cookie := range bad {
		if authVerifyCookie(cookie, secret) {
			t.Errorf("%s: verifies", name)
		}
		for _, path := range paths {
			if code := ask(site, path, cookie); code != http.StatusFound || reached {
				t.Errorf("%s: GET %s = %d, reached %v; want the login page", name, path, code, reached)
			}
		}
		for _, uri := range []string{"/", "/session/" + id, "/dashboard/", "/api/http/routers"} {
			if code := verify(uri, cookie); code != http.StatusUnauthorized {
				t.Errorf("%s: verify %s = %d, want 401", name, uri, code)
			}
		}
		if code := ask(port, "/", cookie); code != http.StatusUnauthorized || reached {
			t.Errorf("%s: pane port = %d, reached %v; want 401", name, code, reached)
		}
	}
	for name, cookie := range good {
		for _, path := range paths {
			if code := ask(site, path, cookie); code != http.StatusOK || !reached {
				t.Errorf("%s login: GET %s = %d, reached %v", name, path, code, reached)
			}
		}
		if code := verify("/dashboard/", cookie); code != http.StatusOK {
			t.Errorf("%s login: verify = %d", name, code)
		}
		if code := ask(port, "/", cookie); code != http.StatusOK || !reached {
			t.Errorf("%s login: pane port = %d, reached %v", name, code, reached)
		}
	}
}

// An old share link still opens the login page. Only the main password works
// there, and it gives the ordinary login.
func TestOldShareLinkIsAnOrdinaryLogin(t *testing.T) {
	const secret = "master"
	registerTestSession(t, "shared-1", &Session{Assistant: "claude"})
	h := authLoginHandler(secret)

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("GET", "/swe-swe-auth/login?scope=shared-1&redirect=%2Fsession%2Fshared-1", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "scope") {
		t.Errorf("login page: %d, mentions the scope: %v", w.Code, strings.Contains(w.Body.String(), "scope"))
	}

	login := func(password string) *httptest.ResponseRecorder {
		form := url.Values{"password": {password}, "scope": {"shared-1"}, "redirect": {"/session/shared-1"}}
		r := httptest.NewRequest("POST", "/swe-swe-auth/login", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "192.0.2.77:5599"
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	for _, password := range []string{"", "shared-1", strings.Repeat("ab", 24)} {
		if w := login(password); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Errorf("password %q: %d, cookies %v", password, w.Code, w.Result().Cookies())
		}
	}
	w = login(secret)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusFound || len(cookies) != 1 {
		t.Fatalf("main password: %d, cookies %v", w.Code, cookies)
	}
	if strings.Contains(cookies[0].Value, "shared-1") || !authVerifyCookie(cookies[0].Value, secret) {
		t.Errorf("main password gave cookie %q, want an ordinary login", cookies[0].Value)
	}
}
