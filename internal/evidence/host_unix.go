//go:build !windows

package evidence

import "inferyard/internal/hostlock"

func HostStatePath() (string, error) { return hostlock.ResolveDefaultStatePath() }
