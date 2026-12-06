//go:build !windows && !darwin

package core

func readOSDownloadProxy() osDownloadProxyConfig {
	return osDownloadProxyConfig{}
}
