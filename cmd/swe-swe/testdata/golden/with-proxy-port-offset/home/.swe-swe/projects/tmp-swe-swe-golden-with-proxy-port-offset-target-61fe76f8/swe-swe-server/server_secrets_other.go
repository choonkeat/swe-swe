//go:build !linux

package main

// hideOwnProcess is a no-op off Linux, where there is no /proc.
func hideOwnProcess() {}
