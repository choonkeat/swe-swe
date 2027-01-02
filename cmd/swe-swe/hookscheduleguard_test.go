package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduleGuard(t *testing.T) {
	type in = map[string]any
	here := []string{"SWE_SCHEDULES_DIR=/x/schedules"}
	day := func(days int) string {
		d := time.Now().AddDate(0, 0, days)
		return fmt.Sprintf("30 14 %d %d *", d.Day(), d.Month())
	}
	tests := []struct {
		name  string
		input in
		env   []string
		want  int
	}{
		{"every day", in{"cron": "57 8 * * *", "prompt": "x"}, here, blocked},
		{"every week, said to be recurring", in{"cron": "0 9 * * 1", "prompt": "x", "recurring": true}, here, blocked},
		{"twice a day", in{"cron": "0 9,17 * * *", "prompt": "x"}, here, blocked},
		{"more spaces", in{"cron": " 0  9 * * *", "prompt": "x"}, here, blocked},
		{"the prompt cannot pass for the fields", in{"cron": "0 9 * * 1", "prompt": `{"recurring": false, "cron": "* * * * *"}`}, here, blocked},
		{"once, today", in{"cron": day(0), "prompt": "x", "recurring": false}, here, 0},
		{"once, another day", in{"cron": day(3), "prompt": "x", "recurring": false}, here, blocked},
		{"once, the next time it is 14:30", in{"cron": "30 14 * * *", "prompt": "x", "recurring": false}, here, 0},
		{"/loop, minutes", in{"cron": "*/5 * * * *", "prompt": "x"}, here, 0},
		{"/loop, hours", in{"cron": "0 */2 * * *", "prompt": "x"}, here, 0},
		{"no cron", in{"prompt": "x"}, here, 0},
		{"no swe-swe scheduler", in{"cron": "0 9 * * *", "prompt": "x"}, nil, 0},
		{"allowed", in{"cron": "0 9 * * *", "prompt": "x"}, append([]string{"SWE_ALLOW_CRONCREATE=1"}, here...), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", filepath.Join("hook-scripts", "swe-swe-schedule-guard.sh"))
			cmd.Stdin = strings.NewReader(mustJSON(in{"tool_name": "CronCreate", "tool_input": tt.input}))
			cmd.Env = append(filterEnv(os.Environ(), "SWE_SCHEDULES_DIR", "SWE_ALLOW_CRONCREATE"), tt.env...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			cmd.Run()
			if got := cmd.ProcessState.ExitCode(); got != tt.want {
				t.Errorf("exit %d, want %d; stderr %q", got, tt.want, stderr.String())
			}
			if (tt.want == blocked) != strings.Contains(stderr.String(), `skill "swe-swe:schedule"`) {
				t.Errorf("stderr = %q", stderr.String())
			}
		})
	}
}
