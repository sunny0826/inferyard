//go:build windows

package hostlock

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	winShareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	winNoFollow = windows.FILE_FLAG_OPEN_REPARSE_POINT | windows.FILE_FLAG_BACKUP_SEMANTICS
)

type fileIdentity struct {
	volume    uint32
	indexHigh uint32
	indexLow  uint32
}

type osLockHandle struct {
	path    string
	handle  windows.Handle
	savedID fileIdentity
	rootID  fileIdentity
}

func windowsLongPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if strings.HasPrefix(abs, `\\?\`) {
		return abs
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:]
	}
	return `\\?\` + abs
}

func identityFromWinInfo(info windows.ByHandleFileInformation) fileIdentity {
	return fileIdentity{
		volume:    info.VolumeSerialNumber,
		indexHigh: info.FileIndexHigh,
		indexLow:  info.FileIndexLow,
	}
}

func isSafeWinInfo(h windows.Handle, info windows.ByHandleFileInformation) bool {
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return false
	}
	if info.NumberOfLinks != 1 {
		return false
	}
	ft, err := windows.GetFileType(h)
	return err == nil && ft == windows.FILE_TYPE_DISK
}

func openNoFollowWin(path string, access, disposition uint32) (windows.Handle, windows.ByHandleFileInformation, error) {
	var zero windows.ByHandleFileInformation
	ptr, err := windows.UTF16PtrFromString(windowsLongPath(path))
	if err != nil {
		return windows.InvalidHandle, zero, err
	}
	h, err := windows.CreateFile(ptr, access, winShareAll, nil, disposition, winNoFollow, 0)
	if err != nil {
		return windows.InvalidHandle, zero, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, zero, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, zero, errReparsePoint
	}
	return h, info, nil
}

var errReparsePoint = errors.New("reparse_point_rejected")

func rootIdentity(dir string) (fileIdentity, error) {
	h, info, err := openNoFollowWin(dir, 0, windows.OPEN_EXISTING)
	if err != nil {
		if errors.Is(err, errReparsePoint) {
			return fileIdentity{}, newError(ErrCodeUnsafeHostRoot, "host lock root is a reparse point", err)
		}
		return fileIdentity{}, newError(ErrCodeLockUnavailable, "host lock root unavailable", err)
	}
	_ = windows.CloseHandle(h)
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fileIdentity{}, newError(ErrCodeUnsafeHostRoot, "host lock root is not a directory", nil)
	}
	return identityFromWinInfo(info), nil
}

func openLockHandleWin(path string) (windows.Handle, windows.ByHandleFileInformation, error) {
	const rw = windows.GENERIC_READ | windows.GENERIC_WRITE
	h, info, err := openNoFollowWin(path, rw, windows.CREATE_NEW)
	if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		h, info, err = openNoFollowWin(path, rw, windows.OPEN_EXISTING)
	}
	if err != nil {
		if errors.Is(err, errReparsePoint) {
			return windows.InvalidHandle, info, newError(ErrCodeUnsafeHostLock, "host lock path is a reparse point", err)
		}
		return windows.InvalidHandle, info, newError(ErrCodeLockUnavailable, "open host lock failed", err)
	}
	return h, info, nil
}

func acquireLockHandle(path string) (*osLockHandle, error) {
	rootID, err := rootIdentity(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	h, info, err := openLockHandleWin(path)
	if err != nil {
		return nil, err
	}
	if !isSafeWinInfo(h, info) {
		_ = windows.CloseHandle(h)
		return nil, newError(ErrCodeUnsafeHostLock, "host lock file failed safety checks", nil)
	}
	if err := lockRangeZeroWin(h); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	lh := &osLockHandle{
		path:    path,
		handle:  h,
		savedID: identityFromWinInfo(info),
		rootID:  rootID,
	}
	if err := lh.checkIdentity(); err != nil {
		_ = lh.release()
		return nil, err
	}
	return lh, nil
}

func lockRangeZeroWin(h windows.Handle) error {
	var ov windows.Overlapped
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	err := windows.LockFileEx(h, flags, 0, 1, 0, &ov)
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return newError(ErrCodeLockHeld, "host lock is held by another process", err)
	}
	return newError(ErrCodeLockUnavailable, "LockFileEx failed", err)
}

func unlockRangeZeroWin(h windows.Handle) error {
	var ov windows.Overlapped
	return windows.UnlockFileEx(h, 0, 1, 0, &ov)
}

func (h *osLockHandle) checkIdentity() error {
	if h == nil || h.handle == windows.InvalidHandle || h.handle == 0 {
		return newError(ErrCodeLockNotHeld, "host lock is not held", nil)
	}
	var finfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h.handle, &finfo); err != nil {
		return newError(ErrCodeIdentityChanged, "GetFileInformationByHandle failed", err)
	}
	lh, linfo, err := openNoFollowWin(h.path, 0, windows.OPEN_EXISTING)
	if err != nil {
		return newError(ErrCodeIdentityChanged, "lstat lock path failed", err)
	}
	safeL := isSafeWinInfo(lh, linfo)
	_ = windows.CloseHandle(lh)

	rootNow, err := rootIdentity(filepath.Dir(h.path))
	if err != nil {
		return newError(ErrCodeIdentityChanged, "lock root identity changed", err)
	}
	if identityFromWinInfo(finfo) != h.savedID ||
		identityFromWinInfo(linfo) != h.savedID ||
		!safeL ||
		rootNow != h.rootID {
		return newError(ErrCodeIdentityChanged, "host lock identity changed", nil)
	}
	return nil
}

func (h *osLockHandle) release() error {
	if h == nil || h.handle == windows.InvalidHandle || h.handle == 0 {
		return nil
	}
	handle := h.handle
	h.handle = windows.InvalidHandle
	unlockErr := unlockRangeZeroWin(handle)
	closeErr := windows.CloseHandle(handle)
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func probeLockFile(path string) (bool, error) {
	const rw = windows.GENERIC_READ | windows.GENERIC_WRITE
	h, info, err := openNoFollowWin(path, rw, windows.OPEN_EXISTING)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, nil
		}
		if errors.Is(err, errReparsePoint) {
			return false, newError(ErrCodeUnsafeHostLock, "host lock path is a reparse point", err)
		}
		return false, err
	}
	defer func() { _ = windows.CloseHandle(h) }()

	if _, err := rootIdentity(filepath.Dir(path)); err != nil {
		return false, err
	}
	if !isSafeWinInfo(h, info) {
		return false, newError(ErrCodeUnsafeHostLock, "host lock file failed safety checks", nil)
	}
	if err := lockRangeZeroWin(h); err != nil {
		if IsCode(err, ErrCodeLockHeld) {
			return true, nil
		}
		return false, err
	}
	_ = unlockRangeZeroWin(h)
	return false, nil
}
