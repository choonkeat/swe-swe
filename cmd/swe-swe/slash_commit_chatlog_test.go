package main

import (
	"os"
	"strings"
	"testing"
)

// Ask aside phase 4: committing a chat's log also commits the side chats
// brought back to it. Both copies of the command (md for Claude/pi, toml for
// Gemini) must say so, in the right order: chatlog_close, then
// close_side_logs, then one scrub and one commit covering both.
func TestCommitChatLogCommandIncludesSideLogs(t *testing.T) {
	for _, f := range []string{
		"slash-commands/swe-swe/commit-session-chat-log.md",
		"slash-commands/swe-swe/commit-session-chat-log.toml",
	} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(data)
		closeAt := strings.Index(s, "`chatlog_close`")
		sideAt := strings.Index(s, "`close_side_logs`")
		if closeAt < 0 || sideAt < 0 || sideAt < closeAt {
			t.Errorf("%s: want chatlog_close, then close_side_logs (got %d, %d)", f, closeAt, sideAt)
		}
		for _, want := range []string{"same commit", "never brought back"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: missing %q", f, want)
			}
		}
		if strings.Contains(s, "stage ONLY the paths returned by `chatlog_close`.") {
			t.Errorf("%s: still says to stage only chatlog_close's paths", f)
		}
	}
}
