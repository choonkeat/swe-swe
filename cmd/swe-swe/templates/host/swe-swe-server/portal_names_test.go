package main

// No two machines are shown under one name.

import (
	"strings"
	"testing"
	"time"
)

func TestPortalNamesBelongToOneMachine(t *testing.T) {
	var hub, ann, ben fakeShared
	host, _ := hostTestPortal(t, "Hub", hub.opt)
	a, b, c := newTestPortal(t, ann.opt), newTestPortal(t, ben.opt), newTestPortal(t)
	link := host.status().JoinLink
	hub.set("h1")
	ann.set("a1")
	ben.set("b1")
	joinTestPortal(t, a, link, "Ann")
	joinTestPortal(t, c, link, "Cat")
	eventually(t, "Ann is listed", func() bool { return teamList(c) == "Ann:a1 Hub:h1" })

	// Ben picks her name: when joining, and by renaming.
	joinTestPortal(t, b, link, " ann ")
	eventually(t, "Ben has a number", func() bool {
		return teamList(c) == "Ann:a1 Hub:h1 ann (2):b1" && boxNames(host) == "Ann,Cat,ann (2)" && b.status().TeamName == "ann (2)"
	})
	rename := func(p *portal, name string) {
		t.Helper()
		if err := p.rename(name); err != nil {
			t.Fatal(err)
		}
	}
	rename(b, "Ben")
	eventually(t, "Ben has his own name", func() bool { return teamList(c) == "Ann:a1 Ben:b1 Hub:h1" && b.status().TeamName == "" })
	rename(b, "Hub")
	eventually(t, "the host keeps its name", func() bool { return teamList(c) == "Ann:a1 Hub:h1 Hub (2):b1" })
	rename(b, "Ann")
	eventually(t, "Ben has a number again", func() bool { return teamList(c) == "Ann:a1 Ann (2):b1 Hub:h1" })
	if st := a.status(); st.TeamName != "" {
		t.Errorf("Ann is told she is shown as %q", st.TeamName)
	}

	// Ann being away, or the host restarting, does not free it.
	a.leave()
	eventually(t, "Ann is away", func() bool { return teamList(c) == "Ann (2):b1 Hub:h1" })
	b.leave()
	eventually(t, "Ben is away", func() bool { return teamList(c) == "Hub:h1" })
	joinTestPortal(t, b, link, "Ann")
	eventually(t, "Ben is back", func() bool { return teamList(c) == "Ann (2):b1 Hub:h1" })
	host.saveClaims()
	again := newTestPortal(t)
	again.path = host.path
	again.mu.Lock()
	again.state = host.state
	again.loadClaimsLocked()
	if got := again.nameForLocked("another box", "Ann", time.Now()); got != "Ann (3)" {
		t.Errorf("after a restart of the host another machine is shown as %q", got)
	}
	again.mu.Unlock()

	// The host takes a name somebody has; then Ann comes back and gives hers up.
	rename(host, "Cat")
	eventually(t, "Cat makes room", func() bool { return boxNames(host) == "Ann (2),Cat (2)" })
	joinTestPortal(t, a, link, "Ann")
	eventually(t, "Ann is back", func() bool { return teamList(c) == "Ann:a1 Ann (2):b1 Cat:h1" })
	rename(a, "Anna")
	eventually(t, "her old name is free", func() bool { return teamList(c) == "Ann:b1 Anna:a1 Cat:h1" })
}

func TestPortalNamesThatLookTheSame(t *testing.T) {
	p := newTestPortal(t)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Name = "Hub"
	now := time.Now()
	long := strings.Repeat("x", portalMaxName)
	for _, x := range []struct{ box, wants, want string }{
		{"a", "Ann", "Ann"},
		{"b", "ANN", "ANN (2)"},
		{"c", "A\u200bnn", "A\u200bnn (3)"},
		{"k", "\uff21nn", "\uff21nn (4)"}, // full-width A
		{"d", "Ann (2)", "Ann (2) (2)"},
		{"b", "ANN", "ANN (2)"}, // the same one again
		{"e", "hub", "hub (2)"},
		{"f", "", portalNoName},
		{"g", "\u2800\u3164", portalNoName + " (2)"},
		{"h", long, long},
		{"i", long, long[4:] + " (2)"},
	} {
		got := p.nameForLocked(x.box, x.wants, now)
		if got != x.want || cleanPortalName(got) != got {
			t.Errorf("%s wants %q: shown as %q, want %q", x.box, x.wants, got, x.want)
		}
	}
	if len(p.names) != 10 {
		t.Errorf("%d names taken by 10 machines", len(p.names))
	}
	if got := p.nameForLocked("j", "Ann", now.Add(portalNameFor+time.Hour)); got != "Ann" {
		t.Errorf("long after Ann was last here: %q", got)
	}
}
