//go:build !windows

package remotenode

import "os"

func currentUID() int {
	return os.Getuid()
}

func startWindowsBackgroundAgent(_ string, _ []string) (int, error) {
	return 0, nil
}
