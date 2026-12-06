package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

type downloadEntry struct {
	Task            DownloadTask
	cancel          context.CancelFunc
	tokenEnv        string
	resume          bool
	retryOf         string
	polystrata      *PolystrataSetupRequest
	polystrataModel *PolystrataModelRequest
	strata          *StrataSetupRequest
	followUpModel   *PolystrataModelRequest
	dataDir         string
	replacedEngine  *replacedEngineTarget
}

type downloadRetrySpec struct {
	retryOf     string
	prevOutName string
	prevOutDir  string
	displayName string
	totalBytes  *int64
	dataDir     string
	modelSource string
}

var (
	outputName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	revision   = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
	repoOwner  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

func parsePinnedSourceParts(source string) ([]string, bool) {
	u, e := url.Parse(source)
	if e != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, false
	}
	if u.Host != "huggingface.co" && u.Host != "modelscope.cn" {
		return nil, false
	}
	for _, c := range source {
		if c < 33 || c >= 127 {
			return nil, false
		}
	}
	p := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i, part := range p {
		decoded, e := url.PathUnescape(part)
		if e != nil {
			return nil, false
		}
		p[i] = decoded
		for _, c := range decoded {
			if c < 32 || c >= 127 || strings.ContainsRune("/\\:", c) {
				return nil, false
			}
		}
		if part == "" || part == "." || part == ".." || decoded == "" || decoded == "." || decoded == ".." || strings.TrimSpace(decoded) != decoded || strings.Contains(decoded, "\\") {
			return nil, false
		}
	}
	if len(p) < 4 || !repoOwner.MatchString(p[0]) || !repoOwner.MatchString(p[1]) || !revision.MatchString(p[3]) {
		return nil, false
	}
	return p, true
}

func validSource(source string) bool {
	p, ok := parsePinnedSourceParts(source)
	return ok && len(p) >= 5 && p[2] == "blob" && (strings.HasSuffix(p[len(p)-1], ".gguf") || strings.HasSuffix(p[len(p)-1], ".ninfer"))
}

func validDirectorySource(source string) bool {
	p, ok := parsePinnedSourceParts(source)
	return ok && len(p) >= 4 && p[2] == "tree" && (len(p) == 4 || (!strings.HasSuffix(p[len(p)-1], ".gguf") && !strings.HasSuffix(p[len(p)-1], ".ninfer")))
}

func PinnedSourceRevision(source string) string {
	if !validSource(source) && !validDirectorySource(source) {
		return ""
	}
	p, ok := parsePinnedSourceParts(source)
	if !ok {
		return ""
	}
	return p[3]
}

func (s *Service) CreateModelDownload(req CreateDownloadRequest, tokenEnv string) (DownloadTask, *ApiError) {
	return s.createModelDownload(req, "", tokenEnv)
}

func (s *Service) createModelDownload(req CreateDownloadRequest, requestedSource, tokenEnv string) (DownloadTask, *ApiError) {
	return s.createModelDownloadWithRetry(req, requestedSource, tokenEnv, nil)
}

func (s *Service) createModelDownloadWithRetry(req CreateDownloadRequest, requestedSource, tokenEnv string, retry *downloadRetrySpec) (DownloadTask, *ApiError) {
	if (req.OutName != "" && !ValidDownloadName(req.OutName)) || (!validSource(req.SourceUrl) && !validDirectorySource(req.SourceUrl)) || (tokenEnv != "" && !envName.MatchString(tokenEnv)) {
		return DownloadTask{}, Err("invalid_request")
	}
	u, root, cliPath, apiErr := s.prepareDownloadEnv("model")
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	retryOf := ""
	if retry != nil {
		retryOf = retry.retryOf
	}
	if retry != nil {
		if existing, found := s.activeDownloadMatchLocked(retryOf, "model", root, req.SourceUrl, ""); found {
			return existing, nil
		}
	} else if req.OutName == "" {
		if existing, found := s.activeDownloadLocked("model", root, req.SourceUrl, requestedSource); found {
			return existing, nil
		}
	}
	base := resolveAutoDownloadName("model", req.SourceUrl)
	name, dir, resume, partBytes, failure := s.resolveOutputWithRetryLocked(root, "model", u, req.SourceUrl, req.OutName, base, retry)
	if failure != nil {
		return DownloadTask{}, failure
	}
	displayName := ResolveDownloadDisplayName("model", req.SourceUrl)
	totalBytes := catalogTotalBytes(req.SourceUrl)
	if retry != nil {
		if retry.displayName != "" {
			displayName = retry.displayName
		}
		if retry.totalBytes != nil {
			totalBytes = ptr(*retry.totalBytes)
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{Task: DownloadTask{
		Kind:               "model",
		DisplayName:        displayName,
		TaskId:             uuid(),
		State:              "downloading",
		SourceUrl:          req.SourceUrl,
		RequestedSourceUrl: requestedSource,
		OutName:            name,
		OutDir:             dir,
		DownloadedBytes:    partBytes,
		TotalBytes:         totalBytes,
		StartedAt:          now(),
	}, cancel: cancel, tokenEnv: tokenEnv, resume: resume, retryOf: retryOf}
	snap := s.registerDownloadLocked(d)
	go s.download(ctx, cliPath, d)
	return snap, nil
}

func (s *Service) Downloads() []DownloadTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DownloadTask, 0, len(s.downloads))
	for i := len(s.downloads) - 1; i >= 0; i-- {
		out = append(out, clone(s.downloads[i].Task))
	}
	return out
}

func (s *Service) CancelDownload(id string) (DownloadTask, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.downloads {
		if d.Task.TaskId == id {
			if d.Task.State != "downloading" {
				return DownloadTask{}, Conflict("invalid_state")
			}
			d.cancel()
			return clone(d.Task), nil
		}
	}
	return DownloadTask{}, Err("not_found")
}

func (s *Service) download(ctx context.Context, binary string, d *downloadEntry) {
	defer d.cancel()
	type result struct {
		out inferyard.Execution
		err error
	}
	var streamSeen atomic.Bool
	done := make(chan result, 1)
	go func() {
		args := []string{"model", "acquire", "--progress-stream"}
		if validDirectorySource(d.Task.SourceUrl) {
			args = append(args, "--kind", "directory")
		}
		if d.resume {
			args = append(args, "--resume")
		}
		if d.tokenEnv != "" {
			args = append(args, "--token-env", d.tokenEnv)
		}
		if proxy := s.downloadProxy(); proxy != "" {
			args = append(args, "--proxy-origin", proxy)
		}
		args = append(args, "--source", d.Task.SourceUrl, "--out", d.Task.OutDir)
		o, e := s.execStream(ctx, s.newStderrProgressHandler(d, &streamSeen), binary, args...)
		done <- result{o, e}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	type reading struct {
		at    time.Time
		bytes int64
	}
	var window []reading
	poll := func() {
		entries, e := os.ReadDir(d.Task.OutDir)
		if e != nil {
			return
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".part") || strings.HasSuffix(entry.Name(), ".json.part") {
				continue
			}
			info, e := entry.Info()
			if e != nil || !info.Mode().IsRegular() {
				continue
			}
			if streamSeen.Load() {
				s.mu.Lock()
				if d.Task.FileName == nil {
					d.Task.FileName = ptr(entry.Name())
				}
				s.mu.Unlock()
				break
			}
			at := time.Now()
			window = append(window, reading{at, info.Size()})
			if len(window) > 5 {
				window = window[len(window)-5:]
			}
			var rate *float64
			if len(window) > 1 && info.Size() >= window[0].bytes {
				if dt := at.Sub(window[0].at).Seconds(); dt > 0 {
					rate = ptr(float64(info.Size()-window[0].bytes) / dt)
				}
			}
			s.mu.Lock()
			d.Task.FileName = ptr(entry.Name())
			d.Task.DownloadedBytes = info.Size()
			d.Task.BytesPerSecond = rate
			s.Bus.Publish("download.progress", map[string]any{"task_id": d.Task.TaskId, "downloaded_bytes": info.Size(), "total_bytes": d.Task.TotalBytes, "bytes_per_second": rate, "utc": now()})
			s.mu.Unlock()
			break
		}
	}
	var r result
loop:
	for {
		select {
		case <-ticker.C:
			poll()
		case r = <-done:
			poll()
			break loop
		}
	}
	s.mu.Lock()
	s.finishDownloadLocked(ctx, d, r.out, r.err, func(cr inferyard.CommandResult, parseErr error) bool {
		var result DownloadResult
		e := parseErr
		if e == nil {
			e = json.Unmarshal(cr.Details, &result)
		}
		if e != nil || result.Sha256 == "" {
			if raw, e1 := os.ReadFile(filepath.Join(d.Task.OutDir, "source.json")); e1 == nil {
				e = json.Unmarshal(raw, &result)
			} else {
				e = e1
			}
		}
		if e != nil || result.Bytes < 0 || len(result.Sha256) != 64 {
			return false
		}
		d.Task.Stage = ""
		d.Task.Result = &result
		d.Task.DownloadedBytes = result.Bytes
		return true
	})
	doneOK := d.Task.State == "done"
	s.mu.Unlock()
	if doneOK {
		_ = s.RefreshAssets()
	}
}

func (s *Service) finishDownloadLocked(ctx context.Context, d *downloadEntry, out inferyard.Execution, execErr error, apply func(inferyard.CommandResult, error) bool) {
	d.Task.FinishedAt = ptr(now())
	d.Task.BytesPerSecond = nil
	switch {
	case out.ExitCode == inferyard.ExitCancelled || ctx.Err() != nil:
		d.Task.State = "cancelled"
	case execErr != nil:
		d.Task.State = "failed"
		d.Task.Error = Err("internal_error")
	case out.ExitCode != inferyard.ExitComplete:
		d.Task.State = "failed"
		d.Task.Error = exitError(out, nil)
		if d.Task.Error == nil {
			d.Task.Error = Err("cli_error")
		}
	default:
		cr, parseErr := inferyard.Parse(out.Stdout)
		if !apply(cr, parseErr) {
			d.Task.State = "failed"
			d.Task.Error = Err("internal_error")
		} else {
			d.Task.State = "done"
		}
	}
	s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
}

func (s *Service) CreateEngineDownload(source, outName string) (DownloadTask, *ApiError) {
	return s.createEngineDownloadTask(source, outName, "", "", 0, nil)
}

func (s *Service) createEngineDownloadTask(source, outName, preferredBase, displayName string, knownBytes int64, replaced *replacedEngineTarget) (DownloadTask, *ApiError) {
	return s.createEngineDownloadTaskWithRetry(source, outName, preferredBase, displayName, knownBytes, replaced, nil)
}

func (s *Service) createEngineDownloadTaskWithRetry(source, outName, preferredBase, displayName string, knownBytes int64, replaced *replacedEngineTarget, retry *downloadRetrySpec) (DownloadTask, *ApiError) {
	if !validEngineSource(source) || (outName != "" && !ValidDownloadName(outName)) {
		return DownloadTask{}, Err("invalid_request")
	}
	u, root, cliPath, apiErr := s.prepareDownloadEnv("engine")
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	retryOf := ""
	if retry != nil {
		retryOf = retry.retryOf
		if existing, found := s.activeDownloadMatchLocked(retryOf, "engine", root, source, ""); found {
			return existing, nil
		}
	} else if outName == "" {
		if existing, found := s.activeDownloadLocked("engine", root, source, ""); found {
			return existing, nil
		}
	}
	base := resolveAutoDownloadName("engine", source)
	if preferredBase != "" && ValidDownloadName(preferredBase) {
		base = preferredBase
	}
	outName, dir, resume, partBytes, failure := s.resolveOutputWithRetryLocked(root, "engine", u, source, outName, base, retry)
	if failure != nil {
		return DownloadTask{}, failure
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = ResolveDownloadDisplayName("engine", source)
	}
	totalBytes := catalogTotalBytes(source)
	if retry != nil && retry.totalBytes != nil {
		totalBytes = ptr(*retry.totalBytes)
	} else if totalBytes == nil && knownBytes > 0 {
		totalBytes = ptr(knownBytes)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	task := DownloadTask{
		Kind:            "engine",
		DisplayName:     displayName,
		TaskId:          uuid(),
		State:           "downloading",
		SourceUrl:       source,
		OutName:         outName,
		OutDir:          dir,
		DownloadedBytes: partBytes,
		TotalBytes:      totalBytes,
		StartedAt:       now(),
	}
	if partBytes == 0 {
		task.ProgressReason = ptr("engine_transfer_progress_unavailable")
	}
	d := &downloadEntry{Task: task, cancel: cancel, resume: resume, retryOf: retryOf, replacedEngine: replaced}
	snap := s.registerDownloadLocked(d)
	go s.downloadEngine(ctx, cliPath, d)
	return snap, nil
}

func enginePrepareArgs(sourceURL, outDir string, resume bool) []string {
	args := []string{"engine", "prepare", "--source", sourceURL, "--out", outDir}
	if entry, ok := CatalogEntryByURL(sourceURL); ok {
		if entry.SHA256 != "" {
			args = append(args, "--expected-sha256", entry.SHA256)
		}
		if entry.Profile != "" {
			args = append(args, "--profile", entry.Profile)
		}
		for _, rt := range entry.AllRuntimeArchives() {
			args = append(args, "--runtime-source", rt.URL)
			if rt.SHA256 != "" {
				args = append(args, "--runtime-expected-sha256", rt.SHA256)
			}
		}
	}
	args = append(args, "--progress-stream")
	if resume {
		args = append(args, "--resume")
	}
	return args
}

func (s *Service) downloadEngine(ctx context.Context, binary string, d *downloadEntry) {
	defer d.cancel()
	if d.Task.ProgressReason != nil {
		s.Bus.Publish("download.progress", map[string]any{
			"task_id": d.Task.TaskId, "downloaded_bytes": nil, "bytes_per_second": nil,
			"total_bytes": d.Task.TotalBytes, "progress_reason": d.Task.ProgressReason, "utc": now(),
		})
	}
	var streamSeen atomic.Bool
	args := enginePrepareArgs(d.Task.SourceUrl, d.Task.OutDir, d.resume)
	if proxy := s.downloadProxy(); proxy != "" {
		args = append(args, "--proxy-origin", proxy)
	}
	out, execErr := s.execStream(ctx, s.newStderrProgressHandler(d, &streamSeen), binary, args...)
	var prepEng, prepSHA string
	var prepBytes int64
	var prepOK bool
	if out.ExitCode == inferyard.ExitComplete && execErr == nil && ctx.Err() == nil {
		cr, parseErr := inferyard.Parse(out.Stdout)
		prepEng, prepBytes, prepSHA, prepOK = parsePreparedEngineDetails(cr, parseErr, d.Task.OutDir, d.Task.SourceUrl)
		if prepOK {
			s.cleanupReplacedManagedBinaryEngine(d.replacedEngine, d.Task.OutDir)
		}
	}
	s.mu.Lock()
	s.finishDownloadLocked(ctx, d, out, execErr, func(_ inferyard.CommandResult, _ error) bool {
		if !prepOK {
			return false
		}
		d.Task.Stage = ""
		d.Task.EnginePath = ptr(prepEng)
		d.Task.Result = &DownloadResult{Bytes: prepBytes, Sha256: prepSHA}
		return true
	})
	doneOK := d.Task.State == "done"
	s.mu.Unlock()
	if doneOK {
		go func() {
			s.VerifyEngines()
			_ = s.RefreshAssets()
			s.publishEngineUpdatesEvent(false)
		}()
	}
}
