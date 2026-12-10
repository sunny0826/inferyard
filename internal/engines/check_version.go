package engines

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"inferyard/internal/evidence"
)

type versionOutput struct {
	stdout string
	stderr string
}

type versionCacheKey struct {
	resolved string
	parent   string
	dev      uint64
	ino      uint64
	size     int64
	mtimeNS  int64
	pattern  string
}

var (
	versionCacheMu    sync.Mutex
	versionCacheOrder []versionCacheKey
	versionCacheMap   = map[versionCacheKey]versionOutput{}
)

func queryVersion(ctx context.Context, engine string, pattern *regexp.Regexp, env legacyEnv) (versionOutput, error) {
	var cacheKey versionCacheKey
	hasCacheKey := false
	if env.useVersionCache {
		if dev, ino, size, mtimeNS, ok := statVersionCacheMeta(engine); ok {
			if resExe, err1 := evidence.ResolvePathStrict(engine); err1 == nil {
				if resParent, err2 := evidence.ResolvePathStrict(filepath.Dir(engine)); err2 == nil {
					cacheKey = versionCacheKey{
						resolved: resExe, parent: resParent,
						dev: dev, ino: ino, size: size, mtimeNS: mtimeNS,
						pattern: pattern.String(),
					}
					hasCacheKey = true
					versionCacheMu.Lock()
					cached, found := versionCacheMap[cacheKey]
					versionCacheMu.Unlock()
					if found {
						return cached, nil
					}
				}
			}
		}
	}
	out, err := env.runVersion(ctx, engine, env.versionTimeout)
	if err != nil {
		return versionOutput{}, err
	}
	if !pattern.MatchString(out.stdout + out.stderr) {
		return versionOutput{}, &preparationError{
			reason: "unsupported_engine_build_requires_adapter_validation",
			code:   2,
		}
	}
	if hasCacheKey {
		storeVersionCache(cacheKey, out)
	}
	return out, nil
}

func storeVersionCache(key versionCacheKey, val versionOutput) {
	versionCacheMu.Lock()
	defer versionCacheMu.Unlock()
	if _, exists := versionCacheMap[key]; exists {
		for i, k := range versionCacheOrder {
			if k == key {
				versionCacheOrder = append(versionCacheOrder[:i], versionCacheOrder[i+1:]...)
				break
			}
		}
	}
	versionCacheMap[key] = val
	versionCacheOrder = append(versionCacheOrder, key)
	for len(versionCacheOrder) > 16 {
		evict := versionCacheOrder[0]
		versionCacheOrder = versionCacheOrder[1:]
		delete(versionCacheMap, evict)
	}
}

func runEngineVersionSubprocess(ctx context.Context, engine string, timeout time.Duration) (versionOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, engine, "--version")
	cmd.Dir = filepath.Dir(engine)
	cmd.WaitDelay = 200 * time.Millisecond
	applyNoWindow(cmd)
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return versionOutput{}, ctx.Err()
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			details := map[string]any{"exit_code": nil, "timed_out": true}
			if tail := sanitizeStderrTail(stderrBuf.Bytes(), 512); tail != "" {
				details["stderr_tail"] = tail
			}
			return versionOutput{}, &preparationError{
				reason:  "engine_version_query_failed",
				code:    4,
				details: details,
			}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			details := map[string]any{"exit_code": exitErr.ExitCode()}
			if tail := sanitizeStderrTail(stderrBuf.Bytes(), 512); tail != "" {
				details["stderr_tail"] = tail
			}
			return versionOutput{}, &preparationError{
				reason:  "engine_version_query_failed",
				code:    4,
				details: details,
			}
		}
		return versionOutput{}, err
	}
	return versionOutput{
		stdout: strings.ToValidUTF8(stdoutBuf.String(), "\ufffd"),
		stderr: strings.ToValidUTF8(stderrBuf.String(), "\ufffd"),
	}, nil
}

func reportedVersionLine(ver versionOutput) any {
	for _, raw := range []string{ver.stdout, ver.stderr} {
		norm := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
		for _, line := range strings.Split(norm, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				return trimmed
			}
		}
	}
	return nil
}

func resolveLlamaServerRelease(ver versionOutput) (string, error) {
	if versionPatternRe.MatchString(ver.stdout + ver.stderr) {
		return Release, nil
	}
	text := ver.stdout + "\n" + ver.stderr
	if m := prismReleaseRe.FindStringSubmatch(text); m != nil {
		return m[1], nil
	}
	if m := upstreamVersionRe.FindStringSubmatch(text); m != nil {
		return "b" + m[1] + "-" + m[2], nil
	}
	if m := buildCommitRe.FindStringSubmatch(text); m != nil {
		return "b" + m[1] + "-" + m[2], nil
	}
	if m := buildTagRe.FindStringSubmatch(text); m != nil {
		return m[1], nil
	}
	return "", &preparationError{
		reason: "unsupported_engine_build_requires_adapter_validation",
		code:   2,
	}
}
