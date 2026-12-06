//go:build !windows && !darwin

package core

func readOSDownloadProxy() string {
	return ""
}
