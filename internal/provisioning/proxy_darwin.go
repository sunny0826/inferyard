//go:build darwin

package provisioning

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const darwinScutilCacheTTL = 5 * time.Second

var (
	darwinScutilMu          sync.Mutex
	darwinScutilCachedRaw   string
	darwinScutilCachedUntil time.Time
)

func queryDarwinScutilProxy() string {
	now := time.Now()
	darwinScutilMu.Lock()
	if now.Before(darwinScutilCachedUntil) {
		raw := darwinScutilCachedRaw
		darwinScutilMu.Unlock()
		return raw
	}
	darwinScutilMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy")
	cmd.Stdin = nil
	out, err := cmd.Output()
	raw := ""
	if err == nil {
		raw = string(out)
	}

	darwinScutilMu.Lock()
	darwinScutilCachedRaw = raw
	darwinScutilCachedUntil = time.Now().Add(darwinScutilCacheTTL)
	darwinScutilMu.Unlock()
	return raw
}

func readOSProxyConfig() (string, []string, bool) {
	origin, bypass := parseDarwinScutilProxy(queryDarwinScutilProxy())
	if origin == "" {
		return "", nil, true
	}
	return origin, bypass, true
}
