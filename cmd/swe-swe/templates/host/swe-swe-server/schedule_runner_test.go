package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// scheduleHome points the schedules at an empty folder.
func scheduleHome(t *testing.T) {
	t.Helper()
	orig := sweHomeDir
	sweHomeDir = t.TempDir()
	t.Cleanup(func() { sweHomeDir = orig })
}

// scheduleBox is a box with a fake clock and fake agents. An agent "has" a
// message once it is in its conversation file, as with the real one.
type scheduleBox struct {
	t    *testing.T
	repo string
	s    *scheduler

	mu       sync.Mutex
	now      time.Time
	busy     bool
	unread   bool
	spawnErr error
	pushErr  error
	deaf     bool // messages arrive but the agent dies before reading them
	spawned  []SessionParams
	sent     []string
	ended    []string
	byPort   map[int]*Session
}

func newScheduleBox(t *testing.T, now string) *scheduleBox {
	scheduleHome(t)
	t.Setenv("HOME", t.TempDir())
	b := &scheduleBox{t: t, repo: t.TempDir(), now: at(t, now), byPort: map[int]*Session{}}
	stubChatPush(t, nil)
	orchestratorCall = func(port int, tool string, args any) (string, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch tool {
		case "send_chat_message":
			if b.pushErr != nil {
				return "", b.pushErr
			}
			m := args.(map[string]string)
			// With a sender the agent takes it for another agent's and declines.
			if len(m) != 1 || !strings.Contains(m["text"], "from the swe-swe scheduler") {
				t.Errorf("message = %v", m)
			}
			b.sent = append(b.sent, m["text"])
			if sess := b.byPort[port]; !b.deaf {
				dir := filepath.Join(os.Getenv("HOME"), ".claude", "projects", encodeClaudeProjectDir(sess.WorkDir))
				os.MkdirAll(dir, 0700)
				f, err := os.OpenFile(filepath.Join(dir, sess.AgentSessionID+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
				if err != nil {
					t.Error(err)
				}
				fmt.Fprintf(f, "%q\n", m["text"])
				f.Close()
			}
			return "message pushed", nil
		case "get_chat_history":
			if b.unread {
				return historyWithUnreadMessage, nil
			}
			return "[]", nil
		}
		return "{}", nil
	}
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.spawnErr != nil {
			return nil, b.spawnErr
		}
		b.spawned = append(b.spawned, p)
		n := len(b.spawned)
		id := fmt.Sprintf("conversation-%d", n)
		if old := parseKnownAgentSessionID("claude", strings.Fields(p.ExtraArgs)); old != "" {
			id = old
		}
		dir := p.WorkDir
		if dir == "" {
			dir = p.RepoPath
		}
		sess := &Session{UUID: p.UUID, RecordingUUID: fmt.Sprintf("recording-%d", n), Assistant: "claude", WorkDir: dir, AgentChatPort: 9000 + n, AgentSessionID: id}
		b.byPort[sess.AgentChatPort] = sess
		sessionsMu.Lock()
		sessions[sess.UUID] = sess
		sessionsMu.Unlock()
		return sess, nil
	})
	origNow, origBusy, origEnd, origProc := scheduleNow, scheduleAgentBusy, scheduleEndSession, processWithArg
	scheduleNow = func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now }
	scheduleAgentBusy = func(*Session) bool { b.mu.Lock(); defer b.mu.Unlock(); return b.busy }
	scheduleEndSession = func(id string) error { b.ended = append(b.ended, id); b.forget(id); return nil }
	processWithArg = func(string) int { return 0 }
	t.Cleanup(func() {
		scheduleNow, scheduleAgentBusy, scheduleEndSession, processWithArg = origNow, origBusy, origEnd, origProc
		b.forgetAll()
		b.s.lock.Close()
	})
	b.s = newScheduler()
	return b
}

func (b *scheduleBox) forget(id string) {
	sessionsMu.Lock()
	delete(sessions, id)
	sessionsMu.Unlock()
}

func (b *scheduleBox) forgetAll() {
	for _, p := range b.spawned {
		b.forget(p.UUID)
	}
}

// job writes a job file at the box's present time.
func (b *scheduleBox) job(name, cron string, more ...string) {
	b.t.Helper()
	path := filepath.Join(schedulesDir(), "jobs", name+".json")
	os.MkdirAll(filepath.Dir(path), 0700)
	text := fmt.Sprintf(`{"prompt":"do %s","repoPath":%q,"cron":%q,"timeZone":"UTC"%s}`, name, b.repo, cron, strings.Join(more, ""))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		b.t.Fatal(err)
	}
	os.Chtimes(path, b.now, b.now)
}

func (b *scheduleBox) tick() {
	b.s.tick()
	b.s.wg.Wait()
}

// tickAt moves the clock and looks.
func (b *scheduleBox) tickAt(now string) {
	b.t.Helper()
	b.mu.Lock()
	b.now = at(b.t, now)
	b.mu.Unlock()
	b.tick()
}

// crash ends the server and every agent, and starts a new server.
func (b *scheduleBox) crash() {
	b.forgetAll()
	b.s.lock.Close()
	b.s = newScheduler()
}

func (b *scheduleBox) run(job, id string) *scheduleRun {
	b.t.Helper()
	r := &scheduleRun{}
	if err := readJSONFile(runPath(job, id), r); err != nil {
		b.t.Fatal(err)
	}
	return r
}

func (b *scheduleBox) expect(what string, spawned, sent int) {
	b.t.Helper()
	if len(b.spawned) != spawned || len(b.sent) != sent {
		b.t.Fatalf("%s: %d sessions and %d messages, want %d and %d\n%s", what, len(b.spawned), len(b.sent), spawned, sent, strings.Join(b.sent, "\n---\n"))
	}
}

func (b *scheduleBox) expectState(job, id, state string) {
	b.t.Helper()
	if r := b.run(job, id); r.State != state {
		b.t.Fatalf("run %s of %s is %s (%s), want %s", id, job, r.State, r.Error, state)
	}
}

func (b *scheduleBox) done(job, id, text string) {
	if err := os.WriteFile(runDonePath(job, id), []byte(text), 0600); err != nil {
		b.t.Fatal(err)
	}
}

func TestScheduleRunsAJobOnce(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.expect("before it is due", 0, 0)
	var st scheduleStatus
	if err := readJSONFile(statusPath("feed"), &st); err != nil || len(st.Next) != 3 || st.Next[0] != "2027-01-01T06:00:00Z" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	b.tickAt("2027-01-01T06:00:10Z")
	b.expect("due", 1, 1)
	const id = "2027-01-01T0600+0000"
	for _, want := range []string{"**\u23f0 Scheduled** [job feed, run 2027-01-01 06:00]\n\ndo feed\n", "do feed", "the user set this job up", "[feed 2027-01-01 06:00]", runDonePath("feed", id)} {
		if !strings.Contains(b.sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, b.sent[0])
		}
	}
	if p := b.spawned[0]; p.RepoPath != b.repo || p.SessionMode != "chat" || p.OriginUUID != "" || !strings.HasPrefix(p.Name, "Scheduled jobs ") {
		t.Errorf("session = %+v", p)
	}
	b.expectState("feed", id, runRunning)
	b.tickAt("2027-01-01T06:00:40Z")
	b.expect("looked again", 1, 1)
	b.done("feed", id, "3 added,\n2 muted\n")
	b.tickAt("2027-01-01T06:10:00Z")
	b.expectState("feed", id, runDone)
	if r := b.run("feed", id); r.Summary != "3 added, 2 muted" {
		t.Errorf("summary = %q", r.Summary)
	}
}

// Jobs alike share one session, also while a run in it is unfinished. Another
// model or worktree gets its own.
func TestScheduleGroupsShareASession(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("a", "0 6 * * *")
	b.job("b", "0 6 * * *")
	b.job("c", "30 6 * * *")
	b.job("d", "0 6 * * *", `,"model":"opus"`)
	b.job("e", "0 6 * * *", `,"branch":"side"`)
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.expect("two alike, a model and a branch", 3, 4)
	b.tickAt("2027-01-01T06:30:00Z")
	b.expect("c joins a and b", 3, 5)
	for _, p := range b.spawned {
		if p.ExtraArgs != "" && p.ExtraArgs != "--model opus" || p.Branch != "" && p.Branch != "side" {
			t.Errorf("session = %+v", p)
		}
	}
	b.done("a", "2027-01-01T0600+0000", "ok")
	b.tick()
	b.expectState("a", "2027-01-01T0600+0000", runDone)
	b.expectState("b", "2027-01-01T0600+0000", runRunning)
}

func TestScheduleCatchesUpOnceAfterDowntime(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	b.job("feed", "0 6 * * *")
	b.job("picky", "0 6 * * *", `,"skipIfLateHours":2`)
	b.tick()
	b.crash()
	b.tickAt("2027-01-05T09:00:00Z")
	b.expect("back after 5 missed runs", 1, 1)
	if !strings.Contains(b.sent[0], "[job feed, run 2027-01-05 06:00]") || !strings.Contains(b.sent[0], "This run is late: it is now 2027-01-05 09:00") {
		t.Errorf("message:\n%s", b.sent[0])
	}
	b.expectState("picky", "2027-01-05T0600+0000", runSkipped)
	b.tick()
	b.expect("looked again", 1, 1)
}

func TestScheduleReopensACutOffRunOnce(t *testing.T) {
	for _, after := range []string{"continue", "ask"} {
		b := newScheduleBox(t, "2027-01-01T05:59:00Z")
		b.job("feed", "0 6 * * *", `,"afterCrash":"`+after+`"`)
		b.tick()
		b.tickAt("2027-01-01T06:00:00Z")
		b.crash()
		b.tickAt("2027-01-01T06:05:00Z")
		b.expect("after the crash", 2, 2)
		if got := b.spawned[1].ExtraArgs; got != "--resume conversation-1" {
			t.Errorf("reopened with %q", got)
		}
		msg := b.sent[1]
		if !strings.Contains(msg, "cut off by a restart") || strings.Contains(msg, "do feed") ||
			strings.Contains(msg, "ask whether to continue") != (after == "ask") {
			t.Errorf("%s: message:\n%s", after, msg)
		}
		b.tick()
		b.expect("looked again", 2, 2)
		b.crash()
		b.tickAt("2027-01-01T06:10:00Z")
		b.expect("after a second crash", 2, 2)
		b.expectState("feed", "2027-01-01T0600+0000", runFailed)
		b.tickAt("2027-01-02T06:00:00Z")
		b.expect("the next day", 3, 3)
	}
}

// Killed between any two steps: the run is neither lost nor sent twice to an
// agent that has it.
func TestScheduleCrashBetweenSteps(t *testing.T) {
	const id = "2027-01-01T0600+0000"
	t.Run("claimed, no session yet", func(t *testing.T) {
		b := newScheduleBox(t, "2027-01-01T05:59:00Z")
		b.job("feed", "0 6 * * *")
		b.tick()
		b.spawnErr = errors.New("not yet")
		b.tickAt("2027-01-01T06:00:00Z")
		b.crash()
		b.spawnErr = nil
		b.tick()
		b.expect("after", 1, 1)
		if !strings.Contains(b.sent[0], "do feed") {
			t.Errorf("message:\n%s", b.sent[0])
		}
	})
	t.Run("session there, message not read", func(t *testing.T) {
		b := newScheduleBox(t, "2027-01-01T05:59:00Z")
		b.job("feed", "0 6 * * *")
		b.tick()
		b.deaf = true
		b.tickAt("2027-01-01T06:00:00Z")
		b.crash()
		b.deaf = false
		b.tick()
		b.expect("after", 2, 2)
		if p := b.spawned[1]; p.ExtraArgs != "" || !strings.Contains(b.sent[1], "do feed") {
			t.Errorf("args %q, message:\n%s", p.ExtraArgs, b.sent[1])
		}
		if r := b.run("feed", id); r.Attempts != 2 {
			t.Errorf("attempts = %d", r.Attempts)
		}
	})
	t.Run("sent, not written down", func(t *testing.T) {
		b := newScheduleBox(t, "2027-01-01T05:59:00Z")
		b.job("feed", "0 6 * * *")
		b.tick()
		b.tickAt("2027-01-01T06:00:00Z")
		r := b.run("feed", id)
		r.State = runStarting
		writeJSONFile(runPath("feed", id), r)
		b.crash()
		b.tick()
		b.expect("after", 2, 2)
		if !strings.Contains(b.sent[1], "cut off") {
			t.Errorf("message:\n%s", b.sent[1])
		}
	})
	t.Run("finished just before", func(t *testing.T) {
		b := newScheduleBox(t, "2027-01-01T05:59:00Z")
		b.job("feed", "0 6 * * *")
		b.tick()
		b.tickAt("2027-01-01T06:00:00Z")
		b.done("feed", id, "ok")
		b.crash()
		b.tick()
		b.expect("after", 1, 1)
		b.expectState("feed", id, runDone)
	})
}

// At shutdown the sessions are closed one by one. That must not read as the
// user ending them.
func TestScheduleShutdownIsNotTheUser(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.s.stop()
	sessions[b.spawned[0].UUID].markEnding()
	b.tick()
	b.expectState("feed", "2027-01-01T0600+0000", runRunning)
	b.crash()
	b.tick()
	b.expect("after the restart", 2, 2)
}

func TestScheduleSessionEndedByUser(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	id := b.spawned[0].UUID
	sessions[id].markEnding()
	b.forget(id)
	b.tick()
	b.expect("ended", 1, 1)
	b.expectState("feed", "2027-01-01T0600+0000", runClosed)
	b.tickAt("2027-01-02T06:00:00Z")
	b.expect("the next day", 2, 2)
}

func TestScheduleAgentDiesWhileServerLives(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.forget(b.spawned[0].UUID) // as the session reaper does
	b.tick()
	b.expect("reopened", 2, 2)
}

func TestScheduleWaitsForAnAgentThatOutlivedTheServer(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.crash()
	alive := processWithArg
	processWithArg = func(id string) int {
		if id != "conversation-1" {
			t.Errorf("looked for %q", id)
		}
		return 4711
	}
	b.tick()
	b.expect("still there", 1, 1)
	processWithArg = alive
	b.tick()
	b.expect("gone", 2, 2)
}

// A run never marked done: the next one is sent and says so. Only an agent in
// the middle of work makes it wait, and not for ever.
func TestScheduleUnfinishedRunDoesNotStopTheJob(t *testing.T) {
	const first, second, third = "2027-01-01T0600+0000", "2027-01-02T0600+0000", "2027-01-03T0600+0000"
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.tickAt("2027-01-02T06:00:00Z")
	b.expect("idle agent", 1, 2)
	if !strings.Contains(b.sent[1], "The run of 2027-01-01 06:00 was never marked done") {
		t.Errorf("message:\n%s", b.sent[1])
	}
	b.expectState("feed", first, runReplaced)
	b.expectState("feed", second, runRunning)
	b.busy = true
	b.tickAt("2027-01-03T06:00:00Z")
	b.tickAt("2027-01-03T06:30:00Z")
	b.expect("busy agent", 1, 2)
	var st scheduleStatus
	readJSONFile(statusPath("feed"), &st)
	if st.Note != scheduleHoldNote {
		t.Errorf("note = %q", st.Note)
	}
	b.tickAt("2027-01-03T07:00:00Z")
	b.expect("busy for an hour", 1, 3)
	b.expectState("feed", third, runRunning)
}

func TestScheduleFreshSessionEachDay(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6,7 * * *")
	b.tick()
	b.tickAt("2027-01-01T06:00:00Z")
	b.done("feed", "2027-01-01T0600+0000", "ok")
	b.tickAt("2027-01-01T07:00:00Z")
	b.expect("same day", 1, 2)
	b.done("feed", "2027-01-01T0700+0000", "ok")
	b.tickAt("2027-01-02T06:00:00Z")
	b.expect("next day", 2, 3)
	if len(b.ended) != 1 || b.ended[0] != b.spawned[0].UUID {
		t.Errorf("ended %v", b.ended)
	}
}

func TestScheduleRetriesAndGivesUp(t *testing.T) {
	const id = "2027-01-01T0600+0000"
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.spawnErr = errors.New("insufficient memory")
	b.tickAt("2027-01-01T06:00:00Z")
	b.expectState("feed", id, runStarting)
	b.spawnErr = nil
	b.pushErr = errors.New("no chat")
	b.tickAt("2027-01-01T06:10:00Z")
	b.tickAt("2027-01-01T06:11:00Z")
	b.expect("session, no chat", 1, 0)
	if r := b.run("feed", id); r.State != runStarting || !strings.Contains(r.Error, "no chat") {
		t.Errorf("run = %+v", r)
	}
	b.tickAt("2027-01-01T06:30:00Z")
	b.expectState("feed", id, runFailed)
	b.pushErr = nil
	b.tickAt("2027-01-02T06:00:00Z")
	b.expectState("feed", "2027-01-02T0600+0000", runRunning)
}

func TestSchedulePauseChangeAndBadFiles(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *", `,"paused":true`)
	b.job("good", "0 8 * * *")
	os.WriteFile(filepath.Join(schedulesDir(), "jobs", "bad.json"), []byte(`{"prompt":`), 0600)
	b.tick()
	b.tickAt("2027-01-01T06:30:00Z")
	b.expect("paused", 0, 0)
	b.job("feed", "0 6 * * *")
	b.tickAt("2027-01-01T06:31:00Z")
	b.expect("unpaused, what it missed does not count", 0, 0)
	b.job("feed", "0 5 * * *")
	b.tick()
	b.expect("moved to a time that is past today", 0, 0)
	var st scheduleStatus
	if readJSONFile(statusPath("bad"), &st); !strings.Contains(st.Problem, "not a valid job file") {
		t.Errorf("status of the bad job = %+v", st)
	}
	b.tickAt("2027-01-01T08:00:00Z")
	b.expect("the good one runs all the same", 1, 1)
	os.Remove(filepath.Join(schedulesDir(), "jobs", "bad.json"))
	b.tick()
	if _, err := os.Stat(statusPath("bad")); err == nil {
		t.Error("the status of a deleted job is still there")
	}
}

func TestScheduleRunNow(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T04:00:30Z")
	b.job("feed", "0 6 * * *")
	if err := b.s.runNow("feed"); err == nil {
		t.Error("ran without the lock")
	}
	b.tick()
	if err := b.s.runNow("nope"); err == nil {
		t.Error("ran a job that does not exist")
	}
	if err := b.s.runNow("feed"); err != nil {
		t.Fatal(err)
	}
	b.tick()
	b.expect("now", 1, 1)
	b.done("feed", "2027-01-01T040030+0000", "ok")
	b.tickAt("2027-01-01T06:00:00Z")
	b.expect("and when it is due", 1, 2)
}

func TestScheduleWarnsWhenTheAgentDoesNotRead(t *testing.T) {
	const id = "2027-01-01T0600+0000"
	b := newScheduleBox(t, "2027-01-01T05:59:00Z")
	b.job("feed", "0 6 * * *")
	b.tick()
	b.unread = true
	b.tickAt("2027-01-01T06:00:00Z")
	b.tickAt("2027-01-01T06:09:00Z")
	if r := b.run("feed", id); r.Warning != "" {
		t.Errorf("warned too early: %q", r.Warning)
	}
	b.tickAt("2027-01-01T06:11:00Z")
	if r := b.run("feed", id); !strings.Contains(r.Warning, "signed out") {
		t.Errorf("warning = %q", r.Warning)
	}
	b.unread = false
	b.tick()
	if r := b.run("feed", id); r.Warning != "" {
		t.Errorf("warning stays: %q", r.Warning)
	}
}

// maxRuns: the job stops after that many scheduled runs, whatever became of
// them, and starts over when its times or maxRuns change.
func TestScheduleMaxRuns(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	next := func(want ...string) {
		t.Helper()
		var st scheduleStatus
		if err := readJSONFile(statusPath("feed"), &st); err != nil {
			t.Fatal(err)
		}
		if strings.Join(st.Next, " ") != strings.Join(want, " ") || st.Finished != (len(want) == 0) {
			t.Fatalf("next = %v, finished = %v, want %v", st.Next, st.Finished, want)
		}
	}
	finish := func(day string) {
		t.Helper()
		b.done("feed", "2027-01-"+day+"T0600+0000", "ok")
		b.tick()
	}
	b.job("feed", "0 6 * * *", `,"maxRuns":2`)
	b.tick()
	next("2027-01-01T06:00:00Z", "2027-01-02T06:00:00Z")
	b.s.locked = true
	if err := b.s.runNow("feed"); err != nil {
		t.Fatal(err)
	}
	b.tick()
	b.expect("by hand, which does not count", 1, 1)
	b.tickAt("2027-01-01T06:00:10Z")
	b.expect("first", 1, 2)
	next("2027-01-02T06:00:00Z")
	finish("01")
	b.crash()
	b.tickAt("2027-01-02T06:00:10Z")
	b.expect("second, after a restart", 2, 3)
	next()
	finish("02")
	b.tickAt("2027-01-03T06:00:10Z")
	b.expect("no third", 2, 3)
	next()
	if j := listSchedules(t)["feed"]; !j.Finished || j.Next != nil || j.Red {
		t.Errorf("finished = %+v", j)
	}
	// One more: counted from now, not from the runs it has had.
	b.job("feed", "0 6 * * *", `,"maxRuns":1`)
	b.tick()
	next("2027-01-04T06:00:00Z")
	if j := listSchedules(t)["feed"]; j.Finished || j.Left != 1 {
		t.Errorf("one more = %+v", j)
	}
	b.tickAt("2027-01-04T06:00:10Z")
	finish("04")
	next()
	// Deleted, and another one of that name.
	os.Remove(filepath.Join(schedulesDir(), "jobs", "feed.json"))
	b.tick()
	b.job("feed", "0 6 * * *", `,"maxRuns":1`)
	b.tick()
	next("2027-01-05T06:00:00Z")
}

// Once, on a date: missed while the box was down it is made up for, and it does
// not come back next year.
func TestScheduleOnceOnADate(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	b.job("remind", "0 15 3 1 *", `,"maxRuns":1`)
	b.tick()
	b.crash()
	b.tickAt("2027-01-04T09:00:00Z")
	b.expect("late", 1, 1)
	b.done("remind", "2027-01-03T1500+0000", "ok")
	b.tickAt("2028-01-03T15:00:10Z")
	b.expect("a year later", 1, 1)
}
