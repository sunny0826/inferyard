//go:build windows

package hostlock

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// ReadStateBytes performs a bounded (1 MiB), no-follow, safety-checked read of statePath.
// Returns (nil, nil) if the file does not exist.
func ReadStateBytes(path string) ([]byte, error) {
	h, before, err := openNoFollowWin(path, windows.GENERIC_READ, windows.OPEN_EXISTING)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, nil
		}
		if errors.Is(err, errReparsePoint) {
			return nil, newError(ErrCodeUnsafeHostState, "host state path is a reparse point", err)
		}
		return nil, newError(ErrCodeStateUnreadable, "open host state failed", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	if !isSafeWinInfo(h, before) {
		return nil, newError(ErrCodeUnsafeHostState, "host state file failed safety checks", nil)
	}
	raw, err := readBoundedWinHandle(h, MaxStateBytes+1)
	if err != nil {
		return nil, newError(ErrCodeStateUnreadable, "read host state failed", err)
	}
	var after windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &after); err != nil {
		return nil, newError(ErrCodeStateUnreadable, "post-read file info failed", err)
	}
	if len(raw) > MaxStateBytes {
		return nil, newError(ErrCodeStateSizeLimit, "host state exceeds 1 MiB limit", nil)
	}
	if err := verifyReadStabilityWin(before, after, path); err != nil {
		return nil, err
	}
	return raw, nil
}

func readBoundedWinHandle(h windows.Handle, limit int) ([]byte, error) {
	var out []byte
	buf := make([]byte, 32*1024)
	for len(out) < limit {
		want := len(buf)
		if rem := limit - len(out); rem < want {
			want = rem
		}
		var done uint32
		if err := windows.ReadFile(h, buf[:want], &done, nil); err != nil {
			return nil, err
		}
		if done == 0 {
			break
		}
		out = append(out, buf[:done]...)
	}
	return out, nil
}

func verifyReadStabilityWin(before, after windows.ByHandleFileInformation, path string) error {
	lh, linfo, err := openNoFollowWin(path, 0, windows.OPEN_EXISTING)
	if err != nil {
		return newError(ErrCodeStateChangedDuringRead, "lstat host state failed after read", err)
	}
	_ = windows.CloseHandle(lh)

	if identityFromWinInfo(before) != identityFromWinInfo(after) ||
		identityFromWinInfo(after) != identityFromWinInfo(linfo) ||
		before.FileSizeHigh != after.FileSizeHigh ||
		before.FileSizeLow != after.FileSizeLow ||
		before.LastWriteTime != after.LastWriteTime {
		return newError(ErrCodeStateChangedDuringRead, "host state changed during read", nil)
	}
	return nil
}

func publishStateBytes(path string, content []byte, overwrite bool) error {
	dir := filepath.Dir(path)
	tmpPath := filepath.Join(dir, "."+newUUIDHex()+".tmp")
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := writeTempSyncedWin(tmpPath, content); err != nil {
		return newError(ErrCodeAtomicWriteFailed, "write temporary host state failed", err)
	}
	srcPtr, err := windows.UTF16PtrFromString(windowsLongPath(tmpPath))
	if err != nil {
		return newError(ErrCodeAtomicWriteFailed, "encode temp path failed", err)
	}
	dstPtr, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return newError(ErrCodeAtomicWriteFailed, "encode state path failed", err)
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if overwrite {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(srcPtr, dstPtr, flags); err != nil {
		return newError(ErrCodeAtomicWriteFailed, "MoveFileExW host state failed", err)
	}
	cleanup = false
	return nil
}

func writeTempSyncedWin(tmpPath string, content []byte) error {
	h, _, err := openNoFollowWin(tmpPath, windows.GENERIC_WRITE, windows.CREATE_NEW)
	if err != nil {
		return err
	}
	if err := writeAllWin(h, content); err != nil {
		_ = windows.CloseHandle(h)
		return err
	}
	if err := windows.FlushFileBuffers(h); err != nil {
		_ = windows.CloseHandle(h)
		return err
	}
	return windows.CloseHandle(h)
}

func writeAllWin(h windows.Handle, content []byte) error {
	for len(content) > 0 {
		var written uint32
		if err := windows.WriteFile(h, content, &written, nil); err != nil {
			return err
		}
		content = content[written:]
	}
	return nil
}
