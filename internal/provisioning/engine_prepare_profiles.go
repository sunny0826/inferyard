package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	pinnedWinRelease        = "prism-b10743-adfffbe"
	pinnedWinBaseURL        = "https://github.com/PrismML-Eng/llama.cpp/releases/download/" + pinnedWinRelease + "/"
	pinnedWinVersionPattern = `\b10743\b.*\badfffbe(?:41)?\b`
)

var (
	pinnedWinArchives = map[string]struct {
		name   string
		bytes  int64
		sha256 string
	}{
		"cpu":     {"llama-" + pinnedWinRelease + "-bin-win-cpu-x64.zip", 19441568, "d0b3016c9cc4bc1385de68be034adee570277ba952dd94292ba3888b7f18cc44"},
		"cuda":    {"llama-" + pinnedWinRelease + "-bin-win-cuda-12.4-x64.zip", 257322810, "1b849f713bee42fda258de83770cd422e8f48dd631ce370eb0641f6458c69d87"},
		"runtime": {"cudart-llama-bin-win-cuda-12.4-x64.zip", 391443627, "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6"},
	}
	supportedRuntimeProfiles = map[string]string{
		pinnedWinRelease + "-win-cpu-x64":       "cpu",
		pinnedWinRelease + "-win-cuda-12.4-x64": "cuda",
	}

	// Package-level hooks for deterministic unit tests across macOS/Linux/Windows.
	loadProfileFn  = loadRuntimeProfile
	queryVersionFn = queryEngineVersion
)

type runtimeProfileArchive struct {
	role, name, sourceURL, sha256 string
	bytes                         int64
}

type runtimeProfileMember struct {
	role, path, sha256 string
	bytes              int64
}

type loadedRuntimeProfile struct {
	raw                    map[string]any
	profile, mode          string
	engineRelease          string
	engineBinary           string
	runtimeLibraryManifest string
	versionPattern         string
	versionTimeoutSeconds  int64
	archives               []runtimeProfileArchive
	members                []runtimeProfileMember
	libraries              map[string]string
}

func runtimeProfileHeader(name string) (map[string]any, []runtimeProfileArchive, error) {
	mode, ok := supportedRuntimeProfiles[name]
	if !ok {
		return nil, nil, NewPrepError("unsupported_runtime_profile", 2, nil)
	}
	pairs := [][2]string{{mode, "engine"}}
	if mode == "cuda" {
		pairs = append(pairs, [2]string{"runtime", "runtime"})
	}
	archivesAny := make([]any, 0, len(pairs))
	archives := make([]runtimeProfileArchive, 0, len(pairs))
	for _, p := range pairs {
		spec := pinnedWinArchives[p[0]]
		archives = append(archives, runtimeProfileArchive{
			role: p[1], name: spec.name, sourceURL: pinnedWinBaseURL + spec.name,
			bytes: spec.bytes, sha256: spec.sha256,
		})
		archivesAny = append(archivesAny, map[string]any{
			"role": p[1], "name": spec.name, "source_url": pinnedWinBaseURL + spec.name,
			"bytes": spec.bytes, "sha256": spec.sha256,
		})
	}
	return map[string]any{
		"kind": "community_runtime_profile.v1", "schema_version": int64(evidence.SchemaVersion),
		"profile": name, "platform": "Windows", "architecture": "x64", "mode": mode,
		"engine_release": pinnedWinRelease, "archives": archivesAny,
		"version_pattern": pinnedWinVersionPattern, "version_timeout_seconds": int64(10),
	}, archives, nil
}

func profileOutputFiles(members []runtimeProfileMember) (string, string, map[string]string, map[string]runtimeProfileMember, error) {
	var servers []runtimeProfileMember
	for _, m := range members {
		if m.role == "engine" && path.Base(m.path) == "llama-server.exe" {
			servers = append(servers, m)
		}
	}
	if len(servers) != 1 {
		return "", "", nil, nil, NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	server := "engine/" + servers[0].path
	parent := path.Dir(server)
	result, folded := map[string]runtimeProfileMember{}, map[string]string{}
	for _, m := range members {
		targets := []string{m.role + "/" + m.path}
		if m.role == "runtime" && strings.EqualFold(path.Ext(m.path), ".dll") {
			targets = append(targets, path.Join(parent, path.Base(m.path)))
		}
		for _, target := range targets {
			key := foldCase(target)
			if old, exists := folded[key]; exists && old != target {
				return "", "", nil, nil, NewPrepError("runtime_library_collision", 2, nil)
			}
			folded[key] = target
			if prev, exists := result[target]; exists && (prev.sha256 != m.sha256 || prev.bytes != m.bytes) {
				return "", "", nil, nil, NewPrepError("runtime_library_collision", 2, nil)
			}
			result[target] = m
		}
	}
	paths := make([]string, 0, len(result))
	for p := range result {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	libraries := map[string]string{}
	for _, p := range paths {
		if path.Dir(p) == parent && (p == server || strings.HasSuffix(strings.ToLower(p), ".dll")) {
			libraries[path.Base(p)] = result[p].sha256
		}
	}
	return server, path.Join(parent, "engine-sha256.json"), libraries, result, nil
}

func loadRuntimeProfile(name string) (*loadedRuntimeProfile, string, error) {
	header, archives, err := runtimeProfileHeader(name)
	if err != nil {
		return nil, "", err
	}
	raw, err := communityResourceBytes("profile/" + name + ".json")
	if err != nil || !utf8.Valid(raw) {
		return nil, "", NewPrepError("package_resource_invalid", 4, nil)
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, "", NewPrepError("package_resource_invalid", 4, nil)
	}
	prof, err := validateRuntimeProfileDoc(parsed, header, archives)
	if err != nil {
		return nil, "", NewPrepError("package_resource_invalid", 4, nil)
	}
	return prof, evidence.SHA256Bytes(raw), nil
}

func validateRuntimeProfileDoc(parsed any, header map[string]any, archives []runtimeProfileArchive) (*loadedRuntimeProfile, error) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil || len(obj) != len(header)+4 {
		return nil, errors.New("invalid profile object")
	}
	for k, want := range header {
		if got, exists := obj[k]; !exists || !profileExactValue(got, want) {
			return nil, errors.New("profile header mismatch")
		}
	}
	membersAny, ok := obj["members"].([]any)
	if !ok || len(membersAny) == 0 {
		return nil, errors.New("missing members")
	}
	allowedRoles := map[string]bool{}
	for _, a := range archives {
		allowedRoles[a.role] = true
	}
	type memberKey struct{ role, pathFold string }
	seen, seenRoles := map[memberKey]bool{}, map[string]bool{}
	members := make([]runtimeProfileMember, 0, len(membersAny))
	for _, item := range membersAny {
		m, ok := item.(map[string]any)
		if !ok || len(m) != 4 {
			return nil, errors.New("bad member")
		}
		role, okR := m["role"].(string)
		mPath, okP := m["path"].(string)
		sha, okS := m["sha256"].(string)
		size, okB := profileExactInt(m["bytes"])
		if !okR || !okP || !okS || !okB || !allowedRoles[role] || size < 0 || !engineSHA256RE.MatchString(sha) {
			return nil, errors.New("bad member field")
		}
		if _, err := SafeArchiveMember(mPath, false); err != nil {
			return nil, err
		}
		mk := memberKey{role: role, pathFold: foldCase(mPath)}
		if seen[mk] {
			return nil, errors.New("duplicate member")
		}
		seen[mk], seenRoles[role] = true, true
		members = append(members, runtimeProfileMember{role: role, path: mPath, bytes: size, sha256: sha})
	}
	if len(seenRoles) != len(allowedRoles) {
		return nil, errors.New("missing role")
	}
	server, manifest, libraries, _, err := profileOutputFiles(members)
	if err != nil {
		return nil, err
	}
	libsAny := make(map[string]any, len(libraries))
	for k, v := range libraries {
		libsAny[k] = v
	}
	if obj["engine_binary"] != server || obj["runtime_library_manifest"] != manifest || !profileExactValue(obj["libraries"], libsAny) {
		return nil, errors.New("profile outputs mismatch")
	}
	return &loadedRuntimeProfile{
		raw: obj, profile: header["profile"].(string), mode: header["mode"].(string),
		engineRelease: header["engine_release"].(string), engineBinary: server,
		runtimeLibraryManifest: manifest, versionPattern: header["version_pattern"].(string),
		versionTimeoutSeconds: header["version_timeout_seconds"].(int64),
		archives:              archives, members: members, libraries: libraries,
	}, nil
}

func profileExactInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		if s := string(n); !strings.ContainsAny(s, ".eE") {
			if bi, ok := new(big.Int).SetString(s, 10); ok && bi.IsInt64() {
				return bi.Int64(), true
			}
		}
	}
	return 0, false
}

func profileExactValue(got, want any) bool {
	if gi, okG := profileExactInt(got); okG {
		wi, okW := profileExactInt(want)
		return okW && gi == wi
	}
	if _, okW := profileExactInt(want); okW {
		return false
	}
	switch w := want.(type) {
	case nil:
		return got == nil
	case bool:
		g, ok := got.(bool)
		return ok && g == w
	case string:
		g, ok := got.(string)
		return ok && g == w
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !profileExactValue(g[i], w[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for k, wv := range w {
			if gv, exists := g[k]; !exists || !profileExactValue(gv, wv) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func verifyRuntimeFiles(root string, profile *loadedRuntimeProfile, metadata bool) error {
	_, manifest, _, expected, err := profileOutputFiles(profile.members)
	if err != nil {
		return err
	}
	actual := map[string]bool{}
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		if info, lErr := os.Lstat(p); lErr != nil || isLinkedInfo(info) {
			return NewPrepError("runtime_asset_mismatch", 2, nil)
		}
		if !d.IsDir() {
			rel, rErr := filepath.Rel(root, p)
			if rErr != nil {
				return rErr
			}
			actual[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if walkErr != nil {
		return walkErr
	}
	if metadata && !actual[manifest] {
		return NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	for rel, member := range expected {
		if !actual[rel] {
			return NewPrepError("runtime_asset_mismatch", 2, nil)
		}
		filePath, err := insideRuntimeFile(root, rel)
		if err != nil {
			return err
		}
		if info, err := os.Stat(filePath); err != nil || info.Size() != member.bytes {
			return NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	return nil
}

func insideRuntimeFile(root, relative string) (string, error) {
	if _, err := SafeArchiveMember(relative, false); err != nil {
		return "", err
	}
	absRoot, err := evidence.AbsolutePreserveLinks(root)
	if err != nil {
		return "", NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	if info, lErr := os.Lstat(absRoot); lErr != nil || isLinkedInfo(info) || !info.IsDir() {
		return "", NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	cur := absRoot
	for _, part := range strings.Split(relative, "/") {
		cur = filepath.Join(cur, part)
		if info, lErr := os.Lstat(cur); lErr != nil || isLinkedInfo(info) {
			return "", NewPrepError("runtime_asset_mismatch", 2, nil)
		}
	}
	if info, err := os.Stat(cur); err != nil || !info.Mode().IsRegular() {
		return "", NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	resCur, err1 := evidence.ResolvePathStrict(cur)
	resRoot, err2 := evidence.ResolvePathStrict(absRoot)
	if err1 != nil || err2 != nil || !isRelativeTo(resCur, resRoot) {
		return "", NewPrepError("runtime_asset_mismatch", 2, nil)
	}
	return cur, nil
}

func queryEngineVersion(ctx context.Context, enginePath, pattern string, timeout time.Duration) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, enginePath, "--version")
	cmd.Dir = filepath.Dir(enginePath)
	cmd.WaitDelay = 200 * time.Millisecond
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdoutBuf, &stderrBuf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			details := map[string]any{"exit_code": nil, "timed_out": true}
			if tail := sanitizeSubprocessText(stderrBuf.Bytes(), 512); tail != "" {
				details["stderr_tail"] = tail
			}
			return nil, NewPrepError("engine_version_query_failed", 4, details)
		}
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			details := map[string]any{"exit_code": exitErr.ExitCode()}
			if tail := sanitizeSubprocessText(stderrBuf.Bytes(), 512); tail != "" {
				details["stderr_tail"] = tail
			}
			return nil, NewPrepError("engine_version_query_failed", 4, details)
		}
		return nil, err
	}
	stdout := strings.ToValidUTF8(stdoutBuf.String(), "\ufffd")
	stderr := strings.ToValidUTF8(stderrBuf.String(), "\ufffd")
	re, err := regexp.Compile(pattern)
	if err != nil || !re.MatchString(stdout+stderr) {
		return nil, NewPrepError("unsupported_engine_build_requires_adapter_validation", 2, nil)
	}
	return map[string]any{"argv": []string{"--version"}, "returncode": 0, "stdout": stdout, "stderr": stderr}, nil
}
