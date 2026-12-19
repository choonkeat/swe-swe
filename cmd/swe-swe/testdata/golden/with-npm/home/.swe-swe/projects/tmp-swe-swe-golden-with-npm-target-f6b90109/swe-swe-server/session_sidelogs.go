package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// close_side_logs (Ask aside phase 4). When the ORIGINAL chat's log is
// committed (/swe-swe:commit-session-chat-log), the side chats brought back to
// it go in the same commit: each live one is frozen through its agent-chat
// (orchestrator chatlog_close) and every brought-back side log still on disk
// is listed. Side chats never brought back are left alone. The paths are
// relative to the caller's working directory when inside it.

type sideLogsResult struct {
	Paths []string `json:"paths"`
	Notes []string `json:"notes,omitempty"`
}

// sideLogTitle names a side log that is still untitled when it is frozen.
func sideLogTitle(sess *Session) string {
	if n := strings.TrimSpace(sess.Name); n != "" {
		return n
	}
	return "side conversation"
}

func closeSideLogs(callerUUID string) (sideLogsResult, error) {
	var res sideLogsResult
	sessionsMu.RLock()
	caller := sessions[callerUUID]
	var live []*Session
	for _, s := range sessions {
		if s.OriginUUID == callerUUID && callerUUID != "" {
			live = append(live, s)
		}
	}
	sessionsMu.RUnlock()
	if callerUUID == "" || caller == nil {
		return res, fmt.Errorf("calling session not found")
	}

	seen := map[string]bool{}
	add := func(p string) {
		p = relativeTo(caller.WorkDir, p)
		if !seen[p] {
			seen[p] = true
			res.Paths = append(res.Paths, p)
		}
	}
	done := map[string]bool{} // recording UUIDs handled as live

	for _, s := range live {
		s.mu.RLock()
		md := s.Metadata
		var at bool
		var recorded, recUUID string
		if md != nil {
			at, recorded, recUUID = md.BroughtBackAt != nil, md.BroughtBackLog, md.UUID
		}
		s.mu.RUnlock()
		if !at {
			continue
		}
		done[recUUID] = true
		out, err := orchestratorCall(s.AgentChatPort, "chatlog_close", map[string]string{"title": sideLogTitle(s)})
		if err == nil && strings.HasPrefix(out, "error:") {
			err = fmt.Errorf("%s", strings.TrimSpace(strings.TrimPrefix(out, "error:")))
		}
		var closed struct {
			Paths []string `json:"paths"`
		}
		if err == nil {
			err = json.Unmarshal([]byte(out), &closed)
		}
		if err != nil {
			log.Printf("Session %s: close_side_logs: %s: %v", callerUUID, s.UUID, err)
			if recorded != "" && fileExists(recorded) {
				add(recorded)
				res.Notes = append(res.Notes, fmt.Sprintf("%s: not frozen (%v); it may still change after this commit", relativeTo(caller.WorkDir, recorded), err))
			}
			continue
		}
		for _, p := range closed.Paths {
			if !filepath.IsAbs(p) && s.WorkDir != "" {
				p = filepath.Join(s.WorkDir, p)
			}
			add(p)
		}
	}

	// Ended side chats: their recorded log, if still on disk.
	entries, _ := os.ReadDir(recordingsDir)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".metadata.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(recordingsDir, name))
		if err != nil {
			continue
		}
		var md RecordingMetadata
		if json.Unmarshal(data, &md) != nil || md.OriginUUID != callerUUID || md.BroughtBackAt == nil || done[md.UUID] {
			continue
		}
		if md.BroughtBackLog != "" && fileExists(md.BroughtBackLog) {
			add(md.BroughtBackLog)
		}
	}
	return res, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
