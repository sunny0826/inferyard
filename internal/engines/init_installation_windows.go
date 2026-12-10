//go:build windows

package engines

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func atomicWriteExclusive(parent, finalTarget string, data []byte) error {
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
	if err := tmp.Close(); err != nil {
		return err
	}

	fromPtr, err := windows.UTF16PtrFromString(tmpName)
	if err != nil {
		return err
	}
	toPtr, err := windows.UTF16PtrFromString(finalTarget)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(fromPtr, toPtr, 0); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
			errors.Is(err, windows.ERROR_FILE_EXISTS) ||
			errors.Is(err, os.ErrExist) {
			return errOutputExists
		}
		return err
	}
	return nil
}
