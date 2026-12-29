package main

// portal_joined.go -- the guest's side: a teammate's session opened from this
// box. The page is this box's own; the terminal, chat and API calls are sent
// to the owner's box over the portal (portal_owner.go).
//
// A joined session is not a Session: no process, recording or folder here. It
// keeps the owner's uuid, so the owner's paths work as they are, and it holds one port slot, like a session of our own. It is let go
// when it ends, is unshared or the user clicks Leave -- not when idle, and not
// while a link is down.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// joinedSlots are the preview ports whose slots joined sessions hold, with the
// session's uuid. Guarded by sessionsMu, like the sessions' own ports.
var joinedSlots = map[int]string{}

type joinedSession struct {
	info  portalSession // as listed when joined
	page  sessionPageData
	proxy *httputil.ReverseProxy
	// ctx ends when the session is let go, closing what is still connected.
	ctx    context.Context
	cancel context.CancelFunc

	slot int // preview port, the key into joinedSlots
	// Our listeners, by pane name. A pane without one is not shown.
	panePorts   map[string]int
	paneServers []*http.Server

	trusted      atomic.Bool // the user lets its pages onto the main address
	panesReached atomic.Bool // some browser got to a pane's own address

	children map[string]bool // Terminal panes seen; guarded by portal.mu
	box      string          // info.Box, kept current; guarded by portal.mu
}

var (
	errPortalBoxOffline = errors.New("that machine is not connected to the team portal right now")
	errPortalNotShared  = errors.New("that session is not shared any more")
	portalFetchTimeout  = 15 * time.Second
)

// portalOwnerHost is the Host and Origin the owner's box sees. The real ones
// name the guest's box and are checked there.
const portalOwnerHost = "localhost"

// portalBareHost stands for a browser address that names no app of the
// owner's. It never reaches an app: Preview replaces it.
const portalBareHost = "swe-swe-portal"

// findLocalSession is the real portalOptions.findSession.
func findLocalSession(id string) *Session {
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	return sessions[id]
}

// newTransport carries requests to other boxes; the URL's host is a box id.
func (p *portal) newTransport() *http.Transport {
	return &http.Transport{
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			boxID, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return p.dialBox(boxID)
		},
		DisableCompression:  true,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
}

// dialBox opens a stream to a box: on the host over that box's own link, on a
// joined box through the host.
func (p *portal) dialBox(boxID string) (net.Conn, error) {
	p.mu.Lock()
	var l *portalLink
	switch p.state.Role {
	case portalHost:
		l = p.links[boxID]
	case portalMember:
		_, _, l = p.member.snapshot()
	}
	p.mu.Unlock()
	if l == nil {
		return nil, errPortalBoxOffline
	}
	s, err := l.mux.openTarget(boxID)
	if err != nil {
		return nil, err
	}
	return portalStreamConn{tunnelStream: s}, nil
}

// listedLocked says which boxes' lists we currently hold, and what is on them.
func (p *portal) listedLocked() (boxes map[string]bool, shared map[string]portalSession) {
	boxes, shared = map[string]bool{}, map[string]portalSession{}
	add := func(l *portalLink) {
		for _, s := range l.sessions {
			if s.BoxID != p.state.BoxID {
				shared[s.UUID] = s
			}
		}
	}
	switch p.state.Role {
	case portalHost:
		for id, l := range p.links {
			if l.listed {
				boxes[id] = true
				add(l)
			}
		}
	case portalMember:
		if _, _, l := p.member.snapshot(); l != nil && l.listed {
			for _, id := range l.boxes {
				boxes[id] = true
			}
			add(l)
		}
	}
	return boxes, shared
}

// dropGoneLocked forgets joined sessions whose box is connected but no longer
// lists them: they ended or were unshared. A box that is away proves nothing.
// It may run in a link's read loop, so the rest happens elsewhere.
func (p *portal) dropGoneLocked() {
	if len(p.joined) == 0 {
		return
	}
	boxes, shared := p.listedLocked()
	for id, j := range p.joined {
		if s, ok := shared[id]; boxes[j.info.BoxID] && (!ok || s.BoxID != j.info.BoxID) {
			delete(p.joined, id)
			was := j.info
			was.Box = j.box
			p.gone[id] = was
			go releaseJoined(j, "it ended or is not shared any more")
		}
	}
}

// renameJoinedLocked picks up new names of the boxes sessions are open from.
func (p *portal) renameJoinedLocked() {
	if len(p.joined) == 0 {
		return
	}
	_, shared := p.listedLocked()
	for id, j := range p.joined {
		if s, ok := shared[id]; ok && s.BoxID == j.info.BoxID {
			j.box = s.Box
		}
	}
}

func releaseJoined(j *joinedSession, why string) {
	defer recoverGoroutine("team portal leave session")
	log.Printf("team portal: left session %s of %q: %s", j.info.UUID, j.info.Box, why)
	j.cancel()
	for _, srv := range j.paneServers {
		srv.Close()
	}
	sessionsMu.Lock()
	delete(joinedSlots, j.slot)
	sessionsMu.Unlock()
}

func (p *portal) hasJoined(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.joined[id] != nil
}

// joinedFor finds the joined session id belongs to: itself, or for a Terminal
// pane its parent.
func (p *portal) joinedFor(id, parent string) *joinedSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	if j := p.joined[id]; j != nil {
		return j
	}
	if j := p.joined[parent]; j != nil {
		j.children[id] = true
		return j
	}
	for _, j := range p.joined {
		if j.children[id] {
			return j
		}
	}
	return nil
}

// joinSession opens the listed session s here, or returns it if already open.
func (p *portal) joinSession(ctx context.Context, s portalSession) (*joinedSession, error) {
	p.joinMu.Lock()
	defer p.joinMu.Unlock()
	p.mu.Lock()
	j := p.joined[s.UUID]
	p.mu.Unlock()
	if j != nil {
		return j, nil
	}

	j = &joinedSession{info: s, box: s.Box, children: map[string]bool{}}
	var err error
	if j.page, err = p.fetchSessionPage(ctx, s); err != nil {
		return nil, err
	}
	j.proxy = p.newJoinedProxy(s)
	j.ctx, j.cancel = context.WithCancel(context.Background())

	sessionsMu.Lock()
	j.slot, _, _, _, _, err = findAvailablePortQuintuple()
	if err == nil {
		joinedSlots[j.slot] = s.UUID
	}
	sessionsMu.Unlock()
	if err != nil {
		j.cancel()
		return nil, err
	}
	if !singlePortMode {
		j.startPanes()
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if boxes, shared := p.listedLocked(); p.state.Role == portalOff || boxes[s.BoxID] && shared[s.UUID].BoxID != s.BoxID {
		go releaseJoined(j, "it went away while opening")
		return nil, errPortalNotShared
	}
	p.joined[s.UUID] = j
	delete(p.gone, s.UUID)
	log.Printf("team portal: opened session %s of %q (slot %d)", s.UUID, s.Box, j.slot)
	return j, nil
}

func (p *portal) fetchSessionPage(ctx context.Context, s portalSession) (d sessionPageData, err error) {
	ctx, cancel := context.WithTimeout(ctx, portalFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.BoxID+portalSessionPath+s.UUID, nil)
	if err != nil {
		return d, err
	}
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		return d, fmt.Errorf("cannot reach %s: %w", s.Box, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return d, errPortalNotShared
	}
	if resp.StatusCode != http.StatusOK {
		return d, fmt.Errorf("%s answered %s", s.Box, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d); err != nil {
		return d, fmt.Errorf("%s sent details this machine cannot read: %w", s.Box, err)
	}
	d.UUID, d.TeamBox = s.UUID, s.Box
	// The browser remembers a color per folder; the owner's /workspace is not
	// ours.
	d.WhereKey = "team:" + s.BoxID + ":" + d.WhereKey
	return d, nil
}

// stripLoginCookie removes our login cookie from a request and keeps the rest
// exactly as sent. Browsers share cookies between all ports of a machine, so a
// joined app's page always sends it.
func stripLoginCookie(h http.Header) {
	var keep []string
	for _, line := range h.Values("Cookie") {
		for _, c := range strings.Split(line, ";") {
			c = strings.TrimSpace(c)
			if name, _, _ := strings.Cut(c, "="); c != "" && strings.TrimSpace(name) != authCookieName {
				keep = append(keep, c)
			}
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}

// stripLoginSetCookie keeps the owner's box from replacing our login.
func stripLoginSetCookie(h http.Header) {
	lines := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, line := range lines {
		if name, _, _ := strings.Cut(line, "="); strings.TrimSpace(name) != authCookieName {
			h.Add("Set-Cookie", line)
		}
	}
}

func (p *portal) newJoinedProxy(s portalSession) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", s.BoxID
			pr.Out.Host = portalOwnerHost
			stripLoginCookie(pr.Out.Header)
			pr.Out.Header.Del(portalBrowserHostHeader)
			if strings.HasPrefix(pr.In.URL.Path, "/api/") {
				if pr.Out.Header.Get("Origin") != "" {
					pr.Out.Header.Set("Origin", "http://"+portalOwnerHost)
				}
				return
			}
			// A pane: its app gets what it would get from a browser on the
			// owner's box.
			for _, k := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded"} {
				if v := pr.In.Header.Values(k); len(v) > 0 {
					pr.Out.Header[k] = v
				}
			}
			if pr.In.TLS != nil && pr.In.Header.Get("X-Forwarded-Proto") == "" {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			}
			host := pr.In.Host
			if strings.HasPrefix(pr.In.URL.Path, portalPanePath) && bareAddress(pr.In) {
				host = portalBareHost
			}
			pr.Out.Header.Set(portalBrowserHostHeader, host)
		},
		Transport:     p.transport,
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			stripLoginSetCookie(resp.Header)
			if loc := resp.Header.Get("Location"); loc != "" {
				if browser, ok := resp.Request.Context().Value(browserHostKey{}).(string); ok {
					resp.Header.Set("Location", strings.Replace(loc, "://"+portalBareHost+"/", "://"+browser+"/", 1))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("team portal: %s on %q: %v", r.URL.Path, s.Box, err)
			}
			p.mu.Lock()
			box := s.Box
			if j := p.joined[s.UUID]; j != nil {
				box = j.box
			}
			p.mu.Unlock()
			http.Error(w, "Cannot reach "+box+" through the team portal", http.StatusBadGateway)
		},
	}
}

// bound ties a request to the joined session: letting go of one ends the other.
func (j *joinedSession) bound(r *http.Request) (*http.Request, func()) {
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(j.ctx, cancel)
	return r.WithContext(ctx), func() { stop(); cancel() }
}

func (j *joinedSession) forward(w http.ResponseWriter, r *http.Request) {
	// Checked here, as the owner's box does not know our addresses. Not for
	// Preview's own port, where our sessions do not check either: one app may
	// connect to another.
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && !checkWebSocketOrigin(r) &&
		!strings.HasPrefix(r.URL.Path, portalPanePath+j.info.UUID+"/preview/") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r, done := j.bound(r)
	defer done()
	j.proxy.ServeHTTP(w, r)
}

type (
	browserHostKey struct{}
	bareAddressKey struct{}
)

// bareAddress is true for a request to a pane's port whose Host only names
// this box: the owner's box must not take it for the name of an app.
func bareAddress(r *http.Request) bool {
	bare, _ := r.Context().Value(bareAddressKey{}).(bool)
	return bare
}

// previewHostIsBare says whether host is this box's own address for its Preview
// listener on port, rather than {app}.{address}. See resolvePreviewVhost.
func previewHostIsBare(host string, port int) bool {
	label, _, ok := splitLeftmostLabel(host)
	if !ok || label == previewReachLabel() {
		return true
	}
	// {port}.{hostname}: how a tunnel or SWE_PUBLIC_HOSTNAME reaches us.
	name, p, parsed := parsePreviewLabel(label)
	return parsed && name == "" && p == port
}

// startPanes opens the ports a session of our own would have. A pane whose port
// cannot be opened is not shown, as in single-port mode: see serveTeamData.
func (j *joinedSession) startPanes() {
	j.panePorts = map[string]int{}
	ports := map[string]int{
		"preview": previewProxyPort(j.slot),
		"vnc":     vncProxyPort(vncPortFromPreview(j.slot)),
		"files":   filesProxyPort(filesPortFromPreview(j.slot)),
	}
	if j.page.SessionMode == "chat" {
		ports["agentchat"] = agentChatProxyPort(agentChatPortFromPreview(j.slot))
	}
	for pane, port := range ports {
		prefix := portalPanePath + j.info.UUID + "/" + pane
		cors := corsWrapper
		if pane == "preview" {
			cors = previewCORS
		}
		handler := cors(requireAuthCookie(serverPassword(),
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := context.WithValue(r.Context(), browserHostKey{}, r.Host)
				if pane == "preview" {
					ctx = context.WithValue(ctx, bareAddressKey{}, previewHostIsBare(r.Host, port))
				}
				r = r.Clone(ctx)
				if r.URL.RawPath != "" {
					r.URL.RawPath = prefix + r.URL.RawPath
				}
				r.URL.Path = prefix + r.URL.Path
				j.forward(w, r)
			})))
		reached := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			j.noteReached(r)
			handler.ServeHTTP(w, r)
		})
		if srv := startProxyListener("joined "+pane, j.info.UUID, fmt.Sprintf(":%d", port), reached); srv != nil {
			j.panePorts[pane] = port
			j.paneServers = append(j.paneServers, srv)
		}
	}
}

// firstPathSegment returns the first "/"-delimited segment of s.
func firstPathSegment(s string) string {
	if i := strings.IndexByte(s, '/'); i >= 0 {
		return s[:i]
	}
	return s
}

// sessionUUIDFromPath extracts the session UUID a request path targets, for the
// route shapes that resolve to one live session. ok is false for paths that
// carry no session UUID (static assets, /terminal-ui.js, /ssl/*, favicon, ...).
func sessionUUIDFromPath(path string) (string, bool) {
	switch {
	case strings.HasPrefix(path, "/session/"):
		return firstPathSegment(path[len("/session/"):]), true
	case strings.HasPrefix(path, "/ws/"):
		return firstPathSegment(path[len("/ws/"):]), true
	case strings.HasPrefix(path, "/proxy/"):
		return firstPathSegment(path[len("/proxy/"):]), true
	case strings.HasPrefix(path, "/api/session/"):
		return firstPathSegment(path[len("/api/session/"):]), true
	}
	return "", false
}

// routeJoined serves the paths of teammates' sessions and reports whether r was
// one. A session of our own with the same uuid always wins.
func (p *portal) routeJoined(w http.ResponseWriter, r *http.Request) bool {
	if p.routeTeamRecording(w, r) {
		return true
	}
	id, ok := sessionUUIDFromPath(r.URL.Path)
	if !ok || id == "" {
		return false
	}
	p.mu.Lock()
	off := p.state.Role == portalOff
	_, shared := p.listedLocked()
	listed, isListed := shared[id]
	was, isGone := p.gone[id]
	p.mu.Unlock()
	if off || p.opts.findSession(id) != nil {
		return false
	}
	j := p.joinedFor(id, r.URL.Query().Get("parent"))

	switch {
	case strings.HasPrefix(r.URL.Path, "/session/"):
		if j == nil && !isListed {
			return false
		}
		p.serveJoinedPage(w, r, j, id, listed)
	case strings.HasPrefix(r.URL.Path, "/ws/"):
		switch {
		case j != nil:
			p.relayJoinedWS(w, r, j)
		case isListed:
			// An open tab after Leave or a restart here. Only opening the
			// page joins, or Leave would undo itself.
			refuseGone(w, r, id, true, "")
		case isGone: // its own box said so
			refuseGone(w, r, id, false, p.whyGone(r.Context(), was))
		case r.URL.Query().Get("team") != "" && p.maybeLater():
			http.Error(w, "still connecting to the team portal", http.StatusServiceUnavailable)
		default:
			return false
		}
	case r.URL.Path == "/api/session/"+id+"/join" && (isListed || j != nil && id == j.info.UUID):
		p.serveJoin(w, r, j, listed)
	case j == nil:
		return false
	case r.URL.Path == "/api/session/"+j.info.UUID+"/leave":
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		p.mu.Lock()
		mine := p.joined[j.info.UUID] == j
		if mine {
			delete(p.joined, j.info.UUID)
		}
		p.mu.Unlock()
		if mine {
			releaseJoined(j, "the user left")
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		p.mu.Lock()
		box := j.box
		p.mu.Unlock()
		if r.URL.Path == "/api/session/"+j.info.UUID+"/trust-pages" {
			j.handleTrust(w, r, box)
			return true
		}
		j.serveTeamData(w, r, box)
	}
	return true
}

// maybeLater is true for a session that is not on the lists but may be soon:
// just after a restart, here or on the host, boxes are still connecting.
func (p *portal) maybeLater() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	since := p.started
	if p.state.Role == portalMember {
		_, _, l := p.member.snapshot()
		if l == nil || !l.listed {
			return true
		}
		since = l.since
	}
	return time.Since(since) < p.opts.settleAfter
}

func (p *portal) serveJoinedPage(w http.ResponseWriter, r *http.Request, j *joinedSession, id string, listed portalSession) {
	if j == nil {
		var err error
		if j, err = p.joinSession(r.Context(), listed); err != nil {
			log.Printf("team portal: could not open session %s of %q: %v", id, listed.Box, err)
			http.Error(w, "Could not open this session: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	d := j.page
	p.mu.Lock()
	d.TeamBox = j.box
	p.mu.Unlock()
	if id != j.info.UUID { // its Terminal pane
		d.UUID, d.Assistant, d.AssistantName, d.SessionMode = id, "shell", "Terminal", "terminal"
	}
	renderSessionPage(w, d)
}

// serveJoin opens a session here without its page, for the homepage's Preview
// button, and says where Preview answers. The answer has the names of a
// /api/sessions/live entry, which the button of our own sessions reads.
func (p *portal) serveJoin(w http.ResponseWriter, r *http.Request, j *joinedSession, listed portalSession) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if j == nil {
		var err error
		if j, err = p.joinSession(r.Context(), listed); err != nil {
			log.Printf("team portal: could not open session %s of %q: %v", listed.UUID, listed.Box, err)
			writeJSONStatus(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
	}
	out := map[string]any{"uuid": j.info.UUID, "publicHostname": getLiveTunnelHostname()}
	if port := j.panePorts["preview"]; port != 0 {
		out["previewProxyPort"] = port
	}
	writeJSONStatus(w, http.StatusOK, out)
}

// whyGone asks the owner's box what happened to a session that left the list:
// "ended", "unshared", or "" when it cannot say.
func (p *portal) whyGone(ctx context.Context, s portalSession) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.BoxID+portalSessionPath+s.UUID, nil)
	if err != nil {
		return ""
	}
	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		return "" // away; the page then names both
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusGone:
		return "unshared"
	case http.StatusNotFound:
		return "ended"
	}
	return ""
}

// refuseGone tells an open page its session is not here, the way
// handleWebSocket does.
func refuseGone(w http.ResponseWriter, r *http.Request, id string, canRejoin bool, reason string) {
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("team portal: upgrade failed: %v", err)
		return
	}
	defer c.Close()
	c.WriteJSON(map[string]any{"type": "session_gone", "uuid": id, "canResume": false, "canRejoin": canRejoin, "reason": reason})
	c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4003, "session gone"))
}

// relayJoinedWS carries the terminal's WebSocket. It is relayed message by
// message because some messages hold addresses that only mean something on the
// owner's box.
func (p *portal) relayJoinedWS(w http.ResponseWriter, r *http.Request, j *joinedSession) {
	if !checkWebSocketOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r, done := j.bound(r)
	defer done()
	dialer := websocket.Dialer{
		HandshakeTimeout: 20 * time.Second,
		NetDialContext:   func(context.Context, string, string) (net.Conn, error) { return p.dialBox(j.info.BoxID) },
	}
	owner, _, err := dialer.DialContext(r.Context(), "ws://"+j.info.BoxID+r.URL.RequestURI(),
		http.Header{"User-Agent": {r.UserAgent()}, "Origin": {"http://" + portalOwnerHost}, "Host": {portalOwnerHost}})
	if err != nil {
		log.Printf("team portal: terminal of session %s on %q: %v", j.info.UUID, j.info.Box, err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	defer owner.Close()
	browser, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("team portal: upgrade failed: %v", err)
		return
	}
	defer browser.Close()
	defer context.AfterFunc(r.Context(), func() { owner.Close(); browser.Close() })()

	ended := make(chan struct{}, 2)
	relay := func(name string, dst, src *websocket.Conn, edit func([]byte) []byte) {
		defer recoverGoroutine("team portal terminal " + name)
		defer func() { ended <- struct{}{} }()
		for {
			mt, b, err := src.ReadMessage()
			if err != nil {
				// Pass the reason on: the page acts on some of the codes.
				var ce *websocket.CloseError
				if errors.As(err, &ce) && ce.Code != websocket.CloseAbnormalClosure && ce.Code != websocket.CloseNoStatusReceived {
					dst.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(ce.Code, ce.Text), time.Now().Add(5*time.Second))
				}
				return
			}
			if edit != nil && mt == websocket.TextMessage {
				b = edit(b)
			}
			if dst.WriteMessage(mt, b) != nil {
				return // the other direction reports it
			}
		}
	}
	go relay("owner->browser", browser, owner, j.localize)
	go relay("browser->owner", owner, browser, nil)
	<-ended
}

// localize replaces what is only true on the owner's box in a message for the
// page.
func (j *joinedSession) localize(b []byte) []byte {
	if !bytes.Contains(b, []byte(`"status"`)) && !bytes.Contains(b, []byte(`"session_gone"`)) {
		return b
	}
	m := map[string]json.RawMessage{}
	var typ string
	if json.Unmarshal(b, &m) != nil || json.Unmarshal(m["type"], &typ) != nil {
		return b
	}
	set := func(k string, v any) {
		if raw, err := json.Marshal(v); err == nil {
			m[k] = raw
		}
	}
	switch typ {
	case "session_gone": // its recordings are not here either
		set("canResume", false)
		set("hasChat", false)
		set("hasTerminal", false)
	case "status":
		for _, k := range []string{"previewProxyPort", "vncProxyPort", "filesProxyPort", "agentChatProxyPort", "tunnelStatus"} {
			delete(m, k)
		}
		var chat int
		json.Unmarshal(m["agentChatPort"], &chat) // absent = no chat
		for pane, k := range map[string]string{"preview": "previewProxyPort", "vnc": "vncProxyPort", "files": "filesProxyPort", "agentchat": "agentChatProxyPort"} {
			if port := j.panePorts[pane]; port != 0 && (pane != "agentchat" || chat != 0) {
				set(k, port)
			}
		}
		set("publicPort", 0)
		set("originUUID", "")
		// The suffix stays the owner's, whose box turns names into apps; the
		// addresses to try are ours.
		set("previewReachCandidates", previewReachCandidates())
		set("publicHostname", getLiveTunnelHostname())
		if ts := getLiveTunnelStatus(); ts.State != "" {
			set("tunnelStatus", ts)
		}
	default:
		return b
	}
	out, err := json.Marshal(m)
	if err != nil {
		return b
	}
	return out
}
