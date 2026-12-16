package main

import (
	"net/url"
	"testing"
)

func TestResolveSessionPageParams(t *testing.T) {
	running := &Session{Assistant: "claude", SessionMode: "chat"}
	tests := []struct {
		name          string
		query         string
		existing      *Session
		wantAssistant string
		wantMode      string
	}{
		{"bare link to running chat session", "", running, "claude", "chat"},
		{"bare link to unknown session stays empty", "", nil, "", ""},
		{"new session link is used as-is", "assistant=codex&session=chat", nil, "codex", "chat"},
		{"link mode wins over stored mode", "session=terminal", running, "claude", "terminal"},
		{"link assistant kept for caller's mismatch redirect", "assistant=gemini", running, "gemini", "chat"},
		{"running terminal session", "", &Session{Assistant: "claude"}, "claude", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q, err := url.ParseQuery(tt.query)
			if err != nil {
				t.Fatal(err)
			}
			a, m := resolveSessionPageParams(q, tt.existing)
			if a != tt.wantAssistant || m != tt.wantMode {
				t.Errorf("got (%q, %q), want (%q, %q)", a, m, tt.wantAssistant, tt.wantMode)
			}
		})
	}
}
