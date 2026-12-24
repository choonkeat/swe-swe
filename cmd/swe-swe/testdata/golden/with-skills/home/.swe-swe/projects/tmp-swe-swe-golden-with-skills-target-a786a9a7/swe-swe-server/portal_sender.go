package main

// portal_sender.go -- "from Ann's machine" on a chat message typed on a
// teammate's box.
//
// The name comes from the links, never from the browser: the host knows which
// box each link belongs to, and tells the owner's box when it passes a stream
// on. The chat relay here then tells agent-chat, on a connection only this
// server can open that way (agent-chat's sender.go is the other end). An older
// agent-chat ignores all of it, and shows no name.

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"strings"

	"github.com/gorilla/websocket"
)

// chatSenderKeyHeader carries a random key to agent-chat. It proves later
// "sender" frames are ours; the browser never sees it.
const chatSenderKeyHeader = "X-Swe-Swe-Sender-Key"

// unknownTeammate stands in when the host is too old to say who it is.
const unknownTeammate = "a teammate"

type chatSenderKey struct{}

// chatSender returns a func for the current name of the teammate's box a
// request came from, or nil for a request of this box's own.
func chatSender(ctx context.Context) func() string {
	name, _ := ctx.Value(chatSenderKey{}).(func() string)
	return name
}

// senderName is the current name of the box that opened c. The host goes by the
// link; a joined box has one link, to the host, and takes the host's word.
func (p *portal) senderName(c portalStreamConn) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := c.link.peer.Name
	if p.state.Role != portalHost {
		name = cleanPortalName(c.link.names[c.from])
	}
	if name == "" {
		return unknownTeammate
	}
	return name
}

// senderTeller names the sender to agent-chat ahead of a teammate's messages.
// A nil one does nothing.
type senderTeller struct {
	name      func() string
	key, told string
}

func newSenderTeller(ctx context.Context) *senderTeller {
	if name := chatSender(ctx); name != nil {
		return &senderTeller{name: name, key: randomHex(16)}
	}
	return nil
}

func (s *senderTeller) header() http.Header {
	if s == nil {
		return nil
	}
	return http.Header{chatSenderKeyHeader: {s.key}}
}

// tell is called before each frame, so a renamed machine's next message has its
// new name.
func (s *senderTeller) tell(agentChat *websocket.Conn) error {
	if s == nil {
		return nil
	}
	name := s.name()
	if name == s.told {
		return nil
	}
	b, err := json.Marshal(map[string]string{"type": "sender", "key": s.key, "name": name})
	if err != nil {
		return err
	}
	s.told = name
	return agentChat.WriteMessage(websocket.TextMessage, b)
}

// unlabelledChatPath is where agent-chat takes messages from this box's server
// and agent. A teammate's browser has no use for it, and what it posted there
// would look typed on this machine.
func unlabelledChatPath(p string) bool {
	p = path.Clean("/" + p)
	return p == "/mcp" || strings.HasPrefix(p, "/mcp/")
}
