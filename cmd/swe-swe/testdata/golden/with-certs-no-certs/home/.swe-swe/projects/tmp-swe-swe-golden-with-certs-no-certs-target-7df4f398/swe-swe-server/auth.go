package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	authCookieName      = "swe_swe_session"
	authCookieDelimiter = "|"
	authCookieMaxAge    = 7 * 24 * 60 * 60 // 7 days in seconds

	// Rate limiting for login endpoint
	authRateLimitWindow  = 5 * time.Minute
	authRateLimitMax     = 10 // max attempts per IP per window
	authRateLimitCleanup = 10 * time.Minute

	// Global ceiling on failed login attempts across ALL throttle keys in a
	// window. The per-key limiter can be sidestepped by an attacker who
	// rotates a forged identifier (e.g. X-Forwarded-For) so every attempt
	// lands in its own bucket; this ceiling is the backstop that no per-key
	// trick can dodge. Sized well above any plausible legitimate burst but
	// far below brute-force speed.
	authGlobalRateLimitMax = 200
)

// authLoginLimiter tracks failed login attempts per IP for rate limiting.
var authLoginLimiter = &authRateLimiter{
	attempts: make(map[string][]time.Time),
}

type authRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

// allow returns true if the IP is allowed to attempt login.
func (rl *authRateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-authRateLimitWindow)

	// Filter to only recent attempts
	recent := rl.attempts[ip][:0]
	for _, t := range rl.attempts[ip] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	rl.attempts[ip] = recent

	return len(recent) < authRateLimitMax
}

// record adds a failed attempt for the IP.
func (rl *authRateLimiter) record(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.attempts[ip] = append(rl.attempts[ip], time.Now())
}

// cleanup removes expired entries to prevent memory growth.
func (rl *authRateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := time.Now().Add(-authRateLimitWindow)
	for ip, attempts := range rl.attempts {
		recent := attempts[:0]
		for _, t := range attempts {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(rl.attempts, ip)
		} else {
			rl.attempts[ip] = recent
		}
	}
}

// authGlobalLimiter is the global failed-attempt backstop. See
// authGlobalRateLimitMax.
var authGlobalLimiter = &authGlobalRateLimiter{}

// authGlobalRateLimiter is a simple sliding-window counter of failed login
// attempts, not keyed by anything. It exists so a brute-forcer who defeats the
// per-key limiter (by rotating X-Forwarded-For) is still capped.
type authGlobalRateLimiter struct {
	mu    sync.Mutex
	times []time.Time
}

// allow returns true if fewer than max failed attempts occurred in the window.
func (g *authGlobalRateLimiter) allow(max int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := time.Now().Add(-authRateLimitWindow)
	recent := g.times[:0]
	for _, t := range g.times {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	g.times = recent
	return len(recent) < max
}

// record adds a failed attempt.
func (g *authGlobalRateLimiter) record() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.times = append(g.times, time.Now())
}

// loginThrottleKey returns the identifier used to bucket login attempts.
//
// By default this is the transport peer address (RemoteAddr host), which the
// client cannot forge. X-Forwarded-For is consulted ONLY when
// SWE_TRUST_FORWARDED_FOR=true, i.e. the operator has confirmed a trusted
// proxy fronts the server and sets that header. Trusting X-Forwarded-For
// unconditionally lets an attacker rotate the value to dodge the per-key
// limiter entirely (see authGlobalRateLimiter for the backstop).
func loginThrottleKey(r *http.Request) string {
	if os.Getenv("SWE_TRUST_FORWARDED_FOR") == "true" {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if idx := strings.Index(xff, ","); idx != -1 {
				xff = xff[:idx]
			}
			return strings.TrimSpace(xff)
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// safeRedirect constrains a post-login redirect target to a same-origin,
// rooted path. Anything else -- absolute URLs, protocol-relative ("//host"),
// backslash-smuggled ("/\host"), scheme-bearing ("javascript:..."), or values
// that don't start with a single "/" -- collapses to "/". This closes the
// open-redirect / login-token-relay vector on the trusted origin.
func safeRedirect(target string) string {
	if target == "" {
		return "/"
	}
	// Must be rooted, and must not be protocol-relative or backslash-smuggled.
	if !strings.HasPrefix(target, "/") ||
		strings.HasPrefix(target, "//") ||
		strings.HasPrefix(target, "/\\") {
		return "/"
	}
	// Defense in depth: parse and reject anything that carries a scheme or host.
	if u, err := url.Parse(target); err != nil || u.IsAbs() || u.Host != "" {
		return "/"
	}
	return target
}

// checkWebSocketOrigin is the Upgrader.CheckOrigin allow-list. It permits:
//   - requests with no Origin header (non-browser clients), and
//   - browser requests whose Origin host matches the request host, the live
//     tunnel apex, or a "{port}.{apex}" per-port subdomain.
//
// Everything else is rejected, closing the cross-site WebSocket hijacking
// vector that "return true" left open.
func checkWebSocketOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client; no Origin to validate
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	// Same host as the request (covers localhost / LAN / apex, with or
	// without a port on r.Host).
	if reqHost, _, err := net.SplitHostPort(r.Host); err == nil {
		if host == reqHost {
			return true
		}
	} else if host == r.Host {
		return true
	}
	// Tunnel apex and any "{port}.{apex}" per-port subdomain.
	if ph := getLiveTunnelHostname(); ph != "" {
		if host == ph || strings.HasSuffix(host, "."+ph) {
			return true
		}
	}
	return false
}

// scopeAllows reports whether a cookie scope may act on a given session UUID.
// An empty scope is a full (unscoped) user and is allowed everywhere. A
// non-empty scope is a shared-session guest and may act ONLY on its own
// session UUID. Default DENY: a guest reaching a UUID-less-but-guarded path
// (uuid == "") is rejected.
func scopeAllows(scope, uuid string) bool {
	if scope == "" {
		return true
	}
	return uuid != "" && scope == uuid
}

// authSignCookie creates an HMAC-signed cookie value for a full (unscoped)
// user. Format: "timestamp|hmac-signature". Kept for existing callers; it is
// exactly authSignScopedCookie(secret, "").
func authSignCookie(secret string) string {
	return authSignScopedCookie(secret, "")
}

// authSignScopedCookie creates an HMAC-signed cookie value, optionally bound
// to a session scope (the shared-session guest case).
//
//   - scope == "" : "timestamp|hmac(timestamp)"          (legacy shape, unchanged)
//   - scope != "" : "timestamp|scope|hmac(timestamp|scope)"
//
// The HMAC is ALWAYS keyed by the master secret (SWE_SWE_PASSWORD), never by a
// share password. A guest therefore cannot forge an unscoped cookie or swap
// their scope to another session: any change to timestamp or scope fails the
// hmac.Equal check because they do not know the master secret.
func authSignScopedCookie(secret, scope string) string {
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	if scope == "" {
		signature := authComputeHMAC(timestamp, secret)
		return timestamp + authCookieDelimiter + signature
	}
	signed := timestamp + authCookieDelimiter + scope
	signature := authComputeHMAC(signed, secret)
	return signed + authCookieDelimiter + signature
}

// authVerifyCookie validates an HMAC-signed cookie value and checks expiry.
// It accepts both legacy (unscoped) and scoped cookies; use
// authVerifyCookieScoped when the scope is needed.
func authVerifyCookie(cookie, secret string) bool {
	_, ok := authVerifyCookieScoped(cookie, secret)
	return ok
}

// authVerifyCookieScoped validates an HMAC-signed cookie value, checks expiry,
// and returns the session scope it is bound to ("" for a full/unscoped user).
// Handles both wire shapes:
//
//   - "timestamp|signature"        -> scope ""       (legacy full user)
//   - "timestamp|scope|signature"  -> scope <scope>  (shared-session guest)
func authVerifyCookieScoped(cookie, secret string) (scope string, valid bool) {
	if cookie == "" {
		return "", false
	}

	parts := strings.Split(cookie, authCookieDelimiter)

	var timestamp, signature, signed string
	switch len(parts) {
	case 2: // legacy: timestamp|signature
		timestamp = parts[0]
		signature = parts[1]
		signed = timestamp
		scope = ""
	case 3: // scoped: timestamp|scope|signature
		timestamp = parts[0]
		scope = parts[1]
		signature = parts[2]
		signed = timestamp + authCookieDelimiter + scope
	default:
		return "", false
	}

	// Verify HMAC signature (keyed by the master secret in both shapes).
	expectedSignature := authComputeHMAC(signed, secret)
	if !hmac.Equal([]byte(signature), []byte(expectedSignature)) {
		return "", false
	}

	// Verify timestamp hasn't expired
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return "", false
	}
	if time.Now().Unix()-ts > int64(authCookieMaxAge) {
		return "", false
	}

	return scope, true
}

// authComputeHMAC generates an HMAC-SHA256 signature.
func authComputeHMAC(data, secret string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

// authRenderLoginForm generates the login HTML with optional redirect value,
// optional session scope (present for a shared-session guest link), and error
// message.
func authRenderLoginForm(redirectURL, scope, errorMsg string) string {
	redirectField := ""
	if redirectURL != "" {
		redirectField = fmt.Sprintf(`<input type="hidden" name="redirect" value="%s">`, html.EscapeString(redirectURL))
	}
	scopeField := ""
	if scope != "" {
		scopeField = fmt.Sprintf(`<input type="hidden" name="scope" value="%s">`, html.EscapeString(scope))
	}
	errorHTML := ""
	if errorMsg != "" {
		errorHTML = fmt.Sprintf(`<div class="error">%s</div>`, html.EscapeString(errorMsg))
	}
	return fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Login - swe-swe</title>
    <link rel="icon" href="/favicon.ico" sizes="48x48">
    <link rel="icon" href="/favicon.svg" type="image/svg+xml">
    <link rel="apple-touch-icon" href="/apple-touch-icon.png">
    <style>
        * { box-sizing: border-box; }
        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
            background: #f5f5f5;
            margin: 0;
            padding: 20px;
            min-height: 100vh;
            display: flex;
            align-items: center;
            justify-content: center;
        }
        .container {
            background: white;
            padding: 40px;
            border-radius: 8px;
            box-shadow: 0 2px 10px rgba(0,0,0,0.1);
            width: 100%%;
            max-width: 400px;
        }
        h1 {
            margin: 0 0 24px 0;
            font-size: 24px;
            text-align: center;
            color: #333;
        }
        .error {
            background: #fee;
            color: #c00;
            padding: 12px;
            border-radius: 4px;
            margin-bottom: 16px;
            text-align: center;
        }
        input[type="text"],
        input[type="password"] {
            width: 100%%;
            padding: 16px;
            font-size: 16px;
            border: 1px solid #ddd;
            border-radius: 4px;
            margin-bottom: 16px;
        }
        input[type="text"]:focus,
        input[type="password"]:focus {
            outline: none;
            border-color: #007bff;
            box-shadow: 0 0 0 3px rgba(0,123,255,0.1);
        }
        button {
            width: 100%%;
            padding: 16px;
            font-size: 16px;
            background: #007bff;
            color: white;
            border: none;
            border-radius: 4px;
            cursor: pointer;
            -webkit-tap-highlight-color: transparent;
        }
        button:hover { background: #0056b3; }
        button:active { background: #004085; }
        .footer { margin-top: 24px; text-align: center; }
        .footer a { color: #999; font-size: 13px; text-decoration: none; }
        .footer a:hover { color: #666; text-decoration: underline; }
    </style>
</head>
<body>
    <div class="container">
        <h1>swe-swe</h1>
        %s
        <form method="POST" action="/swe-swe-auth/login" id="login-form">
            %s
            %s
            <input type="text" name="username" id="username" placeholder="Your name" autocomplete="username">
            <input type="password" name="password" id="password" autocomplete="current-password" placeholder="Password" required autofocus>
            <button type="submit">Login</button>
        </form>
        <div class="footer"><a href="https://swe-swe.netlify.app" target="_blank">swe-swe.netlify.app</a></div>
    </div>
    <script>
        // localStorage key matches terminal-ui.js
        const USERNAME_KEY = 'swe-swe-username';
        const usernameInput = document.getElementById('username');
        const form = document.getElementById('login-form');

        // On load: prefill from localStorage if available
        try {
            const savedName = localStorage.getItem(USERNAME_KEY);
            if (savedName) {
                usernameInput.value = savedName;
            }
        } catch (e) {
            console.warn('Could not read localStorage:', e);
        }

        // On submit: save to localStorage (or clear if empty)
        form.addEventListener('submit', function() {
            try {
                const name = usernameInput.value.trim();
                if (name) {
                    localStorage.setItem(USERNAME_KEY, name);
                } else {
                    localStorage.removeItem(USERNAME_KEY);
                }
            } catch (e) {
                console.warn('Could not write localStorage:', e);
            }
        });
    </script>
</body>
</html>`, errorHTML, redirectField, scopeField)
}

// authLoginHandler handles GET (show form) and POST (validate password) requests.
func authLoginHandler(password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			authLoginPostHandler(w, r, password)
			return
		}
		redirectURL := r.URL.Query().Get("redirect")
		scope := r.URL.Query().Get("scope")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(authRenderLoginForm(redirectURL, scope, "")))
	}
}

// resolveCookieSecure decides the Secure flag for the session cookie.
// Prefer per-request X-Forwarded-Proto set by a fronting proxy (Traefik,
// Fly, Railway) so requests that bypass the proxy -- e.g. a direct hit on
// the swe-swe-server HTTP port over the LAN -- correctly issue non-Secure
// cookies. Fall back to SWE_COOKIE_SECURE only when no proxy sets the
// header (rare PaaS that terminates TLS without forwarded headers, or a
// user fronting the server with custom TLS that omits the header).
//
// Intentionally does not gate on source IP: in tunnel mode, browser TLS
// is forwarded through a tunnel client on localhost, so the source IP at
// swe-swe-server is always 127.0.0.1 even for "real" HTTPS traffic. Trust
// X-Forwarded-Proto, not the connection peer.
func resolveCookieSecure(r *http.Request) bool {
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		return p == "https"
	}
	if v := os.Getenv("SWE_COOKIE_SECURE"); v != "" {
		return v == "true"
	}
	return false
}

// resolveCookieDomain decides the Domain attribute for the session cookie.
// In tunnel mode (publicHostname non-empty) the browser lands on
// "{port}.{publicHostname}" subdomains -- the auth cookie must be set
// with Domain=publicHostname so it is sent across all per-port subdomains.
//
// But tunnel mode and local access are not mutually exclusive: with
// --tunnel-local-ports the same server also answers on localhost:{port}
// and LAN addresses. A cookie stamped Domain={tunnel-hostname} is rejected
// by the browser on a localhost login (RFC 6265 requires Domain to
// domain-match the request host), silently breaking that login. So we
// only pin the cookie to the apex when the browser actually reached us
// via the tunnel hostname (or a subdomain of it); any other host --
// localhost, 127.0.0.1, a LAN IP -- gets a host-only cookie (Domain="").
// Legacy mode (publicHostname empty) is always host-only.
//
// requestHost is r.Host and may carry a :port suffix, which we strip.
//
// Per RFC 6265 a leading "." in Domain is deprecated and stripped on
// parse, so Domain=foo.example.com already matches bar.foo.example.com.
// We omit the dot for clean wire output -- net/http's Cookie.String()
// also strips it.
func resolveCookieDomain(publicHostname, requestHost string) string {
	if publicHostname == "" {
		return ""
	}
	host := requestHost
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == publicHostname || strings.HasSuffix(host, "."+publicHostname) {
		return publicHostname
	}
	return ""
}

// sessionCookieDomain decides the Domain attribute for the session auth cookie,
// combining the two cross-subdomain modes. Tunnel mode wins: if the browser
// reached us via the live tunnel apex (or a per-port subdomain of it), pin to
// that apex. Otherwise, in non-tunnel wildcard preview, pin to the reach suffix
// when the request landed on a configured preview reach origin, so the cookie is
// sent to all "{name}-{port}.{reach}" sub-app origins. Anything else (localhost,
// a LAN IP, an unknown host) stays host-only.
func sessionCookieDomain(requestHost string) string {
	if d := resolveCookieDomain(getLiveTunnelHostname(), requestHost); d != "" {
		return d
	}
	return previewCookieReach(requestHost)
}

// authLoginPostHandler validates password, sets cookie, and redirects.
func authLoginPostHandler(w http.ResponseWriter, r *http.Request, secret string) {
	if err := r.ParseForm(); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(authRenderLoginForm("", "", "Invalid request")))
		return
	}

	password := r.FormValue("password")
	redirectURL := r.FormValue("redirect")
	// scope, when present, is a shared-session guest login: the password is
	// validated against that session's share password (not the master secret)
	// and the issued cookie is scoped to it.
	scope := r.FormValue("scope")

	// Rate limit check. The per-key bucket throttles a single source; the
	// global ceiling backstops an attacker who rotates the throttle key
	// (e.g. a spoofed X-Forwarded-For) to dodge the per-key limiter.
	clientKey := loginThrottleKey(r)

	if !authLoginLimiter.allow(clientKey) || !authGlobalLimiter.allow(authGlobalRateLimitMax) {
		log.Printf("Rate limited: key=%s", clientKey)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(authRenderLoginForm(redirectURL, scope, "Too many attempts. Please wait a few minutes.")))
		return
	}

	// Validate the password. A scoped login checks the session's share
	// password (constant-time inside validSessionShareLogin); an unscoped
	// login checks the master secret. An unknown/ended session or a scope
	// with sharing off fails exactly like a wrong password -- no existence
	// leak.
	var passwordMatch bool
	if scope != "" {
		passwordMatch = validSessionShareLogin(scope, password)
	} else {
		passwordMatch = subtle.ConstantTimeCompare([]byte(password), []byte(secret)) == 1
	}
	if password == "" || !passwordMatch {
		authLoginLimiter.record(clientKey)
		authGlobalLimiter.record()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(authRenderLoginForm(redirectURL, scope, "Invalid password")))
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name: authCookieName,
		// scope == "" yields the legacy unscoped cookie; a non-empty scope
		// boxes the guest into that session.
		Value: authSignScopedCookie(secret, scope),
		Path:  "/",
		Domain:   sessionCookieDomain(r.Host),
		MaxAge:   authCookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   resolveCookieSecure(r),
	})

	// Redirect to original URL or home. safeRedirect rejects off-site
	// targets so a successful login can't be used to bounce the user to an
	// attacker origin (open redirect).
	http.Redirect(w, r, safeRedirect(redirectURL), http.StatusFound)
}

// authLogoutHandler clears the session cookie and redirects to the login page.
// Works for both a full (unscoped) user and a shared-session guest: it simply
// expires the cookie, so the next request is unauthenticated and the auth gate
// bounces it to /swe-swe-auth/login. The cleared cookie mirrors the Path,
// Domain, and Secure attributes of the one authLoginPostHandler set, otherwise
// the browser keeps the original (RFC 6265 matches on name+domain+path).
func authLogoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:     authCookieName,
			Value:    "",
			Path:     "/",
			Domain:   sessionCookieDomain(r.Host),
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   resolveCookieSecure(r),
		})
		http.Redirect(w, r, "/swe-swe-auth/login", http.StatusFound)
	}
}

// publicIconPaths are the favicon / app-icon files. They are served without a
// login so the login page itself can show the icon; they expose nothing else.
var publicIconPaths = map[string]bool{
	"/favicon.ico":           true,
	"/favicon.svg":           true,
	"/favicon-16.png":        true,
	"/favicon-32.png":        true,
	"/apple-touch-icon.png":  true,
	"/icon-192.png":          true,
	"/icon-512.png":          true,
	"/safari-pinned-tab.svg": true,
	"/site.webmanifest":      true,
}

func isPublicIconPath(path string) bool {
	return publicIconPaths[path]
}

// authVerifyHandler checks the session cookie and returns 200 (valid) or a 401
// page that sends the browser to login.
// Used by Traefik ForwardAuth middleware in compose mode.
func authVerifyHandler(secret string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Icons load before login (Traefik ForwardAuth gate; compose mode).
		uri := r.Header.Get("X-Forwarded-Uri")
		if i := strings.IndexByte(uri, '?'); i >= 0 {
			uri = uri[:i]
		}
		if isPublicIconPath(uri) {
			w.WriteHeader(http.StatusOK)
			return
		}
		cookie, err := r.Cookie(authCookieName)
		var scope string
		if err == nil {
			var valid bool
			scope, valid = authVerifyCookieScoped(cookie.Value, secret)
			if !valid {
				err = http.ErrNoCookie
			}
		}
		if err != nil {
			// A page that moves the browser on by itself, not a Location header:
			// Traefik rewrites a relative Location against its own ForwardAuth
			// address (http://swe-swe:PORT), which no browser can open. And never
			// build a host from X-Forwarded-Host / Host -- both are
			// request-controlled (open redirect, CTF #6). The browser resolves
			// this path against the address it already used.
			redirectURI := r.Header.Get("X-Forwarded-Uri")
			if redirectURI == "" {
				redirectURI = "/"
			}
			loginPath := "/swe-swe-auth/login?redirect=" + url.QueryEscape(redirectURI)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			escaped := html.EscapeString(loginPath)
			fmt.Fprintf(w, `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Log in</title>
<meta http-equiv="refresh" content="0;url=%s"></head>
<body><a href="%s">Log in</a></body></html>
`, escaped, escaped)
			return
		}

		// Shared-session guest: enforce the boxing at the ForwardAuth gate too.
		// This is the ONLY gate for compose-mode direct backends that bypass
		// swe-swe-server's authMiddleware -- notably the Traefik dashboard.
		// A 403 (not a login redirect) is correct: the cookie is valid, the
		// path is simply off-limits for this guest.
		if scope != "" {
			uri := r.Header.Get("X-Forwarded-Uri")
			if i := strings.IndexByte(uri, '?'); i >= 0 {
				uri = uri[:i]
			}
			if !scopedVerifyAllowed(scope, uri) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}
}

// proxyOpenControlPath reports whether path is the preview proxy's open-URL
// control endpoint (/proxy/{uuid}/preview/__agent-reverse-proxy-debug__/open)
// and returns the embedded session UUID. This endpoint is driven by the
// in-container open/xdg-open shims -- non-browser clients with no auth cookie
// -- so it is authorized by the per-session MCP key rather than the cookie.
func proxyOpenControlPath(path string) (uuid string, ok bool) {
	const prefix = "/proxy/"
	const suffix = "/preview/__agent-reverse-proxy-debug__/open"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return "", false
	}
	uuid = strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if uuid == "" || strings.Contains(uuid, "/") {
		return "", false
	}
	return uuid, true
}

// proxyPreviewMCPPath reports whether path is the preview proxy's MCP
// endpoint (/proxy/{uuid}/preview/mcp) and returns the embedded session UUID.
// This endpoint is driven by the mcp-cli-proxy fleet / agent MCP client --
// headless, non-browser clients with no auth cookie -- so it is authorized by
// the per-session MCP key rather than the cookie, same as the open-URL control
// endpoint and /api/session/{uuid}/browser/start.
func proxyPreviewMCPPath(path string) (uuid string, ok bool) {
	const prefix = "/proxy/"
	const suffix = "/preview/mcp"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return "", false
	}
	uuid = strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if uuid == "" || strings.Contains(uuid, "/") {
		return "", false
	}
	return uuid, true
}

// authMiddleware wraps an http.Handler with cookie-based authentication.
// Unauthenticated requests are redirected to /swe-swe-auth/login.
// Exempt paths: /swe-swe-auth/login, /swe-swe-auth/verify, /ssl/*, /mcp,
// /swe-swe-portal/connect (exactly; it checks the team key instead),
// /api/session/*, /api/autocomplete/* (these use API key auth instead), and
// the preview proxy open-URL control endpoint (per-session MCP key auth).
func authMiddleware(next http.Handler, secret string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		// Exempt paths that don't require authentication
		// (API key-authenticated routes handle their own auth)
		if path == "/swe-swe-auth/login" ||
			path == "/swe-swe-auth/logout" ||
			path == "/swe-swe-auth/verify" ||
			strings.HasPrefix(path, "/ssl/") ||
			path == "/mcp" ||
			path == portalConnectPath ||
			(strings.HasPrefix(path, "/api/session/") && strings.HasSuffix(path, "/browser/start")) ||
			(strings.HasPrefix(path, "/api/session/") && strings.HasSuffix(path, "/mcp-less/restart")) ||
			strings.HasPrefix(path, "/api/autocomplete/") ||
			isPublicIconPath(path) {
			next.ServeHTTP(w, r)
			return
		}

		// Preview proxy open-URL control endpoint. Driven by the in-container
		// open/xdg-open shims, which are non-browser clients with no auth
		// cookie. Authorize it with the per-session MCP key scoped to the path
		// UUID instead -- same scheme as /api/autocomplete and /browser/start.
		if uuid, ok := proxyOpenControlPath(path); ok {
			if sessionKeyMatchesPath(r, uuid) {
				next.ServeHTTP(w, r)
			} else {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
			return
		}

		// Preview proxy MCP endpoint. Driven by the mcp-cli-proxy fleet (or a
		// native agent MCP client) -- headless clients with no auth cookie.
		// Authorize with the per-session MCP key scoped to the path UUID, same
		// scheme as the open-URL control endpoint above.
		if uuid, ok := proxyPreviewMCPPath(path); ok {
			if sessionKeyMatchesPath(r, uuid) {
				next.ServeHTTP(w, r)
			} else {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
			return
		}

		// Check session cookie
		cookie, err := r.Cookie(authCookieName)
		var scope string
		if err == nil {
			var valid bool
			scope, valid = authVerifyCookieScoped(cookie.Value, secret)
			if !valid {
				err = http.ErrNoCookie
			}
		}
		if err != nil {
			// Build redirect URL
			redirectURI := r.URL.RequestURI()
			if redirectURI == "" {
				redirectURI = "/"
			}
			loginURL := "/swe-swe-auth/login?redirect=" + url.QueryEscape(redirectURI)
			http.Redirect(w, r, loginURL, http.StatusFound)
			return
		}

		// Shared-session guest (scope != ""): this is the single gate that
		// boxes them into one live session. Full users (scope == "") fall
		// straight through, unaffected. The homepage redirects to their own
		// session; every other request must resolve to that session or be a
		// UUID-less asset. See scopedRequestAllowed.
		if scope != "" {
			if path == "/" {
				target, ok := scopedHomeTarget(scope)
				if !ok {
					// Session ended: the share password died with it, so there
					// is nothing left for this guest. Surface it instead of
					// looping "/" -> /session -> "/".
					http.Error(w, "This shared session has ended.", http.StatusGone)
					return
				}
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			if !scopedRequestAllowed(scope, r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// requireAuthCookie wraps a handler with cookie-only auth.
//
// Used for the per-session port-based proxies (preview/23000, agent-chat/24000,
// vnc/27000). In legacy/Traefik mode these listeners were reachable only via
// Traefik with ForwardAuth checking the cookie before forwarding. In tunnel
// mode, tunneld dials the per-port listeners directly inside the container
// with no auth gate, so we have to enforce auth here.
//
// Differs from authMiddleware in two ways:
//   - 401 instead of redirect on missing/invalid cookie. The proxies are loaded
//     cross-origin into iframes and a relative /swe-swe-auth/login redirect
//     would resolve to {port}.{publicHostname} which doesn't serve the auth
//     handlers (those are bound to the apex 1977 mux).
//   - /__probe__ is exempt so the existing client-side reachability probe in
//     terminal-ui.js keeps working without credentials.
//
// If secret is empty (no SWE_SWE_PASSWORD), returns next unwrapped -- harmless
// no-op for compose-mode setups where Traefik fronts everything.
//
// authorized decides whether a validated cookie scope may pass this per-port
// listener. A full (unscoped) user has scope "" and passes everywhere; a
// shared-session guest has a scope and is authorized per the caller's policy
// (see scopeOwnsProxyPort). It is deliberately NOT a fixed owning-UUID match:
// these listeners are registered in the sessions map before they are torn down,
// and a listener can be left behind by an ended session and later serve a port
// a new session reuses. Pinning to the creating session's UUID then 401s the new
// session's legitimate guests, so we authorize by CURRENT port ownership at
// request time instead.
func requireAuthCookie(secret string, authorized func(scope string) bool, next http.Handler) http.Handler {
	if secret == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__probe__" {
			next.ServeHTTP(w, r)
			return
		}
		cookie, err := r.Cookie(authCookieName)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		scope, valid := authVerifyCookieScoped(cookie.Value, secret)
		if !valid || !authorized(scope) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// scopeOwnsProxyPort is the per-port authorizer policy: it reports whether a
// request cookie scope may use the per-port proxy currently listening on
// proxyPort. An empty scope (full/unscoped user) always may. A shared-session
// guest may iff their still-live session maps to exactly this proxy port
// (portOf returns the proxy port for that pane kind, e.g. agentChatProxyPort of
// the session's AgentChatPort). Resolving against the guest's LIVE session --
// rather than the UUID captured when the listener was created -- means an
// orphaned listener from an ended session can no longer wrongly reject the guest
// of whatever session now legitimately owns the port, and still rejects a guest
// whose session maps to some other port.
func scopeOwnsProxyPort(scope string, proxyPort int, portOf func(*Session) int) bool {
	if scope == "" {
		return true
	}
	sessionsMu.RLock()
	sess, ok := sessions[scope]
	sessionsMu.RUnlock()
	if !ok {
		return false
	}
	return portOf(sess) == proxyPort
}

// setupEmbeddedAuth registers the login handler and wraps the default mux with auth middleware.
// Returns the handler to use for the HTTP server.
// If password is empty, returns nil (no auth needed -- compose mode with Traefik handles it).
func setupEmbeddedAuth(password string) http.Handler {
	if password == "" {
		return nil
	}

	// Start periodic cleanup of rate limiter state
	go func() {
		for {
			time.Sleep(authRateLimitCleanup)
			authLoginLimiter.cleanup()
		}
	}()

	// Register auth handlers on the default mux
	http.HandleFunc("/swe-swe-auth/login", authLoginHandler(password))
	http.HandleFunc("/swe-swe-auth/logout", authLogoutHandler())
	http.HandleFunc("/swe-swe-auth/verify", authVerifyHandler(password))

	// Wrap default mux with auth middleware
	return authMiddleware(http.DefaultServeMux, password)
}
