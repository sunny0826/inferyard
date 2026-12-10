//go:build !windows && !darwin && !linux

package engines

import "syscall"

func renameNoReplace(string, string) error {
	return syscall.ENOTSUP
}
