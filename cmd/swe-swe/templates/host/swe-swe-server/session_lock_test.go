package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary plays the launcher.
func TestLockedExecHelper(t *testing.T) {
	spec := os.Getenv("SWE_TEST_LOCK_SPEC")
	if spec == "" {
		t.Skip("helper for the TestLockedExec tests")
	}
	// Tests may run where Docker is reachable, which rightly refuses every lock.
	lockAlwaysFailSockets = nil
	fmt.Println("NOT STARTED:", runLockedExec(spec, []string{"sh", "-c", os.Getenv("SWE_TEST_LOCK_SCRIPT")}))
}

type lockFixture struct {
	spec          lockSpec
	own, other    string
	openPort      int
	forbiddenPort int
}

func newLockFixture(t *testing.T) lockFixture {
	t.Helper()
	if v := landlockVersion(); v < lockMinVersion {
		t.Skipf("Landlock version %d", v)
	}
	listen := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln.Addr().(*net.TCPAddr).Port
	}
	f := lockFixture{own: t.TempDir(), other: t.TempDir(), openPort: listen(), forbiddenPort: listen()}
	for _, dir := range []string{f.own, f.other} {
		if err := os.WriteFile(filepath.Join(dir, "note"), []byte("secret-of-"+filepath.Base(dir)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.spec = lockSpec{Dir: f.own, ReadWrite: []string{f.own}, Connect: []int{f.openPort},
		MustFailPaths: []string{f.other}, MustFailPorts: []int{f.forbiddenPort}}
	return f
}

func runLocked(t *testing.T, spec lockSpec, script string) string {
	t.Helper()
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockedExecHelper$")
	cmd.Env = append(os.Environ(), "SWE_TEST_LOCK_SPEC="+path, "SWE_TEST_LOCK_SCRIPT="+script)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func TestLockedExecReachesOnlyItsOwn(t *testing.T) {
	f := newLockFixture(t)
	try := func(name, cmd string) string {
		return fmt.Sprintf("if (%s) >/dev/null 2>&1; then echo %s=yes; else echo %s=no; fi\n", cmd, name, name)
	}
	// A grandchild, as an agent's tools are.
	script := "[ \"$SWE_LOCKED_PID\" = $$ ] && echo pid=yes\nsh <<'EOF'\n" +
		try("own-read", "cat note") +
		try("own-write", "echo x > new && mv new newer && rm newer") +
		try("dev-null", "echo x > /dev/null") +
		try("other-read", "cat "+f.other+"/note") +
		try("other-list", "ls "+f.other) +
		try("other-write", "echo x > "+f.other+"/new") +
		try("other-by-link", "ln -s "+f.other+" link && cat link/note") +
		try("proc", fmt.Sprintf("cat /proc/%d/cmdline", os.Getpid())) +
		"EOF\n"
	out := runLocked(t, f.spec, script)
	for name, want := range map[string]string{"pid": "yes", "own-read": "yes", "own-write": "yes", "dev-null": "yes",
		"other-read": "no", "other-list": "no", "other-write": "no", "other-by-link": "no", "proc": "no"} {
		if !strings.Contains(out, name+"="+want+"\n") {
			t.Errorf("want %s=%s, got:\n%s", name, want, out)
		}
	}
}

func TestLockedExecPorts(t *testing.T) {
	f := newLockFixture(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("needs bash")
	}
	script := fmt.Sprintf(`for p in %d %d; do if %s -c "exec 3<>/dev/tcp/127.0.0.1/$p" 2>/dev/null; then echo $p=open; else echo $p=blocked; fi; done`,
		f.openPort, f.forbiddenPort, bash)
	out := runLocked(t, f.spec, script)
	for _, want := range []string{fmt.Sprintf("%d=open\n", f.openPort), fmt.Sprintf("%d=blocked\n", f.forbiddenPort)} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q, got:\n%s", want, out)
		}
	}
}

// A lock that leaks must stop the session, not start it unprotected.
func TestLockedExecRefusesToStart(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for name, tc := range map[string]struct {
		change func(*lockFixture)
		want   string
	}{
		"path left open":     {func(f *lockFixture) { f.spec.ReadOnly = []string{f.other} }, "can be opened"},
		"port left open":     {func(f *lockFixture) { f.spec.Connect = append(f.spec.Connect, f.forbiddenPort) }, "is not blocked"},
		"socket reachable":   {func(f *lockFixture) { f.spec.MustFailSockets = []string{sock} }, "accepts connections"},
		"own folder missing": {func(f *lockFixture) { f.spec.ReadWrite = []string{"/no/such/dir"} }, "/no/such/dir"},
		"relative path":      {func(f *lockFixture) { f.spec.ReadOnly = []string{"etc"} }, "not an absolute path"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLockFixture(t)
			tc.change(&f)
			out := runLocked(t, f.spec, "echo RAN")
			if strings.Contains(out, "RAN") || !strings.Contains(out, "NOT STARTED") || !strings.Contains(out, tc.want) {
				t.Errorf("want a refusal with %q, got:\n%s", tc.want, out)
			}
		})
	}
}
