//go:build windows

package core

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type fileInodeKey struct {
	dev uint64
	ino uint64
}

func DiskFreeBytesForPath(string) *int64 { return nil }

func fileInodeLinks(path string, _ os.FileInfo) (fileInodeKey, uint64, bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return fileInodeKey{}, 1, false
	}
	h, err := syscall.CreateFile(p, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fileInodeKey{}, 1, false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var bhfi syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &bhfi); err != nil || bhfi.NumberOfLinks == 0 {
		return fileInodeKey{}, 1, false
	}
	ino := (uint64(bhfi.FileIndexHigh) << 32) | uint64(bhfi.FileIndexLow)
	return fileInodeKey{dev: uint64(bhfi.VolumeSerialNumber), ino: ino}, uint64(bhfi.NumberOfLinks), true
}

var (
	ownerKernel = syscall.NewLazyDLL("kernel32.dll")
	ownerLock   = ownerKernel.NewProc("LockFileEx")
	ownerUnlock = ownerKernel.NewProc("UnlockFileEx")
)

func lockOwnerFile(f *os.File) error {
	var overlap syscall.Overlapped
	if result, _, err := ownerLock.Call(f.Fd(), 2, 0, 1, 0, uintptr(unsafe.Pointer(&overlap))); result == 0 {
		return err
	}
	return nil
}

func unlockOwnerFile(f *os.File) {
	var overlap syscall.Overlapped
	ownerUnlock.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlap)))
}

const (
	windowsCreateNewProcessGroup = 0x00000200
	windowsCreateNoWindow        = 0x08000000
	windowsDetachedFlags         = windowsCreateNewProcessGroup | windowsCreateNoWindow
	internetSettingsRegPath      = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
)

func isolateEngineProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windowsDetachedFlags}
	return nil
}

func configureSubprocessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 3 * time.Second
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
			rows = append(rows, engineProcessRow{pid: int64(entry.ProcessID), parent: int64(entry.ParentProcessID)})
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

func readEngineProcessGroup(int64) (int64, error) { return 0, os.ErrInvalid }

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

func processStartTicks(pid int64) (int64, error) {
	if pid <= 0 || pid > 1<<32-1 {
		return 0, os.ErrNotExist
	}
	handle, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.Errno(87)) {
			return 0, os.ErrNotExist
		}
		return 0, err
	}
	defer syscall.CloseHandle(handle)
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	if exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return 0, os.ErrNotExist
	}
	return int64(uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)), nil
}

func readOSDownloadProxy() osDownloadProxyConfig {
	subkey, err := syscall.UTF16PtrFromString(internetSettingsRegPath)
	if err != nil {
		return osDownloadProxyConfig{}
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subkey, 0, syscall.KEY_QUERY_VALUE, &key); err != nil {
		return osDownloadProxyConfig{}
	}
	defer syscall.RegCloseKey(key)
	if !regQueryProxyEnabled(key) {
		return osDownloadProxyConfig{}
	}
	if server := regQueryStringValue(key, "ProxyServer"); server != "" {
		return osDownloadProxyConfig{Origin: parseWindowsProxyServer(server)}
	}
	return osDownloadProxyConfig{}
}

func regQueryProxyEnabled(key syscall.Handle) bool {
	namePtr, err := syscall.UTF16PtrFromString("ProxyEnable")
	if err != nil {
		return false
	}
	var valType uint32
	var buf [64]byte
	bufLen := uint32(len(buf))
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, &buf[0], &bufLen); err != nil || bufLen == 0 {
		return false
	}
	if valType == syscall.REG_DWORD && bufLen >= 4 {
		return binary.LittleEndian.Uint32(buf[:4]) != 0
	}
	if (valType == syscall.REG_SZ || valType == syscall.REG_EXPAND_SZ) && bufLen >= 2 {
		n, convErr := strconv.Atoi(strings.TrimSpace(decodeUTF16LE(buf[:bufLen])))
		return convErr == nil && n != 0
	}
	return false
}

func regQueryStringValue(key syscall.Handle, name string) string {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var valType, bufLen uint32
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, nil, &bufLen); err != nil {
		return ""
	}
	if (valType != syscall.REG_SZ && valType != syscall.REG_EXPAND_SZ) || bufLen < 2 || bufLen > 8192 {
		return ""
	}
	buf := make([]byte, bufLen)
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, &buf[0], &bufLen); err != nil || bufLen < 2 {
		return ""
	}
	return decodeUTF16LE(buf[:bufLen])
}

func decodeUTF16LE(raw []byte) string {
	count := len(raw) / 2
	u16 := make([]uint16, count)
	for i := range count {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return syscall.UTF16ToString(u16)
}

func inspectPlatformInstallTarget(exePath string) updateInstallTarget {
	return inspectWritableDirInstallTarget(exePath)
}

func applyPlatformUpdate(_ context.Context, plan platformApplyPlan) error {
	installDir, err := requireWritableInstallDir(plan)
	if err != nil {
		return err
	}
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		return newUpdateErr("update_apply_failed", "core.update.err.windows_powershell_missing", err)
	}
	scriptFile, err := os.CreateTemp("", "inferyard-studio-update-*.ps1")
	if err != nil {
		return newUpdateErr("update_apply_failed", "core.update.err.windows_script_create_failed", err)
	}
	scriptPath := scriptFile.Name()
	if _, err := scriptFile.WriteString(windowsUpdateScriptContent()); err != nil {
		_ = scriptFile.Close()
		_ = os.Remove(scriptPath)
		return newUpdateErr("update_apply_failed", "core.update.err.windows_script_write_failed", err)
	}
	if err := scriptFile.Close(); err != nil {
		_ = os.Remove(scriptPath)
		return newUpdateErr("update_apply_failed", "core.update.err.windows_script_close_failed", err)
	}

	launchExe := plan.ExePath
	if plan.SkipRelaunch {
		launchExe = ""
	}
	if plan.PreserveDir != nil {
		plan.PreserveDir()
	}
	cmd := exec.Command(
		psPath, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass",
		"-File", scriptPath, "-TargetPid", strconv.Itoa(os.Getpid()), "-InstallerPath", plan.ArtifactPath,
		"-InstallDir", installDir, "-StagingDir", plan.StagingDir, "-LaunchExe", launchExe,
		"-ErrorRecordPath", plan.ErrorRecordPath, "-TargetVersion", plan.TargetVersion, "-ReleaseURL", plan.ReleaseURL,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windowsDetachedFlags}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(scriptPath)
		return newUpdateErr("update_apply_failed", "core.update.err.windows_installer_launch_failed", err)
	}
	if plan.Shutdown != nil {
		_ = plan.Shutdown()
	}
	if plan.RequestQuit != nil {
		plan.RequestQuit()
	}
	return nil
}
