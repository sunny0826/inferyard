package inferyard

import (
	"errors"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
)

const ModelResolveDefinition = "model-resolve.v1"

var (
	resolveHex40    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	resolveRepoPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

type ModelResolve struct {
	Definition        string `json:"definition"`
	Kind              string `json:"kind,omitempty"`
	Platform          string `json:"platform"`
	Repository        string `json:"repository"`
	Revision          string `json:"revision"`
	Path              string `json:"path" strict:"empty"`
	PinnedURL         string `json:"pinned_url"`
	DownloadURL       string `json:"download_url"`
	Filename          string `json:"filename"`
	Bytes             *int64 `json:"bytes" strict:"pos"`
	AlreadyPinned     bool   `json:"already_pinned"`
	ModelRequestsSent int    `json:"model_requests_sent"`
}

func validResolveRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	return len(parts) == 2 && resolveRepoPart.MatchString(parts[0]) && resolveRepoPart.MatchString(parts[1])
}

func validResolveSubpath(filePath string) bool {
	if filePath == "" {
		return true
	}
	if strings.HasPrefix(filePath, "/") || strings.HasSuffix(filePath, "/") || strings.Contains(filePath, "\\") {
		return false
	}
	for part := range strings.SplitSeq(filePath, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validResolvePath(filePath string) bool {
	if filePath == "" || !validResolveSubpath(filePath) || (!strings.HasSuffix(filePath, ".gguf") && !strings.HasSuffix(filePath, ".ninfer")) {
		return false
	}
	base := path.Base(filePath)
	if strings.HasSuffix(base, ".ninfer") {
		return len(base) > len(".ninfer")
	}
	return len(base) > len(".gguf")
}

func parseResolveHTTPSHost(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return "", false
	}
	return strings.ToLower(u.Host), true
}

func configuredHFEndpointHost() string {
	raw := strings.TrimRight(strings.TrimSpace(os.Getenv("HF_ENDPOINT")), "/")
	if raw == "" {
		return ""
	}
	host, ok := parseResolveHTTPSHost(raw)
	if !ok {
		return ""
	}
	return host
}

func validResolveHost(platform, rawURL string) bool {
	host, ok := parseResolveHTTPSHost(rawURL)
	if !ok {
		return false
	}
	return (platform == "huggingface" && host == "huggingface.co") ||
		(platform == "modelscope" && host == "modelscope.cn")
}

func validResolveDownloadHost(platform, rawURL string) bool {
	host, ok := parseResolveHTTPSHost(rawURL)
	if !ok {
		return false
	}
	if platform == "modelscope" {
		return host == "modelscope.cn"
	}
	if platform != "huggingface" {
		return false
	}
	if host == "huggingface.co" || host == "hf-mirror.com" {
		return true
	}
	envHost := configuredHFEndpointHost()
	return envHost != "" && host == envHost
}

func validResolveIdentity(out ModelResolve) bool {
	if out.Kind != "" && out.Kind != "gguf" && out.Kind != "ninfer" && out.Kind != "directory" {
		return false
	}
	if !validResolveRepo(out.Repository) || !resolveHex40.MatchString(out.Revision) || strings.Contains(out.PinnedURL, "?") {
		return false
	}
	return validResolveHost(out.Platform, out.PinnedURL) && validResolveDownloadHost(out.Platform, out.DownloadURL)
}

func validResolveTarget(out ModelResolve) bool {
	if out.Kind == "directory" {
		return validResolveSubpath(out.Path) && strings.TrimSpace(out.Filename) != "" &&
			strings.Contains(out.PinnedURL, "/"+out.Repository+"/tree/"+out.Revision)
	}
	return validResolvePath(out.Path) && out.Filename == path.Base(out.Path) &&
		strings.Contains(out.PinnedURL, "/"+out.Repository+"/blob/"+out.Revision+"/")
}

func ParseModelResolve(raw []byte) (ModelResolve, error) {
	invalid := errors.New("invalid model resolve result")
	data, err := unwrapStrictCommandDetails(raw, "model resolve", "resolved", true)
	if err != nil {
		return ModelResolve{}, invalid
	}
	var out ModelResolve
	if err := decodeStrictShape(data, &out); err != nil ||
		out.Definition != ModelResolveDefinition || out.ModelRequestsSent != 0 {
		return ModelResolve{}, invalid
	}
	if !validResolveIdentity(out) || !validResolveTarget(out) {
		return ModelResolve{}, invalid
	}
	return out, nil
}
