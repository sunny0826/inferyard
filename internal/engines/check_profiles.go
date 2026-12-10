package engines

import (
	"encoding/json"
	"math/big"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	// Release is the pinned Prism llama.cpp release tag used for legacy engine verification.
	Release             = "prism-b10743-adfffbe"
	baseURL             = "https://github.com/PrismML-Eng/llama.cpp/releases/download/" + Release + "/"
	versionPatternStr   = `\b10743\b.*\badfffbe(?:41)?\b`
	maxReceiptJSONBytes = 16 * 1024 * 1024
)

var (
	versionPatternRe  = regexp.MustCompile(versionPatternStr)
	prismReleaseRe    = regexp.MustCompile(`\b(prism-b\d+-[0-9a-f]{7,40})\b`)
	upstreamVersionRe = regexp.MustCompile(`\bversion:\s*(\d+)\s*\(([0-9a-f]{7,40})\)`)
	buildCommitRe     = regexp.MustCompile(`\(\s*build\s+(\d+)\s*,\s*commit\s+([0-9a-f]{7,40})\s*\)`)
	buildTagRe        = regexp.MustCompile(`\b(b\d+-[0-9a-f]{7,40})\b`)
	llamaServerVersionRe = regexp.MustCompile(
		`(?:` + versionPatternStr + `|\bprism-b\d+-[0-9a-f]{7,40}\b` +
			`|\bversion:\s*\d+\s*\([0-9a-f]{7,40}\)` +
			`|\(\s*build\s+\d+\s*,\s*commit\s+[0-9a-f]{7,40}\s*\)|\bb\d+-[0-9a-f]{7,40}\b)`,
	)
	digestHexRe         = regexp.MustCompile(`^[0-9a-f]{64}$`)
	windowsDeviceNameRe = regexp.MustCompile(`(?i)^(?:CON|PRN|AUX|NUL|COM[1-9\x{00b9}\x{00b2}\x{00b3}]|LPT[1-9\x{00b9}\x{00b2}\x{00b3}])(?:\..*)?$`)

	archiveSpecs = map[string]struct {
		name   string
		bytes  int64
		sha256 string
	}{
		"cpu":     {"llama-" + Release + "-bin-win-cpu-x64.zip", 19441568, "d0b3016c9cc4bc1385de68be034adee570277ba952dd94292ba3888b7f18cc44"},
		"cuda":    {"llama-" + Release + "-bin-win-cuda-12.4-x64.zip", 257322810, "1b849f713bee42fda258de83770cd422e8f48dd631ce370eb0641f6458c69d87"},
		"runtime": {"cudart-llama-bin-win-cuda-12.4-x64.zip", 391443627, "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6"},
	}
	supportedProfiles = map[string]string{
		Release + "-win-cpu-x64":      "cpu",
		Release + "-win-cuda-12.4-x64": "cuda",
	}
)

type profileMember struct {
	role   string
	path   string
	bytes  int64
	sha256 string
}

type validatedProfile struct {
	raw                    map[string]any
	mode                   string
	engineRelease          string
	engineBinary           string
	runtimeLibraryManifest string
	libraries              map[string]string
	librariesAny           map[string]any
	members                []profileMember
}

func safeMember(name string, directory bool) (string, error) {
	original := name
	if directory && strings.HasSuffix(name, "/") {
		name = name[:len(name)-1]
	}
	if name == "" || strings.HasPrefix(name, "/") {
		return "", &preparationError{reason: "unsafe_archive_entry", code: 2}
	}
	if len(name) >= 2 && ((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z')) && name[1] == ':' {
		return "", &preparationError{reason: "unsafe_archive_entry", code: 2}
	}
	for _, r := range original {
		if r < 32 || strings.ContainsRune("\\:\x00<>\"|?*", r) {
			return "", &preparationError{reason: "unsafe_archive_entry", code: 2}
		}
	}
	for _, p := range strings.Split(name, "/") {
		if p == "" || p == "." || p == ".." || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || windowsDeviceNameRe.MatchString(p) {
			return "", &preparationError{reason: "unsafe_archive_entry", code: 2}
		}
	}
	return name, nil
}

func profileHeader(name string) (map[string]any, error) {
	mode, ok := supportedProfiles[name]
	if !ok {
		return nil, &preparationError{reason: "unsupported_runtime_profile", code: 2}
	}
	pairs := [][2]string{{mode, "engine"}}
	if mode == "cuda" {
		pairs = append(pairs, [2]string{"runtime", "runtime"})
	}
	archives := make([]any, 0, len(pairs))
	for _, pair := range pairs {
		spec := archiveSpecs[pair[0]]
		archives = append(archives, map[string]any{
			"role":       pair[1],
			"name":       spec.name,
			"source_url": baseURL + spec.name,
			"bytes":      spec.bytes,
			"sha256":     spec.sha256,
		})
	}
	return map[string]any{
		"kind":                    "community_runtime_profile.v1",
		"schema_version":          int64(evidence.SchemaVersion),
		"profile":                 name,
		"platform":                "Windows",
		"architecture":            "x64",
		"mode":                    mode,
		"engine_release":          Release,
		"archives":                archives,
		"version_pattern":         versionPatternStr,
		"version_timeout_seconds": int64(10),
	}, nil
}

func outputFiles(members []profileMember) (string, string, map[string]string, map[string]profileMember, error) {
	var servers []profileMember
	for _, m := range members {
		if m.role == "engine" && path.Base(m.path) == "llama-server.exe" {
			servers = append(servers, m)
		}
	}
	if len(servers) != 1 {
		return "", "", nil, nil, &preparationError{reason: "runtime_asset_mismatch", code: 2}
	}
	server := "engine/" + servers[0].path
	parent := path.Dir(server)
	result := map[string]profileMember{}
	folded := map[string]string{}
	for _, m := range members {
		dest := m.role + "/" + m.path
		targets := []string{dest}
		if m.role == "runtime" && strings.EqualFold(path.Ext(m.path), ".dll") {
			targets = append(targets, path.Join(parent, path.Base(m.path)))
		}
		for _, target := range targets {
			key := caseFold(target)
			if old, exists := folded[key]; exists {
				if old != target {
					return "", "", nil, nil, &preparationError{reason: "runtime_library_collision", code: 2}
				}
			} else {
				folded[key] = target
			}
			if prev, exists := result[target]; exists && (prev.sha256 != m.sha256 || prev.bytes != m.bytes) {
				return "", "", nil, nil, &preparationError{reason: "runtime_library_collision", code: 2}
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
	manifest := path.Join(parent, "engine-sha256.json")
	return server, manifest, libraries, result, nil
}

func loadProfile(name string, env legacyEnv) (*validatedProfile, string, error) {
	header, err := profileHeader(name)
	if err != nil {
		return nil, "", err
	}
	raw, err := env.profileBytesFn(name)
	if err != nil || !utf8.Valid(raw) {
		return nil, "", &preparationError{reason: "package_resource_invalid", code: 4}
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, "", &preparationError{reason: "package_resource_invalid", code: 4}
	}
	prof, err := validateProfile(parsed, header)
	if err != nil {
		return nil, "", &preparationError{reason: "package_resource_invalid", code: 4}
	}
	return prof, sha256Hex(raw), nil
}

func validateProfile(parsed any, header map[string]any) (*validatedProfile, error) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, &preparationError{reason: "package_resource_invalid", code: 4}
	}
	expectedKeys := make([]string, 0, len(header)+4)
	for k := range header {
		expectedKeys = append(expectedKeys, k)
	}
	expectedKeys = append(expectedKeys, "members", "engine_binary", "runtime_library_manifest", "libraries")
	if !hasExactKeySet(obj, expectedKeys) {
		return nil, &preparationError{reason: "package_resource_invalid", code: 4}
	}
	for k, v := range header {
		if !exactValue(obj[k], v) {
			return nil, &preparationError{reason: "package_resource_invalid", code: 4}
		}
	}
	membersAny, ok := obj["members"].([]any)
	if !ok || len(membersAny) == 0 {
		return nil, &preparationError{reason: "package_resource_invalid", code: 4}
	}
	allowedRoles := map[string]bool{}
	for _, a := range header["archives"].([]any) {
		allowedRoles[a.(map[string]any)["role"].(string)] = true
	}
	type memberKey struct{ role, pathFold string }
	seen := map[memberKey]bool{}
	seenRoles := map[string]bool{}
	members := make([]profileMember, 0, len(membersAny))
	for _, item := range membersAny {
		m, ok := item.(map[string]any)
		if !ok || !hasExactKeySet(m, []string{"role", "path", "bytes", "sha256"}) {
			return nil, &preparationError{reason: "package_resource_invalid", code: 4}
		}
		role, okR := m["role"].(string)
		mPath, okP := m["path"].(string)
		sha, okS := m["sha256"].(string)
		size, okB := exactInt(m["bytes"])
		if !okR || !okP || !okS || !okB || !allowedRoles[role] || size < 0 || !digestHexRe.MatchString(sha) {
			return nil, &preparationError{reason: "package_resource_invalid", code: 4}
		}
		if _, err := safeMember(mPath, false); err != nil {
			return nil, err
		}
		mk := memberKey{role: role, pathFold: caseFold(mPath)}
		if seen[mk] {
			return nil, &preparationError{reason: "package_resource_invalid", code: 4}
		}
		seen[mk] = true
		seenRoles[role] = true
		members = append(members, profileMember{role: role, path: mPath, bytes: size, sha256: sha})
	}
	if len(seenRoles) != len(allowedRoles) {
		return nil, &preparationError{reason: "package_resource_invalid", code: 4}
	}
	server, manifest, libraries, _, err := outputFiles(members)
	if err != nil {
		return nil, err
	}
	libsAny := make(map[string]any, len(libraries))
	for k, v := range libraries {
		libsAny[k] = v
	}
	if obj["engine_binary"] != server || obj["runtime_library_manifest"] != manifest || !exactValue(obj["libraries"], libsAny) {
		return nil, &preparationError{reason: "package_resource_invalid", code: 4}
	}
	return &validatedProfile{
		raw:                    obj,
		mode:                   header["mode"].(string),
		engineRelease:          header["engine_release"].(string),
		engineBinary:           server,
		runtimeLibraryManifest: manifest,
		libraries:              libraries,
		librariesAny:           libsAny,
		members:                members,
	}, nil
}

func hasExactKeySet(m map[string]any, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func exactInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		bi, ok := new(big.Int).SetString(s, 10)
		if !ok || !bi.IsInt64() {
			return 0, false
		}
		return bi.Int64(), true
	default:
		return 0, false
	}
}

func exactValue(got, want any) bool {
	if gi, okG := exactInt(got); okG {
		wi, okW := exactInt(want)
		return okW && gi == wi
	}
	if _, okW := exactInt(want); okW {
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
	case float64:
		g, ok := got.(float64)
		return ok && g == w
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !exactValue(g[i], w[i]) {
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
			gv, exists := g[k]
			if !exists || !exactValue(gv, wv) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
