//go:build windows

package engines

import (
	"errors"
	"os"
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

	if err := os.Link(tmpName, finalTarget); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errOutputExists
		}
		return writeExclusiveFallback(finalTarget, data)
	}
	return nil
}

func writeExclusiveFallback(finalTarget string, data []byte) error {
	f, err := os.OpenFile(finalTarget, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errOutputExists
		}
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
