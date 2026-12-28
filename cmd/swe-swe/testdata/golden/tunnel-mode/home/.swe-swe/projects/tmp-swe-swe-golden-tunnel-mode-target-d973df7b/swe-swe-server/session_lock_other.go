//go:build !linux

package main

import "errors"

func landlockVersion() int { return 0 }

func applyLock(lockSpec) error {
	return errors.New("locked sessions need Linux")
}
