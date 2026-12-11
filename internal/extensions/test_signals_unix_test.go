//go:build unix

package extensions

import (
	"os/signal"
	"syscall"
)

func ignoreTerminateSignals() {
	signal.Ignore(syscall.SIGTERM)
}
