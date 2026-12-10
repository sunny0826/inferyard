//go:build windows

package config

import (
	"os"
	"syscall"
)

func fileDevIno(f *os.File, _ os.FileInfo) (uint64, uint64, bool) {
	var fi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &fi); err != nil {
		return 0, 0, false
	}
	return uint64(fi.VolumeSerialNumber), (uint64(fi.FileIndexHigh) << 32) | uint64(fi.FileIndexLow), true
}

func pathDevIno(path string, _ os.FileInfo) (uint64, uint64, bool) {
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	h, err := syscall.CreateFile(
		p16, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0,
	)
	if err != nil {
		return 0, 0, false
	}
	defer syscall.CloseHandle(h)

	var fi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &fi); err != nil {
		return 0, 0, false
	}
	return uint64(fi.VolumeSerialNumber), (uint64(fi.FileIndexHigh) << 32) | uint64(fi.FileIndexLow), true
}
