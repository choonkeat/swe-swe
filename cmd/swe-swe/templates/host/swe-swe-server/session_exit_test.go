package main

import (
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Everybody who waits for the agent process learns how it ended, not only the
// first. Others may ask meanwhile; run with -race to check that part.
func TestEveryWaiterLearnsTheExitCode(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 0.2; exit 3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &Session{UUID: "exit", Cmd: cmd}
	if s.exitState() != nil || s.agentPID() != cmd.Process.Pid {
		t.Error("it is still running")
	}
	stop := make(chan struct{})
	asking := make(chan struct{})
	go func() {
		defer close(asking)
		for {
			select {
			case <-stop:
				return
			default:
				s.reapable()
				time.Sleep(time.Millisecond)
			}
		}
	}()
	var wg sync.WaitGroup
	wait := func() {
		defer wg.Done()
		err := s.waitCmd(cmd)
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
			t.Errorf("a waiter got %v", err)
		}
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go wait()
	}
	wg.Wait()
	wg.Add(1)
	wait() // and one that comes late
	close(stop)
	<-asking
	if st := s.exitState(); st == nil || st.ExitCode() != 3 || !s.reapable() {
		t.Errorf("exit state = %v", st)
	}

	// A restart puts another process in its place; the old one stays ended.
	s.mu.Lock()
	s.Cmd = runningCmd(t)
	s.mu.Unlock()
	if s.exitState() != nil {
		t.Error("the new process counts as ended")
	}
	if s.cmdState(cmd) == nil {
		t.Error("the old process counts as running")
	}
}

// A session can be renamed, resized and so on while its metadata is saved.
func TestMetadataIsSavedWhileItChanges(t *testing.T) {
	old := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = old })
	s := &Session{UUID: "meta", RecordingPrefix: "session-meta", Metadata: &RecordingMetadata{UUID: "meta"}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			now := time.Now()
			s.mu.Lock()
			s.Metadata.EndedAt = &now
			s.Metadata.Visitors = append(s.Metadata.Visitors, Visitor{JoinedAt: now})
			s.mu.Unlock()
		}
	}()
	for i := 0; i < 50; i++ {
		if err := s.saveMetadata(); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}
