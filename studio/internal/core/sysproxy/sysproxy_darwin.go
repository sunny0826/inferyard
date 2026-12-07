//go:build darwin

package sysproxy

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const darwinScutilProxyCacheTTL = 5 * time.Second

var (
	darwinScutilProxyMu    sync.Mutex
	darwinScutilProxyValue Config
	darwinScutilProxyUntil time.Time
)

func readOSDownloadProxy() Config {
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
	var val Config
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output(); err == nil {
		val = ParseDarwinScutilProxy(string(out))
	}
	darwinScutilProxyMu.Lock()
	darwinScutilProxyValue, darwinScutilProxyUntil = val, time.Now().Add(darwinScutilProxyCacheTTL)
	darwinScutilProxyMu.Unlock()
	return val
}
