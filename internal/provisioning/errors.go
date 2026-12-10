package provisioning

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
)

// PreparationError mirrors Python inferyard.provisioning.preparation_io.PreparationError.
type PreparationError struct {
	Reason  string
	Code    int
	Details map[string]any
	Err     error
}

// Error implements the error interface.
func (e *PreparationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason != "" {
		return e.Reason
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("preparation_error (code %d)", e.Code)
}

// Unwrap returns the wrapped underlying error, if any.
func (e *PreparationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// NewPrepError constructs a PreparationError with default exit code 2.
func NewPrepError(reason string, code int, details map[string]any) *PreparationError {
	if code == 0 {
		code = 2
	}
	return &PreparationError{Reason: reason, Code: code, Details: details}
}

// FailureDetails builds the credential-safe failure stage/cause details map.
func FailureDetails(stage, cause string) map[string]any {
	return map[string]any{
		"failure_stage": stage,
		"failure_cause": cause,
	}
}

// Result holds the structured CLI-compatible output of a provisioning command.
type Result struct {
	ExitCode     int
	Status       string
	Completeness string
	Limitations  []string
	Details      map[string]any
	Stderr       string
}

// ClassifyHTTPStatus maps an upstream HTTP status code to a fixed failure cause.
func ClassifyHTTPStatus(statusCode int) string {
	switch statusCode {
	case 401, 403:
		return "auth_required"
	case 404:
		return "not_found"
	case 429:
		return "rate_limited"
	default:
		return "upstream_http_error"
	}
}

// ClassifyNetError maps a Go network/HTTP error to a fixed failure cause matching classify_httpx_error.
func isContextCanceled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

func ClassifyNetError(err error) string {
	if err == nil {
		return "transfer_error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "network_timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "network_timeout"
		}
		return "connection_error"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return "connection_error"
	}
	return "transfer_error"
}

// ClassifyOSError maps an OS/filesystem error to a fixed failure cause matching classify_os_error.
func ClassifyOSError(err error) string {
	if err == nil {
		return "io_error"
	}
	if errors.Is(err, syscall.ENOSPC) {
		return "disk_full"
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return "permission_denied"
	}
	return "io_error"
}

// PlatformPair represents a normalized (system, arch) tuple like ("Darwin", "arm64").
type PlatformPair struct {
	System string
	Arch   string
}

// NativePlatform returns the normalized current platform matching Python native_platform().
func NativePlatform() PlatformPair {
	sys := runtime.GOOS
	switch runtime.GOOS {
	case "darwin":
		sys = "Darwin"
	case "linux":
		sys = "Linux"
	case "windows":
		sys = "Windows"
	}
	arch := runtime.GOARCH
	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	}
	return PlatformPair{System: sys, Arch: arch}
}

// RequirePlatform verifies the current host platform is in allowed, else returns unsupported_platform.
func RequirePlatform(allowed ...PlatformPair) (PlatformPair, error) {
	cur := NativePlatform()
	for _, item := range allowed {
		if cur == item {
			return cur, nil
		}
	}
	return cur, NewPrepError("unsupported_platform", 2, nil)
}
