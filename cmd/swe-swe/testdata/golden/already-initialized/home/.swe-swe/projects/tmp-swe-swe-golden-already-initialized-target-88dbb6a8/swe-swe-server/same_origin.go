package main

import (
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
)

// The login cookie is SameSite=Lax, which keeps unrelated websites out. It does
// not tell ports of one host apart, nor {port}.{apex} addresses of one tunnel:
// to the browser they are the same site. An app in Preview is on such an
// address, so without these checks its pages could act as the user, in chat or
// by starting a session. The browser says which page a request came from, and
// this file is where that is read.

// comesFromAnotherPage is true for a request a browser sent for a page of
// another address than the one asked. Agents, curl and other machines send
// neither header and are not pages.
func comesFromAnotherPage(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none": // none: typed or bookmarked
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Header.Get("Sec-Fetch-Site") != ""
	}
	host := originHost(origin)
	if host == "" { // includes "null", a sandboxed page
		return true
	}
	// A page cannot set X-Forwarded-Host: it is not among the headers that the
	// answer to a preflight allows.
	return host != bareHost(r.Host) && host != bareHost(r.Header.Get("X-Forwarded-Host"))
}

// sentByPage is true for what a script or form in a browser sends, whichever
// page it is on.
func sentByPage(r *http.Request) bool {
	return r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != ""
}

func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return bareHost(u.Host)
}

// bareHost drops the port a browser leaves out.
func bareHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	return strings.TrimSuffix(strings.TrimSuffix(host, ":443"), ":80")
}

// mainAddresses are the hosts that swe-swe's own pages are open on, as the
// browser spells them. Behind a port mapping, a proxy or a tunnel the server
// cannot work them out, so it learns them from logged-in requests. The ports of
// a session ask this list which other address may talk to them.
var mainAddresses = struct {
	sync.RWMutex
	hosts map[string]bool
}{hosts: map[string]bool{}}

const maxMainAddresses = 64

func isMainAddress(host string) bool {
	mainAddresses.RLock()
	defer mainAddresses.RUnlock()
	return host != "" && mainAddresses.hosts[host]
}

func learnMainAddress(r *http.Request, secret string) {
	host := bareHost(r.Host)
	if host == "" || isMainAddress(host) {
		return
	}
	if secret != "" {
		if c, err := r.Cookie(authCookieName); err != nil || !authVerifyCookie(c.Value, secret) {
			return
		}
	}
	mainAddresses.Lock()
	defer mainAddresses.Unlock()
	if len(mainAddresses.hosts) < maxMainAddresses {
		mainAddresses.hosts[host] = true
	}
}

// actsOnServer is true for a request that can change something: any method but
// a read, and a WebSocket, whose handshake is a GET.
func actsOnServer(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	}
	return true
}

func refuseOtherPage(w http.ResponseWriter, r *http.Request) {
	log.Printf("Refused %s %s: sent by a page on %q, asked of %q. If that is a proxy in front of swe-swe, it must pass the Host header on unchanged, port included",
		r.Method, r.URL.Path, r.Header.Get("Origin"), r.Host)
	http.Error(w, "Refused: this request came from a page on another address", http.StatusForbidden)
}

// ownPagesOnly guards the main listener.
func ownPagesOnly(secret string, next http.Handler) http.Handler {
	if next == nil {
		next = http.DefaultServeMux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other := comesFromAnotherPage(r)
		if other && actsOnServer(r) && !isPreviewAppRequest(r.URL.Path) {
			refuseOtherPage(w, r)
			return
		}
		if !other {
			learnMainAddress(r, secret)
		}
		next.ServeHTTP(w, r)
	})
}

// isPreviewAppRequest is true for /proxy/{uuid}/preview/... that reaches the
// user's app: who may call that is the app's own business, as on Preview's port.
func isPreviewAppRequest(p string) bool {
	rest, ok := strings.CutPrefix(p, "/proxy/")
	if !ok {
		return false
	}
	_, rest, ok = strings.Cut(rest, "/")
	if !ok {
		return false
	}
	rest, ok = strings.CutPrefix(rest, "preview/")
	return ok && !isPreviewControl("/"+rest)
}

// isPreviewControl is true for the paths of Preview's port that belong to
// swe-swe and not to the app: they steer the pane and talk to the agent.
// A path written in an odd way counts as one.
func isPreviewControl(p string) bool {
	clean := path.Clean(p)
	if clean != p && clean+"/" != p {
		return true
	}
	for _, own := range []string{"/__agent-reverse-proxy-debug__", "/mcp"} {
		if clean == own || strings.HasPrefix(clean, own+"/") {
			return true
		}
	}
	return false
}

// paneFromPage guards a pane's own port. allowed says whether the page that
// sent the request may read the answer, refuse whether it may not even ask.
func paneFromPage(r *http.Request) (allowed, refuse bool) {
	if !comesFromAnotherPage(r) || isMainAddress(originHost(r.Header.Get("Origin"))) {
		return true, false
	}
	// Reading it asks the browser to open an address in Preview.
	opens := strings.HasSuffix(r.URL.Path, "/__agent-reverse-proxy-debug__/open")
	return false, actsOnServer(r) || opens
}
