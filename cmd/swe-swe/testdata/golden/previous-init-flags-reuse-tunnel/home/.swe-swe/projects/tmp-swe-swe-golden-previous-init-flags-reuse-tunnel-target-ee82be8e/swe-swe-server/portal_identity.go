package main

// portal_identity.go -- a joined box's id is its own.
//
// Each box keeps a secret. What it shows the host is a proof made from that
// secret for this portal only, and its box id is the hash of the proof. The
// host can check that the two belong together without remembering anybody, so
// there is no first join to win and nothing to reset: a box that lost its
// secret, or was installed again, is simply a new box.
//
// The proof is a credential: never log it or pass it on to other boxes.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log"
)

// portalProof is what a box with this secret shows the portal at address. It
// differs per portal, so one host cannot use it at another.
func portalProof(secret, address, key string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("swe-swe portal box\x00" + address + "\x00" + key))
	return hex.EncodeToString(mac.Sum(nil))
}

func portalBoxID(proof string) string {
	sum := sha256.Sum256([]byte(proof))
	return hex.EncodeToString(sum[:])
}

// provesBoxID reports whether the box that sent h owns the id in it.
func (h portalHello) provesBoxID() bool {
	return h.Proof != "" && subtle.ConstantTimeCompare([]byte(portalBoxID(h.Proof)), []byte(h.BoxID)) == 1
}

// identify gives the box the id for its role, and the secret behind it if it
// has none yet. A host needs no proof: the others reach it by its address. It
// reports whether anything changed.
func (st *portalState) identify() bool {
	was := *st
	if st.BoxID == "" {
		st.BoxID = randomHex(16)
	}
	if st.Role == portalMember {
		if st.BoxSecret == "" {
			st.BoxSecret = randomHex(32)
		}
		st.BoxID = portalBoxID(st.proof())
	}
	return *st != was
}

// proof is what this box shows the host it joined.
func (st portalState) proof() string { return portalProof(st.BoxSecret, st.Address, st.Key) }

// identifySaved does the same for a role saved by an earlier version.
func identifySaved(path string, st *portalState) {
	if st.Role == portalOff || !st.identify() {
		return
	}
	if err := savePortalState(path, *st); err != nil {
		log.Printf("team portal: could not save this machine's identity; it gets another one after a restart: %v", err)
	}
}
