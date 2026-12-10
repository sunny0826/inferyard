//go:build windows

package provisioning

import (
	"context"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	psCreateNewProcessGroup   = 0x00000200
	psCreateNoWindow          = 0x08000000
	psFileAttributeReparsePt  = 0x0400
)

type psFileFingerprint struct {
	ino     uint64
	mtimeNS int64
	size    int64
}

func psConfigureProcGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= psCreateNewProcessGroup | psCreateNoWindow
}

func psApplyNoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= psCreateNoWindow
}

func psPGIDAlive(_ int) bool { return false }

func psTerminateProcessGroup(cmd *exec.Cmd, _ int) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tk := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	psApplyNoWindow(tk)
	_ = tk.Run()
	_ = cmd.Process.Kill()
}

func psIsLinkedPath(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if attr, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return attr.FileAttributes&psFileAttributeReparsePt != 0
	}
	return false
}

func psStatDeviceID(path string) (uint64, bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, false
	}
	vol := strings.ToUpper(filepath.VolumeName(abs))
	if vol == "" {
		return 0, false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(vol))
	return h.Sum64(), true
}

func psStatFingerprint(path string) (psFileFingerprint, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return psFileFingerprint{}, false
	}
	return psFileFingerprint{
		mtimeNS: info.ModTime().UnixNano(),
		size:    info.Size(),
	}, true
}

func psCurrentMacOSVersion(_ context.Context) string { return "" }

func psSetConfigEnv(env map[string]string, configDir string) {
	env["APPDATA"] = configDir
}

func psFileExecutable(info os.FileInfo, _ string) bool {
	return info != nil && info.Mode().IsRegular()
}

func psPIDAlive(_ int) bool { return false }

func psIsWindowsRuntime() bool { return true }
