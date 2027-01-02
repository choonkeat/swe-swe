package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func callSchedules(t *testing.T, method, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	handleSchedulesAPI(w, httptest.NewRequest(method, schedulesAPI+path, nil))
	return w.Code, w.Body.String()
}

func listSchedules(t *testing.T) map[string]scheduleView {
	t.Helper()
	code, body := callSchedules(t, http.MethodGet, "")
	var got struct{ Jobs []scheduleView }
	if err := json.Unmarshal([]byte(body), &got); code != 200 || err != nil {
		t.Fatalf("%d %s: %v", code, body, err)
	}
	byName := map[string]scheduleView{}
	for _, j := range got.Jobs {
		byName[j.Name] = j
	}
	return byName
}

func TestSchedulesAPIList(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	if got := listSchedules(t); len(got) != 0 {
		t.Errorf("with no jobs: %v", got)
	}
	b.job("feed", "0 6 * * *", `,"model":"opus"`)
	b.job("bad", "nonsense")
	b.tick()
	got := listSchedules(t)
	if j := got["feed"]; j.Red || j.Next == nil || !j.Next.Equal(at(t, "2027-01-01T06:00:00Z")) || j.Last != nil || j.Model != "opus" {
		t.Errorf("feed = %+v", j)
	}
	if j := got["bad"]; !j.Red || !strings.Contains(j.Problem, "5 fields") {
		t.Errorf("bad = %+v", j)
	}
	b.tickAt("2027-01-01T06:00:00Z")
	if j := listSchedules(t)["feed"]; j.Red || j.Last == nil || j.Last.State != runRunning || !strings.HasPrefix(j.Last.URL, "/session/"+b.spawned[0].UUID) {
		t.Errorf("running = %+v, last %+v", j, j.Last)
	}
	b.done("feed", "2027-01-01T0600+0000", "ok")
	b.tick()
	// The scheduler is stuck or gone: nobody takes up the next run.
	b.now = at(t, "2027-01-02T06:09:00Z")
	if j := listSchedules(t)["feed"]; j.Red {
		t.Errorf("red after 9 minutes: %+v", j)
	}
	b.now = at(t, "2027-01-02T06:11:00Z")
	if j := listSchedules(t)["feed"]; !j.Red || j.Note != "a run is overdue" {
		t.Errorf("overdue = %+v", j)
	}
}

func TestSchedulesAPIActions(t *testing.T) {
	b := newScheduleBox(t, "2027-01-01T05:00:00Z")
	orig := theScheduler
	theScheduler = b.s
	t.Cleanup(func() { theScheduler = orig })
	b.job("feed", "0 6 * * *", `,"Paused":false`)
	b.tick()
	post := func(path string, want int) string {
		t.Helper()
		code, body := callSchedules(t, http.MethodPost, path)
		if code != want {
			t.Errorf("POST %s = %d %s, want %d", path, code, body, want)
		}
		return body
	}
	post("/feed/pause", 200)
	if j := listSchedules(t)["feed"]; !j.Paused || j.Next != nil || j.Prompt != "do feed" {
		t.Errorf("paused = %+v", j)
	}
	post("/feed/resume", 200)
	if j := listSchedules(t)["feed"]; j.Paused {
		t.Errorf("resumed = %+v", j)
	}
	post("/feed/run", 200)
	b.tick()
	b.expect("run now", 1, 1)
	post("/nope/run", 404)
	post("/nope/pause", 404)
	post("/feed/explode", 404)
	post("/..%2Fx/delete", 404)
	if code, _ := callSchedules(t, http.MethodGet, "/feed/delete"); code != http.StatusMethodNotAllowed {
		t.Errorf("GET on an action = %d", code)
	}
	os.WriteFile(filepath.Join(schedulesDir(), "jobs", "Bad Name.json"), []byte("{}"), 0600)
	post("/Bad%20Name/delete", 200)
	post("/feed/delete", 200)
	post("/feed/delete", 404)
	if got := listSchedules(t); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
}

// The cards name a repo the way the session and recording cards do.
func TestScheduleRepoLabel(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "workspace")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "remote", "add", "origin", "https://github.com/ann/app.git"},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t.test", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if got := scheduleRepoLabel(repo, ""); got != "ann/app@main" {
		t.Errorf("no branch: %q", got)
	}
	if got := scheduleRepoLabel(repo, "fix/side"); got != "ann/app@fix/side" {
		t.Errorf("branch: %q", got)
	}
	if got := scheduleRepoLabel(t.TempDir()+"/plain", ""); got != "plain" {
		t.Errorf("no git: %q", got)
	}
}
