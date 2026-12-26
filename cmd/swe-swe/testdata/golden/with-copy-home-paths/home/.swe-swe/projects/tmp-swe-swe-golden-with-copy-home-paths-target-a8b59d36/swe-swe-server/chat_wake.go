package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Waking an idle Claude without typing into its terminal.
//
// Claude Code runs hook-scripts/swe-swe-chat-wake.sh in the background. The
// script long-polls POST /api/session/{uuid}/chat-wake; the answer 200 makes it
// exit 2, on which Claude Code starts a turn that reads the message. Without a
// helper a message stays unread until the user presses Nudge: nothing is typed
// instead. Since a living helper is always polling, the server knows when there
// is none, and logs it.

var (
	// chatWakeHold is how long one poll is held. The script's curl gives up
	// after 40s, so it must stay well below that.
	chatWakeHold = 25 * time.Second
	// chatWakePollEvery is how often a held poll looks for unread messages.
	chatWakePollEvery = time.Second
	// chatWakeDelay is how long a message must stay unread first: an agent in
	// the middle of a turn often picks it up by itself.
	chatWakeDelay = 2 * time.Second
	// chatWakeGap is how long a helper may take between two polls.
	chatWakeGap = 10 * time.Second
	// chatWakeSettle is how long after a wake-up the turn it starts may take to
	// bring the next helper (at check_messages, or at its end).
	chatWakeSettle = 3 * time.Minute
	// chatWakeStart is how long a session's first helper may take to arrive:
	// Claude Code starts it once it is up itself.
	chatWakeStart = 30 * time.Second
	// chatWakeSlack puts a check safely after the limit it checks.
	chatWakeSlack = time.Second
)

// chatWakeMaxPerMessage stops a turn-after-turn loop when the agent is woken
// but does not read. The message then stays unread and the chat page offers
// "Agent stuck?".
const chatWakeMaxPerMessage = 2

// chatWaker is one session's helper, and what it knows about unread messages.
type chatWaker struct {
	mu       sync.Mutex
	id       string    // helper in charge; "" when none
	polls    int       // requests held for that helper
	lastSeen time.Time // when its last poll was answered
	firedAt  time.Time // last wake-up; zero once a new helper arrived

	lookMu   sync.Mutex // serializes looks at the chat history
	cursor   int64
	unread   map[string]time.Time // message id -> first seen
	wokenFor map[string]int       // message id -> wake-ups so far
}

// arrive registers a poll from helper id. A new helper replaces the one in
// charge, unless it is only a spare and that one is alive; one that is neither
// new nor in charge was replaced and must leave.
func (w *chatWaker) arrive(id string, isNew, spare bool) (tookOver, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.id != id {
		if (!isNew && w.id != "") || (spare && w.alive()) {
			return false, false
		}
		w.id, w.polls = id, 0
		w.firedAt = time.Time{}
		tookOver = true
	}
	w.polls++
	return tookOver, true
}

// leave ends one poll of helper id. gone means the helper will not be back.
func (w *chatWaker) leave(id string, gone bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.id != id {
		return
	}
	w.polls--
	w.lastSeen = time.Now()
	if gone {
		w.id, w.polls = "", 0
	}
}

// alive reports whether the helper in charge is polling or between two polls.
// Caller holds w.mu.
func (w *chatWaker) alive() bool {
	return w.id != "" && (w.polls > 0 || time.Since(w.lastSeen) < chatWakeGap)
}

func (w *chatWaker) inCharge(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.id == id
}

// fire marks helper id as used up by a wake-up. False if it was replaced.
func (w *chatWaker) fire(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.id != id {
		return false
	}
	w.id, w.polls = "", 0
	w.firedAt = time.Now()
	return true
}

// covers reports whether a helper will see to unread messages: one is polling
// or between polls, or one just woke the agent and its successor is due.
func (w *chatWaker) covers() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.alive() || !w.firedAt.IsZero() && time.Since(w.firedAt) < chatWakeSettle
}

// warnUnlessChatWakeHelper logs, after a delay in which one may still arrive,
// that a Claude session has no helper.
func warnUnlessChatWakeHelper(sess *Session, after time.Duration) {
	time.AfterFunc(after, func() {
		sessionsMu.RLock()
		live := sessions[sess.UUID] == sess
		sessionsMu.RUnlock()
		if live && !sess.chatWake.covers() {
			log.Printf("Session %s: no chat wake helper is running, so a chat message does not wake Claude until its next turn ends or the user presses Nudge", sess.UUID)
		}
	})
}

// look updates the unread messages from the chat's new events and returns the
// ids that have waited long enough to wake the agent for. An agent-chat that
// does not answer (not started yet, or restarting) has nothing to report.
func (w *chatWaker) look(sess *Session) []string {
	w.lookMu.Lock()
	defer w.lookMu.Unlock()
	if w.unread == nil {
		w.unread, w.wokenFor = map[string]time.Time{}, map[string]int{}
	}
	out, err := orchestratorCall(sess.AgentChatPort, "get_chat_history", map[string]int64{"cursor": w.cursor})
	if err != nil {
		w.cursor = 0 // a restarted agent-chat may number its events afresh
		return nil
	}
	var events []bubbleEvent
	if json.Unmarshal([]byte(out), &events) != nil {
		return nil
	}
	now := time.Now()
	for _, ev := range events {
		if ev.Seq > w.cursor {
			w.cursor = ev.Seq
		}
		switch ev.Type {
		case "userMessage":
			if _, seen := w.unread[ev.ID]; ev.ID != "" && !seen {
				w.unread[ev.ID] = now
			}
		case "userMessagesConsumed":
			for _, id := range ev.IDs {
				delete(w.unread, id)
				delete(w.wokenFor, id)
			}
		case "userMessageDeleted":
			delete(w.unread, ev.ID)
			delete(w.wokenFor, ev.ID)
		}
	}
	var due []string
	for id, since := range w.unread {
		if now.Sub(since) >= chatWakeDelay && w.wokenFor[id] < chatWakeMaxPerMessage {
			due = append(due, id)
		}
	}
	return due
}

func (w *chatWaker) countWake(ids []string) {
	w.lookMu.Lock()
	defer w.lookMu.Unlock()
	for _, id := range ids {
		if _, still := w.unread[id]; still {
			w.wokenFor[id]++
		}
	}
}

// handleChatWakeAPI serves POST /api/session/{uuid}/chat-wake?key=&id=[&new=1[&spare=1]].
//
//	200  wake the agent: a message is unread and nobody is waiting for it
//	204  nothing yet, ask again
//	409  another helper is in charge, leave
//	401/404  wrong key / session over, leave
func handleChatWakeAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sessionUUID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/chat-wake")
	if !sessionKeyMatchesPath(r, sessionUUID) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing id", http.StatusBadRequest)
		return
	}
	live := func() *Session {
		sessionsMu.RLock()
		defer sessionsMu.RUnlock()
		return sessions[sessionUUID]
	}
	sess := live()
	if sess == nil || sess.AgentChatPort == 0 {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	waker := &sess.chatWake
	tookOver, ok := waker.arrive(id, r.URL.Query().Get("new") == "1", r.URL.Query().Get("spare") == "1")
	if !ok {
		http.Error(w, "another helper is in charge", http.StatusConflict)
		return
	}
	if tookOver {
		log.Printf("Session %s: chat wake helper %s is watching", sess.UUID, id)
	}

	tick := time.NewTicker(chatWakePollEvery)
	defer tick.Stop()
	hold := time.NewTimer(chatWakeHold)
	defer hold.Stop()
	for {
		select {
		case <-r.Context().Done():
			// Killed mid-poll: Claude exited, or the hook's time limit passed.
			if waker.inCharge(id) {
				log.Printf("Session %s: chat wake helper %s is gone", sess.UUID, id)
			}
			waker.leave(id, true)
			warnUnlessChatWakeHelper(sess, chatWakeGap)
			return
		case <-hold.C:
			waker.leave(id, false)
			warnUnlessChatWakeHelper(sess, chatWakeGap+chatWakeSlack)
			w.WriteHeader(http.StatusNoContent)
			return
		case <-tick.C:
		}
		if !waker.inCharge(id) {
			http.Error(w, "a newer helper is in charge", http.StatusConflict)
			return
		}
		if live() != sess {
			waker.leave(id, true)
			http.Error(w, "Session not found", http.StatusNotFound)
			return
		}
		due := waker.look(sess)
		if len(due) == 0 || agentIsParkedOnChat(sess) || !waker.fire(id) {
			continue
		}
		waker.countWake(due)
		log.Printf("Session %s: chat wake helper %s wakes the agent for %d unread message(s)", sess.UUID, id, len(due))
		warnUnlessChatWakeHelper(sess, chatWakeSettle+chatWakeSlack)
		w.WriteHeader(http.StatusOK)
		return
	}
}
