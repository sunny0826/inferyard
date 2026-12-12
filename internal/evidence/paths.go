package evidence

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const maxSymlinkHops = 40

// JoinRaw joins base and rel without lexically collapsing ".." segments, so
// symlinks preceding ".." are evaluated in OS traversal order. On Windows it
// preserves drive-rooted ("\foo") and drive-relative ("C:foo") semantics.
func JoinRaw(base, rel string) string {
	return joinRawForOS(runtime.GOOS, base, rel)
}

func joinRawForOS(goos, base, rel string) string {
	if rel == "" {
		return base
	}
	if goos == "windows" {
		return joinRawWindows(base, rel)
	}
	if strings.HasPrefix(rel, "/") || base == "" {
		return rel
	}
	if strings.HasSuffix(base, "/") {
		return base + rel
	}
	return base + "/" + rel
}

func windowsVolume(p string) string {
	if runtime.GOOS == "windows" {
		return filepath.VolumeName(p)
	}
	return parseWindowsVolume(p)
}

func parseWindowsVolume(p string) string {
	if len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':' {
		return p[:2]
	}
	if len(p) < 2 || !isWinSep(p[0]) {
		return ""
	}
	// Device prefixes: \\?\ , \\.\ , \??\
	if hasWinDevicePrefix(p) {
		if len(p) == 3 {
			return p
		}
		if hasWinPathPrefixFold(p[4:], "UNC") {
			if end := parseWinUNCEnd(p, 8); end > 0 {
				return p[:end]
			}
			return p
		}
		if end := nextWinSegmentEnd(p, 4); end > 4 {
			return p[:end]
		}
		return p
	}
	// Standard UNC: \\server\share
	if isWinSep(p[1]) && len(p) >= 5 && !isWinSep(p[2]) {
		if end := parseWinUNCEnd(p, 2); end > 0 {
			return p[:end]
		}
	}
	return ""
}

func hasWinDevicePrefix(p string) bool {
	if len(p) < 3 {
		return false
	}
	isDev := (isWinSep(p[0]) && isWinSep(p[1]) && (p[2] == '.' || p[2] == '?')) ||
		(isWinSep(p[0]) && p[1] == '?' && p[2] == '?')
	if !isDev {
		return false
	}
	return len(p) == 3 || isWinSep(p[3])
}

func hasWinPathPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return false
	}
	return len(s) == len(prefix) || isWinSep(s[len(prefix)])
}

func nextWinSegmentEnd(p string, start int) int {
	if start >= len(p) {
		return start
	}
	i := start
	for i < len(p) && !isWinSep(p[i]) {
		i++
	}
	return i
}

func parseWinUNCEnd(p string, start int) int {
	if start >= len(p) || isWinSep(p[start]) {
		return 0
	}
	hostEnd := nextWinSegmentEnd(p, start)
	if hostEnd == start || hostEnd+1 >= len(p) || !isWinSep(p[hostEnd]) {
		return 0
	}
	shareStart := hostEnd + 1
	if isWinSep(p[shareStart]) {
		return 0
	}
	shareEnd := nextWinSegmentEnd(p, shareStart)
	if shareEnd == shareStart {
		return 0
	}
	return shareEnd
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWinSep(b byte) bool {
	return b == '\\' || b == '/'
}

func joinRawWindows(base, rel string) string {
	relVol := windowsVolume(rel)
	if relVol != "" {
		rest := rel[len(relVol):]
		// Full drive-absolute (C:\...) or UNC (\\server\share...) replaces base.
		if (len(rest) > 0 && isWinSep(rest[0])) || len(relVol) > 2 {
			return rel
		}
		// Drive-relative (e.g. C:sub\file): join to base only when same drive.
		baseVol := windowsVolume(base)
		if strings.EqualFold(baseVol, relVol) {
			if rest == "" {
				return base
			}
			if strings.HasSuffix(base, `\`) || strings.HasSuffix(base, "/") {
				return base + rest
			}
			return base + `\` + rest
		}
		return rel
	}
	// Rooted without drive letter (e.g. \configs\candidate.toml): inherit base's volume only.
	if isWinSep(rel[0]) && !(len(rel) >= 2 && isWinSep(rel[1])) {
		if baseVol := windowsVolume(base); baseVol != "" {
			return baseVol + rel
		}
		return rel
	}
	if base == "" {
		return rel
	}
	if strings.HasSuffix(base, `\`) || strings.HasSuffix(base, "/") {
		return base + rel
	}
	return base + `\` + rel
}

// AbsolutePreserveLinks mirrors Python Path(p).absolute(): prepends os.Getwd()
// (or drive CWD on Windows) without resolving symlinks or lexically collapsing "..".
func AbsolutePreserveLinks(p string) (string, error) {
	if p == "" {
		return os.Getwd()
	}
	if filepath.IsAbs(p) {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		if vol := windowsVolume(p); len(vol) == 2 && (len(p) == 2 || !isWinSep(p[2])) {
			driveCWD, err := filepath.Abs(vol + ".")
			if err != nil {
				return "", err
			}
			return joinRawWindows(driveCWD, p), nil
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return JoinRaw(cwd, p), nil
}

// ResolvePath mirrors Python Path(p).resolve(strict=False): resolves symlinks
// left-to-right before applying ".." and tolerates non-existent trailing segments.
func ResolvePath(p string) (string, error) {
	return withOnDiskNames(resolvePathMode(p, false))
}

// ResolvePathStrict mirrors Python Path(p).resolve(strict=True): resolves
// symlinks left-to-right before applying ".." and requires every traversed
// component to exist.
func ResolvePathStrict(p string) (string, error) {
	return withOnDiskNames(resolvePathMode(p, true))
}

func resolvePathMode(p string, strict bool) (string, error) {
	if p == "" {
		if strict {
			return "", errors.New("empty path")
		}
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		p = cwd
	}
	raw, err := AbsolutePreserveLinks(p)
	if err != nil {
		return "", err
	}
	resolved, queue := splitRootAndSegments(raw)
	hops := 0
	for len(queue) > 0 {
		seg := queue[0]
		queue = queue[1:]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if strict {
				if _, err := os.Lstat(resolved); err != nil {
					return "", err
				}
			}
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, seg)
		info, err := os.Lstat(next)
		if err != nil {
			if strict {
				return "", err
			}
			resolved = next
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			resolved = next
			continue
		}
		hops++
		if hops > maxSymlinkHops {
			return "", fmt.Errorf("too many levels of symbolic links: %s", p)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			tRoot, tSegs := splitRootAndSegments(target)
			resolved = tRoot
			queue = append(tSegs, queue...)
		} else if runtime.GOOS == "windows" && len(target) > 0 && isWinSep(target[0]) {
			_, tSegs := splitRootAndSegments(target)
			resolved = filepath.VolumeName(resolved) + string(os.PathSeparator)
			queue = append(tSegs, queue...)
		} else {
			_, tSegs := splitRootAndSegments(target)
			queue = append(tSegs, queue...)
		}
	}
	if strict {
		if _, err := os.Lstat(resolved); err != nil {
			return "", err
		}
	}
	return filepath.Clean(resolved), nil
}

func splitRootAndSegments(raw string) (string, []string) {
	vol := filepath.VolumeName(raw)
	rest := raw[len(vol):]
	root := vol
	if len(rest) > 0 && os.IsPathSeparator(rest[0]) {
		root = vol + string(os.PathSeparator)
		for len(rest) > 0 && os.IsPathSeparator(rest[0]) {
			rest = rest[1:]
		}
	}
	var segs []string
	start := 0
	for i := 0; i < len(rest); i++ {
		if os.IsPathSeparator(rest[i]) {
			if i > start {
				segs = append(segs, rest[start:i])
			}
			start = i + 1
		}
	}
	if start < len(rest) {
		segs = append(segs, rest[start:])
	}
	return root, segs
}
