package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Phase 4: the End dialogs (gear and homepage) are unchanged except for one
// warning line under Discard, shown only in a side session that was brought
// back -- the original chat's card links to its log.

const discardWarningText = "The original chat links to this conversation. Discarding breaks that link."

func TestChatLogAPIReportsBroughtBack(t *testing.T) {
	now := time.Now()
	swapSessions(t, map[string]*Session{
		"side":  {UUID: "side", AgentChatPort: 4001, Metadata: &RecordingMetadata{OriginUUID: "p", BroughtBackAt: &now}},
		"plain": {UUID: "plain", AgentChatPort: 4001, Metadata: &RecordingMetadata{}},
	})
	swapOrchestrator(t, func(int, string, any) (string, error) { return statusJSON, nil })
	for uuid, want := range map[string]bool{"side": true, "plain": false} {
		w := httptest.NewRecorder()
		handleSessionChatLogAPI(w, httptest.NewRequest(http.MethodGet, "/api/session/"+uuid+"/chatlog", nil))
		var got map[string]any
		if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
			t.Fatalf("%s: decode: %v", uuid, err)
		}
		if got["broughtBack"] != want {
			t.Errorf("%s: broughtBack = %v, want %v", uuid, got["broughtBack"], want)
		}
	}
}

func TestEndDialogsCarryDiscardWarning(t *testing.T) {
	for file, id := range map[string]string{
		"static/terminal-ui.js":         "settings-end-discard-warning",
		"page-templates/selection.html": "end-dialog-discard-warning",
	} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		s := string(data)
		at := strings.Index(s, `id="`+id+`"`)
		if at < 0 {
			t.Errorf("%s: no #%s", file, id)
			continue
		}
		// Inside the Discard option, hidden until the status says so.
		discard := strings.LastIndex(s[:at], `data-chatlog="discard"`)
		if discard < 0 || strings.Contains(s[discard:at], "</button>") {
			t.Errorf("%s: #%s is not inside the Discard option", file, id)
		}
		tag := s[strings.LastIndex(s[:at], "<"):]
		tag = tag[:strings.Index(tag, ">")]
		if !strings.Contains(tag, "hidden") {
			t.Errorf("%s: #%s must start hidden: %s", file, id, tag)
		}
		if !strings.Contains(s[at:at+400], discardWarningText) {
			t.Errorf("%s: #%s text != %q", file, id, discardWarningText)
		}
	}
	// Each dialog reveals it from the status, and only from broughtBack.
	for _, file := range []string{"static/terminal-ui.js", "static/homepage-main.js"} {
		data, _ := os.ReadFile(file)
		if !strings.Contains(string(data), "info.broughtBack") {
			t.Errorf("%s: does not read info.broughtBack", file)
		}
	}
}
