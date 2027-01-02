package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Scheduled jobs on the homepage: GET the list, POST .../<job>/<action>.

const schedulesAPI = "/api/schedules"

// scheduleOverdue is how late a run may start before the homepage shows red.
const scheduleOverdue = 10 * time.Minute

type scheduleRunView struct {
	State   string    `json:"state"`
	DueAt   time.Time `json:"dueAt"`
	Summary string    `json:"summary,omitempty"`
	Error   string    `json:"error,omitempty"`
	Warning string    `json:"warning,omitempty"`
	URL     string    `json:"url,omitempty"` // its session, or the recording of it
}

type scheduleView struct {
	Name     string           `json:"name"`
	Prompt   string           `json:"prompt,omitempty"`
	Repo     string           `json:"repo,omitempty"`
	Where    string           `json:"where,omitempty"` // "owner/repo@branch", as on the session cards
	Model    string           `json:"model,omitempty"`
	Cron     string           `json:"cron,omitempty"`
	TimeZone string           `json:"timeZone,omitempty"`
	Paused   bool             `json:"paused,omitempty"`
	Next     *time.Time       `json:"next,omitempty"`
	Left     int              `json:"left,omitempty"` // runs left, for a job with maxRuns
	Finished bool             `json:"finished,omitempty"`
	Problem  string           `json:"problem,omitempty"`
	Note     string           `json:"note,omitempty"`
	Last     *scheduleRunView `json:"last,omitempty"`
	Red      bool             `json:"red,omitempty"`
}

// scheduleList is the homepage's list. It reads the files, so that it shows
// what is there even when this server does not run the jobs.
func scheduleList() ([]scheduleView, error) {
	jobs, problems, err := loadScheduleJobs()
	if err != nil {
		return nil, err
	}
	now := scheduleNow()
	list := []scheduleView{}
	for name, j := range jobs {
		v := scheduleView{Name: name, Prompt: j.Prompt, Repo: j.RepoPath, Where: scheduleRepoLabel(j.RepoPath, j.Branch), Model: j.Model, Cron: j.Cron, TimeZone: j.TimeZone, Paused: j.Paused}
		var st scheduleStatus
		if err := readJSONFile(statusPath(name), &st); err == nil {
			v.Note = st.Note
		}
		runs, err := loadScheduleRuns(name)
		if err != nil {
			v.Problem, v.Red = err.Error(), true
		}
		left := st.runsLeft(j, runs)
		v.Left, v.Finished = max(left, 0), left == 0
		if next, ok := j.next(now); ok && !j.Paused && !v.Finished {
			v.Next = &next
		}
		since := st.Since
		for _, r := range runs {
			if !r.Manual && r.DueAt.After(since) {
				since = r.DueAt
			}
		}
		// Due and nobody took it up, for whatever reason. Since is zero until
		// the scheduler has seen the job.
		if due, ok := j.latest(since, now); ok && !j.Paused && !v.Finished && !since.IsZero() && now.Sub(due) > scheduleOverdue && v.Note == "" {
			v.Note, v.Red = "a run is overdue", true
		}
		if v.Note != "" && !st.NoteSince.IsZero() && now.Sub(st.NoteSince) > scheduleHoldMax {
			v.Red = true
		}
		if len(runs) > 0 {
			r := runs[len(runs)-1]
			v.Last = &scheduleRunView{State: r.State, DueAt: r.DueAt, Summary: r.Summary, Error: r.Error, Warning: r.Warning, URL: scheduleRunURL(r)}
			v.Red = v.Red || r.State == runFailed || r.Warning != "" || r.State == runStarting && now.Sub(r.SentAt) > scheduleOverdue
		}
		list = append(list, v)
	}
	for name, problem := range problems {
		list = append(list, scheduleView{Name: name, Problem: problem, Red: true})
	}
	sort.Slice(list, func(a, b int) bool { return list[a].Name < list[b].Name })
	return list, nil
}

// scheduleRepoLabel is "owner/repo@branch", named like any other session's repo.
// Without a branch of its own, a job runs on whatever the repo has checked out.
func scheduleRepoLabel(repoPath, branch string) string {
	label := portalRepoLabels.get(repoPath)
	if branch != "" {
		label, _, _ = strings.Cut(label, "@")
		label += "@" + branch
	}
	return label
}

func scheduleRunURL(r *scheduleRun) string {
	sessionsMu.RLock()
	sess := sessions[r.SessionUUID]
	sessionsMu.RUnlock()
	if sess != nil && !sess.isEnding() {
		return sessionChatURL(sess)
	}
	if r.RecordingUUID == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "session-"+r.RecordingUUID+".metadata.json")); err != nil {
		return ""
	}
	return "/recording/" + r.RecordingUUID + "/chat"
}

func handleSchedulesAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(code int, err error) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	if r.URL.Path == schedulesAPI {
		if r.Method != http.MethodGet {
			fail(http.StatusMethodNotAllowed, errors.New("use GET"))
			return
		}
		list, err := scheduleList()
		if err != nil {
			fail(http.StatusInternalServerError, err)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jobs": list, "runsHere": theScheduler.runsHere()})
		return
	}
	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, errors.New("use POST"))
		return
	}
	name, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, schedulesAPI+"/"), "/")
	// A file with a bad name can be deleted, so that it can go from the list.
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		fail(http.StatusNotFound, errors.New("no such job"))
		return
	}
	path := filepath.Join(schedulesDir(), "jobs", name+".json")
	var err error
	switch action {
	case "run":
		err = theScheduler.runNow(name)
	case "pause", "resume":
		err = setSchedulePaused(path, action == "pause")
	case "delete":
		err = os.Remove(path)
	default:
		fail(http.StatusNotFound, errors.New("no such action"))
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		fail(http.StatusNotFound, errors.New("no such job, it may have been deleted"))
		return
	}
	if err != nil {
		fail(http.StatusConflict, err)
		return
	}
	log.Printf("Scheduled job %s: %s, asked for on the homepage", name, action)
	theScheduler.checkNow()
	json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// setSchedulePaused changes that one field of a job file.
func setSchedulePaused(path string, paused bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if _, err := parseScheduleJob(strings.TrimSuffix(filepath.Base(path), ".json"), data); err != nil {
		return err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for k := range fields {
		if strings.EqualFold(k, "paused") {
			delete(fields, k)
		}
	}
	if paused {
		fields["paused"] = json.RawMessage("true")
	}
	return writeJSONFile(path, fields)
}

// runsHere: this server holds the lock. False also in its first seconds.
func (s *scheduler) runsHere() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.locked
}
