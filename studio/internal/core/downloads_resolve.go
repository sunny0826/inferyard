package core

import (
	"context"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	shortCommitSuffix  = regexp.MustCompile(`-[0-9a-f]{7,40}$`)
	resolvableRepoPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func (s *Service) downloadProxy() string { return str(s.userSettings().DownloadProxy) }

func isPrintableASCII(s string) bool {
	for _, r := range s {
		if r < 33 || r >= 127 {
			return false
		}
	}
	return true
}

func decodeCleanURLPathParts(escapedPath string) ([]string, bool) {
	parts := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
	for i, part := range parts {
		decoded, err := url.PathUnescape(part)
		if err != nil || part == "" || part == "." || part == ".." || decoded == "" || decoded == "." || decoded == ".." || strings.TrimSpace(decoded) != decoded {
			return nil, false
		}
		for _, r := range decoded {
			if r < 32 || r >= 127 || strings.ContainsRune("/\\:", r) {
				return nil, false
			}
		}
		parts[i] = decoded
	}
	return parts, true
}

func directorySourceName(sourceURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || u.Path == "" {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 5 && parts[0] == "models" && parts[3] == "tree" {
		if len(parts) > 5 {
			return parts[len(parts)-1], true
		}
		return parts[2], true
	}
	if len(parts) >= 4 && parts[2] == "tree" {
		if len(parts) > 4 {
			return parts[len(parts)-1], true
		}
		return parts[1], true
	}
	return "", false
}

func SuggestDownloadSlug(kind, sourceURL string) string {
	fallback := "model"
	if kind == "engine" {
		fallback = "engine"
	}
	var base string
	if name, ok := directorySourceName(sourceURL); ok && kind == "model" {
		base = name
	} else {
		u, err := url.Parse(strings.TrimSpace(sourceURL))
		if err != nil || u.Path == "" {
			return fallback
		}
		base = path.Base(u.Path)
	}
	if decoded, err := url.PathUnescape(base); err == nil && decoded != "" {
		base = decoded
	}
	if base == "" || base == "." || base == "/" {
		return fallback
	}
	lower := strings.ToLower(base)
	exts := []string{".tar.gz", ".tgz", ".zip", ".exe"}
	if kind == "model" {
		exts = []string{".gguf", ".ninfer"}
	}
	for _, ext := range exts {
		if strings.HasSuffix(lower, ext) {
			base = base[:len(base)-len(ext)]
			break
		}
	}
	if kind != "model" {
		if idx := strings.Index(strings.ToLower(base), "-bin-"); idx > 0 {
			base = shortCommitSuffix.ReplaceAllString(base[:idx], "")
		}
	}
	var b strings.Builder
	prevDash := false
	for _, r := range base {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			prevDash = r == '-'
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), ".-")
	if len(slug) > 64 {
		slug = strings.TrimRight(slug[:64], ".-")
	}
	if !ValidDownloadName(slug) {
		return fallback
	}
	return slug
}

func ResolveDownloadDisplayName(kind, sourceURL string) string {
	if entry, ok := CatalogEntryByURL(sourceURL); ok {
		return entry.DisplayName()
	}
	if name, ok := directorySourceName(sourceURL); ok && kind == "model" {
		return name
	}
	if u, err := url.Parse(strings.TrimSpace(sourceURL)); err == nil && u.Path != "" {
		base := path.Base(u.Path)
		if decoded, err := url.PathUnescape(base); err == nil && decoded != "" {
			base = decoded
		}
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if kind == "engine" {
		return l10n.TR("core.download.kind.engine")
	}
	return l10n.TR("core.download.kind.model")
}

func resolveAutoDownloadName(kind, sourceURL string) string { return SuggestDownloadSlug(kind, sourceURL) }

func ValidDownloadName(name string) bool {
	return outputName.MatchString(name) && strings.Trim(name, ".") != ""
}

func (s *Service) downloadOutputLocked(root, explicit, base string) (string, string, *ApiError) {
	auto := explicit == ""
	if !auto {
		base = explicit
	}
	if !ValidDownloadName(base) {
		return "", "", Err("invalid_request")
	}
	for n := 1; n <= 1000; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		p := filepath.Join(root, name)
		_, err := os.Lstat(p)
		occupied := err == nil
		if err != nil && !os.IsNotExist(err) {
			return "", "", Err("internal_error")
		}
		if !occupied {
			resolved, err := Resolve(root, name)
			if err != nil {
				return "", "", Err("invalid_request")
			}
			p = resolved
			for _, d := range s.downloads {
				if d.Task.State == "downloading" && d.Task.OutDir == p {
					occupied = true
					break
				}
			}
		}
		if !occupied {
			return name, p, nil
		}
		if !auto {
			resolved, err := Resolve(root, name)
			if err != nil {
				return "", "", Err("invalid_request")
			}
			conflictErr := Conflict("output_exists")
			conflictErr.Details["out_dir"] = resolved
			return "", "", conflictErr
		}
	}
	return "", "", Err("output_name_exhausted")
}

func ValidateDownloadProxy(raw string) bool {
	if raw == "" {
		return true
	}
	if !isPrintableASCII(raw) || strings.ContainsAny(raw, "?#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.User != nil || strings.Contains(u.Host, "@") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if port := u.Port(); port != "" {
		for _, r := range port {
			if r < '0' || r > '9' {
				return false
			}
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func IsResolvableModelURL(raw string) bool {
	if raw == "" || strings.Contains(raw, "#") || !isPrintableASCII(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(u.Host, "@") || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Host)
	if (host != "huggingface.co" && host != "modelscope.cn") || (strings.Contains(raw, "?") && u.RawQuery != "download=true" && u.RawQuery != "download=1") {
		return false
	}
	parts, ok := decodeCleanURLPathParts(u.EscapedPath())
	if !ok || len(parts) < 4 {
		return false
	}
	owner, repo, mode, ref, fileParts, ok := extractResolvableParts(host, parts)
	if !ok || !resolvableRepoPart.MatchString(owner) || !resolvableRepoPart.MatchString(repo) || ref == "" || strings.Contains(ref, "..") || !isPrintableASCII(ref) {
		return false
	}
	if mode == "tree" {
		if len(fileParts) > 0 {
			low := strings.ToLower(fileParts[len(fileParts)-1])
			if strings.HasSuffix(low, ".gguf") || strings.HasSuffix(low, ".ninfer") {
				return false
			}
		}
		return true
	}
	if len(fileParts) == 0 {
		return false
	}
	last := fileParts[len(fileParts)-1]
	return (strings.HasSuffix(last, ".ninfer") && len(last) > len(".ninfer")) || (strings.HasSuffix(last, ".gguf") && len(last) > len(".gguf"))
}

func extractResolvableParts(host string, parts []string) (owner, repo, mode, ref string, fileParts []string, ok bool) {
	if host == "modelscope.cn" && len(parts) > 0 && parts[0] == "models" {
		if len(parts) >= 5 && (parts[3] == "blob" || parts[3] == "resolve" || parts[3] == "tree") {
			return parts[1], parts[2], parts[3], parts[4], parts[5:], true
		}
		if len(parts) >= 7 && parts[3] == "file" && parts[4] == "view" {
			return parts[1], parts[2], "blob", parts[5], parts[6:], true
		}
		return "", "", "", "", nil, false
	}
	if len(parts) >= 4 && parts[2] == "tree" {
		return parts[0], parts[1], "tree", parts[3], parts[4:], true
	}
	if len(parts) < 5 || (parts[2] != "blob" && parts[2] != "resolve") {
		return "", "", "", "", nil, false
	}
	return parts[0], parts[1], parts[2], parts[3], parts[4:], true
}

func IsSupportedModelURL(raw string) bool {
	return validSource(raw) || validDirectorySource(raw) || IsResolvableModelURL(raw)
}

func (s *Service) ResolveModelURL(ctx context.Context, rawURL, tokenEnv string) (inferyard.ModelResolve, *ApiError) {
	if !IsResolvableModelURL(rawURL) || (tokenEnv != "" && !envName.MatchString(tokenEnv)) {
		return inferyard.ModelResolve{}, Err("invalid_request")
	}
	p := s.probe(s.userSettings())
	if p.Status != "ok" {
		return inferyard.ModelResolve{}, cliProbeError(p)
	}
	proxy := s.downloadProxy()
	if proxy != "" && !ValidateDownloadProxy(proxy) {
		return inferyard.ModelResolve{}, Err("invalid_request")
	}
	args := []string{"model", "resolve", "--source", rawURL}
	if strings.Contains(rawURL, "/tree/") {
		args = append(args, "--kind", "directory")
	}
	if tokenEnv != "" {
		args = append(args, "--token-env", tokenEnv)
	}
	if proxy != "" {
		args = append(args, "--proxy-origin", proxy)
	}
	out, execErr := s.exec(ctx, *p.Path, args...)
	if execErr != nil {
		return inferyard.ModelResolve{}, Err("internal_error")
	}
	if out.ExitCode != inferyard.ExitComplete {
		if apiErr := exitError(out, nil); apiErr != nil {
			return inferyard.ModelResolve{}, apiErr
		}
		return inferyard.ModelResolve{}, Err("cli_error")
	}
	resolved, parseErr := inferyard.ParseModelResolve(out.Stdout)
	if parseErr != nil {
		return inferyard.ModelResolve{}, Err("internal_error")
	}
	return resolved, nil
}

func (s *Service) CreateOrResolveModelDownload(ctx context.Context, req CreateDownloadRequest, tokenEnv string) (DownloadTask, *ApiError) {
	if validSource(req.SourceUrl) || validDirectorySource(req.SourceUrl) {
		return s.CreateModelDownload(req, tokenEnv)
	}
	if (req.OutName != "" && !ValidDownloadName(req.OutName)) || !IsResolvableModelURL(req.SourceUrl) || (tokenEnv != "" && !envName.MatchString(tokenEnv)) {
		return DownloadTask{}, Err("invalid_request")
	}
	root, apiErr := s.downloadRoot("model", s.userSettings())
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if req.OutName == "" {
		s.mu.Lock()
		existing, found := s.activeDownloadLocked("model", root, req.SourceUrl, "")
		s.mu.Unlock()
		if found {
			return existing, nil
		}
	}
	resolved, apiErr := s.ResolveModelURL(ctx, req.SourceUrl, tokenEnv)
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	pinned := req.SourceUrl
	req.SourceUrl = resolved.PinnedURL
	return s.createModelDownload(req, pinned, tokenEnv)
}
