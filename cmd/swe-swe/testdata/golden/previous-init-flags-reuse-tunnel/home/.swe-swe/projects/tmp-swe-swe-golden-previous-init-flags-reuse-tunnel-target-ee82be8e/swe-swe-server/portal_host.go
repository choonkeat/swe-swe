package main

// portal_host.go -- the hosting side: accept links from the team's boxes.

import (
	"crypto/subtle"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// portalUpgrader needs no origin check: the caller proved it has the team key
// in a header, which no web page can make a browser send.
var portalUpgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
}

// handleConnect serves portalConnectPath. It is reachable without a login, so
// the team key is checked before anything else happens.
func (p *portal) handleConnect(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	st := p.state
	p.mu.Unlock()
	if st.Role != portalHost {
		http.NotFound(w, r)
		return
	}

	// The login limiter, in buckets of its own: one box with an old key must
	// not lock people behind the same proxy out of the login page.
	bucket := "portal:" + loginThrottleKey(r)
	if !p.opts.limiter.allow(bucket) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(key), []byte(st.Key)) != 1 {
		p.opts.limiter.record(bucket)
		log.Printf("team portal: refused a connection from %s: wrong team key", r.RemoteAddr)
		http.Error(w, "wrong team key", http.StatusUnauthorized)
		return
	}

	challenge := randomHex(32)
	ws, err := portalUpgrader.Upgrade(w, r, http.Header{portalChallengeHeader: {challenge}})
	if err != nil {
		log.Printf("team portal: upgrade from %s failed: %v", r.RemoteAddr, err)
		return
	}
	conn := newPortalConn(ws, p.opts.deadAfter)
	hello, err := conn.readHello()
	if err != nil {
		log.Printf("team portal: dropped %s: %v", r.RemoteAddr, err)
		conn.Close()
		return
	}
	peer := hello.portalPeer
	if peer.BoxID == st.BoxID {
		log.Printf("team portal: dropped %s: it has this box's own id", r.RemoteAddr)
		conn.Close()
		return
	}
	if peer.Protocol < portalOldestProtocol {
		p.noteRefused(peer)
		conn.refuseTooOld()
		return
	}
	if !hello.provesBoxID(challenge) {
		log.Printf("team portal: dropped %s, calling itself %q: it did not prove its box id", r.RemoteAddr, peer.Name)
		conn.Close()
		return
	}
	if err := conn.sendHello(p.self(st), ""); err != nil {
		log.Printf("team portal: dropped %s: %v", r.RemoteAddr, err)
		conn.Close()
		return
	}
	l := &portalLink{peer: peer, wants: peer.Name, since: time.Now()}
	l.mux = newPortalMux(conn, false, func(s *tunnelStream, target string) { p.handleStream(l, s, target) }, func(ctl tunnelControl) { p.receive(l, ctl) })
	l.mux.self = st.BoxID
	p.serveLink(l, st.Key)
}

// serveLink registers a joined box and runs its link until it ends. A second
// connection from the same box replaces the first, which is usually a dead one
// this side has not noticed yet. handleConnect checked that the id is its own.
func (p *portal) serveLink(l *portalLink, key string) {
	p.mu.Lock()
	if p.state.Role != portalHost || p.state.Key != key {
		// Hosting stopped or restarted while this box was introducing itself.
		p.mu.Unlock()
		l.mux.close()
		return
	}
	p.nameLinkLocked(l)
	name := l.peer.Name
	old := p.links[l.peer.BoxID]
	p.links[l.peer.BoxID] = l
	delete(p.refused, l.peer.BoxID) // it was updated
	p.mu.Unlock()
	if old != nil {
		log.Printf("team portal: %q reconnected; closing its previous link", name)
		old.mux.close()
	}
	log.Printf("team portal: %q joined (swe-swe %s, protocol %d)", name, l.peer.Version, l.peer.Protocol)

	done := make(chan struct{})
	go func() {
		defer recoverGoroutine("team portal session lists")
		p.sendLists(l, done)
	}()
	err := l.mux.run()
	close(done)
	l.mux.close()

	p.mu.Lock()
	name = l.peer.Name
	if p.links[l.peer.BoxID] == l {
		delete(p.links, l.peer.BoxID)
		p.changedLocked()
	}
	p.mu.Unlock()
	log.Printf("team portal: link to %q ended: %v", name, err)
}
