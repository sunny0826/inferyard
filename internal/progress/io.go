package progress

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func resolveStrict(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func resolveNonStrict(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	cur := filepath.Clean(abs)
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{filepath.Clean(resolved)}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
}

func isRelativeTo(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func pathLexExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isRegularDir(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 && info.IsDir()
}

func isRegularFile(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 && info.Mode().IsRegular()
}

// latestPath returns the path with maximum (mtime_ns, path) matching Python community_workspace.latest.
func latestPath(paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	var (
		best      string
		bestMtime int64
		hasBest   bool
	)
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		mtime := info.ModTime().UnixNano()
		if !hasBest || mtime > bestMtime || (mtime == bestMtime && p > best) {
			best = p
			bestMtime = mtime
			hasBest = true
		}
	}
	return best, nil
}

func comparePathParts(a, b string) int {
	pa := strings.Split(filepath.ToSlash(a), "/")
	pb := strings.Split(filepath.ToSlash(b), "/")
	limit := min(len(pa), len(pb))
	for i := 0; i < limit; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}

func artifactPaths(root, marker string) ([]string, error) {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, unreadableErr(err)
	}
	if !info.IsDir() {
		return nil, unreadableErr(errors.New("artifact root is not a directory"))
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, entry := range entries {
		child := filepath.Join(root, entry.Name())
		if !isDir(child) {
			continue
		}
		cand := filepath.Join(child, marker)
		if pathExists(cand) {
			out = append(out, cand)
		}
	}
	return out, nil
}

func readPrepJSON(path string) (any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, unreadableErr(errors.New("expected file, got directory"))
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPreparationBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxPreparationBytes || !utf8.Valid(raw) {
		return nil, unreadableErr(errors.New("invalid preparation JSON"))
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, unreadableErr(err)
	}
	return val, nil
}

func readPreparation(path string, allowedKinds ...string) (map[string]any, error) {
	val, err := readPrepJSON(path)
	if err != nil {
		return nil, err
	}
	rec, ok := val.(map[string]any)
	if !ok {
		return nil, unreadableErr(errors.New("preparation root must be object"))
	}
	kind, _ := rec["kind"].(string)
	if !slices.Contains(allowedKinds, kind) || !evidence.ValuesEqual(rec["schema_version"], int64(evidence.SchemaVersion)) {
		return nil, unreadableErr(errors.New("preparation kind or schema_version mismatch"))
	}
	return rec, nil
}

func requiredPath(record map[string]any, key string) (string, error) {
	val, ok := record[key].(string)
	if !ok || val == "" {
		return "", unreadableErr(fmt.Errorf("missing required path %q", key))
	}
	return val, nil
}

func newOutput(root, stem string) string {
	for n := 1; ; n++ {
		cand := filepath.Join(root, fmt.Sprintf("%s-%d", stem, n))
		if !pathLexExists(cand) {
			return cand
		}
	}
}

func deviceCommand(workspace string) string {
	return formatCommand("device-check", "--json", "--out", newOutput(filepath.Join(workspace, "preflight"), "device"))
}

func formatCommand(parts ...string) string {
	all := make([]string, 0, len(parts)+1)
	all = append(all, "inferyard")
	all = append(all, parts...)
	return shlexJoin(all)
}

func shlexJoin(parts []string) string {
	quoted := make([]string, len(parts))
	for i, part := range parts {
		quoted[i] = shlexQuote(part)
	}
	return strings.Join(quoted, " ")
}

// shlexQuote mirrors Python shlex.quote (ASCII safe set: [A-Za-z0-9_@%+=:,./-]).
func shlexQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		if !isShlexSafeByte(s[i]) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func isShlexSafeByte(b byte) bool {
	if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '_', '@', '%', '+', '=', ':', ',', '.', '/', '-':
		return true
	default:
		return false
	}
}
