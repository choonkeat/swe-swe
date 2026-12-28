package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func freshProposals(t *testing.T) *settingsProposalStore {
	t.Helper()
	orig := settingsProposals
	settingsProposals = &settingsProposalStore{now: time.Now}
	t.Cleanup(func() { settingsProposals = orig })
	return settingsProposals
}

func proposePortal(t *testing.T, hosting bool) {
	t.Helper()
	orig := teamPortal
	t.Cleanup(func() { teamPortal = orig })
	teamPortal = newTestPortal(t, noLocalSessions)
	if hosting {
		if err := teamPortal.host("https://team.example", "Hub"); err != nil {
			t.Fatal(err)
		}
	}
}

func propose(t *testing.T, uuid string, pairs ...string) (id string, err error) {
	t.Helper()
	var changes []map[string]string
	for i := 0; i < len(pairs); i += 2 {
		changes = append(changes, map[string]string{"setting": pairs[i], "value": pairs[i+1]})
	}
	out, err := callToolText(t, orchToolClient(t, uuid), "propose_settings_change", map[string]any{"changes": changes})
	if err != nil {
		return "", err
	}
	var got struct{ URL string }
	if err := json.Unmarshal([]byte(out), &got); err != nil || !strings.HasPrefix(got.URL, "/#change/") {
		t.Fatalf("answer = %q, %v", out, err)
	}
	return strings.TrimPrefix(got.URL, "/#change/"), nil
}

func proposalCall(method, path, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, settingsProposalAPI+path, strings.NewReader("{}"))
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	handleSettingsProposalAPI(w, r)
	return w
}

func applyProposal(id string) int {
	return proposalCall("POST", id+"/apply", "application/json").Code
}

func TestOnlyTheAssistantCanUseTheSettingsTools(t *testing.T) {
	workingPairs(t)
	freshProposals(t)
	proposePortal(t, false)
	homepageSessions(t, roleSession("a", "x"), roleSession("b", "Assistant"))
	for _, id := range []string{"a", "b", ""} {
		if _, err := propose(t, id, "theme", "dark"); err == nil {
			t.Errorf("%q proposed with no Assistant", id)
		}
	}
	mustClaim(t, "a")
	if _, err := propose(t, "a", "theme", "dark"); err != nil {
		t.Error(err)
	}
	if _, err := propose(t, "b", "theme", "dark"); err == nil {
		t.Error("another session proposed")
	}
	if _, err := callToolText(t, orchToolClient(t, "b"), "list_settings", nil); err == nil {
		t.Error("another session listed the settings")
	}
}

func TestProposalValuesAreChecked(t *testing.T) {
	workingPairs(t)
	freshProposals(t)
	proposePortal(t, false)
	homepageSessions(t, roleSession("a", "x"))
	mustClaim(t, "a")
	for _, bad := range [][]string{
		{},
		{"theme", "pink"},
		{"theme", "dark", "theme", "light"},
		{"server_color", "red"},
		{"server_color", "#12345g"},
		{"username", ""},
		{"username", "<b>Ann</b>"},
		{"username", "12345678901234567"},
		{"chatlog_screenshots", "huge"},
		{"machine_name", "Box"}, // not on a portal
		{"env", "NODE_OPTIONS=x"},
		{"swe-swe-creds:github.com", "x"},
	} {
		if _, err := propose(t, "a", bad...); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if n := len(settingsProposals.list); n != 0 {
		t.Errorf("%d proposals kept", n)
	}
	proposePortal(t, true)
	for _, bad := range []string{" ", "a\nb", strings.Repeat("x", 81)} {
		if _, err := propose(t, "a", "machine_name", bad); err == nil {
			t.Errorf("machine name %q was accepted", bad)
		}
	}
}

func TestProposalIsShownThenAppliedOnce(t *testing.T) {
	workingPairs(t)
	freshProposals(t)
	proposePortal(t, true)
	homepageSessions(t, roleSession("a", "x"))
	mustClaim(t, "a")
	id, err := propose(t, "a", "server_color", "#ABCDEF", "machine_name", "Ann's box")
	if err != nil {
		t.Fatal(err)
	}
	shown := proposalCall("GET", id, "").Body.String()
	for _, want := range []string{`"value":"#abcdef"`, `"label":"Server color"`, `"value":"Ann's box"`, `"current":"Hub"`, `"applied":false`} {
		if !strings.Contains(shown, want) {
			t.Errorf("dialog lacks %s: %s", want, shown)
		}
	}
	if name := teamPortal.status().Name; name != "Hub" {
		t.Errorf("renamed to %q before Apply", name)
	}
	if code := proposalCall("POST", id+"/apply", "text/plain").Code; code != http.StatusUnsupportedMediaType {
		t.Errorf("form post = %d", code)
	}
	if code := applyProposal(id); code != http.StatusNoContent {
		t.Fatalf("apply = %d", code)
	}
	if name := teamPortal.status().Name; name != "Ann's box" {
		t.Errorf("machine name = %q", name)
	}
	if code := applyProposal(id); code != http.StatusConflict {
		t.Errorf("second apply = %d", code)
	}
	list, err := callToolText(t, orchToolClient(t, "a"), "list_settings", nil)
	if err != nil || !strings.Contains(list, `"state":"applied"`) || !strings.Contains(list, `"value":"Ann's box"`) {
		t.Errorf("list = %s, %v", list, err)
	}
	if strings.Contains(list, teamPortal.state.Key) {
		t.Error("the list has the team key")
	}
}

func TestFailedApplyCanBeTriedAgain(t *testing.T) {
	workingPairs(t)
	freshProposals(t)
	proposePortal(t, true)
	homepageSessions(t, roleSession("a", "x"))
	mustClaim(t, "a")
	id, err := propose(t, "a", "machine_name", "New")
	if err != nil {
		t.Fatal(err)
	}
	if err := teamPortal.leave(); err != nil {
		t.Fatal(err)
	}
	if code := applyProposal(id); code != http.StatusConflict {
		t.Errorf("apply off the portal = %d", code)
	}
	if err := teamPortal.host("https://team.example", "Hub"); err != nil {
		t.Fatal(err)
	}
	if code := applyProposal(id); code != http.StatusNoContent {
		t.Errorf("apply again = %d", code)
	}
}

func TestProposalsExpireAndAreCapped(t *testing.T) {
	st := freshProposals(t)
	now := time.Now()
	st.now = func() time.Time { return now }
	first := st.add([]settingsChange{{"theme", "dark"}})
	now = now.Add(settingsProposalTTL - time.Second)
	if code := proposalCall("GET", first, "").Code; code != http.StatusOK {
		t.Errorf("before the hour = %d", code)
	}
	now = now.Add(time.Second)
	if code := applyProposal(first); code != http.StatusNotFound {
		t.Errorf("after the hour = %d", code)
	}
	oldest := st.add(nil)
	for i := 0; i < settingsProposalMax; i++ {
		st.add(nil)
	}
	if len(st.list) != settingsProposalMax || applyProposal(oldest) != http.StatusNotFound {
		t.Errorf("%d kept, the oldest among them", len(st.list))
	}
}
