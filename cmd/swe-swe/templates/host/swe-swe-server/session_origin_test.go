package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// OriginUUID ("the chat this session came from", P2 of the Ask aside plan) is
// deliberately NOT ParentUUID: ParentUUID already means "terminal child that
// shares the parent's ports", and reusing it would give a side conversation
// that sharing. These tests pin the three places OriginUUID must surface.

// Persisted in the recording metadata, so it survives a server restart and a
// resumed/forked recording can still find where it came from.
func TestOriginUUIDPersistsInMetadata(t *testing.T) {
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })

	sess := &Session{
		UUID:            "child",
		OriginUUID:      "parent",
		RecordingPrefix: "session-child",
		Metadata:        &RecordingMetadata{UUID: "child", OriginUUID: "parent"},
	}
	if err := sess.saveMetadata(); err != nil {
		t.Fatalf("saveMetadata: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(recordingsDir, "session-child.metadata.json"))
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["origin_uuid"] != "parent" {
		t.Errorf("metadata origin_uuid = %v, want parent; file: %s", got["origin_uuid"], data)
	}
}

// A session without an origin must not grow an empty key in old-style files.
func TestOriginUUIDOmittedWhenEmpty(t *testing.T) {
	data, _ := json.Marshal(RecordingMetadata{UUID: "plain"})
	var got map[string]any
	json.Unmarshal(data, &got)
	if _, ok := got["origin_uuid"]; ok {
		t.Errorf("origin_uuid must be omitted when empty, got %s", data)
	}
}

// Visible to agents through list_sessions.
func TestListSessionsShowsOriginUUID(t *testing.T) {
	swapSessions(t, map[string]*Session{
		"parent": {UUID: "parent", Cmd: runningCmd(t)},
		"child":  {UUID: "child", Cmd: runningCmd(t), OriginUUID: "parent"},
	})
	got := map[string]string{}
	for _, s := range listSessionsSnapshot() {
		got[s.UUID] = s.OriginUUID
	}
	if got["child"] != "parent" {
		t.Errorf("child originUUID = %q, want parent", got["child"])
	}
	if got["parent"] != "" {
		t.Errorf("parent originUUID = %q, want empty", got["parent"])
	}
	data, _ := json.Marshal(listSessionsSnapshot())
	var raw []map[string]any
	json.Unmarshal(data, &raw)
	for _, r := range raw {
		if r["uuid"] == "child" && r["originUUID"] != "parent" {
			t.Errorf("list_sessions JSON key originUUID missing: %s", data)
		}
		if r["uuid"] == "parent" {
			if _, ok := r["originUUID"]; ok {
				t.Errorf("originUUID must be omitted for a session with no origin: %s", data)
			}
		}
	}
}

// Visible to the session page, which hands it to the agent-chat iframe as
// parent_session (so a later "Bring back" knows where to go).
func TestStatusPayloadCarriesOriginUUID(t *testing.T) {
	sess := &Session{UUID: "child", OriginUUID: "parent", WorkDir: "/workspace"}
	if got := sess.buildStatusPayload(0, 24, 80)["originUUID"]; got != "parent" {
		t.Errorf("status originUUID = %v, want parent", got)
	}
	plain := &Session{UUID: "plain", WorkDir: "/workspace"}
	if got, ok := plain.buildStatusPayload(0, 24, 80)["originUUID"]; ok && got != "" {
		t.Errorf("status originUUID for a plain session = %v, want empty/absent", got)
	}
}
