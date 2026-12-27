//go:build linux

package main

import (
	"log"
	"syscall"
)

// hideOwnProcess clears the "dumpable" flag, which makes the kernel refuse
// /proc/<pid>/environ, /proc/<pid>/mem and debuggers to other processes of the
// same user. Children get the flag back when they exec.
func hideOwnProcess() {
	// PR_SET_DUMPABLE = 4
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, 4, 0, 0); errno != 0 {
		log.Printf("[SECRETS] prctl(PR_SET_DUMPABLE) failed: %v -- sessions can read the password from this process", errno)
	}
}
