//go:build windows

package matrix

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

type detachedChild struct {
	pid      int
	mu       sync.Mutex
	exited   bool
	exitCode int
}

func (c *detachedChild) PID() int { return c.pid }

func (c *detachedChild) Poll() (bool, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exited, c.exitCode
}

func spawnDetachedMatrix(argv []string, logFile *os.File, token string) (SpawnedProcess, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = append(os.Environ(), StartTokenEnv+"="+token, "INFERYARD_NO_DAEMON=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := &detachedChild{pid: cmd.Process.Pid}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		child.mu.Lock()
		child.exited = true
		child.exitCode = code
		child.mu.Unlock()
	}()
	return child, nil
}
