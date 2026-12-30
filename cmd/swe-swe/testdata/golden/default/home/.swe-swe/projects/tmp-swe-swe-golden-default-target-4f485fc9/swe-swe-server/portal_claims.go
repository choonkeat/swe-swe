package main

// portal_claims.go -- the host remembers which box listed a session or a
// recording first, and ignores it on any other box's list.
//
// Others learn an id only from the lists the host sends out, so the first box
// to list one is its owner. That must still hold while the owner is away and
// after the host restarts, so it is kept in {sweHomeDir}/portal/claims.json.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

const (
	// portalMaxClaims bounds what is remembered of one box. It is well above
	// what one list holds; the ids not listed for longest go first.
	portalMaxClaims = 2000
	// An id not listed for this long is forgotten when hosting starts.
	portalClaimFor = 90 * 24 * time.Hour
	// Seen is only saved when it moved by this much.
	portalClaimStep = 24 * time.Hour
)

type portalClaim struct {
	Box  string    `json:"box"` // its id
	Seen time.Time `json:"seen"`
}

// portalClaimsFile is claims.json. Another team key gives every box another
// id (portal_identity.go), so claims only count for the Portal they were made on.
type portalClaimsFile struct {
	Portal string                 `json:"portal"`
	Claims map[string]portalClaim `json:"claims"`
	Names  map[string]portalClaim `json:"names,omitempty"` // portal_names.go
}

func (p *portal) claimsPath() string { return filepath.Join(filepath.Dir(p.path), "claims.json") }

// claimsScope names the portal without giving away its key.
func (st portalState) claimsScope() string {
	sum := sha256.Sum256([]byte("swe-swe portal claims\x00" + st.Key))
	return hex.EncodeToString(sum[:])
}

// loadClaimsLocked is called when hosting starts, and when its settings change.
func (p *portal) loadClaimsLocked() {
	scope := p.state.claimsScope()
	if p.claimsFor == scope {
		return // the ones in memory are newer
	}
	p.claims, p.names, p.claimsFor, p.claimsDirty = map[string]portalClaim{}, map[string]portalClaim{}, scope, false
	data, err := os.ReadFile(p.claimsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var f portalClaimsFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err != nil {
		log.Printf("team portal: cannot read which machine listed what, starting afresh: %v", err)
		return
	}
	if f.Portal != scope {
		return
	}
	for id, c := range f.Claims {
		if time.Since(c.Seen) < portalClaimFor {
			p.claims[id] = c
		}
	}
	for name, c := range f.Names {
		if time.Since(c.Seen) < portalNameFor {
			p.names[name] = c
		}
	}
}

// saveClaims writes the file if there is something new. watchOwn calls it every
// few seconds, so that a list that arrives does not wait for the disk.
func (p *portal) saveClaims() {
	p.claimsMu.Lock()
	defer p.claimsMu.Unlock()
	p.mu.Lock()
	p.nameLinksLocked()
	if !p.claimsDirty {
		p.mu.Unlock()
		return
	}
	data, err := json.Marshal(portalClaimsFile{p.claimsFor, p.claims, p.names})
	p.claimsDirty = false
	p.mu.Unlock()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(p.path), 0700)
	}
	if err == nil {
		err = atomicWriteFile(p.claimsPath(), append(data, '\n'), 0600)
	}
	if err != nil {
		log.Printf("team portal: could not save which machine listed what: %v", err)
		p.mu.Lock()
		p.claimsDirty = true
		p.mu.Unlock()
	}
}

// claimLocked reports whether box may list id: nobody else listed it before.
func (p *portal) claimLocked(box, id string, now time.Time) bool {
	u, err := uuid.Parse(id)
	if err != nil {
		return false
	}
	id = u.String() // one spelling
	c, known := p.claims[id]
	if known && c.Box != box {
		return false
	}
	if !known {
		p.makeRoomLocked(box)
	}
	if !known || now.Sub(c.Seen) > portalClaimStep {
		p.claimsDirty = true
	}
	p.claims[id] = portalClaim{box, now}
	return true
}

// claimOwnLocked does it for the host's own, which are its own whatever others
// said, and also when this box has another id than when it last hosted.
func (p *portal) claimOwnLocked(id string) {
	if p.state.Role != portalHost {
		return
	}
	if c, known := p.claims[id]; known && c.Box != p.state.BoxID {
		delete(p.claims, id)
	}
	p.claimLocked(p.state.BoxID, id, time.Now())
}

// staleLocked reports whether l was replaced, or is from before the portal
// changed: a list still arriving on it must not claim anything.
func (p *portal) staleLocked(l *portalLink) bool {
	return p.state.Role == portalHost && p.links[l.peer.BoxID] != l
}

func (p *portal) makeRoomLocked(box string) {
	n, oldest := 0, ""
	for id, c := range p.claims {
		if c.Box != box {
			continue
		}
		if n++; oldest == "" || c.Seen.Before(p.claims[oldest].Seen) {
			oldest = id
		}
	}
	if n >= portalMaxClaims {
		delete(p.claims, oldest)
	}
}

// claimedLocked keeps of a list from peer what is not another box's.
func claimedLocked[T any](p *portal, peer portalPeer, list []T, id func(T) string) []T {
	now := time.Now()
	out := []T{}
	for _, x := range list {
		if p.claimLocked(peer.BoxID, id(x), now) {
			out = append(out, x)
		}
	}
	if n := len(list) - len(out); n > 0 {
		log.Printf("team portal: left out %d of the sessions or recordings %q lists: another machine listed them first", n, peer.Name)
	}
	return out
}
