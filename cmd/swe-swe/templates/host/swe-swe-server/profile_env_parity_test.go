package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// findProfileEnvScript locates templates/host/swe-swe-env.sh, the loader the
// Dockerfile installs as /etc/profile.d/zz-swe-swe-env.sh. `make test-server`
// copies it into testdata/; a plain `go test` in the template dir finds it
// one level up.
func findProfileEnvScript(t *testing.T) string {
	t.Helper()
	for _, p := range []string{"testdata/swe-swe-env.sh", "../swe-swe-env.sh"} {
		if _, err := os.Stat(p); err == nil {
			abs, _ := filepath.Abs(p)
			return abs
		}
	}
	t.Skip("swe-swe-env.sh not found (run via make test-server)")
	return ""
}

// TestProfileEnvScriptMatchesParseEnvLines guards the bug where login shells
// SOURCED .swe-swe/env as shell code while swe-swe-server read it as literal
// KEY=VALUE data. An unquoted `&` in a SAS token made bash background-split
// the line (spurious "[1] Done" noise, variable never set) while the agent got
// the right value. The terminal and the agent must now agree byte for byte.
func TestProfileEnvScriptMatchesParseEnvLines(t *testing.T) {
	script := findProfileEnvScript(t)

	raw := strings.Join([]string{
		"# comment",
		"",
		"   SAS=sv=2022-11-02&ss=b&srt=co&sp=rl&se=2030-01-01 T00:00Z&sig=abc%2Bdef   ",
		`QUOTED="hello world"`,
		`SINGLE='it''s'`,
		"META=a;b|c`echo pwned`$(echo pwned)>out<in",
		"EQ=a=b=c",
		"EMPTY=",
		"BASE=/opt/base",
		"DERIVED=$BASE/bin:${BASE}/lib:$FROM_ENV",
		"UNSET=[$NOPE][${NOPE}]",
		"WEIRD=$ end$ ${A:-b} $1x $$y $?z trail$",
		"UNCLOSED=${BASE",
		"BACKSLASH=a\\nb\\\\c",
		"  # indented comment",
		"NOEQUALS",
		"LAST=no-trailing-newline",
	}, "\n")

	lookup := func(k string) string {
		if k == "FROM_ENV" {
			return "from-env"
		}
		return ""
	}
	entries := parseEnvLines(raw, lookup, nil, nil)
	want := map[string]string{}
	var keys []string
	for _, e := range entries {
		k, v, _ := strings.Cut(e, "=")
		want[k] = v
		keys = append(keys, k)
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".swe-swe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".swe-swe", "env"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	// Print each key's value NUL-terminated, then any helper that leaked.
	probe := `. "$1"; shift; for k in "$@"; do eval "printf '%s\0' \"\${$k-<unset>}\""; done; ` +
		`set | grep -c '^__swe' || true; command -v __swe_env_expand || true`

	for _, shell := range []string{"sh", "bash", "dash"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		t.Run(shell, func(t *testing.T) {
			cmd := exec.Command(path, append([]string{"-c", probe, shell, script}, keys...)...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FROM_ENV=from-env"}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s failed: %v\nstderr: %s", shell, err, stderr.String())
			}
			if stderr.Len() > 0 {
				t.Errorf("%s wrote to stderr: %s", shell, stderr.String())
			}
			parts := strings.Split(string(out), "\x00")
			if len(parts) != len(keys)+1 {
				t.Fatalf("expected %d values, got %d: %q", len(keys), len(parts)-1, out)
			}
			for i, k := range keys {
				if parts[i] != want[k] {
					t.Errorf("%s: %s\n  shell %q\n  go    %q", shell, k, parts[i], want[k])
				}
			}
			if tail := strings.TrimSpace(parts[len(keys)]); tail != "0" {
				t.Errorf("%s: helper names leaked into the shell: %q", shell, tail)
			}
			if _, err := os.Stat(filepath.Join(dir, "out")); err == nil {
				t.Errorf("%s: env file content was executed (created ./out)", shell)
			}
		})
	}
}
