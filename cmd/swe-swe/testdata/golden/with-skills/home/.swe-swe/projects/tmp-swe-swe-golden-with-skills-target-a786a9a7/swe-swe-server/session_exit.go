package main

// session_exit.go -- the end of a session's agent process.
//
// exec.Cmd.Wait may be called once, and writes ProcessState while others may
// be reading it. The PTY reader, a restart and the end of the session all have
// to wait for the process, so they wait here, and nothing else calls
// s.Cmd.Wait() or reads s.Cmd.ProcessState.

import (
	"log"
	"os"
	"os/exec"
)

// cmdExit is one process that somebody waits for.
type cmdExit struct {
	done chan struct{} // closed once Wait returned
	err  error         // what it returned; read after done
}

// waitCmd waits until cmd, which is or was s.Cmd, has ended, and returns what
// its Wait did, to every caller. It does not take s.mu.
func (s *Session) waitCmd(cmd *exec.Cmd) error {
	s.exitMu.Lock()
	e := s.exits[cmd]
	if e == nil {
		e = &cmdExit{done: make(chan struct{})}
		if s.exits == nil {
			s.exits = map[*exec.Cmd]*cmdExit{}
		}
		s.exits[cmd] = e
		go func() {
			defer close(e.done)
			e.err = cmd.Wait()
			pid := 0
			if cmd.Process != nil {
				pid = cmd.Process.Pid
			}
			log.Printf("Session %s: agent process %s (pid %d) ended: %v (error: %v)", s.UUID, cmd.Path, pid, cmd.ProcessState, e.err)
		}()
	}
	s.exitMu.Unlock()
	<-e.done
	return e.err
}

// cmdState is how cmd ended, nil while it runs or nobody has waited for it yet.
func (s *Session) cmdState(cmd *exec.Cmd) *os.ProcessState {
	if cmd == nil {
		return nil
	}
	s.exitMu.Lock()
	defer s.exitMu.Unlock()
	if e := s.exits[cmd]; e != nil {
		select {
		case <-e.done:
		default:
			return nil
		}
	}
	return cmd.ProcessState
}

// currentCmd is s.Cmd, which a restart replaces. Do not call it with s.mu held.
func (s *Session) currentCmd() *exec.Cmd {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Cmd
}

// exitState is how the agent process ended, nil while it runs. Do not call it
// with s.mu held.
func (s *Session) exitState() *os.ProcessState {
	return s.cmdState(s.currentCmd())
}

// agentPID is 0 for a session without a process. Do not call it with s.mu held.
func (s *Session) agentPID() int {
	if cmd := s.currentCmd(); cmd != nil && cmd.Process != nil {
		return cmd.Process.Pid
	}
	return 0
}
