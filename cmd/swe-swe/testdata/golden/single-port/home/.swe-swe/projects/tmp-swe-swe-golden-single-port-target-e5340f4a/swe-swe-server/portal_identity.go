package main

// portal_identity.go -- a joined box's id is its own.
//
// Each box keeps a secret, from which it makes a signing key for each portal.
// The public half is its box id. The host sends a challenge with its answer to
// the connection, and the box signs it in its hello. So the host can check the
// id without remembering any box, there is nothing to reset for one that lost
// its secret or was installed again (it is simply a new box), and the host
// learns nothing it could use itself.

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
)

// portalChallengeHeader is on the host's answer to the WebSocket request. A
// host from before protocol 3 has none and checks nothing.
const portalChallengeHeader = "Swe-Swe-Portal-Challenge"

// portalIdentity is this box's signing key on the portal with the team key
// teamKey. It does not depend on the host's address: a host can have several.
func portalIdentity(secret, teamKey string) ed25519.PrivateKey {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("swe-swe portal box\x00" + teamKey))
	return ed25519.NewKeyFromSeed(mac.Sum(nil))
}

func portalBoxID(key ed25519.PrivateKey) string {
	return hex.EncodeToString(key.Public().(ed25519.PublicKey))
}

func portalChallengeText(challenge string) []byte {
	return []byte("swe-swe portal join\x00" + challenge)
}

// signPortalChallenge is the proof in a hello; "" for a host that wants none.
func signPortalChallenge(key ed25519.PrivateKey, challenge string) string {
	if challenge == "" {
		return ""
	}
	return hex.EncodeToString(ed25519.Sign(key, portalChallengeText(challenge)))
}

// provesBoxID reports whether the box that sent h owns the id in it.
func (h portalHello) provesBoxID(challenge string) bool {
	pub, err := hex.DecodeString(h.BoxID)
	if err != nil || len(pub) != ed25519.PublicKeySize || hex.EncodeToString(pub) != h.BoxID {
		return false
	}
	sig, err := hex.DecodeString(h.Proof)
	return err == nil && ed25519.Verify(pub, portalChallengeText(challenge), sig)
}

// identify gives the box the id for its role, and the secret behind it if it
// has none yet. A host proves nothing: the others reach it by its address. It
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
		st.BoxID = portalBoxID(portalIdentity(st.BoxSecret, st.Key))
	}
	return *st != was
}

// identifySaved does the same for a role saved by an earlier version.
func identifySaved(path string, st *portalState) {
	if st.Role == portalOff || !st.identify() {
		return
	}
	if err := savePortalState(path, *st); err != nil {
		log.Printf("team portal: could not save this machine's identity; it gets another one after a restart: %v", err)
	}
}
