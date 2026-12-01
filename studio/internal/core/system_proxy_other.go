//go:build !windows

package core

func readOSDownloadProxy() string {
	return ""
}
