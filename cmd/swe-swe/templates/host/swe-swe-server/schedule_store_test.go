package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustJob(t *testing.T, cron, zone string) *scheduleJob {
	t.Helper()
	j, err := parseScheduleJob("x", []byte(`{"prompt":"p","repoPath":"/w","cron":"`+cron+`","timeZone":"`+zone+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestParseScheduleJob(t *testing.T) {
	const ok = `"prompt":"p","repoPath":"/w","cron":"0 6 * * *","timeZone":"Asia/Singapore"`
	j, err := parseScheduleJob("x-daily-feed", []byte("{"+ok+`,"model":"opus","extraArgs":"--verbose"}`))
	if err != nil {
		t.Fatal(err)
	}
	if j.Assistant != "claude" || j.AfterCrash != "continue" || j.args() != "--model opus --verbose" {
		t.Errorf("defaults: %+v, args %q", j, j.args())
	}
	for _, c := range []struct{ name, json, want string }{
		{"Bad_Name", "{" + ok + "}", "file name"},
		{"x", "{" + ok, "not a valid job file"}, // half-written
		{"x", "", "not a valid job file"},
		{"x", "{" + ok + "} {}", "after the closing brace"},
		{"x", "{" + ok + `,"repo":"/w"}`, `unknown field "repo"`},
		{"x", `{"repoPath":"/w","cron":"0 6 * * *","timeZone":"UTC"}`, "prompt is missing"},
		{"x", `{"prompt":"p","repoPath":"w","cron":"0 6 * * *","timeZone":"UTC"}`, "full path"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"0 6 * * *"}`, "timeZone is missing"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"0 6 * * *","timeZone":"Singapore Time"}`, "is unknown"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"6am","timeZone":"UTC"}`, "5 fields"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"@daily","timeZone":"UTC"}`, "5 fields"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"TZ=UTC 0 6 * * *","timeZone":"UTC"}`, "must not name a time zone"},
		{"x", `{"prompt":"p","repoPath":"/w","cron":"0 6 30 2 *","timeZone":"UTC"}`, "never happens"},
		{"x", "{" + ok + `,"assistant":"codex"}`, "only claude"},
		{"x", "{" + ok + `,"model":"opus --resume y"}`, "not a model name"},
		{"x", "{" + ok + `,"extraArgs":"--resume=y"}`, "must not contain --resume"},
		{"x", "{" + ok + `,"afterCrash":"maybe"}`, "afterCrash must be"},
		{"x", "{" + ok + `,"skipIfLateHours":-1}`, "skipIfLateHours"},
		{"x", "{" + ok + `,"maxRuns":-1}`, "maxRuns must be"},
		{"x", "{" + ok + `,"maxRuns":51}`, "maxRuns must be"},
	} {
		if _, err := parseScheduleJob(c.name, []byte(c.json)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s\n got %v, want %q", c.name, c.json, err, c.want)
		}
	}
}

func TestScheduleTimes(t *testing.T) {
	const ny = "America/New_York"
	for _, c := range []struct{ what, cron, zone, after, now, latest, next string }{
		{"not due", "0 6 * * *", "Asia/Singapore", "2027-01-01T22:00:00Z", "2027-01-02T21:59:59Z", "", "2027-01-02T22:00:00Z"},
		{"due to the second", "0 6 * * *", "Asia/Singapore", "2027-01-01T22:00:00Z", "2027-01-02T22:00:00Z", "2027-01-02T22:00:00Z", "2027-01-03T22:00:00Z"},
		{"missed 5, only the last counts", "0 6 * * *", "Asia/Singapore", "2027-01-01T22:00:00Z", "2027-01-07T01:00:00Z", "2027-01-06T22:00:00Z", "2027-01-07T22:00:00Z"},
		{"clock moved back", "0 6 * * *", "UTC", "2027-01-05T06:00:00Z", "2027-01-04T07:00:00Z", "", "2027-01-05T06:00:00Z"},
		{"every 5 minutes", "*/5 * * * *", "UTC", "2027-01-01T00:00:00Z", "2027-01-01T00:13:00Z", "2027-01-01T00:10:00Z", "2027-01-01T00:15:00Z"},
		{"weekdays, on a Saturday", "0 9 * * 1-5", "UTC", "2026-12-31T09:00:00Z", "2027-01-02T10:00:00Z", "2027-01-01T09:00:00Z", "2027-01-04T09:00:00Z"},
		{"month day or weekday", "0 9 13 * 5", "UTC", "2027-01-09T00:00:00Z", "2027-01-13T10:00:00Z", "2027-01-13T09:00:00Z", "2027-01-15T09:00:00Z"},
		{"leap day", "0 0 29 2 *", "UTC", "2027-01-01T00:00:00Z", "2027-06-01T00:00:00Z", "", "2028-02-29T00:00:00Z"},
		// Clocks go forward at 2:00 on 14 March 2027: 2:30 does not exist.
		{"skipped hour still runs", "30 2 * * *", ny, "2027-03-13T07:30:00Z", "2027-03-14T12:00:00Z", "2027-03-14T07:30:00Z", "2027-03-15T06:30:00Z"},
		// Clocks go back at 2:00 on 7 November 2027: 1:30 happens twice.
		{"repeated hour runs once", "30 1 * * *", ny, "2027-11-07T05:30:00Z", "2027-11-07T12:00:00Z", "", "2027-11-08T06:30:00Z"},
	} {
		j := mustJob(t, c.cron, c.zone)
		got, ok := j.latest(at(t, c.after), at(t, c.now))
		if ok != (c.latest != "") || ok && !got.Equal(at(t, c.latest)) {
			t.Errorf("%s: latest = %v %v, want %q", c.what, got.UTC(), ok, c.latest)
		}
		if got, ok := j.next(at(t, c.now)); !ok || !got.Equal(at(t, c.next)) {
			t.Errorf("%s: next = %v %v, want %s", c.what, got.UTC(), ok, c.next)
		}
	}
}

// A due time is claimed once, and the claim is never half written.
func TestCreateScheduleRunOnce(t *testing.T) {
	scheduleHome(t)
	r := &scheduleRun{Job: "x", ID: "2027-01-02T0600+0800", State: runStarting}
	if err := createScheduleRun(r); err != nil {
		t.Fatal(err)
	}
	if err := createScheduleRun(r); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second claim: %v, want it to exist already", err)
	}
	runs, err := loadScheduleRuns("x")
	if err != nil || len(runs) != 1 || runs[0].State != runStarting {
		t.Errorf("runs = %v, %v", runs, err)
	}
}

func TestLockSchedulesOneServer(t *testing.T) {
	scheduleHome(t)
	first, err := lockSchedules()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockSchedules(); err == nil {
		t.Error("a second server got the lock too")
	}
	first.Close() // what the system does when the server ends
	again, err := lockSchedules()
	if err != nil {
		t.Fatalf("lock not free after its server ended: %v", err)
	}
	again.Close()
}

func TestPruneScheduleRunsKeepsOpenOnes(t *testing.T) {
	scheduleHome(t)
	start := at(t, "2026-01-01T00:00:00Z")
	for i := 0; i < scheduleRunsKept+5; i++ {
		d := start.AddDate(0, 0, i)
		r := &scheduleRun{Job: "x", ID: runID(d), DueAt: d, SentAt: d, State: runDone}
		if i == 0 {
			r.State = runRunning
		}
		if err := createScheduleRun(r); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(runDonePath("x", r.ID), []byte("ok"), 0600)
	}
	d := start.AddDate(1, 0, 0)
	if err := createScheduleRun(&scheduleRun{Job: "x", ID: runID(d), DueAt: d, SentAt: d, State: runDone, Manual: true}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(runDonePath("x", runID(d)), []byte("ok"), 0600)
	runs, _ := loadScheduleRuns("x")
	pruneScheduleRuns(runs)
	runs, _ = loadScheduleRuns("x")
	done, _ := filepath.Glob(filepath.Join(schedulesDir(), "runs", "x", "*.done"))
	if len(runs) != scheduleRunsKept+2 || len(done) != len(runs) || runs[0].State != runRunning {
		t.Errorf("%d runs and %d done files left, first is %s", len(runs), len(done), runs[0].State)
	}
}
