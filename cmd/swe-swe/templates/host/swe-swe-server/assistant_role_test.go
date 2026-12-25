package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// Exactly one session is the Assistant, and the server says which: names, which
// agents choose for themselves, decide nothing.

func roleSession(uuid, name string) *Session {
	s := assistantSession(uuid, name)
	s.Cmd = &exec.Cmd{}
	return s
}

type claimAnswer struct {
	Claimed   bool `json:"claimed"`
	Assistant struct {
		UUID string `json:"uuid"`
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"assistant"`
}

// claimAs runs the tool as the agent of session uuid does.
func claimAs(t *testing.T, uuid string) (got claimAnswer, err error) {
	t.Helper()
	out, err := callToolText(t, orchToolClient(t, uuid), "claim_assistant_role", nil)
	if err == nil {
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Errorf("claim answered %q: %v", out, jsonErr)
		}
	}
	return got, err
}

func mustClaim(t *testing.T, uuid string) {
	t.Helper()
	if got, err := claimAs(t, uuid); err != nil || !got.Claimed || got.Assistant.UUID != uuid {
		t.Fatalf("claim by %s = %+v, %v", uuid, got, err)
	}
}

// shownAssistant is the session in the homepage's box, "" for none.
func shownAssistant(t *testing.T) string { t.Helper(); return getAssistant(t).UUID }

func TestNameDoesNotMakeAnAssistant(t *testing.T) {
	workingPairs(t, assistantPair{Repo: workspaceDir, Agent: "claude"})
	onlyAssistants(t, "claude")
	real, worker := roleSession("real", "Login page"), roleSession("worker", "Assistant full width and focus")
	homepageSessions(t, real, worker)
	if id := shownAssistant(t); id != "" {
		t.Fatalf("%s is the Assistant by its name", id)
	}
	if len(hiddenFromSessionList()) != 0 {
		t.Error("the worker's card is hidden")
	}
	mustClaim(t, "real")
	worker.CreatedAt = real.CreatedAt.Add(time.Hour)
	if err := renameSession(worker, "Assistant a/b@main"); err != nil {
		t.Fatal(err)
	}
	if err := renameSession(real, "Something else"); err != nil {
		t.Fatal(err)
	}
	if id := shownAssistant(t); id != "real" {
		t.Errorf("the box shows %q, want the one that holds the role", id)
	}
	if hidden := hiddenFromSessionList(); !hidden["real"] || hidden["worker"] {
		t.Errorf("hidden = %v", hidden)
	}
}

func TestSecondAssistantIsRefusedWithALink(t *testing.T) {
	workingPairs(t)
	homepageSessions(t, roleSession("a", "First"), roleSession("b", "Second"))
	mustClaim(t, "a")
	mustClaim(t, "a") // asking again is fine
	got, err := claimAs(t, "b")
	if err != nil || got.Claimed || got.Assistant.UUID != "a" || got.Assistant.Name != "First" ||
		got.Assistant.URL != "/session/a?assistant=claude&session=chat" {
		t.Errorf("second claim = %+v, %v", got, err)
	}
	if id := shownAssistant(t); id != "a" {
		t.Errorf("the box shows %q", id)
	}
}

func TestClaimsAtOnceGiveOneAssistant(t *testing.T) {
	workingPairs(t)
	var list []*Session
	for i := 0; i < 8; i++ {
		list = append(list, roleSession(fmt.Sprintf("s%d", i), "x"))
	}
	homepageSessions(t, list...)
	var mu sync.Mutex
	var wg sync.WaitGroup
	won, named := 0, map[string]bool{}
	for _, s := range list {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			got, err := claimAs(t, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("claim by %s: %v", id, err)
			}
			if got.Claimed {
				won++
			}
			named[got.Assistant.UUID] = true
		}(s.UUID)
	}
	wg.Wait()
	if won != 1 || len(named) != 1 {
		t.Errorf("%d winners, answers name %v", won, named)
	}
}

// A session runs assistant-mode while the homepage is starting one.
func TestClaimDuringAHomepageStart(t *testing.T) {
	workspace, _ := homepageRepos(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"})
	homepageSessions(t, roleSession("other", "Other"))
	f := newPreparing(t)
	pushing, deliver := make(chan bool), make(chan bool)
	inner := orchestratorCall
	orchestratorCall = func(port int, tool string, args any) (string, error) {
		if tool == "send_chat_message" {
			close(pushing)
			<-deliver
		}
		return inner(port, tool, args)
	}
	sent := make(chan *httptest.ResponseRecorder, 1)
	go func() { sent <- homepageReq("POST", "/api/homepage/assistant", `{"text":"hi"}`) }()
	<-pushing
	claimed := make(chan claimAnswer, 1)
	go func() {
		got, err := claimAs(t, "other")
		if err != nil {
			t.Errorf("claim: %v", err)
		}
		claimed <- got
	}()
	time.Sleep(50 * time.Millisecond)
	close(deliver)
	if w := <-sent; w.Code != 200 {
		t.Fatalf("send = %d %s", w.Code, w.Body)
	}
	started := f.spawned[0].UUID
	if got := <-claimed; got.Claimed || got.Assistant.UUID != started {
		t.Errorf("claim = %+v, want a link to %s", got, started)
	}
	if id := shownAssistant(t); id != started {
		t.Errorf("the box shows %q, want %s", id, started)
	}
	mustClaim(t, started) // its agent now runs assistant-mode
}

// The first message goes to an Assistant that turned up while it was written.
func TestHomepageSendsToAClaimedAssistant(t *testing.T) {
	workspace, _ := homepageRepos(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"})
	homepageSessions(t, roleSession("other", "Other"))
	f := newPreparing(t)
	homepageReq("POST", "/api/homepage/assistant/prepare", "{}")
	mustClaim(t, "other")
	w := homepageReq("POST", "/api/homepage/assistant", `{"text":"hi"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"uuid":"other"`) || strings.Join(f.texts, "|") != "hi" {
		t.Errorf("= %d %s, texts %q", w.Code, w.Body, f.texts)
	}
}

func TestRoleIsFreeAfterItsHolder(t *testing.T) {
	workingPairs(t)
	exited := exec.Command("true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	for how, stop := range map[string]func(*Session){
		"ended": func(s *Session) {
			if err := markSessionEnding(s.UUID); err != nil {
				t.Fatal(err)
			}
		},
		"asked to commit and end": func(s *Session) { s.markEndRequested() },
		"process gone":            func(s *Session) { s.mu.Lock(); s.Cmd = exited; s.mu.Unlock() },
		"removed": func(s *Session) {
			sessionsMu.Lock()
			delete(sessions, s.UUID)
			sessionsMu.Unlock()
		},
	} {
		t.Run(how, func(t *testing.T) {
			first := roleSession("first", "Assistant a/b@main")
			homepageSessions(t, first, roleSession("next", "Next"))
			mustClaim(t, "first")
			stop(first)
			if id := shownAssistant(t); id != "" {
				t.Fatalf("still shows %q", id)
			}
			if _, err := claimAs(t, "first"); err == nil {
				t.Error("it took the role back")
			}
			mustClaim(t, "next")
			if first.Name != "Assistant a/b@main" {
				t.Errorf("renamed to %q", first.Name)
			}
		})
	}
}

func TestOnlyAChatSessionCanClaim(t *testing.T) {
	workingPairs(t)
	terminal := roleSession("terminal", "x")
	terminal.SessionMode, terminal.AgentChatPort = "terminal", 0
	child := roleSession("child", "x")
	child.ParentUUID = "p"
	homepageSessions(t, terminal, child)
	for _, id := range []string{"terminal", "child", "unknown", ""} {
		if got, err := claimAs(t, id); err == nil {
			t.Errorf("claim by %q = %+v, want an error", id, got)
		}
	}
}

func TestListSessionsMarksTheAssistant(t *testing.T) {
	workingPairs(t)
	homepageSessions(t, roleSession("a", "x"), roleSession("b", "Assistant"))
	mustClaim(t, "a")
	out, err := callToolText(t, orchToolClient(t, "b"), "list_sessions", nil)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if got := r["holdsAssistantRole"] == true; got != (r["uuid"] == "a") {
			t.Errorf("%v: holdsAssistantRole = %v", r["uuid"], got)
		}
	}
}
