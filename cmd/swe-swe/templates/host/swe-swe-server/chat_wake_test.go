package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type chatWakeRig struct {
	sess   *Session
	typed  func() string
	events atomic.Pointer[[]bubbleEvent]
	parked atomic.Bool
	down   atomic.Bool
}

func newChatWakeRig(t *testing.T) *chatWakeRig {
	t.Helper()
	orig := orchestratorCall
	oDelay, oWake, oHold, oEvery, oGap, oSettle := chatNudgeDelay, chatWakeDelay, chatWakeHold, chatWakePollEvery, chatWakeGap, chatWakeSettle
	chatNudgeDelay, chatWakeDelay, chatWakeHold, chatWakePollEvery = 30*time.Millisecond, 30*time.Millisecond, 300*time.Millisecond, 5*time.Millisecond
	chatWakeGap, chatWakeSettle = 100*time.Millisecond, 200*time.Millisecond
	rig := &chatWakeRig{}
	rig.sess, rig.typed = nudgeSession(t)
	rig.say()
	orchestratorCall = func(_ int, tool string, args any) (string, error) {
		if rig.down.Load() {
			return "", errors.New("connection refused")
		}
		if tool == "agent_waiting" {
			b, _ := json.Marshal(map[string]bool{"waiting": rig.parked.Load()})
			return string(b), nil
		}
		out := []bubbleEvent{}
		for _, ev := range *rig.events.Load() {
			if ev.Seq > args.(map[string]int64)["cursor"] {
				out = append(out, ev)
			}
		}
		b, _ := json.Marshal(out)
		return string(b), nil
	}
	sessionsMu.Lock()
	sessions[rig.sess.UUID] = rig.sess
	sessionsMu.Unlock()
	t.Cleanup(func() {
		sessionsMu.Lock()
		delete(sessions, rig.sess.UUID)
		sessionsMu.Unlock()
		time.Sleep(20 * time.Millisecond)
		orchestratorCall = orig
		chatNudgeDelay, chatWakeDelay, chatWakeHold, chatWakePollEvery, chatWakeGap, chatWakeSettle = oDelay, oWake, oHold, oEvery, oGap, oSettle
	})
	return rig
}

func (rig *chatWakeRig) say(events ...bubbleEvent) {
	for i := range events {
		events[i].Seq = int64(i + 1)
	}
	rig.events.Store(&events)
}

func (rig *chatWakeRig) poll(query string) int {
	r := httptest.NewRequest(http.MethodPost, "/api/session/"+rig.sess.UUID+"/chat-wake?key="+issueSessionKey(rig.sess.UUID)+"&"+query, nil)
	w := httptest.NewRecorder()
	handleChatWakeAPI(w, r)
	return w.Code
}

func TestChatWakeWakesForUnreadMessage(t *testing.T) {
	rig := newChatWakeRig(t)
	if code := rig.poll("id=a&new=1"); code != http.StatusNoContent {
		t.Fatalf("quiet chat: %d, want 204", code)
	}
	rig.say(bubbleEvent{Type: "userMessage", ID: "m1"})
	if code := rig.poll("id=a"); code != http.StatusOK {
		t.Fatalf("unread message: %d, want 200", code)
	}
}

func TestChatWakeStaysQuiet(t *testing.T) {
	msg := bubbleEvent{Type: "userMessage", ID: "m1"}
	tests := map[string]func(*chatWakeRig){
		"agent is waiting for a reply": func(r *chatWakeRig) { r.say(msg); r.parked.Store(true) },
		"message was read":             func(r *chatWakeRig) { r.say(msg, bubbleEvent{Type: "userMessagesConsumed", IDs: []string{"m1"}}) },
		"message was withdrawn":        func(r *chatWakeRig) { r.say(msg, bubbleEvent{Type: "userMessageDeleted", ID: "m1"}) },
		"agent-chat not up":            func(r *chatWakeRig) { r.say(msg); r.down.Store(true) },
	}
	for name, setUp := range tests {
		t.Run(name, func(t *testing.T) {
			rig := newChatWakeRig(t)
			setUp(rig)
			if code := rig.poll("id=a&new=1"); code != http.StatusNoContent {
				t.Errorf("%d, want 204", code)
			}
		})
	}
}

// An agent that is woken but never reads must not be woken after every turn.
func TestChatWakeGivesUpOnAMessage(t *testing.T) {
	rig := newChatWakeRig(t)
	rig.say(bubbleEvent{Type: "userMessage", ID: "m1"})
	for i := 0; i < chatWakeMaxPerMessage; i++ {
		if code := rig.poll("new=1&id=" + string(rune('a'+i))); code != http.StatusOK {
			t.Fatalf("wake %d: %d, want 200", i+1, code)
		}
	}
	if code := rig.poll("new=1&id=z"); code != http.StatusNoContent {
		t.Fatalf("after %d wakes: %d, want 204", chatWakeMaxPerMessage, code)
	}
	rig.say(bubbleEvent{Type: "userMessage", ID: "m1"}, bubbleEvent{Type: "userMessage", ID: "m2"})
	if code := rig.poll("id=z"); code != http.StatusOK {
		t.Fatalf("a new message: %d, want 200", code)
	}
}

func TestChatWakeNewestHelperTakesOver(t *testing.T) {
	rig := newChatWakeRig(t)
	old := make(chan int, 1)
	go func() { old <- rig.poll("id=old&new=1") }()
	time.Sleep(50 * time.Millisecond)
	go rig.poll("id=new&new=1")
	if code := <-old; code != http.StatusConflict {
		t.Errorf("held poll of the old helper: %d, want 409", code)
	}
	if code := rig.poll("id=old"); code != http.StatusConflict {
		t.Errorf("next poll of the old helper: %d, want 409", code)
	}
}

// A helper started by a tool call dies with an interrupted turn, so it must not
// replace one that would survive.
func TestChatWakeSpareOnlyFillsAVacancy(t *testing.T) {
	rig := newChatWakeRig(t)
	if code := rig.poll("id=spare1&new=1&spare=1"); code != http.StatusNoContent {
		t.Errorf("spare with nobody in charge: %d, want 204", code)
	}
	if code := rig.poll("id=main&new=1"); code != http.StatusNoContent {
		t.Errorf("main helper: %d, want 204", code)
	}
	if code := rig.poll("id=spare2&new=1&spare=1"); code != http.StatusConflict {
		t.Errorf("spare with a helper in charge: %d, want 409", code)
	}
	time.Sleep(chatWakeGap + 20*time.Millisecond)
	if code := rig.poll("id=spare3&new=1&spare=1"); code != http.StatusNoContent {
		t.Errorf("spare after the helper was lost: %d, want 204", code)
	}
}

func TestChatWakeEndsWithItsSession(t *testing.T) {
	rig := newChatWakeRig(t)
	done := make(chan int, 1)
	go func() { done <- rig.poll("id=a&new=1") }()
	time.Sleep(50 * time.Millisecond)
	sessionsMu.Lock()
	delete(sessions, rig.sess.UUID)
	sessionsMu.Unlock()
	if code := <-done; code != http.StatusNotFound {
		t.Errorf("%d, want 404", code)
	}
}

func TestChatWakeNeedsTheSessionsOwnKey(t *testing.T) {
	rig := newChatWakeRig(t)
	w := httptest.NewRecorder()
	handleChatWakeAPI(w, httptest.NewRequest(http.MethodPost, "/api/session/"+rig.sess.UUID+"/chat-wake?id=a&key="+issueSessionKey("someone-else"), nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("%d, want 401", w.Code)
	}
}

// With a living helper nothing is typed; once it is lost, typing comes back.
func TestChatWakeReplacesTyping(t *testing.T) {
	t.Run("helper alive", func(t *testing.T) {
		rig := newChatWakeRig(t)
		rig.say(bubbleEvent{Type: "userMessage", ID: "m1"})
		wakeAgentForPushedChat(rig.sess, true)
		if code := rig.poll("id=a&new=1"); code != http.StatusOK {
			t.Fatalf("%d, want 200", code)
		}
		rig.say(bubbleEvent{Type: "userMessage", ID: "m1"}, bubbleEvent{Type: "userMessagesConsumed", IDs: []string{"m1"}})
		if got := rig.typed(); got != "" {
			t.Errorf("typed %q although the helper woke the agent", got)
		}
	})
	t.Run("helper woke the agent but nothing came of it", func(t *testing.T) {
		rig := newChatWakeRig(t)
		rig.say(bubbleEvent{Type: "userMessage", ID: "m1"})
		wakeAgentForPushedChat(rig.sess, true)
		if code := rig.poll("id=a&new=1"); code != http.StatusOK {
			t.Fatalf("%d, want 200", code)
		}
		time.Sleep(chatWakeSettle)
		if got := rig.typed(); !strings.Contains(got, chatNudgeText) {
			t.Errorf("typed %q, want the wake-up line", got)
		}
	})
	t.Run("no helper", func(t *testing.T) {
		rig := newChatWakeRig(t)
		rig.say(bubbleEvent{Type: "userMessage", ID: "m1"})
		wakeAgentForPushedChat(rig.sess, true)
		if got := rig.typed(); !strings.Contains(got, chatNudgeText) {
			t.Errorf("typed %q, want the wake-up line", got)
		}
	})
}
