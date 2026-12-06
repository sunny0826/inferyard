//go:build darwin

package core

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const darwinScutilProxyCacheTTL = 5 * time.Second

var (
	darwinScutilProxyMu    sync.Mutex
	darwinScutilProxyValue osDownloadProxyConfig
	darwinScutilProxyUntil time.Time
)

func readOSDownloadProxy() osDownloadProxyConfig {
	nowTime := time.Now()
	darwinScutilProxyMu.Lock()
	if !darwinScutilProxyUntil.IsZero() && nowTime.Before(darwinScutilProxyUntil) {
		cached := darwinScutilProxyValue
		darwinScutilProxyMu.Unlock()
		return cached
	}
	darwinScutilProxyMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	var val osDownloadProxyConfig
	if err == nil {
		val = parseDarwinScutilProxy(string(out))
	}

	darwinScutilProxyMu.Lock()
	darwinScutilProxyValue = val
	darwinScutilProxyUntil = time.Now().Add(darwinScutilProxyCacheTTL)
	darwinScutilProxyMu.Unlock()
	return val
}
