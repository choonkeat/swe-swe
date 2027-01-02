package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // a box without Docker may have no time zone files

	"github.com/robfig/cron/v3"
)

// Scheduled jobs (tasks/2027-01-01-scheduled-jobs.md): the files.
//
//	jobs/<job>.json         agents and the homepage: what to run and when
//	status/<job>.json       this server: next run, or what is wrong with the job
//	runs/<job>/<run>.json   this server: one run
//	runs/<job>/<run>.done   the agent: that run is finished, and what happened
//	groups.json             this server: the session each group of jobs shares
//	lock                    held by the one server that runs the jobs
//
// Reading and writing only. schedule_runner.go decides what to do.

func schedulesDir() string { return filepath.Join(sweHomeDir, "schedules") }

// scheduleJob is one file in jobs/. Its name is the file's name.
type scheduleJob struct {
	Name            string `json:"-"`
	Prompt          string `json:"prompt"`
	RepoPath        string `json:"repoPath"`
	Branch          string `json:"branch,omitempty"`    // empty = the checkout at repoPath
	Assistant       string `json:"assistant,omitempty"` // empty = claude
	Model           string `json:"model,omitempty"`
	ExtraArgs       string `json:"extraArgs,omitempty"`
	Cron            string `json:"cron"`
	TimeZone        string `json:"timeZone"`
	MaxRuns         int    `json:"maxRuns,omitempty"` // 0 = no end
	Paused          bool   `json:"paused,omitempty"`
	SkipIfLateHours int    `json:"skipIfLateHours,omitempty"` // 0 = run however late
	AfterCrash      string `json:"afterCrash,omitempty"`      // "continue" (default) or "ask"

	times cron.SpecSchedule
	loc   *time.Location
	mtime time.Time
}

// group is what jobs must have in common to share a session.
func (j *scheduleJob) group() string {
	return strings.Join([]string{j.RepoPath, j.Branch, j.Assistant, j.args()}, "|")
}

// args are the agent's extra command line arguments.
func (j *scheduleJob) args() string {
	a := strings.Join(strings.Fields(j.ExtraArgs), " ")
	if j.Model != "" {
		a = strings.TrimSpace("--model " + j.Model + " " + a)
	}
	return a
}

var (
	scheduleNameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	scheduleModelRE = regexp.MustCompile(`^[A-Za-z0-9._:/\[\]-]+$`)
	scheduleCron    = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
)

// parseScheduleJob reads a job file's content. Errors are for the agent or
// user that wrote it, so they say what to change.
func parseScheduleJob(name string, data []byte) (*scheduleJob, error) {
	if !scheduleNameRE.MatchString(name) {
		return nil, fmt.Errorf("the file name must be lowercase letters, digits and dashes, at most 63, then .json")
	}
	j := &scheduleJob{}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(j); err != nil {
		return nil, fmt.Errorf("not a valid job file: %w", err)
	}
	if dec.More() {
		return nil, errors.New("not a valid job file: there is something after the closing brace")
	}
	j.Name = name
	if strings.TrimSpace(j.Prompt) == "" {
		return nil, errors.New("prompt is missing")
	}
	if !filepath.IsAbs(j.RepoPath) {
		return nil, errors.New("repoPath must be a full path, such as /workspace")
	}
	j.RepoPath = filepath.Clean(j.RepoPath)
	if j.Assistant == "" {
		j.Assistant = "claude"
	}
	if j.Assistant != "claude" {
		return nil, fmt.Errorf("assistant %q cannot run scheduled jobs yet, only claude can", j.Assistant)
	}
	if j.Model != "" && (!scheduleModelRE.MatchString(j.Model) || strings.HasPrefix(j.Model, "-")) {
		return nil, fmt.Errorf("model %q is not a model name", j.Model)
	}
	for _, a := range strings.Fields(j.ExtraArgs) {
		switch flag, _, _ := strings.Cut(a, "="); flag {
		case "--resume", "-r", "--continue", "-c", "--session-id", "--fork-session", "--from-pr", "--print", "-p":
			return nil, fmt.Errorf("extraArgs must not contain %s, swe-swe picks the conversation", flag)
		}
	}
	if j.SkipIfLateHours < 0 {
		return nil, errors.New("skipIfLateHours must be 0 or more")
	}
	if j.MaxRuns < 0 || j.MaxRuns > scheduleRunsKept {
		return nil, fmt.Errorf("maxRuns must be from 1 to %d, or left out for a job without an end", scheduleRunsKept)
	}
	switch j.AfterCrash {
	case "":
		j.AfterCrash = "continue"
	case "continue", "ask":
	default:
		return nil, fmt.Errorf(`afterCrash must be "continue" or "ask", not %q`, j.AfterCrash)
	}
	// "Local" and "" are this box's zone, which a rebuild can change.
	if j.TimeZone == "" || j.TimeZone == "Local" {
		return nil, errors.New("timeZone is missing, give a name such as Asia/Singapore or UTC")
	}
	var err error
	if j.loc, err = time.LoadLocation(j.TimeZone); err != nil {
		return nil, fmt.Errorf("timeZone %q is unknown, give a name such as Asia/Singapore or UTC", j.TimeZone)
	}
	if strings.Contains(j.Cron, "TZ=") {
		return nil, errors.New("cron must not name a time zone, use timeZone")
	}
	s, err := scheduleCron.Parse(j.Cron)
	if err != nil {
		return nil, fmt.Errorf("cron %q is not 5 fields (minute hour day month weekday): %v", j.Cron, err)
	}
	j.times = *s.(*cron.SpecSchedule)
	if _, ok := j.next(time.Now()); !ok {
		return nil, fmt.Errorf("cron %q never happens", j.Cron)
	}
	return j, nil
}

// cronStar marks a day field written as "*" (cron's own constant is private).
const cronStar = 1 << 63

// onDay lists the job's times on the day that d falls on in the job's zone.
//
// A time skipped when the clocks go forward runs at the moved hour, and a time
// that happens twice when they go back runs once. Package cron would leave a
// 2:30 job out for that day, and a daily job must not go missing.
func (j *scheduleJob) onDay(d time.Time) []time.Time {
	y, m, day := d.Date()
	s := &j.times
	if s.Month&(1<<uint(m)) == 0 {
		return nil
	}
	dom, dow := s.Dom&(1<<uint(day)) != 0, s.Dow&(1<<uint(time.Date(y, m, day, 12, 0, 0, 0, j.loc).Weekday())) != 0
	if s.Dom&cronStar != 0 || s.Dow&cronStar != 0 {
		if !dom || !dow {
			return nil
		}
	} else if !dom && !dow {
		return nil
	}
	var out []time.Time
	for h := 0; h < 24; h++ {
		if s.Hour&(1<<uint(h)) == 0 {
			continue
		}
		for min := 0; min < 60; min++ {
			if s.Minute&(1<<uint(min)) != 0 {
				at := time.Date(y, m, day, h, min, 0, 0, j.loc)
				if early := h*60 + min - at.Hour()*60 - at.Minute(); early > 0 {
					at = at.Add(time.Duration(early) * time.Minute) // the skipped hour
				}
				out = append(out, at)
			}
		}
	}
	return out
}

// noon is the middle of t's day in the job's zone, moved by days. Noon exists
// once on every day, whatever the clocks do.
func (j *scheduleJob) noon(t time.Time, days int) time.Time {
	y, m, d := t.In(j.loc).Date()
	return time.Date(y, m, d+days, 12, 0, 0, 0, j.loc)
}

// next is the first time after t. False if there is none (30 February).
func (j *scheduleJob) next(t time.Time) (time.Time, bool) {
	for i := 0; i <= 9*366; i++ { // 29 February can be 8 years away
		var best time.Time
		for _, at := range j.onDay(j.noon(t, i)) {
			if at.After(t) && (best.IsZero() || at.Before(best)) {
				best = at
			}
		}
		if !best.IsZero() {
			return best, true
		}
	}
	return time.Time{}, false
}

// latest is the last time in (after, now]: however many were missed, one run
// makes up for them.
func (j *scheduleJob) latest(after, now time.Time) (time.Time, bool) {
	first := j.noon(after, -1)
	for i := 0; ; i++ {
		day := j.noon(now, -i)
		if day.Before(first) {
			return time.Time{}, false
		}
		var best time.Time
		for _, at := range j.onDay(day) {
			if !at.After(now) && at.After(after) && at.After(best) {
				best = at
			}
		}
		if !best.IsZero() {
			return best, true
		}
	}
}

// Run states. Starting and running are open: something is still to come.
const (
	runStarting = "starting" // its message is not with the agent yet
	runRunning  = "running"
	runDone     = "done"
	runFailed   = "failed"
	runReplaced = "replaced" // never marked done when the next one was sent
	runSkipped  = "skipped"  // too late
	runClosed   = "closed"   // the user ended its session
)

// scheduleRun is one file in runs/<job>/.
type scheduleRun struct {
	Job    string    `json:"job"`
	ID     string    `json:"id"`
	Group  string    `json:"group"`
	DueAt  time.Time `json:"dueAt"`
	SentAt time.Time `json:"sentAt"` // when it was taken up, late or not
	Manual bool      `json:"manual,omitempty"`
	State  string    `json:"state"`
	// Attempts is how often the agent was started or reopened for this run.
	Attempts int `json:"attempts"`
	// Resume: the agent had this run before it was cut off.
	Resume bool `json:"resume,omitempty"`
	// SessionUUID is empty until a session is there for this attempt.
	SessionUUID   string    `json:"sessionUUID,omitempty"`
	RecordingUUID string    `json:"recordingUUID,omitempty"`
	TroubleSince  time.Time `json:"troubleSince,omitempty"`
	Error         string    `json:"error,omitempty"`
	Warning       string    `json:"warning,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	EndedAt       time.Time `json:"endedAt,omitempty"`
}

func (r *scheduleRun) open() bool { return r.State == runStarting || r.State == runRunning }

// runID is a run's due time in the job's zone. With the UTC offset, no two
// due times of a job are written alike.
func runID(t time.Time) string { return t.Format("2006-01-02T1504-0700") }

var runIDRE = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d{4,6}[+-]\d{4}$`)

func runPath(job, id string) string {
	return filepath.Join(schedulesDir(), "runs", job, id+".json")
}

func runDonePath(job, id string) string {
	return filepath.Join(schedulesDir(), "runs", job, id+".done")
}

// scheduleStatus is one file in status/.
type scheduleStatus struct {
	Cron     string `json:"cron,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
	// Next are the next run times, in the job's zone.
	Next []string `json:"next,omitempty"`
	// Problem: the job file cannot be used, and why.
	Problem string `json:"problem,omitempty"`
	// Note: why a due run has not started yet.
	Note      string    `json:"note,omitempty"`
	NoteSince time.Time `json:"noteSince,omitempty"`
	// Since: due times up to here are settled.
	Since time.Time `json:"since"`
	// MaxRuns is the job's, and CountFrom when counting for it began: when the
	// job was written, or its times or maxRuns last changed.
	MaxRuns   int       `json:"maxRuns,omitempty"`
	CountFrom time.Time `json:"countFrom"`
	// Finished: a job with maxRuns has had them all.
	Finished bool `json:"finished,omitempty"`
}

// runsLeft is how many scheduled runs a job with maxRuns still has, -1 if it
// has no end. Skipped and failed ones count, and runs started by hand do not.
func (st *scheduleStatus) runsLeft(j *scheduleJob, runs []*scheduleRun) int {
	if j.MaxRuns == 0 {
		return -1
	}
	left := j.MaxRuns
	if st.Cron != j.Cron || st.TimeZone != j.TimeZone || st.MaxRuns != j.MaxRuns {
		return left // changed, and not looked at since
	}
	for _, r := range runs {
		if !r.Manual && r.DueAt.After(st.CountFrom) {
			left--
		}
	}
	return max(left, 0)
}

// scheduleGroup is the session that jobs with the same repo, worktree, agent
// and model share.
type scheduleGroup struct {
	SessionUUID    string    `json:"sessionUUID"`
	RecordingUUID  string    `json:"recordingUUID"`
	AgentSessionID string    `json:"agentSessionID"`
	ChatLogPath    string    `json:"chatLogPath"`
	WorkDir        string    `json:"workDir"`
	StartedAt      time.Time `json:"startedAt"`
}

func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return atomicWriteFile(path, append(data, '\n'), 0600)
}

// loadScheduleJobs reads jobs/. A file that cannot be used is in problems and
// stops nobody else's job.
func loadScheduleJobs() (jobs map[string]*scheduleJob, problems map[string]string, err error) {
	jobs, problems = map[string]*scheduleJob{}, map[string]string{}
	dir := filepath.Join(schedulesDir(), "jobs")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return jobs, problems, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		name, isJob := strings.CutSuffix(e.Name(), ".json")
		if !isJob || e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted just now
		}
		if err != nil {
			problems[name] = err.Error()
			continue
		}
		j, err := parseScheduleJob(name, data)
		if err != nil {
			problems[name] = err.Error()
			continue
		}
		if info, err := os.Stat(path); err == nil {
			j.mtime = info.ModTime()
		}
		jobs[name] = j
	}
	return jobs, problems, nil
}

// loadScheduleRuns reads a job's runs, oldest first.
func loadScheduleRuns(job string) ([]*scheduleRun, error) {
	entries, err := os.ReadDir(filepath.Join(schedulesDir(), "runs", job))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []*scheduleRun
	for _, e := range entries {
		id, isRun := strings.CutSuffix(e.Name(), ".json")
		if !isRun || !runIDRE.MatchString(id) {
			continue
		}
		r := &scheduleRun{}
		if err := readJSONFile(runPath(job, id), r); err != nil {
			return nil, err
		}
		r.Job, r.ID = job, id
		runs = append(runs, r)
	}
	sort.Slice(runs, func(a, b int) bool { return runs[a].SentAt.Before(runs[b].SentAt) })
	return runs, nil
}

// createScheduleRun claims a due time. It fails with fs.ErrExist if that due
// time was claimed before, whatever became of it: this is what makes a run
// happen once. The content is complete before the name exists, so that a crash
// cannot leave a claimed time without its run.
func createScheduleRun(r *scheduleRun) error {
	path := runPath(r.Job, r.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Link(tmp, path)
}

// scheduleDoneSummary reads what the agent wrote when it finished a run.
func scheduleDoneSummary(job, id string) (summary string, done bool) {
	data, err := os.ReadFile(runDonePath(job, id))
	if err != nil {
		return "", false
	}
	s := strings.Join(strings.Fields(strings.ToValidUTF8(string(data), "")), " ")
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500]) + "..."
	}
	return s, true
}

// scheduleRunsKept is how many runs of a job stay on disk. Those started by
// hand are counted apart: they must not push out runs that maxRuns counts.
const scheduleRunsKept = 50

func pruneScheduleRuns(runs []*scheduleRun) {
	kept := map[bool]int{}
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		kept[r.Manual]++
		if kept[r.Manual] > scheduleRunsKept && !r.open() {
			os.Remove(runPath(r.Job, r.ID))
			os.Remove(runDonePath(r.Job, r.ID))
		}
	}
}

// lockSchedules makes this server the one that runs the jobs in this home. It
// fails while another has it. The system frees the lock when a server ends,
// however it ends.
func lockSchedules() (*os.File, error) {
	if err := os.MkdirAll(filepath.Join(schedulesDir(), "jobs"), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(schedulesDir(), "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
