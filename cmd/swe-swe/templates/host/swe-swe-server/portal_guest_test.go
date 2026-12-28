package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestGuestMayPane(t *testing.T) {
	all := []string{"GET", "HEAD", "POST", "PUT", "DELETE", "PATCH"}
	reads, posts := "GET HEAD", "POST"
	for _, c := range []struct{ pane, path, methods string }{
		{"preview", "/", strings.Join(all, " ")},
		{"preview", "/api/anything", strings.Join(all, " ")},
		{"preview", previewVhostPinPath, reads},
		{"vnc", "/vnc_lite.html", reads},
		{"vnc", "/websockify", reads},
		{"files", "/README.md", reads},
		{"nothing", "/", ""},
		{"agentchat", "/", reads},
		{"agentchat", "/app.js", reads},
		{"agentchat", "/ws", reads},
		{"agentchat", "/uploads/a.png", reads},
		{"agentchat", "/api/changelog", reads},
		{"agentchat", "/api/chatlog-path", reads},
		{"agentchat", "/api/mcp-app/page/x", reads},
		{"agentchat", "/upload", posts},
		{"agentchat", "/upload/chunk", posts},
		{"agentchat", "/autocomplete", posts},
		{"agentchat", "/upload/other", reads},
		{"agentchat", "/mcp", ""},
		{"agentchat", "/mcp/orchestrator", ""},
		{"agentchat", "/api/mcp-app", ""},
		{"agentchat", "/api/mcp-app/call", ""},
		{"agentchat", "/api/mcp-app/allow", ""},
		{"agentchat", "/api/mcp-app/page/../call", ""},
		{"agentchat", "/api/secret", ""},
		{"agentchat", "/api/secret/", ""},
		{"agentchat", "/api/ctx-only", ""},
		{"agentchat", "/api/export", ""},
		{"agentchat", "/api/upload-rename", ""},
		{"agentchat", "/api/something-new", ""},
		{"agentchat", "//api/secret", ""},
		{"agentchat", "/x/../mcp", ""},
	} {
		for _, m := range all {
			got := guestMayPane(&Session{}, httptest.NewRequest(m, "/", nil), c.pane, c.path)
			if want := strings.Contains(" "+c.methods+" ", " "+m+" "); got != want {
				t.Errorf("%s %s%s: %v", m, c.pane, c.path, got)
			}
		}
	}
}

// What a VNC client sends, with what of it goes on.
func rfbSample() (in, want []byte) {
	be := binary.BigEndian
	add := func(pass bool, b ...byte) {
		in = append(in, b...)
		if pass {
			want = append(want, b...)
		}
	}
	zeros := func(first byte, n int) []byte { return append([]byte{first}, bytes.Repeat([]byte{4}, n-1)...) }
	add(true, []byte("RFB 003.008\n")...)
	add(true, 1)
	in, want = append(in, 0), append(want, 1) // exclusive becomes shared
	add(true, zeros(0, 20)...)
	enc := be.AppendUint16([]byte{2, 0}, 3)
	add(true, append(enc, bytes.Repeat([]byte{5}, 12)...)...)
	add(false, zeros(4, 8)...)
	add(true, zeros(3, 10)...)
	add(false, zeros(5, 6)...)
	add(false, append(be.AppendUint32([]byte{6, 0, 0, 0}, 5), "\x03\x03\x03\x03\x03"...)...)
	add(false, append(be.AppendUint32([]byte{6, 0, 0, 0}, 0xfffffffc), 0, 0, 0, 1)...) // extended: -4
	add(true, zeros(150, 10)...)
	add(true, 248, 0, 0, 0, 0, 0, 0, 1, 2, 9, 9)
	add(false, zeros(250, 4)...)
	add(false, append([]byte{251, 0, 0, 9, 0, 9, 1, 0}, zeros(0, 16)...)...)
	add(false, append([]byte{255, 0}, zeros(4, 10)...)...)
	add(true, zeros(3, 10)...)
	return in, want
}

func TestRFBViewOnly(t *testing.T) {
	in, want := rfbSample()
	run := func(pieces ...[]byte) (got []byte) {
		t.Helper()
		var f rfbViewOnly
		for _, p := range pieces {
			b, err := f.filter(p)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, b...)
		}
		return got
	}
	for i := 0; i <= len(in); i++ {
		if got := run(in[:i], in[i:]); !bytes.Equal(got, want) {
			t.Fatalf("cut at %d:\n%v\nwant\n%v", i, got, want)
		}
	}
	var bytewise [][]byte
	for i := range in {
		bytewise = append(bytewise, in[i:i+1])
	}
	if got := run(bytewise...); !bytes.Equal(got, want) {
		t.Errorf("byte by byte: %v", got)
	}

	const hello = "RFB 003.008\n\x01\x01"
	for name, bad := range map[string]string{
		"old version":          "RFB 003.003\n",
		"unknown security":     "RFB 003.008\n\x13",
		"unknown message":      hello + "\x07",
		"unknown QEMU message": hello + "\xff\x01",
		"huge clipboard":       hello + "\x06\x00\x00\x00\x7f\xff\xff\xff",
		"smallest negative":    hello + "\x06\x00\x00\x00\x80\x00\x00\x00",
		"long fence":           hello + "\xf8\x00\x00\x00\x00\x00\x00\x00\xff",
	} {
		var f rfbViewOnly
		if out, err := f.filter([]byte(bad)); err == nil || len(out) > len(hello) {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
	// With a password, 16 bytes of it are not messages.
	var f rfbViewOnly
	pw := "RFB 003.008\n\x02" + strings.Repeat("\x04", 16) + "\x01"
	if out, err := f.filter([]byte(pw)); err != nil || string(out) != pw {
		t.Errorf("password: %q, %v", out, err)
	}
}

// Only the relay may open a connection to the screen for a guest.
func TestGuestScreenUpgradesAreRelayed(t *testing.T) {
	through := false
	h := asTestGuest(viewOnlyForGuests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { through = true })))
	for _, up := range []string{"websocket", "WebSocket", "websocket, x", "x"} {
		r := httptest.NewRequest("GET", "/websockify", nil)
		r.Header.Set("Upgrade", up)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if through {
			t.Fatalf("Upgrade: %s went past the filter", up)
		}
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/vnc_lite.html", nil))
	if !through {
		t.Error("the viewer page did not load")
	}
}

func FuzzRFBViewOnly(f *testing.F) {
	in, _ := rfbSample()
	f.Add(in, 7)
	f.Fuzz(func(t *testing.T, in []byte, cut int) {
		if cut < 0 || cut > len(in) {
			return
		}
		var a, b rfbViewOnly
		whole, errA := a.filter(in)
		one, errB := b.filter(in[:cut])
		if errB == nil {
			var two []byte
			two, errB = b.filter(in[cut:])
			one = append(one, two...)
		}
		if !bytes.Equal(whole, one) || (errA == nil) != (errB == nil) {
			t.Errorf("cut at %d: %v %v, whole %v %v", cut, one, errB, whole, errA)
		}
	})
}

func asTestGuest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), chatSenderKey{}, func() string { return "Ann" })))
	})
}

// An agent-chat from before guests would hand what they write to the agent.
func TestGuestOnlyReadsAnOlderChat(t *testing.T) {
	for _, knows := range []bool{false, true} {
		heard := make(chan string, 10)
		chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hdr := http.Header{}
			if knows {
				hdr.Set(chatKnowsGuestsHeader, "1")
			}
			if r.Header.Get(chatGuestHeader) == "" {
				t.Error("not marked as a guest")
			}
			c, err := upgrader.Upgrade(w, r, hdr)
			if err != nil {
				return
			}
			defer c.Close()
			c.WriteMessage(websocket.TextMessage, []byte("history"))
			for {
				_, b, err := c.ReadMessage()
				if err != nil {
					close(heard)
					return
				}
				heard <- string(b)
			}
		}))
		target, _ := url.Parse(chat.URL)
		srv := httptest.NewServer(asTestGuest(agentChatProxyHandler(target)))
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, b, err := c.ReadMessage(); err != nil || string(b) != "history" {
			t.Errorf("reading: %s %v", b, err)
		}
		c.WriteMessage(websocket.TextMessage, []byte("run this"))
		c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""))
		var got []string
		for s := range heard {
			got = append(got, s)
		}
		if all := strings.Join(got, " "); strings.Contains(all, "run this") != knows {
			t.Errorf("knows guests=%v: agent-chat got %q", knows, all)
		}
		srv.Close()
		chat.Close()
	}
}

// Logins and signing keys are the user's; and a guest does not decide the size.
func TestGuestTerminalConnection(t *testing.T) {
	sess := &Session{UUID: "s", wsClients: map[*SafeConn]bool{}, wsClientSizes: map[*SafeConn]TermSize{}, ptySize: TermSize{Rows: 40, Cols: 132}}
	pair := func() (*SafeConn, *websocket.Conn) {
		got := make(chan *websocket.Conn, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
			}
			got <- c
		}))
		t.Cleanup(srv.Close)
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return NewSafeConn(<-got), c
	}
	guest, guestEnd := pair()
	guest.guest = true
	user, userEnd := pair()
	sess.wsClients[guest] = true
	if r, c := sess.calculateMinSize(); r != 40 || c != 132 {
		t.Errorf("only a guest watching: %dx%d", c, r)
	}
	sess.wsClients[user] = true
	sess.BroadcastJSON(map[string]string{"type": "session_cred_state"})
	sess.Broadcast([]byte("output"))
	read := func(c *websocket.Conn) string {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, b, _ := c.ReadMessage()
		return string(b)
	}
	if got := read(userEnd); !strings.Contains(got, "cred_state") {
		t.Errorf("the user got %q", got)
	}
	if got := read(guestEnd); got != "output" {
		t.Errorf("a guest got %q", got)
	}
}
