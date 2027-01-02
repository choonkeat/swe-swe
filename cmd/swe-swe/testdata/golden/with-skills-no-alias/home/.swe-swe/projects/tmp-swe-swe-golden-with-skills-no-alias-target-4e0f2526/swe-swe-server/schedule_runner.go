package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Scheduled jobs: running them (tasks/2027-01-01-scheduled-jobs.md).
//
// Every 30 seconds the server compares the job files with the clock. A due job
// is a chat message to the session its group shares; that session is started
// if there is none. Each step is written down before it is taken, so that a
// server that starts again after a crash knows which runs were cut off. It
// reopens their conversation once and asks the agent to continue.

var (
	scheduleTickEvery = 30 * time.Second
	scheduleFirstTick = 5 * time.Second
	// scheduleGiveUp is how long a run is retried while its session cannot be
	// started, for example for lack of memory.
	scheduleGiveUp = 30 * time.Minute
	// scheduleHoldMax is how long a due run waits for an agent that looks busy
	// with the one before. Then it is sent anyway: a wrong guess must not stop
	// a job for good.
	scheduleHoldMax = time.Hour
	// scheduleUnreadAfter is when an unread job message becomes a warning.
	scheduleUnreadAfter = 10 * time.Minute

	scheduleNow = time.Now
	// scheduleAgentBusy reports that a session's agent is in the middle of
	// work. Waiting for the user is not work.
	scheduleAgentBusy = func(s *Session) bool {
		busy := sessionTailBusy(s.Assistant, s.WorkDir, s.AgentSessionID)
		return busy != nil && *busy
	}
	scheduleEndSession = endSessionByUUID
)

// scheduleMaxAttempts: the first, and one more after a crash. A run that takes
// the server down with it must not do so for ever.
const scheduleMaxAttempts = 2

// scheduleHoldNote: why a due run waits while an earlier one is still going.
const scheduleHoldNote = "the next run is due, and waits for the agent to finish what it is doing"

var errScheduleStopped = errors.New("the scheduler has stopped")

type scheduler struct {
	kick chan struct{}
	lock *os.File // held = this server runs the jobs; used by the loop only
	wg   sync.WaitGroup

	// mu guards what follows, and every write to runs/, status/ and
	// groups.json. Not held while a session starts or a message is sent.
	mu      sync.Mutex
	stopped bool
	locked  bool
	working map[string]bool     // groups being worked on
	live    map[string]*Session // the session this server started, by group
}

func newScheduler() *scheduler {
	return &scheduler{kick: make(chan struct{}, 1), working: map[string]bool{}, live: map[string]*Session{}}
}

var theScheduler = newScheduler()

func (s *scheduler) start() {
	go func() {
		timer := time.NewTimer(scheduleFirstTick)
		for {
			select {
			case <-serverCtx.Done():
				return
			case <-timer.C:
			case <-s.kick:
			}
			s.tick()
			timer.Reset(scheduleTickEvery)
		}
	}()
}

// stop must come before the sessions are closed at shutdown. From then on
// nothing is written down, so the open runs stay open and the next server
// finds them cut off. Otherwise a reboot would look as if the user had ended
// the sessions.
func (s *scheduler) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
}

// checkNow makes the loop look at once.
func (s *scheduler) checkNow() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// write runs fn unless the server is shutting down.
func (s *scheduler) write(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return errScheduleStopped
	}
	return fn()
}

func (s *scheduler) saveRun(r *scheduleRun) error {
	err := s.write(func() error { return writeJSONFile(runPath(r.Job, r.ID), r) })
	if err != nil && !errors.Is(err, errScheduleStopped) {
		log.Printf("Scheduled job %s, run %s: cannot save: %v", r.Job, r.ID, err)
	}
	return err
}

func (s *scheduler) endRun(r *scheduleRun, state, why string) {
	r.State, r.Error, r.Warning, r.TroubleSince, r.EndedAt = state, why, "", time.Time{}, scheduleNow()
	if s.saveRun(r) == nil {
		log.Printf("Scheduled job %s, run %s: %s %s", r.Job, r.ID, state, why)
	}
}

func groupsPath() string { return filepath.Join(schedulesDir(), "groups.json") }

func loadScheduleGroups() map[string]*scheduleGroup {
	groups := map[string]*scheduleGroup{}
	if err := readJSONFile(groupsPath(), &groups); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("Scheduled jobs: %v", err)
	}
	return groups
}

// saveGroup records a group's session; nil forgets it.
func (s *scheduler) saveGroup(key string, g *scheduleGroup) error {
	return s.write(func() error {
		groups := loadScheduleGroups()
		if g == nil {
			delete(groups, key)
		} else {
			groups[key] = g
		}
		return writeJSONFile(groupsPath(), groups)
	})
}

// groupWork is what one look found for one group.
type groupWork struct {
	key  string
	jobs []*scheduleJob
	runs map[string][]*scheduleRun // all runs of those jobs, oldest first
	open []*scheduleRun            // open runs in this group, oldest first
}

// tick looks at every job once. Groups are worked on side by side, since
// starting a session can take a minute; one group never twice at a time.
func (s *scheduler) tick() {
	defer recoverGoroutine("scheduled jobs")
	if s.lock == nil {
		lock, err := lockSchedules()
		if err != nil {
			return // another server with this home runs the jobs
		}
		s.lock = lock
		s.mu.Lock()
		s.locked = true
		s.mu.Unlock()
		log.Printf("Scheduled jobs: this server runs them, from %s", schedulesDir())
	}
	jobs, problems, err := loadScheduleJobs()
	if err != nil {
		log.Printf("Scheduled jobs: %v", err)
		return
	}
	work := map[string]*groupWork{}
	at := func(key string) *groupWork {
		if work[key] == nil {
			work[key] = &groupWork{key: key, runs: map[string][]*scheduleRun{}}
		}
		return work[key]
	}
	for name, j := range jobs {
		runs, err := loadScheduleRuns(name)
		if err != nil {
			problems[name] = err.Error()
			continue
		}
		pruneScheduleRuns(runs)
		w := at(j.group())
		w.jobs = append(w.jobs, j)
		w.runs[name] = runs
		for _, r := range runs {
			if r.open() {
				// After a change of model or repo, an open run stays with the
				// session that has it.
				g := at(r.Group)
				g.open = append(g.open, r)
			}
		}
	}
	s.pruneStatus(jobs, problems)
	for name, problem := range problems {
		s.updateStatus(name, func(st *scheduleStatus) { st.Problem, st.Next = problem, nil })
	}
	for key, w := range work {
		s.mu.Lock()
		skip := s.working[key] || s.stopped
		if !skip {
			s.working[key] = true
			s.wg.Add(1)
		}
		s.mu.Unlock()
		if skip {
			continue
		}
		go func() {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.working, key)
				s.mu.Unlock()
			}()
			defer recoverGoroutine("scheduled jobs of " + key)
			s.work(w)
		}()
	}
}

// work brings one group up to date: runs that finished, runs that were cut
// off, and runs that are due.
func (s *scheduler) work(w *groupWork) {
	s.settle(w)
	sess := s.liveSession(w)
	for _, j := range w.jobs {
		s.takeUp(w, j, sess)
	}
	s.deliver(w, sess)
}

// settle closes the open runs that the agent marked done.
func (s *scheduler) settle(w *groupWork) {
	var open []*scheduleRun
	for _, r := range w.open {
		if summary, done := scheduleDoneSummary(r.Job, r.ID); done {
			r.Summary = summary
			s.endRun(r, runDone, "")
		} else {
			open = append(open, r)
		}
	}
	w.open = open
}

// liveSession returns the group's session, nil if it has none. If the session
// is gone, its open runs are dealt with here.
func (s *scheduler) liveSession(w *groupWork) *Session {
	s.mu.Lock()
	sess := s.live[w.key]
	stopped := s.stopped
	s.mu.Unlock()
	if stopped {
		return nil // the sessions are being closed; that is not the user's doing
	}
	byUser := false
	if sess != nil {
		sessionsMu.RLock()
		there := sessions[sess.UUID] == sess
		sessionsMu.RUnlock()
		state := sess.exitState()
		if there && !sess.isEnding() && !sess.reapable() {
			s.warnUnread(w, sess)
			return sess
		}
		// Exit code 0 is the user leaving the agent in its terminal.
		byUser = sess.isEnding() || state != nil && state.Success()
		if !byUser && state == nil && there {
			return sess // between two processes
		}
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return nil
		}
		delete(s.live, w.key)
		s.mu.Unlock()
	}
	s.recoverRuns(w, byUser)
	return nil
}

// recoverRuns decides about runs whose session is gone.
func (s *scheduler) recoverRuns(w *groupWork, byUser bool) {
	var lost []*scheduleRun
	for _, r := range w.open {
		if r.SessionUUID != "" { // else no session was there yet, nothing is lost
			lost = append(lost, r)
		}
	}
	if len(lost) == 0 {
		return
	}
	group := loadScheduleGroups()[w.key]
	var conversation []byte
	if group != nil {
		// Without Docker an agent can outlive its server. Two agents must not
		// work on one conversation.
		if pid := processWithArg(group.AgentSessionID); pid != 0 {
			log.Printf("Scheduled jobs: agent process %d still has conversation %s, not reopening it yet", pid, group.AgentSessionID)
			for _, r := range lost {
				s.note(r.Job, fmt.Sprintf("the agent from before the restart is still running (process %d)", pid))
			}
			w.open = nil
			return
		}
		if path, err := agentSessionFilePath("claude", group.WorkDir, group.AgentSessionID); err == nil {
			conversation, _ = os.ReadFile(path)
		}
	}
	for _, r := range lost {
		switch {
		case byUser:
			s.endRun(r, runClosed, "the session was ended before the run was marked done")
			continue
		case r.Attempts >= scheduleMaxAttempts:
			s.endRun(r, runFailed, "the agent or the server stopped twice during this run")
			continue
		}
		r.Attempts++
		r.State, r.SessionUUID = runStarting, ""
		r.Resume = bytes.Contains(conversation, []byte(runDonePath(r.Job, r.ID)))
		if s.saveRun(r) == nil {
			log.Printf("Scheduled job %s, run %s: was cut off, trying again (the agent had it: %v)", r.Job, r.ID, r.Resume)
		}
	}
	w.open = openRuns(w.open)
}

func openRuns(runs []*scheduleRun) []*scheduleRun {
	var open []*scheduleRun
	for _, r := range runs {
		if r.open() {
			open = append(open, r)
		}
	}
	return open
}

// takeUp creates the job's run if one is due, and brings its status up to date.
func (s *scheduler) takeUp(w *groupWork, j *scheduleJob, sess *Session) {
	now := scheduleNow()
	runs := w.runs[j.Name]
	note := ""
	var created *scheduleRun
	s.updateStatus(j.Name, func(st *scheduleStatus) {
		if st.Since.IsZero() || st.Cron != j.Cron || st.TimeZone != j.TimeZone {
			// New or moved: count from when it was written, not from now, or a
			// job for the next minute would be missed.
			st.Since = now.Add(-10 * time.Minute)
			if j.mtime.After(st.Since) {
				st.Since = j.mtime
			}
			st.CountFrom = st.Since
		} else if st.MaxRuns != j.MaxRuns {
			st.CountFrom = now
			if j.mtime.Before(now) {
				st.CountFrom = j.mtime
			}
			// What came and went while it was finished is not made up for.
			if st.CountFrom.After(st.Since) {
				st.Since = st.CountFrom
			}
		}
		if j.Paused {
			st.Since = now.Truncate(time.Minute) // what is due while paused does not count
		}
		st.Cron, st.TimeZone, st.MaxRuns, st.Problem, st.Next = j.Cron, j.TimeZone, j.MaxRuns, "", nil
		left := st.runsLeft(j, runs)
		st.Finished = left == 0
		if st.Finished {
			st.Note, st.NoteSince = "", time.Time{}
			return
		}
		for t := now; !j.Paused && len(st.Next) < 3 && len(st.Next) != left; {
			next, ok := j.next(t)
			if !ok {
				break
			}
			st.Next = append(st.Next, next.Format(time.RFC3339))
			t = next
		}
		if j.Paused {
			st.Note, st.NoteSince = "", time.Time{}
			return
		}
		since := st.Since
		for _, r := range runs {
			if !r.Manual && r.DueAt.After(since) {
				since = r.DueAt
			}
		}
		due, ok := j.latest(since, now)
		if !ok {
			st.Note, st.NoteSince = "", time.Time{}
			return
		}
		held := st.Note == scheduleHoldNote && now.Sub(st.NoteSince) >= scheduleHoldMax
		if sess != nil && len(openRuns(runs)) > 0 && !held && scheduleAgentBusy(sess) {
			note = scheduleHoldNote
			return
		}
		st.Note, st.NoteSince = "", time.Time{}
		run := &scheduleRun{Job: j.Name, ID: runID(due), Group: j.group(), DueAt: due, SentAt: now, State: runStarting, Attempts: 1}
		late := time.Duration(j.SkipIfLateHours) * time.Hour
		if late > 0 && now.Sub(due) > late {
			run.State, run.EndedAt = runSkipped, now
			run.Error = fmt.Sprintf("more than %d hours late", j.SkipIfLateHours)
		}
		// s.mu is held: updateStatus runs this inside write.
		if err := createScheduleRun(run); err != nil {
			log.Printf("Scheduled job %s, run %s: cannot create: %v", j.Name, run.ID, err)
			return
		}
		log.Printf("Scheduled job %s, run %s: %s", j.Name, run.ID, run.State)
		created = run
		if left > 0 { // that was one of them
			st.Finished = left == 1
			st.Next = st.Next[:min(len(st.Next), left-1)]
		}
	})
	if created != nil {
		for _, r := range runs {
			if r.State == runStarting && !r.Resume {
				s.endRun(r, runReplaced, "had not started when the next run was due")
			}
		}
		w.runs[j.Name] = append(runs, created)
		if created.open() {
			w.open = append(w.open, created)
		}
		w.open = openRuns(w.open)
	}
	if note != "" {
		s.note(j.Name, note)
	}
}

// runNow takes up a run the user asked for, due or not.
func (s *scheduler) runNow(name string) error {
	jobs, problems, err := loadScheduleJobs()
	if err != nil {
		return err
	}
	j := jobs[name]
	if j == nil {
		if p := problems[name]; p != "" {
			return errors.New(p)
		}
		return fs.ErrNotExist
	}
	now := scheduleNow()
	err = s.write(func() error {
		if !s.locked {
			return errors.New("another swe-swe server runs the scheduled jobs of this home")
		}
		runs, err := loadScheduleRuns(name)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if r.State == runStarting {
				return errors.New("a run is already starting")
			}
		}
		return createScheduleRun(&scheduleRun{Job: name, ID: now.In(j.loc).Format("2006-01-02T150405-0700"), Group: j.group(),
			DueAt: now, SentAt: now, Manual: true, State: runStarting, Attempts: 1})
	})
	if err == nil {
		s.checkNow()
	}
	return err
}

// deliver gives the starting runs to the group's session.
func (s *scheduler) deliver(w *groupWork, sess *Session) {
	var starting, resume []*scheduleRun
	running := false
	for _, r := range w.open {
		if r.State == runRunning {
			running = true
			continue
		}
		starting = append(starting, r)
		if r.Resume {
			resume = append(resume, r)
		}
	}
	if len(starting) == 0 {
		return
	}
	group := loadScheduleGroups()[w.key]
	if sess != nil && !running && len(resume) == 0 && group != nil && s.stale(group, sess, starting[0]) {
		log.Printf("Scheduled jobs: session %s is from an earlier day, starting a fresh one", sess.UUID)
		s.mu.Lock()
		delete(s.live, w.key)
		s.mu.Unlock()
		if err := scheduleEndSession(sess.UUID); err != nil {
			log.Printf("Scheduled jobs: ending session %s: %v", sess.UUID, err)
		}
		sess = nil
	}
	if sess == nil {
		var err error
		if sess, err = s.openSession(w, group, starting[0], len(resume) > 0); err != nil {
			for _, r := range starting {
				s.trouble(r, "could not start a session: "+err.Error())
			}
			return
		}
	}
	for _, r := range starting {
		// Written down first: a crash from here on means that the agent may
		// have the run, and recoverRuns looks for it in the conversation.
		r.SessionUUID, r.RecordingUUID = sess.UUID, sess.RecordingUUID
		if s.saveRun(r) != nil {
			return
		}
		// Without a sender name. With one, agent-chat presents it as written by
		// another agent session, and the agent declines to act on it. The text
		// says who sent it and why.
		text := s.message(w, r)
		if text == "" {
			s.endRun(r, runFailed, "the job was changed or deleted before the run started")
			continue
		}
		if _, err := pushChatMessage(sess.AgentChatPort, map[string]string{"text": text}); err != nil {
			s.trouble(r, "could not send the message: "+err.Error())
			continue
		}
		wakeAgentForPushedChat(sess, true)
		s.replaceOlder(w, r)
		r.State, r.Error, r.TroubleSince = runRunning, "", time.Time{}
		if s.saveRun(r) == nil {
			log.Printf("Scheduled job %s, run %s: sent to session %s", r.Job, r.ID, sess.UUID)
		}
	}
}

// replaceOlder closes the job's earlier runs that were never marked done. A
// forgotten mark must not stop a daily job, and the agent has been told.
func (s *scheduler) replaceOlder(w *groupWork, run *scheduleRun) {
	for _, r := range w.runs[run.Job] {
		if r.open() && r.SentAt.Before(run.SentAt) {
			s.endRun(r, runReplaced, "was not marked done when the next run was sent")
		}
	}
}

// trouble keeps a run for the next look, until it has lasted too long.
func (s *scheduler) trouble(r *scheduleRun, why string) {
	why = strings.Join(strings.Fields(why), " ") // an answer can be a whole page
	if c := []rune(why); len(c) > 200 {
		why = string(c[:200]) + "..."
	}
	now := scheduleNow()
	if r.TroubleSince.IsZero() {
		r.TroubleSince = now
	}
	if now.Sub(r.TroubleSince) >= scheduleGiveUp {
		s.endRun(r, runFailed, why)
		return
	}
	r.Error = why
	if s.saveRun(r) == nil {
		log.Printf("Scheduled job %s, run %s: %s (will retry)", r.Job, r.ID, why)
	}
}

// stale: the session is from an earlier day and nobody needs it. Without a
// fresh one now and then, a single conversation would grow for ever.
func (s *scheduler) stale(g *scheduleGroup, sess *Session, r *scheduleRun) bool {
	loc := r.DueAt.Location()
	return g.StartedAt.In(loc).Format("2006-01-02") != scheduleNow().In(loc).Format("2006-01-02") &&
		sess.ClientCount() == 0 && !scheduleAgentBusy(sess)
}

// openSession starts the group's session, or reopens its conversation.
func (s *scheduler) openSession(w *groupWork, old *scheduleGroup, first *scheduleRun, resume bool) (*Session, error) {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()
	if stopped {
		return nil, errScheduleStopped
	}
	part := strings.SplitN(w.key, "|", 4) // see scheduleJob.group
	if len(part) != 4 {
		return nil, fmt.Errorf("group %q is not valid", w.key)
	}
	p := SessionParams{UUID: uuid.New().String(), Assistant: part[2], RepoPath: part[0], Branch: part[1], ExtraArgs: part[3], SessionMode: "chat"}
	if info, err := os.Stat(p.RepoPath); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("there is no folder %s", p.RepoPath)
	}
	p.Name = "Scheduled jobs " + scheduleRepoLabel(p.RepoPath, p.Branch)
	if resume && old != nil {
		p.WorkDir, p.ExtraArgs = old.WorkDir, buildForkResumeArgs(p.Assistant, p.ExtraArgs, old.AgentSessionID)
		if _, err := os.Stat(old.ChatLogPath); err == nil {
			p.PrepopulateChatLog = old.ChatLogPath
		}
	}
	sess, err := spawnSession(p)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.live[w.key] = sess
	s.mu.Unlock()
	log.Printf("Scheduled jobs: session %s started for %s (reopened: %v)", sess.UUID, first.Job, resume)
	if err := s.saveGroup(w.key, &scheduleGroup{SessionUUID: sess.UUID, RecordingUUID: sess.RecordingUUID, AgentSessionID: sess.AgentSessionID,
		ChatLogPath: sess.ChatLogPath, WorkDir: sess.WorkDir, StartedAt: scheduleNow()}); err != nil {
		return nil, err
	}
	return sess, nil
}

// message is what the agent reads for a run. Empty if the job is gone.
func (s *scheduler) message(w *groupWork, r *scheduleRun) string {
	var j *scheduleJob
	if jobs, _, err := loadScheduleJobs(); err == nil {
		j = jobs[r.Job]
	}
	if j == nil {
		return ""
	}
	when := r.DueAt.In(j.loc).Format("2006-01-02 15:04")
	// The first line is the only thing in the chat that tells it from a message
	// the user typed. What is for the agent comes last, and is short.
	var b strings.Builder
	fmt.Fprintf(&b, "**\u23f0 Scheduled** [job %s, run %s]", r.Job, when)
	if r.Resume {
		b.WriteString(", cut off by a restart\n\n")
		b.WriteString("You were cut off during this run. It is the same run, not a new one. ")
		b.WriteString("Check what was finished, including the action that was in progress at that moment, before you do anything else. ")
		if j.AfterCrash == "ask" {
			b.WriteString("Then tell the user what was finished and what was not, and ask whether to continue. Do not continue before they answer.")
		} else {
			b.WriteString("Then continue from there. Do not repeat anything that already happened.")
		}
	} else {
		b.WriteString("\n\n" + strings.TrimSpace(j.Prompt))
	}
	b.WriteString("\n\n---\nFor the agent, from the swe-swe scheduler (the user set this job up):\n")
	if now := scheduleNow(); now.Sub(r.DueAt) > 10*time.Minute {
		fmt.Fprintf(&b, "- This run is late: it is now %s.\n", now.In(j.loc).Format("2006-01-02 15:04"))
	}
	for _, old := range w.runs[r.Job] {
		if old.open() && old != r && old.SentAt.Before(r.SentAt) {
			fmt.Fprintf(&b, "- The run of %s was never marked done. Deal with what is left of it together with this one.\n", old.DueAt.In(j.loc).Format("2006-01-02 15:04"))
		}
	}
	fmt.Fprintf(&b, "- Start each message about this run with [%s %s].\n", r.Job, when)
	b.WriteString("- Finish or park any other job first. If a reply could be about another job, ask which.\n")
	fmt.Fprintf(&b, "- When done, write the result to `%s`, as one short line for the homepage, such as \"10 added, 3 muted\"", runDonePath(r.Job, r.ID))
	return b.String()
}

// warnUnread flags runs whose message the agent has not read: it may be signed
// out or stuck.
func (s *scheduler) warnUnread(w *groupWork, sess *Session) {
	var old []*scheduleRun
	for _, r := range w.open {
		if r.State == runRunning && scheduleNow().Sub(r.SentAt) > scheduleUnreadAfter {
			old = append(old, r)
		}
	}
	if len(old) == 0 {
		return
	}
	warning := ""
	if chatHasUnreadMessage(sess) {
		warning = "the agent has not read all of its messages; it may be signed out or stuck"
	}
	for _, r := range old {
		if r.Warning != warning {
			r.Warning = warning
			s.saveRun(r)
		}
	}
}

func statusPath(job string) string { return filepath.Join(schedulesDir(), "status", job+".json") }

// updateStatus changes a job's status file, if that changes anything.
func (s *scheduler) updateStatus(job string, change func(*scheduleStatus)) {
	err := s.write(func() error {
		var was scheduleStatus
		if err := readJSONFile(statusPath(job), &was); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("Scheduled job %s: %v", job, err)
			was = scheduleStatus{}
		}
		st := was
		change(&st)
		if fmt.Sprint(st) == fmt.Sprint(was) {
			return nil
		}
		return writeJSONFile(statusPath(job), st)
	})
	if err != nil && !errors.Is(err, errScheduleStopped) {
		log.Printf("Scheduled job %s: cannot save its status: %v", job, err)
	}
}

func (s *scheduler) note(job, note string) {
	s.updateStatus(job, func(st *scheduleStatus) {
		if st.Note != note {
			st.Note, st.NoteSince = note, scheduleNow()
		}
	})
}

// pruneStatus removes the status of jobs that were deleted, so that a new job
// of the same name starts afresh.
func (s *scheduler) pruneStatus(jobs map[string]*scheduleJob, problems map[string]string) {
	entries, err := os.ReadDir(filepath.Join(schedulesDir(), "status"))
	if err != nil {
		return
	}
	for _, e := range entries {
		name, isStatus := strings.CutSuffix(e.Name(), ".json")
		if isStatus && jobs[name] == nil && problems[name] == "" {
			s.write(func() error { return os.Remove(statusPath(name)) })
		}
	}
}

// processWithArg finds a process that was started with arg, 0 if there is none
// or the system has no /proc.
var processWithArg = func(arg string) int {
	if arg == "" {
		return 0
	}
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, a := range bytes.Split(data, []byte{0}) {
			if string(a) == arg {
				var pid int
				fmt.Sscanf(f, "/proc/%d/cmdline", &pid)
				return pid
			}
		}
	}
	return 0
}
