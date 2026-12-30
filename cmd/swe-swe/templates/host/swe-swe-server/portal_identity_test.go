package main

// A machine's box id is its own: nobody else on the portal can use it.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// sendsHello introduces a machine with exactly these fields and reports whether
// the host let it in.
func sendsHello(t *testing.T, host *portal, hello map[string]any) bool {
	t.Helper()
	hello["op"] = "hello"
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(host.state.Address, "http")+portalConnectPath,
		http.Header{"Authorization": {"Bearer " + host.state.Key}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	b, _ := json.Marshal(hello)
	if err := ws.WriteMessage(websocket.TextMessage, b); err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err = ws.ReadMessage()
	return err == nil
}

func TestPortalBoxIDBelongsToOneMachine(t *testing.T) {
	var shared fakeShared
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t, shared.opt)
	shared.set("a1")
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	eventually(t, "Ann's session is listed", func() bool { return teamList(host) == "Ann:a1" })
	before := host.status().Boxes[0]

	for name, hello := range map[string]map[string]any{
		"nothing to show":     {"protocol": portalProtocol},
		"a proof of its own":  {"protocol": portalProtocol, "proof": strings.Repeat("ab", 32)},
		"the id as the proof": {"protocol": portalProtocol, "proof": before.BoxID},
		"an older protocol":   {"protocol": 2},
	} {
		hello["box_id"], hello["name"] = before.BoxID, "Mallory"
		if sendsHello(t, host, hello) {
			t.Errorf("%s: let in with Ann's id", name)
		}
	}
	time.Sleep(20 * time.Millisecond) // a replaced link would be gone by now
	if b := host.status().Boxes; len(b) != 1 || b[0] != before {
		t.Errorf("Ann's link was touched: %+v, was %+v", b, before)
	}
	if got := teamList(host); got != "Ann:a1" {
		t.Errorf("listed: %q", got)
	}
}

// The id is the same whenever a machine comes back, and its secrets stay out of
// what others see.
func TestPortalBoxIDIsKept(t *testing.T) {
	logged := captureLog(t)
	host, _ := hostTestPortal(t, "Hub")
	ann, ben := newTestPortal(t), newTestPortal(t)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	joinTestPortal(t, ben, host.status().JoinLink, "Ben")
	eventually(t, "both join", func() bool { return boxNames(host) == "Ann,Ben" })
	st := ann.state
	if boxes := host.status().Boxes; boxes[0].BoxID != st.BoxID || boxes[1].BoxID == st.BoxID {
		t.Errorf("ids: %+v, Ann's is %q", boxes, st.BoxID)
	}

	if err := ann.leave(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ann left", func() bool { return boxNames(host) == "Ben" })
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	if ann.state.BoxID != st.BoxID {
		t.Error("joining again changed the id")
	}
	again := openTestPortal(t, ann.path, fastPortalOptions())
	if again.state != ann.state {
		t.Error("a restart changed the identity")
	}

	// Another portal gets another proof, so its host cannot use it here.
	other, _ := hostTestPortal(t, "Other")
	joinTestPortal(t, ann, other.status().JoinLink, "Ann")
	if ann.state.BoxID == st.BoxID || ann.state.proof() == st.proof() || ann.state.BoxSecret != st.BoxSecret {
		t.Error("the proof is not made for one portal")
	}

	seen := logged()
	for _, p := range []*portal{host, ben, ann} {
		b, _ := json.Marshal(p.status())
		seen += string(b)
	}
	host.mu.Lock()
	sent, _ := json.Marshal([]any{host.outgoingLocked(), host.outgoingRecordingsLocked()})
	host.mu.Unlock()
	seen += string(sent)
	for what, secret := range map[string]string{"secret": st.BoxSecret, "proof": st.proof()} {
		if strings.Contains(seen, secret) {
			t.Errorf("Ann's %s was logged or shown", what)
		}
	}
}

// A machine that joined with an earlier version comes back by itself.
func TestPortalJoinedBeforeProofs(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	ann := newTestPortal(t)
	saved := portalState{Role: portalMember, Address: host.state.Address, Key: host.state.Key, BoxID: randomHex(16), Name: "Ann"}
	if err := savePortalState(ann.path, saved); err != nil {
		t.Fatal(err)
	}
	updated := openTestPortal(t, ann.path, fastPortalOptions())
	eventually(t, "Ann is back", func() bool { return boxNames(host) == "Ann" })
	if st, err := loadPortalState(ann.path); err != nil || st != updated.state || st.BoxSecret == "" {
		t.Errorf("saved %+v, %v", st, err)
	}
}

// Without its saved state a machine is a new one, and can join at once.
func TestPortalLostSecretIsANewMachine(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	link := host.status().JoinLink
	before, after := newTestPortal(t), newTestPortal(t)
	joinTestPortal(t, before, link, "Ann")
	eventually(t, "Ann joins", func() bool { return boxNames(host) == "Ann" })
	before.leave()
	eventually(t, "Ann is gone", func() bool { return boxNames(host) == "" })
	joinTestPortal(t, after, link, "Ann")
	eventually(t, "Ann is back", func() bool { return boxNames(host) == "Ann" })
	if host.status().Boxes[0].BoxID == before.state.BoxID {
		t.Error("two machines have one id")
	}
}

// An updated machine still joins a host that does not know about proofs.
func TestPortalJoinsAnOlderHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := portalUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		c := newPortalConn(ws, 5*time.Second)
		defer c.Close()
		if h, err := c.readHello(); err != nil || h.BoxID == "" {
			t.Errorf("hello = %+v, %v", h, err)
		}
		c.sendHello(portalPeer{BoxID: "old-host", Name: "Hub", Version: "2.50.0", Protocol: 2}, "")
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	ann := newTestPortal(t)
	joinTestPortal(t, ann, portalJoinLink(srv.URL, newPortalKey()), "Ann")
	eventually(t, "Ann joins", func() bool { return ann.status().Status == portalConnected })
	ann.leave()
}
