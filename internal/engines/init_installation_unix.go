//go:build !windows

package engines

import (
	"errors"
	"os"
	"syscall"
)

func atomicWriteExclusive(parent, finalTarget string, data []byte) error {
	return atomicWriteExclusiveWith(parent, finalTarget, data, os.Link, renameNoReplace)
}

func atomicWriteExclusiveWith(
	parent, finalTarget string,
	data []byte,
	linkFn, renameFn func(oldpath, newpath string) error,
) error {
	tmp, err := os.CreateTemp(parent, ".installation-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return publishTempExclusive(tmpName, finalTarget, linkFn, renameFn)
}

func publishTempExclusive(
	tmpName, finalTarget string,
	linkFn, renameFn func(oldpath, newpath string) error,
) error {
	err := linkFn(tmpName, finalTarget)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST) {
		return errOutputExists
	}
	if !errors.Is(err, syscall.EXDEV) &&
		!errors.Is(err, syscall.EPERM) &&
		!errors.Is(err, syscall.ENOTSUP) &&
		!errors.Is(err, syscall.EOPNOTSUPP) {
		return err
	}
	if err := renameFn(tmpName, finalTarget); err != nil {
		if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST) {
			return errOutputExists
		}
		return err
	}
	return nil
}
