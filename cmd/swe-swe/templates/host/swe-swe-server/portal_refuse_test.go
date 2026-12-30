package main

// Machines from before the guest rules are refused, and both sides are told.

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// oldBoxJoins introduces a box as swe-swe 2.49.0 does -- hello first, then wait
// for the host's -- and returns what it is told instead of a hello.
func oldBoxJoins(t *testing.T, host *portal, id, name string, protocol int, identity ...ed25519.PrivateKey) error {
	t.Helper()
	st := host.status()
	_, key, err := parsePortalJoinLink(st.JoinLink)
	if err != nil {
		t.Fatal(err)
	}
	ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(st.Address, "http")+portalConnectPath,
		http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	proof := ""
	if len(identity) > 0 {
		proof = signPortalChallenge(identity[0], resp.Header.Get(portalChallengeHeader))
	}
	hello, _ := json.Marshal(portalHello{Op: "hello", portalPeer: portalPeer{BoxID: id, Name: name, Version: "2.49.0", Protocol: protocol}, Proof: proof})
	if err := ws.WriteMessage(websocket.TextMessage, hello); err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err = ws.ReadMessage()
	return err
}

func refusedNames(p *portal) string {
	var names []string
	for _, b := range p.status().Refused {
		names = append(names, b.Name)
	}
	return strings.Join(names, ",")
}

func TestPortalRefusesOldMachines(t *testing.T) {
	logged := captureLog(t)
	host, _ := hostTestPortal(t, "Hub")
	identity := portalIdentity("ann", "")
	id := portalBoxID(identity)
	for i := 0; i < 3; i++ { // it keeps trying
		err := oldBoxJoins(t, host, id, "Ann", 1)
		if !websocket.IsCloseError(err, portalCloseTooOld) || !strings.Contains(err.Error(), "update") {
			t.Fatalf("the old box was told %v", err)
		}
	}
	oldBoxJoins(t, host, "ben-box", "Ben", 2) // 2.50.0: cannot prove its id
	if got := refusedNames(host); got != "Ann,Ben" {
		t.Errorf("refused = %q", got)
	}
	if b := host.status().Refused[0]; b.Version != "2.49.0" || time.Since(b.LastTry) > time.Minute {
		t.Errorf("refused = %+v", b)
	}
	if got := boxNames(host); got != "" {
		t.Errorf("connected = %q", got)
	}
	if n := strings.Count(logged(), `refused "Ann"`); n != 1 {
		t.Errorf("logged %d times, want once however often it tries", n)
	}

	// Updated: it joins, and is not listed as refused any more.
	if err := oldBoxJoins(t, host, id, "Ann", portalProtocol, identity); err != nil {
		t.Errorf("after the update: %v", err)
	}
	eventually(t, "Ann is off the list", func() bool { return refusedNames(host) == "Ben" })

	// A new link is a new team.
	if err := host.regenerate(); err != nil {
		t.Fatal(err)
	}
	if got := refusedNames(host); got != "" {
		t.Errorf("refused after a new link = %q", got)
	}
}

// Close reasons longer than this are not sent at all.
func TestPortalTooOldReasonFits(t *testing.T) {
	if n := len(portalTooOldReason); n > 123 {
		t.Errorf("the reason has %d bytes, a close frame takes 123", n)
	}
}

func TestPortalRefusedListIsBounded(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	for i := 0; i < portalMaxRefused+5; i++ {
		host.noteRefused(portalPeer{BoxID: fmt.Sprint(i), Name: fmt.Sprintf("box %03d", i)})
	}
	if n := len(host.status().Refused); n != portalMaxRefused {
		t.Errorf("%d listed", n)
	}
	host.mu.Lock()
	for id, b := range host.refused {
		b.LastTry = time.Now().Add(-portalRefusedFor - time.Minute)
		host.refused[id] = b
	}
	host.mu.Unlock()
	if n := len(host.status().Refused); n != 0 {
		t.Errorf("%d listed long after they stopped trying", n)
	}
}

// When a later protocol leaves this version behind, its user is told plainly,
// and it joins by itself once the portal takes it.
func TestPortalMemberSaysItWasRefused(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub")
	refuse := make(chan bool, 1)
	refuse <- true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		on := <-refuse
		refuse <- on
		if !on {
			host.handleConnect(w, r)
			return
		}
		ws, err := portalUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		c := newPortalConn(ws, 5*time.Second)
		if _, err := c.readHello(); err != nil {
			t.Error(err)
		}
		c.refuseTooOld()
	}))
	t.Cleanup(srv.Close)
	ann := newTestPortal(t)
	_, key, _ := parsePortalJoinLink(host.status().JoinLink)
	if err := ann.join(srv.URL, key, "Ann"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ann is told", func() bool { return ann.status().Status == portalRefused })
	if got := ann.status().Error; got != portalTooOldReason {
		t.Errorf("Ann reads %q", got)
	}
	<-refuse
	refuse <- false
	eventually(t, "Ann joins", func() bool { return ann.status().Status == portalConnected })
}
