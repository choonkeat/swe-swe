//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Landlock's system call numbers are the same on every architecture.
const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	landlockRulePath = 1
	landlockRulePort = 2

	fsExecute  = 1 << 0
	fsWrite    = 1 << 1
	fsReadFile = 1 << 2
	fsReadDir  = 1 << 3
	fsTruncate = 1 << 14
	fsIoctlDev = 1 << 15 // version 5

	fsRead = fsExecute | fsReadFile | fsReadDir
	fsAll4 = 1<<15 - 1 // every file right of version 4

	netBind    = 1 << 0
	netConnect = 1 << 1

	scopeSignal = 1 << 1 // version 6
)

type landlockRulesetAttr struct{ fs, net, scoped uint64 }

// landlockPathAttr is packed in the kernel: 12 bytes, not Go's 16. The kernel
// reads only those 12.
type landlockPathAttr struct {
	access uint64
	fd     int32
}

type landlockPortAttr struct{ access, port uint64 }

// landlockVersion is 0 when the kernel has no Landlock.
func landlockVersion() int {
	v, _, errno := syscall.Syscall(sysLandlockCreateRuleset, 0, 0, 1)
	if errno != 0 {
		return 0
	}
	return int(v)
}

// applyLock locks the calling thread for good, and pins the goroutine to it.
// Exec from the same goroutine carries the lock over to the new program.
func applyLock(spec lockSpec) error {
	version := landlockVersion()
	if version < lockMinVersion {
		return fmt.Errorf("this Linux has Landlock version %d, sharing needs %d (Linux 6.7)", version, lockMinVersion)
	}
	// Before anything else: with the Docker group the session would be root on
	// the host. Only the copy of this program in the image is allowed to. A
	// failure is not an error here, checkLock tries the socket itself.
	if err := syscall.Setgroups(nil); err != nil && !errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("drop groups: %w", err)
	}
	runtime.LockOSThread()

	attr := landlockRulesetAttr{fs: fsAll4, net: netBind | netConnect}
	size := unsafe.Sizeof(attr.fs) + unsafe.Sizeof(attr.net)
	if version >= 5 {
		attr.fs |= fsIoctlDev
	}
	if version >= 6 {
		attr.scoped = scopeSignal
		size = unsafe.Sizeof(attr)
	}
	r, _, errno := syscall.Syscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), size, 0)
	if errno != 0 {
		return fmt.Errorf("create ruleset: %w", errno)
	}
	ruleset := int(r)
	defer syscall.Close(ruleset)

	for _, p := range spec.ReadWrite {
		if err := allowPath(ruleset, p, attr.fs); err != nil {
			return err
		}
	}
	devices := lockDevices
	if tty, err := os.Readlink("/proc/self/fd/0"); err == nil && strings.HasPrefix(tty, "/dev/pts/") {
		devices = append(append([]string{}, devices...), tty)
	}
	for _, list := range []struct {
		paths  []string
		access uint64
	}{
		{devices, attr.fs},
		{lockSystemPaths, fsRead},
		{spec.ReadOnly, fsRead},
	} {
		for _, p := range list.paths {
			if err := allowPath(ruleset, p, list.access); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	for access, ports := range map[uint64][]int{netConnect: spec.Connect, netBind: spec.Bind} {
		for _, port := range ports {
			rule := landlockPortAttr{access: access, port: uint64(port)}
			if err := addRule(ruleset, landlockRulePort, unsafe.Pointer(&rule)); err != nil {
				return fmt.Errorf("port %d: %w", port, err)
			}
		}
	}

	// No gaining rights through sudo, sg and the like. PR_SET_NO_NEW_PRIVS = 38
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("no_new_privs: %w", errno)
	}
	if _, _, errno := syscall.Syscall(sysLandlockRestrictSelf, uintptr(ruleset), 0, 0); errno != 0 {
		return fmt.Errorf("restrict: %w", errno)
	}
	// Files already open stay usable, so hand over only stdin, stdout and
	// stderr. close_range = 436, CLOSE_RANGE_CLOEXEC = 4
	if _, _, errno := syscall.Syscall(436, 3, uintptr(^uint32(0)), 4); errno != 0 {
		return fmt.Errorf("close_range: %w", errno)
	}
	return nil
}

func allowPath(ruleset int, path string, access uint64) error {
	// O_PATH = 0x200000
	fd, err := syscall.Open(path, 0x200000|syscall.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "allow", Path: path, Err: err}
	}
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return &os.PathError{Op: "allow", Path: path, Err: err}
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		access &= fsExecute | fsWrite | fsReadFile | fsTruncate | fsIoctlDev
	}
	rule := landlockPathAttr{access: access, fd: int32(fd)}
	if err := addRule(ruleset, landlockRulePath, unsafe.Pointer(&rule)); err != nil {
		return &os.PathError{Op: "allow", Path: path, Err: err}
	}
	return nil
}

func addRule(ruleset, kind int, attr unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall6(sysLandlockAddRule, uintptr(ruleset), uintptr(kind), uintptr(attr), 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
