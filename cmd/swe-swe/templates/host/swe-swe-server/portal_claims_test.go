package main

// A session or recording belongs to the machine that listed it first.

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPortalListedIDsBelongToOneMachine(t *testing.T) {
	var hub, ann, ben fakeShared
	var hubRec, annRec, benRec fakeRecordings
	both := func(s *fakeShared, r *fakeRecordings) func(*portalOptions) {
		return func(o *portalOptions) { r.opt(o); s.opt(o) }
	}
	host, srv := hostTestPortal(t, "Hub", both(&hub, &hubRec))
	a, b := newTestPortal(t, both(&ann, &annRec)), newTestPortal(t, both(&ben, &benRec))
	c := newTestPortal(t)
	link := host.status().JoinLink
	hub.set("h1")
	hubRec.set("hr")
	ann.set("a1")
	annRec.set("ar")
	for p, name := range map[*portal]string{a: "Ann", c: "Cat"} {
		joinTestPortal(t, p, link, name)
	}
	recordings := func(p *portal) string { return recordingNames(p.teamRecordings()) }
	good := func() bool {
		return teamList(c) == "Ann:a1 Hub:h1" && strings.Contains(recordings(c), "Ann:ar") && strings.Contains(recordings(c), "Hub:hr")
	}
	eventually(t, "Cat sees the lists", good)

	// Ben lists theirs as his own, next to one that is his.
	ben.set("a1", "h1", "b1")
	benRec.set("ar", "hr", "br")
	joinTestPortal(t, b, link, "Ben")
	settled := func(p *portal) bool {
		return strings.Contains(teamList(p), "Ben:b1") && strings.Contains(recordings(p), "Ben:br")
	}
	check := func(when string, want string) {
		t.Helper()
		for i := 0; i < 20; i++ { // map order must not decide
			if got := teamList(c); got != want {
				t.Fatalf("%s: Cat sees %q, want %q", when, got, want)
			}
			if got := recordings(c); strings.Contains(got, "Ben:ar") || strings.Contains(got, "Ben:hr") {
				t.Fatalf("%s: Cat sees the recordings %q", when, got)
			}
			time.Sleep(time.Millisecond)
		}
	}
	eventually(t, "Ben's own are listed", func() bool { return settled(c) })
	check("both here", "Ann:a1 Ben:b1 Hub:h1")

	// Not while Ann is away either, nor after the host restarts.
	a.leave()
	eventually(t, "Ann is away", func() bool { return !strings.Contains(teamList(c), "Ann:") })
	ben.set("a1", "h1", "b1", "b2")
	eventually(t, "Ben's next list", func() bool { return strings.Contains(teamList(c), "Ben:b2") })
	check("Ann away", "Ben:b1 Ben:b2 Hub:h1")
	host.saveClaims()
	again := newTestPortal(t)
	again.path = host.path
	again.mu.Lock()
	again.state = host.state
	again.loadClaimsLocked()
	id := uuid.NewSHA1(uuid.Nil, []byte("a1")).String()
	if again.claimLocked(b.state.BoxID, id, time.Now()) {
		t.Error("a restart of the host forgot whose it is")
	}
	if !again.claimLocked(a.state.BoxID, id, time.Now()) {
		t.Error("Ann cannot list her own after a restart of the host")
	}
	again.mu.Unlock()

	// Ann comes back to what is hers.
	joinTestPortal(t, a, link, "Ann")
	eventually(t, "Ann is back", func() bool { return teamList(c) == "Ann:a1 Ben:b1 Ben:b2 Hub:h1" })

	// A new link gives every machine another id, so it starts afresh.
	if err := host.regenerate(); err != nil {
		t.Fatal(err)
	}
	b.leave()
	c.leave()
	joinTestPortal(t, a, portalJoinLink(srv.URL, host.state.Key), "Ann")
	eventually(t, "Ann joins with the new link", func() bool { return teamList(host) == "Ann:a1" })
}

func TestPortalClaimsAreBounded(t *testing.T) {
	p := newTestPortal(t)
	p.mu.Lock()
	defer p.mu.Unlock()
	start := time.Now()
	first := uuid.New().String()
	p.claimLocked("ann", first, start)
	for i := 0; i < portalMaxClaims+10; i++ {
		p.claimLocked("ben", uuid.New().String(), start.Add(time.Duration(i)*time.Second))
	}
	if n := len(p.claims); n != portalMaxClaims+1 {
		t.Errorf("%d remembered", n)
	}
	if p.claims[first].Box != "ann" {
		t.Error("one machine's ids pushed out another's")
	}
	if p.claimLocked("ben", strings.ToUpper(first), start) {
		t.Error("the same id in capitals counts as another")
	}
}
