package evidence

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxSymlinkHops = 40

// JoinRaw joins base and rel without lexically collapsing ".." segments, so
// symlinks preceding ".." are evaluated in OS traversal order.
func JoinRaw(base, rel string) string {
	if rel == "" {
		return base
	}
	if filepath.IsAbs(rel) || base == "" {
		return rel
	}
	if strings.HasSuffix(base, "/") || (os.PathSeparator != '/' && strings.HasSuffix(base, string(os.PathSeparator))) {
		return base + rel
	}
	return base + string(os.PathSeparator) + rel
}

// AbsolutePreserveLinks mirrors Python Path(p).absolute(): prepends os.Getwd()
// for relative paths without resolving symlinks or lexically collapsing "..".
func AbsolutePreserveLinks(p string) (string, error) {
	if p == "" {
		return os.Getwd()
	}
	if filepath.IsAbs(p) {
		return p, nil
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
	return resolvePathMode(p, false)
}

// ResolvePathStrict mirrors Python Path(p).resolve(strict=True): resolves
// symlinks left-to-right before applying ".." and requires every traversed
// component to exist.
func ResolvePathStrict(p string) (string, error) {
	return resolvePathMode(p, true)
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
