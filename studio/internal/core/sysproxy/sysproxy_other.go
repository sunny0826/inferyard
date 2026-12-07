//go:build !windows && !darwin

package sysproxy

func readOSDownloadProxy() Config {
	return Config{}
}
