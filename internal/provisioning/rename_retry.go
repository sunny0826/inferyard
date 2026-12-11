package provisioning

import (
	"os"
	"time"
)

var (
	renameRetryDelays = []time.Duration{
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
		time.Second,
	}

	renamePathFn           = os.Rename
	lstatPathFn            = os.Lstat
	retrySleepFn           = time.Sleep
	isTransientRenameErrFn = isWindowsTransientRenameErr
)

// renamePathWithRetry renames oldPath to newPath, retrying transient Windows
// sharing/access-denied errors (e.g., Defender or kernel teardown briefly
// locking a freshly executed engine binary or CUDA DLL inside a staged dir).
func renamePathWithRetry(oldPath, newPath string, noOverwrite bool) error {
	var err error
	for attempt := 0; ; attempt++ {
		err = renamePathFn(oldPath, newPath)
		if err == nil {
			return nil
		}
		if noOverwrite {
			if _, statErr := lstatPathFn(newPath); statErr == nil {
				return os.ErrExist
			}
		}
		if !isTransientRenameErrFn(err) || attempt >= len(renameRetryDelays) {
			return err
		}
		retrySleepFn(renameRetryDelays[attempt])
	}
}
