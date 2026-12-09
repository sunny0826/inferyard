//go:build windows

package remotenode

import (
	"os/exec"
	"strconv"
)

func configureDownloadWorkerCmd(_ *exec.Cmd) {}

func stopDownloadWorker(cmd *exec.Cmd, _ <-chan struct{}) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
	_ = cmd.Process.Kill()
}
