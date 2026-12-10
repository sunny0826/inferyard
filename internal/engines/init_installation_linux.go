//go:build linux

package engines

import "golang.org/x/sys/unix"

func renameNoReplace(tmpName, finalTarget string) error {
	return unix.Renameat2(unix.AT_FDCWD, tmpName, unix.AT_FDCWD, finalTarget, unix.RENAME_NOREPLACE)
}
