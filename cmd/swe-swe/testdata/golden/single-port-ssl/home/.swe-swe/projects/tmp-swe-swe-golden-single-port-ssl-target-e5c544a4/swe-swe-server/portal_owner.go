package main

// portal_owner.go -- the owner's side of a joined session: requests that other
// boxes send over the link are answered here, for shared sessions and their
// recordings only.
//
// A stream carries plain HTTP/1.1. Its target is the id of the box it is for;
// the host passes streams for other boxes on. There is no login on this side:
// holding the team key is what lets a box in, and everyone on the portal is a
// guest in a shared session (portal_guest.go). Everything else is 404.

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// portalSessionPath + uuid answers what the guest's page needs to know. It
// exists only on links; the browser never sees it.
const portalSessionPath = "/swe-swe-portal/session/"

// portalPanePath + uuid/pane/... is a pane as its own port serves it, where
// /proxy/{uuid}/... is the form for a page on the main port. Also only on links.
const portalPanePath = "/swe-swe-portal/pane/"

// portalBrowserHostHeader tells the owner's box the Host the browser used.
// Panes need it: Preview picks an app by it, and redirects are built from it.
const portalBrowserHostHeader = "X-Swe-Swe-Portal-Host"

// ownerSessionActions are the /api/session/{uuid}/ calls a joined page makes.
// Not here: anything that changes the session, and calls meant for agents.
var ownerSessionActions = map[string]http.HandlerFunc{
	"vnc-ready":     handleVNCReadyAPI,
	"files-ready":   handleFilesReadyAPI,
	"preview-ready": handlePreviewReadyAPI,
}

// portalAddr names the far end of a stream in logs.
type portalAddr struct{}

func (portalAddr) Network() string { return "portal" }
func (portalAddr) String() string  { return "team-portal" }

// portalStreamConn is a stream as net/http wants it.
type portalStreamConn struct {
	*tunnelStream
	link *portalLink // on the owner's side: the link it came over
}

func (portalStreamConn) LocalAddr() net.Addr  { return portalAddr{} }
func (portalStreamConn) RemoteAddr() net.Addr { return portalAddr{} }

// oneConnListener hands http.Server a single connection.
type oneConnListener struct {
	once sync.Once
	conn net.Conn
}

func (l *oneConnListener) Accept() (c net.Conn, err error) {
	err = io.EOF
	l.once.Do(func() { c, err = l.conn, nil })
	return c, err
}
func (l *oneConnListener) Close() error   { return nil }
func (l *oneConnListener) Addr() net.Addr { return portalAddr{} }

type portalConnKey struct{}

func (p *portal) newOwnerServer() *http.Server {
	return &http.Server{
		Handler:           http.HandlerFunc(p.serveOwner),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			ctx = context.WithValue(ctx, portalConnKey{}, c)
			if c, ok := c.(portalStreamConn); ok && c.link != nil {
				ctx = context.WithValue(ctx, chatSenderKey{}, func() string { return p.senderName(c) })
			}
			return ctx
		},
	}
}

// handleStream serves a stream the other end of from opened: for this box, or
// on the host for another one.
func (p *portal) handleStream(from *portalLink, s *tunnelStream, target string) {
	p.mu.Lock()
	mine := target == p.state.BoxID && p.state.Role != portalOff
	var next *portalLink
	var nextName string
	if p.state.Role == portalHost {
		if next = p.links[target]; next != nil {
			nextName = next.peer.Name
		}
	}
	p.mu.Unlock()
	switch {
	case mine:
		// Serve returns once it has the connection, which it goes on serving.
		if err := p.ownerServer.Serve(&oneConnListener{conn: portalStreamConn{s, from}}); err != nil && err != io.EOF {
			log.Printf("team portal: cannot serve a stream: %v", err)
			s.Close()
		}
	case next != nil && next != from:
		out, err := next.mux.open(tunnelControl{Target: target, From: from.peer.BoxID})
		if err != nil {
			log.Printf("team portal: cannot pass a stream on to %q: %v", nextName, err)
			s.Close()
			return
		}
		pipeStreams(s, out)
	default:
		s.Close() // that box is not connected; the guest reports it
	}
}

// pipeStreams copies both ways until either side ends, then ends both. A
// stream's Close is sent after everything written to it.
func pipeStreams(a, b *tunnelStream) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src *tunnelStream) {
		defer recoverGoroutine("team portal relay")
		defer wg.Done()
		defer dst.Close()
		defer src.Close()
		io.Copy(dst, src) // an error only means one side ended
	}
	go cp(a, b)
	cp(b, a)
	wg.Wait()
}

// sharedSession returns the top-level session id belongs to if it is shared on
// this portal: id itself, or the parent of a Terminal child.
func (p *portal) sharedSession(id string) *Session {
	hostname := p.hostname()
	if hostname == "" || id == "" {
		return nil
	}
	sess := p.opts.findSession(id)
	if sess != nil && sess.ParentUUID != "" {
		if sess.isEnding() {
			return nil
		}
		sess = p.opts.findSession(sess.ParentUUID)
	}
	if sess == nil || !sess.sharedOn(hostname) {
		return nil
	}
	return sess
}

func (s *Session) sharedOn(hostname string) bool {
	if s.reapable() {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.SharedOn == hostname && !s.ending
}

func (p *portal) serveOwner(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/recording/") {
		p.serveOwnerRecording(w, r)
		return
	}
	if strings.HasPrefix(path, portalRecordingPath) {
		p.serveOwnerUnshare(w, r)
		return
	}
	var id string
	var serve func()
	switch {
	case strings.HasPrefix(path, portalSessionPath):
		id = path[len(portalSessionPath):]
		if r.Method == http.MethodGet {
			serve = func() { serveSessionPageData(w, p.opts.findSession(id)) }
		}
	case strings.HasPrefix(path, "/ws/"):
		id = path[len("/ws/"):]
		serve = func() { handleWebSocket(w, r, id) }
		if p.opts.findSession(id) == nil {
			serve = func() { refuseNewTerminal(w, r) }
		}
	case strings.HasPrefix(path, "/proxy/"):
		var ok bool
		var rest string
		id, rest, ok = strings.Cut(path[len("/proxy/"):], "/")
		_, forAgents := proxyPreviewMCPPath(path)
		_, forShims := proxyOpenControlPath(path)
		pane, below, _ := strings.Cut(rest, "/")
		if sess := p.opts.findSession(id); ok && sess != nil && !forAgents && !forShims {
			if h := guestPane(sess, r, pane, "/"+below, true); h != nil {
				serve = func() { h.ServeHTTP(w, withBrowserHost(r)) }
			}
		}
	case strings.HasPrefix(path, portalPanePath):
		var rest string
		id, rest, _ = strings.Cut(path[len(portalPanePath):], "/")
		pane, below, ok := strings.Cut(rest, "/")
		if sess := p.opts.findSession(id); ok && sess != nil {
			if h := guestPane(sess, r, pane, "/"+below, false); h != nil {
				serve = func() {
					http.StripPrefix(portalPanePath+id+"/"+pane, h).ServeHTTP(w, withBrowserHost(r))
				}
			}
		}
	case strings.HasPrefix(path, "/api/session/"):
		var action string
		id, action, _ = strings.Cut(path[len("/api/session/"):], "/")
		if h := ownerSessionActions[action]; h != nil {
			serve = func() { h(w, r) }
		}
	}
	if serve == nil {
		http.NotFound(w, r)
		return
	}

	top := id
	if strings.HasPrefix(path, "/ws/") && p.opts.findSession(id) == nil {
		// The Terminal pane of a live shared session, which the user has not
		// opened yet.
		top = r.URL.Query().Get("parent")
	}
	// Tracked before the check, so unsharing cannot slip in between.
	conn, _ := r.Context().Value(portalConnKey{}).(net.Conn)
	defer p.trackOwnerConn(top, conn)()
	if p.sharedSession(top) == nil {
		if strings.HasPrefix(path, portalSessionPath) && p.unsharedButLive(id) {
			http.Error(w, "not shared any more", http.StatusGone)
			return
		}
		http.NotFound(w, r)
		return
	}
	serve()
}

// unsharedButLive tells a guest who was in a session that it did not end. Any
// session that was never shared stays unknown to other boxes.
func (p *portal) unsharedButLive(id string) bool {
	p.mu.Lock()
	was := p.wasShared[id]
	p.mu.Unlock()
	sess := p.opts.findSession(id)
	return was && sess != nil && !sess.reapable() && !sess.isEnding()
}

// withBrowserHost gives r the Host the browser used on the guest's box.
func withBrowserHost(r *http.Request) *http.Request {
	host := r.Header.Get(portalBrowserHostHeader)
	if host == "" {
		return r
	}
	r = r.Clone(r.Context())
	r.Host = host
	r.Header.Del(portalBrowserHostHeader)
	return r
}

// trackOwnerConn remembers that conn is serving session id until the returned
// func is called.
func (p *portal) trackOwnerConn(id string, conn net.Conn) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.serving[id] == nil {
		p.serving[id] = map[net.Conn]bool{}
	}
	p.serving[id][conn] = true
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.serving[id], conn)
		if len(p.serving[id]) == 0 {
			delete(p.serving, id)
		}
	}
}

// closeUnshared cuts off everyone still in a session that is no longer shared.
func (p *portal) closeUnshared() {
	p.mu.Lock()
	var ids []string
	for id := range p.serving {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	for _, id := range ids {
		if p.sharedSession(id) != nil {
			continue
		}
		p.mu.Lock()
		var conns []net.Conn
		for c := range p.serving[id] {
			conns = append(conns, c)
		}
		p.mu.Unlock()
		if len(conns) > 0 {
			log.Printf("team portal: session %s is not shared any more; closing %d connections", id, len(conns))
		}
		for _, c := range conns {
			if c != nil {
				c.Close()
			}
		}
	}
}

func serveSessionPageData(w http.ResponseWriter, sess *Session) {
	if sess == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	name := sess.AssistantConfig.Name
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(newSessionPageData(sess.UUID, sess.Assistant, name, sess.SessionMode, sess.WorkDir, true)); err != nil {
		log.Printf("team portal: sending session details failed: %v", err)
	}
}
