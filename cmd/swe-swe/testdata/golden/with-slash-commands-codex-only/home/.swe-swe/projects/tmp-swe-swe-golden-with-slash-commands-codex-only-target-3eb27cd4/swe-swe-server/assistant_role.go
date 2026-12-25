package main

import (
	"errors"
	"sync/atomic"
)

// The Assistant role. The server records the one session that holds it; a
// session's name, which its agent chooses, says nothing about it. There are two
// ways to get it: the homepage starts a session and sends it the first message,
// or the user runs /swe-swe:assistant-mode, which calls claim_assistant_role.
//
// Nothing hands the role back: a holder that is ending, was asked to end, or is
// gone no longer counts (see canBeAssistant), and the next claim replaces it.
// A session resumed from an old Assistant is a new session, without the role.

// assistantHolder is written only under homepageSendMu, by claimAssistantRole.
var assistantHolder atomic.Pointer[Session]

var (
	errClaimNoChat = errors.New("only a chat session can be the Assistant: this one has no agent chat")
	errClaimEnding = errors.New("this session is ending, so it cannot be the Assistant")
)

// canBeAssistant is nil if s can hold the role now.
func canBeAssistant(s *Session) error {
	sessionsMu.RLock()
	live := sessions[s.UUID] == s
	sessionsMu.RUnlock()
	if !live || s.reapable() {
		return errClaimEnding
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ParentUUID != "" || s.SessionMode != "chat" || s.AgentChatPort == 0 {
		return errClaimNoChat
	}
	if s.ending || s.endRequested {
		return errClaimEnding
	}
	return nil
}

// findAssistantSession returns the session that holds the role, or nil.
func findAssistantSession() *Session {
	if s := assistantHolder.Load(); s != nil && canBeAssistant(s) == nil {
		return s
	}
	return nil
}

// claimAssistantRole gives sess the role unless another session holds it, and
// returns the holder. Callers hold homepageSendMu, which makes the check and
// the claim one step, also against a homepage start that is under way.
func claimAssistantRole(sess *Session) (*Session, error) {
	if holder := findAssistantSession(); holder != nil {
		return holder, nil
	}
	if err := canBeAssistant(sess); err != nil {
		return nil, err
	}
	sess.mu.Lock()
	if sess.preparedTimer != nil { // it is in use now
		sess.preparedTimer.Stop()
		sess.preparedTimer = nil
	}
	sess.mu.Unlock()
	assistantHolder.Store(sess)
	return sess, nil
}

type claimedAssistant struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// claimAssistantResult says whether the caller is the Assistant, and which
// session is.
type claimAssistantResult struct {
	Claimed   bool             `json:"claimed"`
	Assistant claimedAssistant `json:"assistant"`
}

// claimAssistantTool backs the claim_assistant_role MCP tool.
func claimAssistantTool(callerUUID string) (claimAssistantResult, error) {
	sessionsMu.RLock()
	sess := sessions[callerUUID]
	sessionsMu.RUnlock()
	if sess == nil {
		return claimAssistantResult{}, errors.New("the calling session could not be identified")
	}
	homepageSendMu.Lock()
	defer homepageSendMu.Unlock()
	holder, err := claimAssistantRole(sess)
	if err != nil {
		return claimAssistantResult{}, err
	}
	holder.mu.RLock()
	name := holder.Name
	holder.mu.RUnlock()
	return claimAssistantResult{Claimed: holder == sess,
		Assistant: claimedAssistant{UUID: holder.UUID, Name: name, URL: sessionChatURL(holder)}}, nil
}
