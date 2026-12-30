package main

// portal_refuse.go -- the host turns away boxes that are too old. The guest
// rules are enforced on the machine that runs a session, so one from before
// them (protocol 1) would give everyone on the portal full control. One from
// before protocol 3 cannot prove its box id. The whole box is refused: swe-swe
// 2.49.0 can show its user why a connection failed, but not that one session is
// left out.

import (
	"errors"
	"log"
	"sort"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// portalCloseTooOld is the WebSocket close code of a refusal.
	portalCloseTooOld = 4001
	// portalTooOldReason is read by the refused box's user. 2.49.0 shows it as
	// "Trying to reach HOST... (no introduction from the other box: websocket:
	// close 4001: REASON)". A close frame has room for 123 bytes.
	portalTooOldReason = "the swe-swe on this machine is too old for this team portal; update it to connect again"

	portalMaxRefused = 50
	// A box that has not tried for this long is not listed any more.
	portalRefusedFor = 24 * time.Hour
)

type portalRefusedBox struct {
	portalPeer
	LastTry time.Time `json:"last_try"`
}

// refuseTooOld ends a connection whose hello was read, instead of answering it.
func (c *portalConn) refuseTooOld() {
	msg := websocket.FormatCloseMessage(portalCloseTooOld, portalTooOldReason)
	if err := c.WriteControl(websocket.CloseMessage, msg, time.Now().Add(portalHandshakeTimeout)); err != nil {
		log.Printf("team portal: could not tell a box that it is too old: %v", err)
	}
	c.Close()
}

// noteRefused remembers a box for the host's Settings. It tries again every
// half minute, so only the first time is logged.
func (p *portal) noteRefused(peer portalPeer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old, known := p.refused[peer.BoxID]
	if !known && len(p.refused) >= portalMaxRefused {
		oldest := ""
		for id, b := range p.refused {
			if oldest == "" || b.LastTry.Before(p.refused[oldest].LastTry) {
				oldest = id
			}
		}
		delete(p.refused, oldest)
	}
	p.refused[peer.BoxID] = portalRefusedBox{peer, time.Now()}
	if !known || old.portalPeer != peer {
		log.Printf("team portal: refused %q: its swe-swe %s (protocol %d) is too old", peer.Name, peer.Version, peer.Protocol)
	}
}

func (p *portal) refusedLocked() []portalRefusedBox {
	var out []portalRefusedBox
	for id, b := range p.refused {
		if time.Since(b.LastTry) > portalRefusedFor {
			delete(p.refused, id)
			continue
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Name < b.Name || a.Name == b.Name && a.BoxID < b.BoxID
	})
	return out
}

// portalRefusal is the host's reason, as the refused box shows it.
type portalRefusal string

func (r portalRefusal) Error() string { return string(r) }

// explainPortalRefusal finds the host's reason in a failed handshake.
func explainPortalRefusal(err error) error {
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != portalCloseTooOld {
		return err
	}
	if reason := cleanPortalText(ce.Text, 123); reason != "" {
		return portalRefusal(reason)
	}
	return portalRefusal(portalTooOldReason)
}
