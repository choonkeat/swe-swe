package main

// portal_guest.go -- what a guest may do in a shared session.
//
// A guest is anybody whose request came over a portal link. They watch, talk to
// the people in the chat, edit files (portal_guest_edit.go), and use the
// session's own app in Preview. Everything else is refused here, on the user's box; the guest's page only leaves out
// what would not work.
//
// guestMayPane and ownerSessionActions are the whole list of requests. The
// messages inside a WebSocket are checked where they are relayed: the terminal
// in handleWebSocket, the chat in handleWebSocketRelay, Agent View in
// portal_guest_vnc.go.

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/gorilla/websocket"

	agentproxy "github.com/choonkeat/agent-reverse-proxy"
)

const (
	// chatGuestHeader tells agent-chat that a connection is a guest's, and
	// chatKnowsGuestsHeader is its answer (agent-chat's guest.go).
	chatGuestHeader       = "X-Swe-Swe-Guest"
	chatKnowsGuestsHeader = "X-Agent-Chat-Guests"
)

// isGuest is true for a request that came over a portal link.
func isGuest(ctx context.Context) bool { return chatSender(ctx) != nil }

func onlyReads(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead
}

// guestMayPane is the list of what a guest may ask of a session's panes. p is
// the path below the pane.
func guestMayPane(sess *Session, r *http.Request, pane, p string) bool {
	switch pane {
	case "preview":
		// The user's own choice of app is theirs to change.
		return p != previewVhostPinPath || onlyReads(r)
	case "vnc":
		return onlyReads(r)
	case "files":
		return onlyReads(r) || isGuestSave(r)
	case "agentchat":
		return guestMayChat(r, p)
	}
	return false
}

func guestMayChat(r *http.Request, p string) bool {
	if path.Clean(p) != strings.TrimSuffix(p, "/") && p != "/" {
		return false // no two ways to write an address
	}
	switch p {
	case "/upload", "/upload/start", "/upload/chunk", "/upload/finish", "/upload/cancel", "/autocomplete":
		return r.Method == http.MethodPost
	case "/api/changelog", "/api/chatlog-path":
		return onlyReads(r)
	}
	if strings.HasPrefix(p, "/api/mcp-app/page/") {
		return onlyReads(r)
	}
	for _, private := range []string{"/api", "/mcp"} {
		if p == private || strings.HasPrefix(p, private+"/") {
			return false
		}
	}
	return onlyReads(r) // the page, its files, uploads, and /ws
}

// guestPreview is Preview as guests get it. It has a DebugHub of its own: on
// the user's, a guest's page would answer the agent's questions about the page,
// and move the user's Preview along with the guest's.
type guestPreview struct {
	port http.Handler // at the root of an address of its own
	path http.Handler // below /proxy/{uuid}/preview
}

func newGuestPreview(sess *Session, target *url.URL) *guestPreview {
	hub := agentproxy.NewDebugHub()
	port, err := agentproxy.New(agentproxy.Config{
		Target:      target,
		ToolPrefix:  "preview",
		ThemeCookie: "swe-swe-theme",
		Hub:         hub,
		ResolveTarget: func(inboundHost string) (*url.URL, string, bool) {
			return previewResolveTarget(inboundHost, sess)
		},
		CookieDomainRewrite: previewCookieDomainRewrite,
	})
	if err != nil {
		log.Printf("Warning: no Preview for guests of session %s: %v", sess.UUID, err)
		return nil
	}
	byPath, err := agentproxy.New(agentproxy.Config{
		BasePath:    "/proxy/" + sess.UUID + "/preview",
		Target:      target,
		ToolPrefix:  "preview",
		ThemeCookie: "swe-swe-theme",
		Hub:         hub,
	})
	if err != nil {
		log.Printf("Warning: no Preview for guests of session %s: %v", sess.UUID, err)
		return nil
	}
	return &guestPreview{port: previewVhostPinHandler(sess, onlyOwnPorts(sess, port)), path: byPath}
}

// onlyOwnPorts refuses addresses like 5432.lvh.me: Preview reaches any port of
// this machine by name, and a guest may use the session's app, and the one the
// user picked, not whatever else listens here.
func onlyOwnPorts(sess *Session, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		label, _, _ := splitLeftmostLabel(r.Host)
		if port, _, ok := resolvePreviewVhost(label, sess); ok && port != sess.PreviewPort {
			if pin := sess.getVhostPin(); pin == nil || pin.Port != port {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// guestPane returns the handler for a guest's request to a pane, or nil if it
// is not on the list. byPath is the /proxy/{uuid}/{pane} form.
func guestPane(sess *Session, r *http.Request, pane, p string, byPath bool) http.Handler {
	if !guestMayPane(sess, r, pane, p) {
		return nil
	}
	if pane == "agentchat" {
		next := guestPaneHandler(sess, pane, byPath)
		if next == nil {
			return nil
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), guestChatKey{}, sess)))
		})
	}
	if pane == "files" && isGuestSave(r) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveGuestSave(sess, w, r, p) })
	}
	return guestPaneHandler(sess, pane, byPath)
}

// guestChatKey carries the *Session whose chat a guest opens to the chat relay.
type guestChatKey struct{}

func (s *Session) setGuestChatReadOnly(on bool) {
	if s.guestChatReadOnly.Swap(on) != on {
		s.BroadcastStatus()
	}
}

func guestPaneHandler(sess *Session, pane string, byPath bool) http.Handler {
	sess.mu.RLock()
	defer sess.mu.RUnlock()
	switch {
	case pane == "preview" && sess.guestPreview == nil:
		return nil
	case pane == "preview" && byPath:
		return sess.guestPreview.path
	case pane == "preview":
		return sess.guestPreview.port
	case byPath:
		return http.HandlerFunc(serveProxyRoute)
	}
	return sess.paneHandlers[pane]
}

// refuseNewTerminal answers a guest whose Terminal pane the user has not opened
// yet. The code makes the page try again.
func refuseNewTerminal(w http.ResponseWriter, r *http.Request) {
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("team portal: upgrade failed: %v", err)
		return
	}
	defer c.Close()
	c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "not open yet"))
}
