//go:build darwin

package engines

import "golang.org/x/sys/unix"

func renameNoReplace(tmpName, finalTarget string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, tmpName, unix.AT_FDCWD, finalTarget, unix.RENAME_EXCL)
}
