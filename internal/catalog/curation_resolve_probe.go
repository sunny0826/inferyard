package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func extractMSFiles(payload map[string]any) ([]any, bool) {
	data := payload
	if nested, ok := payload["Data"].(map[string]any); ok {
		data = nested
	}
	files, ok := data["Files"].([]any)
	return files, ok
}

func extractMSRevision(data map[string]any, filePath string, directory bool) (string, error) {
	if succ, ok := data["Success"].(bool); ok && !succ {
		if code := optInt64(data["Code"]); code != nil && *code == 404 {
			return "", curationResolveErr("resolve", "not_found")
		}
		return "", curationResolveErr("resolve", "upstream_http_error")
	}
	if code := optInt64(data["Code"]); code != nil && *code != 200 {
		if *code == 404 {
			return "", curationResolveErr("resolve", "not_found")
		}
		return "", curationResolveErr("resolve", "upstream_http_error")
	}
	payload := data
	if nested, ok := data["Data"].(map[string]any); ok {
		payload = nested
	}
	if files, ok := extractMSFiles(data); ok {
		prefix := ""
		if directory && filePath != "" {
			prefix = filePath + "/"
		}
		found := false
		for _, rawItem := range files {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			itemPath := asString(item["Path"])
			if (!directory && itemPath != filePath) || (directory && prefix != "" && !strings.HasPrefix(itemPath, prefix)) {
				continue
			}
			found = true
			if rev, rOK := item["Revision"].(string); rOK && curationRevRE.MatchString(rev) {
				return strings.ToLower(rev), nil
			}
			if !directory {
				break
			}
		}
		if !found && (!directory || prefix != "") {
			return "", curationResolveErr("resolve", "not_found")
		}
	}
	var committerID any
	if cm := asMap(payload["LatestCommitter"]); len(cm) > 0 {
		committerID = cm["Id"]
	}
	for _, cand := range []any{payload["Revision"], payload["sha"], committerID} {
		if s, ok := cand.(string); ok && curationRevRE.MatchString(s) {
			return strings.ToLower(s), nil
		}
	}
	return "", curationResolveErr("resolve", "upstream_http_error")
}

func curationTreeAPIURL(platform, repo, rev, subpath, hfBase, msBase string) string {
	if platform == "huggingface" {
		suffix := ""
		if subpath != "" {
			suffix = "/" + quoteCurationURLPath(subpath)
		}
		return fmt.Sprintf("%s/api/models/%s/tree/%s%s?recursive=true", hfBase, repo, rev, suffix)
	}
	return fmt.Sprintf("%s/api/v1/models/%s/repo/files?Revision=%s&Recursive=True", msBase, repo, url.QueryEscape(rev))
}

func extractCurationTreeItems(val any, platform string) ([]map[string]any, bool) {
	if platform == "huggingface" {
		rawList, ok := val.([]any)
		if !ok {
			return nil, false
		}
		var items []map[string]any
		for _, it := range rawList {
			if m, mOK := it.(map[string]any); mOK && asString(m["type"]) == "file" {
				items = append(items, m)
			}
		}
		return items, true
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, false
	}
	files, okF := extractMSFiles(obj)
	if !okF {
		return nil, false
	}
	var items []map[string]any
	for _, it := range files {
		if m, mOK := it.(map[string]any); mOK {
			t := asString(m["Type"])
			if t == "" || t == "blob" || t == "file" {
				items = append(items, m)
			}
		}
	}
	return items, true
}

func probeCurationDirectorySummary(
	ctx context.Context,
	client *http.Client,
	parsed parsedResolvableURL,
	revision string,
	hdrs http.Header,
	hfBase, msBase string,
) (any, any, error) {
	treeURL := curationTreeAPIURL(parsed.Platform, parsed.Repository, revision, parsed.Path, hfBase, msBase)
	resp, err := doCurationRequest(ctx, client, http.MethodGet, treeURL, hdrs, "probe")
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, nil, curationResolveErr("probe", classifyCurationHTTPStatus(resp.StatusCode))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, nil
	}
	val, err := readBodyJSONValue(ctx, resp.Body)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, nil, context.Canceled
		}
		return nil, nil, nil
	}
	items, ok := extractCurationTreeItems(val, parsed.Platform)
	if !ok {
		return nil, nil, nil
	}
	pathKey, sizeKey := "path", "size"
	if parsed.Platform != "huggingface" {
		pathKey, sizeKey = "Path", "Size"
	}
	prefix := ""
	if parsed.Path != "" {
		prefix = parsed.Path + "/"
	}
	var total int64
	assets, assetsComplete := map[string]int64{}, true
	for _, item := range items {
		rawPath, ok := item[pathKey].(string)
		if !ok || rawPath == "" || (prefix != "" && !strings.HasPrefix(rawPath, prefix)) {
			continue
		}
		rel := strings.TrimPrefix(rawPath, prefix)
		var sz *int64
		if parsed.Platform == "huggingface" {
			rawSz := item["size"]
			if rawSz == nil {
				rawSz = asMap(item["lfs"])["size"]
			}
			sz = strictNonnegInt64(rawSz)
		} else {
			sz = strictNonnegInt64(item[sizeKey])
		}
		if sz != nil {
			total += *sz
		}
		if isCurationModelAssetPath(rel) {
			if sz == nil {
				assetsComplete = false
			} else {
				assets[rel] = *sz
			}
		}
	}
	var totalOut, assetsOut any
	if total > 0 {
		totalOut = total
	}
	link := strings.ToLower(resp.Header.Get("Link"))
	hasNext := strings.Contains(link, `rel="next"`) || strings.Contains(link, `rel='next'`) || strings.Contains(link, `rel=next`)
	if assetsComplete && len(assets) > 0 && !hasNext {
		assetsOut = assets
	}
	return totalOut, assetsOut, nil
}

func probeCurationContentLength(ctx context.Context, client *http.Client, downloadURL string, hdrs http.Header) (any, error) {
	resp, err := doCurationRequest(ctx, client, http.MethodHead, downloadURL, hdrs, "probe")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		return nil, nil
	}
	if resp.StatusCode >= 400 {
		return nil, curationResolveErr("probe", classifyCurationHTTPStatus(resp.StatusCode))
	}
	cl := strings.TrimSpace(resp.Header.Get("Content-Length"))
	if cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n > 0 {
			return n, nil
		}
	}
	return nil, nil
}
