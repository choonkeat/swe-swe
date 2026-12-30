package main

// portal_link.go -- one connection between a joined box and the portal host:
// a WebSocket the joined box dialed, carrying many streams (newPortalMux).
// Both ends introduce themselves in the first message, before any stream.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

// portalProtocol changes when the link's wire format does, or what a box
// promises the others. A box below portalOldestProtocol is refused by the host
// (portal_refuse.go); any other mismatch is only reported.
//
//	1: swe-swe 2.49.0 and older: everyone on the portal has full control
//	2: the owner's box enforces the guest rules (portal_guest.go)
//	3: a joining box proves that its id is its own (portal_identity.go)
const (
	portalProtocol       = 3
	portalOldestProtocol = 3
)

const (
	portalHandshakeTimeout = 10 * time.Second
	portalWriteTimeout     = 60 * time.Second
	portalMaxMessage       = 4 << 20
)

// portalPeer is how a box introduces itself.
type portalPeer struct {
	BoxID    string `json:"box_id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
}

type portalHello struct {
	Op string `json:"op"`
	portalPeer
	// Proof is the joining box's signature: portal_identity.go.
	Proof string `json:"proof,omitempty"`
}

// portalConn adds liveness to a WebSocket: anything received proves the peer
// is there, and a write that cannot finish fails instead of blocking for ever.
type portalConn struct {
	*websocket.Conn
	deadAfter time.Duration
}

func newPortalConn(ws *websocket.Conn, deadAfter time.Duration) *portalConn {
	c := &portalConn{ws, deadAfter}
	ws.SetReadLimit(portalMaxMessage)
	c.alive()
	ws.SetPongHandler(func(string) error { c.alive(); return nil })
	ws.SetPingHandler(func(data string) error {
		c.alive()
		err := ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(portalHandshakeTimeout))
		if errors.Is(err, websocket.ErrCloseSent) {
			return nil
		}
		return err
	})
	return c
}

func (c *portalConn) alive() { c.SetReadDeadline(time.Now().Add(c.deadAfter)) }

func (c *portalConn) ReadMessage() (int, []byte, error) {
	mt, p, err := c.Conn.ReadMessage()
	if err == nil {
		c.alive()
	}
	return mt, p, err
}

// WriteMessage is only called under the mux's writeMu.
func (c *portalConn) WriteMessage(mt int, p []byte) error {
	c.SetWriteDeadline(time.Now().Add(portalWriteTimeout))
	return c.Conn.WriteMessage(mt, p)
}

func (c *portalConn) ping() error {
	return c.WriteControl(websocket.PingMessage, nil, time.Now().Add(portalHandshakeTimeout))
}

// handshake is the joining side's: introduce ourselves, then wait for the host,
// which reads first so that it can refuse us instead of answering. Call it
// before the mux owns the conn.
func (c *portalConn) handshake(self portalPeer, proof string) (portalPeer, error) {
	if err := c.sendHello(self, proof); err != nil {
		return portalPeer{}, err
	}
	h, err := c.readHello()
	return h.portalPeer, err
}

func (c *portalConn) sendHello(self portalPeer, proof string) error {
	b, err := json.Marshal(portalHello{Op: "hello", portalPeer: self, Proof: proof})
	if err != nil {
		return err
	}
	return c.WriteMessage(tunnelTextMessage, b)
}

func (c *portalConn) readHello() (portalHello, error) {
	c.SetReadDeadline(time.Now().Add(portalHandshakeTimeout))
	mt, data, err := c.ReadMessage()
	if err != nil {
		return portalHello{}, fmt.Errorf("no introduction from the other box: %w", err)
	}
	var h portalHello
	if mt != tunnelTextMessage || json.Unmarshal(data, &h) != nil || h.Op != "hello" || h.BoxID == "" || len(h.BoxID) > 64 {
		return portalHello{}, errors.New("the other box did not introduce itself")
	}
	h.Name = cleanPortalName(h.Name)
	h.Version = cleanPortalName(h.Version)
	return h, nil
}

// cleanPortalName makes a peer's text safe to log and list.
func cleanPortalName(s string) string { return cleanPortalText(s, 80) }

func cleanPortalText(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

// portalLink is one live connection.
type portalLink struct {
	// peer.Name can change while the link is up, so it is guarded by portal.mu.
	// On the host it is the name the box is shown under: portal_names.go.
	peer  portalPeer
	wants string // host: what the box calls itself. Guarded likewise.
	since time.Time
	mux   *tunnelMux
	// sessions is the last list the other end sent. Guarded by portal.mu.
	sessions []portalSession
	listed   bool // a list has arrived
	// recordings likewise: see portal_recordings.go. Guarded by portal.mu.
	recordings []portalRecording
	boxes      []string          // from the host: the boxes it covers
	names      map[string]string // from the host: see tunnelControl.Names
}
