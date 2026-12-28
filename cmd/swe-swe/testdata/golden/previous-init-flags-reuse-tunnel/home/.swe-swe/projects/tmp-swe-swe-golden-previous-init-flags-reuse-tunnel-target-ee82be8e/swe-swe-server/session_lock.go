package main

// session_lock.go -- run a command that can reach only what its lockSpec
// lists. Meant for sessions shared on a team portal: everything the session
// starts inherits the lock, and nothing can lift it. See
// tasks/2026-12-28-lock-shared-sessions.md.
//
//	swe-swe-server -mode=locked-exec -lock-spec=spec.json -- claude ...

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// lockMinVersion of Landlock has file and TCP port rules: Linux 6.7.
const lockMinVersion = 4

// lockSpec is what a locked session may use. Anything not listed is refused.
type lockSpec struct {
	Dir       string   `json:"dir"`       // where the command starts
	ReadWrite []string `json:"readWrite"` // must exist
	ReadOnly  []string `json:"readOnly"`  // skipped when missing
	Connect   []int    `json:"connect"`   // TCP ports, on any address
	Bind      []int    `json:"bind"`      // TCP ports to listen on
	// MustFail* are tried from inside the lock before the command starts. If
	// any of them works, the command does not start.
	MustFailPaths   []string `json:"mustFailPaths"`
	MustFailSockets []string `json:"mustFailSockets"`
	MustFailPorts   []int    `json:"mustFailPorts"`
	// Command and Env replace the ones the launcher was started with, so that
	// nothing in them (BASH_ENV, SHELL, a stray ";") acts before the lock. They
	// hold secrets: a spec with an Env is deleted once read.
	Command []string `json:"command,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// lockSystemPaths are readable in every lock. /proc is left out on purpose:
// command lines there show other sessions' tool keys, and Landlock cannot
// allow "your own processes only".
var lockSystemPaths = []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/opt",
	"/proc/cpuinfo", "/proc/meminfo", "/proc/stat", "/proc/loadavg", "/proc/uptime", "/proc/version", "/proc/sys",
	"/sys/fs/cgroup", "/sys/devices/system/cpu"}

// lockDevices are the harmless ones. /dev/shm and /dev/pts are shared with the
// other sessions, so only the command's own terminal is added to these.
var lockDevices = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty"}

const lockedPIDEnvKey = "SWE_LOCKED_PID"

// These are tried in every lock, whatever the spec says.
var (
	lockAlwaysFailPaths   = []string{"/proc/1/cmdline", "/dev/pts", "/dev/shm"}
	lockAlwaysFailSockets = []string{"/var/run/docker.sock", "/run/docker.sock"}
)

func readLockSpec(path string) (lockSpec, error) {
	var s lockSpec
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return s, fmt.Errorf("%s: more than one JSON value", path)
	}
	for _, list := range [][]string{{s.Dir}, s.ReadWrite, s.ReadOnly, s.MustFailPaths, s.MustFailSockets} {
		for _, p := range list {
			if !filepath.IsAbs(p) {
				return s, fmt.Errorf("%s: %q is not an absolute path", path, p)
			}
		}
	}
	return s, nil
}

// runLockedExec locks the calling process and replaces it with argv. It
// returns only when something went wrong, and then argv has not run.
func runLockedExec(specPath string, argv []string) error {
	spec, err := readLockSpec(specPath)
	if err != nil {
		return err
	}
	env := os.Environ()
	if spec.Env != nil {
		if err := os.Remove(specPath); err != nil {
			return err
		}
		env = spec.Env
	}
	if spec.Command != nil {
		argv = spec.Command
	}
	if len(argv) == 0 {
		return errors.New("no command given")
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	if err := applyLock(spec); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	if err := checkLock(spec); err != nil {
		return fmt.Errorf("the lock leaks: %w", err)
	}
	if err := os.Chdir(spec.Dir); err != nil {
		return err
	}
	// Exec keeps the process id. The command cannot look it up under /proc, and
	// the chat-wake hook needs it.
	env = append(filterEnv(env, lockedPIDEnvKey), fmt.Sprintf("%s=%d", lockedPIDEnvKey, os.Getpid()))
	return fmt.Errorf("start %s: %w", bin, syscall.Exec(bin, argv, env))
}

// checkLock tries what must not work.
func checkLock(spec lockSpec) error {
	for _, p := range append(append([]string{}, lockAlwaysFailPaths...), spec.MustFailPaths...) {
		if f, err := os.Open(p); err == nil {
			f.Close()
			return fmt.Errorf("%s can be opened", p)
		}
	}
	for _, p := range append(append([]string{}, lockAlwaysFailSockets...), spec.MustFailSockets...) {
		if err := tryConnect(&syscall.SockaddrUnix{Name: p}); err == nil {
			return fmt.Errorf("%s accepts connections", p)
		}
	}
	for _, port := range spec.MustFailPorts {
		// "Connection refused" would mean the port is merely closed right now.
		err := tryConnect(&syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}})
		if !errors.Is(err, syscall.EACCES) {
			return fmt.Errorf("port %d is not blocked (%v)", port, err)
		}
	}
	return nil
}

// tryConnect uses plain system calls: the lock is on this thread, and package
// net may dial from another one.
func tryConnect(addr syscall.Sockaddr) error {
	family := syscall.AF_INET
	if _, ok := addr.(*syscall.SockaddrUnix); ok {
		family = syscall.AF_UNIX
	}
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	return syscall.Connect(fd, addr)
}
