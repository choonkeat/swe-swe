package main

// portal_names.go -- no two machines on a portal are shown under one name.
//
// The host decides what everybody sees: the machine that had a name first is
// shown under it, another one that picks it gets a number, "Ann (2)". Like the
// ids in portal_claims.go, a name stays taken while its machine is away and
// after the host restarts. The host's own name is always its own.

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	// A name is free again when its machine has not been here for this long.
	portalNameFor = 30 * 24 * time.Hour
	// Shown for a name with nothing to see in it.
	portalNoName = "Unnamed machine"
	// cleanPortalName cuts off what is longer, which must not be the number.
	portalMaxName = 80
)

// portalNameKey is the same for names that look the same but for case, spaces,
// characters that do not show, and other ways to write the same letter.
func portalNameKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '\u2800' || // a braille cell without dots
			unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zs, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		// The smallest of the letters that differ only in case.
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < r {
				r = f
			}
		}
		return r
	}, norm.NFKC.String(name))
}

// nameForLocked is what the box is shown as when it calls itself wants. It
// takes that name, and frees the one the box had.
func (p *portal) nameForLocked(box, wants string, now time.Time) string {
	if portalNameKey(wants) == "" {
		wants = portalNoName
	}
	own := portalNameKey(p.state.nameOrDefault())
	name, key := wants, portalNameKey(wants)
	for n := 2; ; n++ {
		c, known := p.names[key]
		if key != own && (!known || c.Box == box || now.Sub(c.Seen) > portalNameFor) {
			break
		}
		suffix := fmt.Sprintf(" (%d)", n)
		base := []rune(wants)
		name = strings.TrimSpace(string(base[:min(len(base), portalMaxName-len(suffix))])) + suffix
		key = portalNameKey(name)
	}
	for k, c := range p.names {
		if c.Box == box && k != key {
			delete(p.names, k)
			p.claimsDirty = true
		}
	}
	if c := p.names[key]; c.Box != box || now.Sub(c.Seen) > portalClaimStep {
		p.names[key] = portalClaim{box, now}
		p.claimsDirty = true
	}
	return name
}

// nameLinkLocked shows the box of l under the name it may have, and reports
// whether that is another one than before.
func (p *portal) nameLinkLocked(l *portalLink) bool {
	name := p.nameForLocked(l.peer.BoxID, l.wants, time.Now())
	if name == l.peer.Name {
		return false
	}
	l.peer.Name = name
	for i := range l.sessions {
		l.sessions[i].Box = name
	}
	return true
}

// nameLinksLocked does it for every box here: the host may have taken a name,
// or another box may have freed one.
func (p *portal) nameLinksLocked() {
	if p.state.Role != portalHost {
		return
	}
	links := make([]*portalLink, 0, len(p.links))
	for _, l := range p.links {
		links = append(links, l)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].since.Before(links[j].since) })
	changed := false
	for _, l := range links {
		changed = p.nameLinkLocked(l) || changed
	}
	if changed {
		p.renameJoinedLocked()
		p.changedLocked()
	}
}

// teamNameLocked is what the host shows this box as, "" if that is its name.
func (p *portal) teamNameLocked(l *portalLink) string {
	name := cleanPortalName(l.names[p.state.BoxID])
	if name == p.state.nameOrDefault() {
		return ""
	}
	return name
}
