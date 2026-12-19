package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Phase 4: when the ORIGINAL chat's log is committed, the side chats brought
// back to it go in the same commit. close_side_logs (called by the original
// chat's agent) freezes each live one and lists every brought-back side log
// still on disk. Side chats never brought back are left alone.

type sideLogsFixture struct {
	work        string
	closeCalls  map[int]any
	closeErrFor map[int]error
}

func writeSideMeta(t *testing.T, name string, m RecordingMetadata) {
	t.Helper()
	data, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(recordingsDir, name+".metadata.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0755)
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
}

func newSideLogsFixture(t *testing.T) *sideLogsFixture {
	t.Helper()
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })
	f := &sideLogsFixture{work: t.TempDir(), closeCalls: map[int]any{}, closeErrFor: map[int]error{}}
	now := time.Now()

	parent := &Session{UUID: "parent-uuid", AgentChatPort: 4100, WorkDir: f.work}
	// Live, brought back: frozen now.
	live := &Session{UUID: "live-child", Name: "why backoff", OriginUUID: "parent-uuid", AgentChatPort: 4200, WorkDir: f.work,
		Metadata: &RecordingMetadata{UUID: "live-rec", OriginUUID: "parent-uuid", BroughtBackAt: &now,
			BroughtBackLog: filepath.Join(f.work, "agent-chats/2026-12/19-02-why-backoff.md")}}
	// Live, never brought back: left alone.
	quiet := &Session{UUID: "quiet-child", OriginUUID: "parent-uuid", AgentChatPort: 4300, WorkDir: f.work,
		Metadata: &RecordingMetadata{UUID: "quiet-rec", OriginUUID: "parent-uuid"}}
	// Live, brought back to ANOTHER chat.
	other := &Session{UUID: "other-child", OriginUUID: "someone-else", AgentChatPort: 4400, WorkDir: f.work,
		Metadata: &RecordingMetadata{UUID: "other-rec", OriginUUID: "someone-else", BroughtBackAt: &now}}
	swapSessions(t, map[string]*Session{"parent-uuid": parent, "live-child": live, "quiet-child": quiet, "other-child": other})

	// The live child's own metadata file is on disk too: must not be listed twice.
	writeSideMeta(t, "session-live-rec", *live.Metadata)
	// Ended, brought back, log still there: listed as-is.
	endedLog := filepath.Join(f.work, "agent-chats/2026-12/18-03-ended-side.md")
	touch(t, endedLog)
	writeSideMeta(t, "session-ended-rec", RecordingMetadata{UUID: "ended-rec", OriginUUID: "parent-uuid", BroughtBackAt: &now, BroughtBackLog: endedLog, EndedAt: &now})
	// Ended, brought back, log since discarded: skipped.
	writeSideMeta(t, "session-gone-rec", RecordingMetadata{UUID: "gone-rec", OriginUUID: "parent-uuid", BroughtBackAt: &now,
		BroughtBackLog: filepath.Join(f.work, "agent-chats/2026-12/18-04-gone.md"), EndedAt: &now})
	// Ended, never brought back: skipped.
	touch(t, filepath.Join(f.work, "agent-chats/2026-12/18-05-never.md"))
	writeSideMeta(t, "session-never-rec", RecordingMetadata{UUID: "never-rec", OriginUUID: "parent-uuid",
		BroughtBackLog: filepath.Join(f.work, "agent-chats/2026-12/18-05-never.md"), EndedAt: &now})

	swapOrchestrator(t, func(port int, tool string, args any) (string, error) {
		if tool != "chatlog_close" {
			t.Errorf("unexpected tool %s on :%d", tool, port)
			return "", nil
		}
		f.closeCalls[port] = args
		if err := f.closeErrFor[port]; err != nil {
			return "", err
		}
		return `{"paths":["agent-chats/2026-12/19-02-why-backoff.md","agent-chats/index.html","agent-chats/assets/viewer.css"]}`, nil
	})
	return f
}

func TestCloseSideLogsFreezesLiveAndListsEnded(t *testing.T) {
	f := newSideLogsFixture(t)
	res, err := closeSideLogs("parent-uuid")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(f.closeCalls) != 1 || f.closeCalls[4200] == nil {
		t.Errorf("chatlog_close calls = %v, want only the brought-back live child (:4200)", f.closeCalls)
	}
	// An untitled side log is named after the side session.
	if args, _ := json.Marshal(f.closeCalls[4200]); !strings.Contains(string(args), `"title":"why backoff"`) {
		t.Errorf("close args = %s", args)
	}
	got := append([]string(nil), res.Paths...)
	sort.Strings(got)
	want := []string{
		"agent-chats/2026-12/18-03-ended-side.md",
		"agent-chats/2026-12/19-02-why-backoff.md",
		"agent-chats/assets/viewer.css",
		"agent-chats/index.html",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("paths =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An agent-chat that cannot freeze (released before phase 4) still has its
// log listed from the recorded path, with a note that it was not frozen.
func TestCloseSideLogsUnfreezableLiveChild(t *testing.T) {
	f := newSideLogsFixture(t)
	f.closeErrFor[4200] = errors.New(`RPC error: unknown tool "chatlog_close"`)
	touch(t, filepath.Join(f.work, "agent-chats/2026-12/19-02-why-backoff.md"))
	res, err := closeSideLogs("parent-uuid")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	found := false
	for _, p := range res.Paths {
		if p == "agent-chats/2026-12/19-02-why-backoff.md" {
			found = true
		}
	}
	if !found {
		t.Errorf("paths = %v, want the recorded log path", res.Paths)
	}
	if len(res.Notes) == 0 || !strings.Contains(strings.Join(res.Notes, "\n"), "not frozen") {
		t.Errorf("notes = %v, want a not-frozen note", res.Notes)
	}
}

func TestCloseSideLogsNone(t *testing.T) {
	newSideLogsFixture(t)
	res, err := closeSideLogs("quiet-child")
	if err != nil || len(res.Paths) != 0 {
		t.Errorf("res = %+v err = %v, want no paths", res, err)
	}
	if _, err := closeSideLogs(""); err == nil {
		t.Error("unknown caller: want error")
	}
}
