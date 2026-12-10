package inferyard

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

type ExitStatus string

const (
	Complete   ExitStatus = "complete"
	Blocked    ExitStatus = "blocked"
	Incomplete ExitStatus = "incomplete"
	Error      ExitStatus = "error"
	Cancelled  ExitStatus = "cancelled"
	Unknown    ExitStatus = "unknown"
)

const (
	ExitComplete   = 0
	ExitBlocked    = 2
	ExitIncomplete = 3
	ExitToolError  = 4
	ExitCancelled  = 130
)

func MapExitCode(code int) ExitStatus {
	switch code {
	case ExitComplete:
		return Complete
	case ExitBlocked:
		return Blocked
	case ExitIncomplete:
		return Incomplete
	case ExitToolError:
		return Error
	case ExitCancelled:
		return Cancelled
	default:
		return Unknown
	}
}

func ParseVersion(data []byte) (string, string, error) {
	fields := strings.Fields(string(data))
	if len(fields) < 2 || len(fields) > 3 || fields[0] != "inferyard" {
		return "", "", errors.New("invalid inferyard version output")
	}
	if len(fields) == 2 {
		return fields[1], "", nil
	}
	if !strings.HasPrefix(fields[2], "source=") {
		return "", "", errors.New("invalid inferyard version output")
	}
	source := strings.TrimPrefix(fields[2], "source=")
	if source != "checkout" && source != "release" {
		return "", "", errors.New("invalid inferyard version output")
	}
	return fields[1], source, nil
}

type Client struct {
	Path        string
	Dir         string
	Env         []string
	GracePeriod time.Duration
}
type Execution struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	Status   ExitStatus
}

func (c Client) Exec(ctx context.Context, args ...string) (Execution, error) {
	return c.run(ctx, nil, args...)
}

func (c Client) ExecStream(ctx context.Context, onStderrLine func(string), args ...string) (Execution, error) {
	return c.run(ctx, onStderrLine, args...)
}

func (c Client) buildEnv(ctx context.Context, hasEvent bool) []string {
	extraPaths, ctxEnv := PrependedPaths(ctx), EnvOverrides(ctx)
	if len(extraPaths) == 0 && len(ctxEnv) == 0 && !hasEvent && len(c.Env) == 0 {
		return nil
	}
	env := os.Environ()
	if len(extraPaths) > 0 {
		env = MergePrependedPath(env, extraPaths)
	}
	if len(ctxEnv) > 0 {
		env = MergeEnvOverrides(env, ctxEnv)
	}
	env = MergeEnvOverrides(env, c.Env)
	if hasEvent {
		env = setEnvKey(env, StderrEventsEnv, "1")
	}
	return env
}

func attachStderrCapture(cmd *exec.Cmd, stderr *bytes.Buffer, onStderrLine func(string), onEvent func(LiveEvent)) func() {
	if onStderrLine == nil && onEvent == nil {
		cmd.Stderr = stderr
		return func() {}
	}
	pr, pw := io.Pipe()
	cmd.Stderr = pw
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		reader := bufio.NewReaderSize(pr, 64*1024)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				dispatchStderrLine(line, stderr, onStderrLine, onEvent)
			}
			if readErr != nil {
				break
			}
		}
		_, _ = io.Copy(io.Discard, pr)
		_ = pr.Close()
	}()
	return func() {
		_ = pw.Close()
		<-scanDone
	}
}

func dispatchStderrLine(line []byte, stderr *bytes.Buffer, onStderrLine func(string), onEvent func(LiveEvent)) {
	if isControl, ev, ok := parseStderrControlLine(line); isControl {
		if ok && onEvent != nil {
			onEvent(ev)
		}
		return
	}
	_, _ = stderr.Write(line)
	if onStderrLine != nil {
		onStderrLine(strings.TrimRight(string(line), "\r\n"))
	}
}

func waitCommandWithGrace(ctx context.Context, cmd *exec.Cmd, proc *processHandle, grace time.Duration) (error, error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case waitErr := <-done:
		return waitErr, nil
	case <-ctx.Done():
		select {
		case waitErr := <-done:
			return waitErr, nil
		default:
			cancelErr := ctx.Err()
			interruptProcess(cmd)
			timer := time.NewTimer(effectiveDrainGrace(ctx, grace))
			defer timer.Stop()
			select {
			case waitErr := <-done:
				return waitErr, cancelErr
			case <-timer.C:
				proc.kill(cmd)
				return <-done, cancelErr
			}
		}
	}
}

func (c Client) run(ctx context.Context, onStderrLine func(string), args ...string) (Execution, error) {
	out := Execution{ExitCode: -1, Status: Unknown}
	if err := ctx.Err(); err != nil {
		out.Status = Cancelled
		return out, err
	}
	path := c.Path
	if path == "" {
		path = "inferyard"
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = c.Dir
	prepareProcess(cmd)
	onEvent := EventHandlerFrom(ctx)
	if env := c.buildEnv(ctx, onEvent != nil); env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	closeStderr := attachStderrCapture(cmd, &stderr, onStderrLine, onEvent)
	if err := cmd.Start(); err != nil {
		closeStderr()
		return out, err
	}
	proc := attachProcess(cmd)
	defer proc.close()
	waitErr, cancelErr := waitCommandWithGrace(ctx, cmd, proc, c.GracePeriod)
	closeStderr()
	out.Stdout, out.Stderr = stdout.Bytes(), stripStderrControlBytes(stderr.Bytes())
	out.ExitCode = cmd.ProcessState.ExitCode()
	out.Status = MapExitCode(out.ExitCode)
	if cancelErr != nil {
		out.Status = Cancelled
		return out, cancelErr
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return out, nil
	}
	return out, waitErr
}
