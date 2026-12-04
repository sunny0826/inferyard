//go:build windows

package core

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	windowsCreateNewProcessGroup = 0x00000200
	windowsCreateNoWindow        = 0x08000000
)

func isolateEngineProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windowsCreateNewProcessGroup | windowsCreateNoWindow,
	}
	return nil
}

func engineProcessTable() ([]engineProcessRow, error) {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snapshot)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(snapshot, &entry); err != nil {
		if err == syscall.ERROR_NO_MORE_FILES {
			return nil, nil
		}
		return nil, err
	}
	var rows []engineProcessRow
	for {
		if entry.ProcessID > 0 {
			rows = append(rows, engineProcessRow{
				pid:    int64(entry.ProcessID),
				parent: int64(entry.ParentProcessID),
				group:  0,
			})
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		if err := syscall.Process32Next(snapshot, &entry); err != nil {
			if err == syscall.ERROR_NO_MORE_FILES {
				break
			}
			return nil, err
		}
	}
	return rows, nil
}

func readEngineProcessGroup(int64) (int64, error) {
	return 0, os.ErrInvalid
}

func readEngineProcessParent(pid int64) (int64, error) {
	if pid <= 0 {
		return 0, os.ErrInvalid
	}
	rows, err := engineProcessTable()
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if row.pid == pid {
			return row.parent, nil
		}
	}
	return 0, os.ErrNotExist
}
