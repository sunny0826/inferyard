package core

import (
	"os"
	"path/filepath"
	"strings"
)

type transferProgressLine struct {
	Event           string   `json:"event"`
	Stage           string   `json:"stage"`
	DownloadedBytes *int64   `json:"downloaded_bytes"`
	TotalBytes      *int64   `json:"total_bytes"`
	BytesPerSecond  *float64 `json:"bytes_per_second"`
	Step            *int     `json:"step,omitempty"`
	StepTotal       *int     `json:"step_total,omitempty"`
	Percent         *float64 `json:"percent,omitempty"`
	Detail          *string  `json:"detail,omitempty"`
}

func (s *Service) applyTransferProgress(d *downloadEntry, ev transferProgressLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.Task.Kind == "polystrata" || d.Task.Kind == ManagedStrataInstallMode {
		stageChanged := ev.Stage != "" && ev.Stage != d.Task.Stage
		stepChanged := ev.Step != nil && (d.Task.Step == nil || *ev.Step != *d.Task.Step)
		if stageChanged || stepChanged {
			if ev.Percent == nil {
				d.Task.Percent = nil
			}
			if ev.TotalBytes == nil {
				d.Task.TotalBytes = nil
			}
			if ev.Detail == nil {
				d.Task.Detail = nil
			}
			if ev.BytesPerSecond == nil {
				d.Task.BytesPerSecond = nil
			}
		} else {
			if ev.TotalBytes == nil {
				d.Task.TotalBytes = nil
				if ev.DownloadedBytes == nil || *ev.DownloadedBytes == 0 {
					d.Task.BytesPerSecond = nil
				}
			}
			if ev.Percent == nil && ((ev.Detail != nil && strings.HasPrefix(strings.TrimSpace(*ev.Detail), "Step ")) || (ev.Stage == "downloading_model" && ev.TotalBytes == nil)) {
				d.Task.Percent = nil
			}
		}
	}
	if ev.Stage != "" {
		d.Task.Stage = ev.Stage
	}
	if ev.DownloadedBytes != nil {
		d.Task.DownloadedBytes = *ev.DownloadedBytes
	}
	if ev.TotalBytes != nil {
		d.Task.TotalBytes = ptr(*ev.TotalBytes)
	}
	if ev.BytesPerSecond != nil {
		d.Task.BytesPerSecond = ptr(*ev.BytesPerSecond)
	} else if ev.Stage != "" && ev.Stage != "downloading" && ev.Stage != "downloading_runtime" && ev.Stage != "downloading_model" {
		d.Task.BytesPerSecond = nil
	}
	if ev.Step != nil {
		d.Task.Step = ptr(*ev.Step)
	}
	if ev.StepTotal != nil {
		d.Task.StepTotal = ptr(*ev.StepTotal)
	}
	if ev.Percent != nil {
		d.Task.Percent = ptr(*ev.Percent)
	}
	if ev.Detail != nil {
		if detail := strings.TrimSpace(*ev.Detail); detail != "" {
			d.Task.Detail = ptr(detail)
		}
	}
	if ev.DownloadedBytes != nil || ev.TotalBytes != nil || ev.BytesPerSecond != nil || ev.Percent != nil {
		d.Task.ProgressReason = nil
	}
	if d.Task.FileName == nil {
		if name := detectPartFileName(d.Task.OutDir); name != "" {
			d.Task.FileName = ptr(name)
		}
	}
	payload := map[string]any{
		"task_id": d.Task.TaskId, "stage": d.Task.Stage, "downloaded_bytes": d.Task.DownloadedBytes,
		"total_bytes": d.Task.TotalBytes, "bytes_per_second": d.Task.BytesPerSecond, "utc": now(),
	}
	if d.Task.Step != nil {
		payload["step"] = *d.Task.Step
	}
	if d.Task.StepTotal != nil {
		payload["step_total"] = *d.Task.StepTotal
	}
	if d.Task.Percent != nil {
		payload["percent"] = *d.Task.Percent
	}
	if d.Task.Detail != nil {
		payload["detail"] = *d.Task.Detail
	}
	s.Bus.Publish("download.progress", payload)
}

func detectPartFileName(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if name := entry.Name(); strings.HasSuffix(name, ".part") && !strings.HasSuffix(name, ".json.part") {
			return name
		}
	}
	return ""
}

func catalogTotalBytes(sourceURL string) *int64 {
	entry, ok := CatalogEntryByURL(sourceURL)
	if !ok || entry.Bytes <= 0 {
		return nil
	}
	total := entry.Bytes
	for _, rt := range entry.AllRuntimeArchives() {
		if rt.Bytes > 0 {
			total += rt.Bytes
		}
	}
	return ptr(total)
}

func inspectResumeDirectory(dir string) (bool, int64) {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return true, 0
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, 0
	}
	var totalPartBytes int64
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".part") {
			return false, 0
		}
		st, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return false, 0
		}
		if !strings.HasSuffix(name, ".json.part") {
			totalPartBytes += st.Size()
		}
	}
	return true, totalPartBytes
}

func (s *Service) downloadRoot(kind string, u UserSettings) (string, *ApiError) {
	if kind == "engine" || kind == "polystrata" || kind == ManagedStrataInstallMode {
		var root string
		var err error
		if s.paths != nil {
			root, err = Resolve(s.paths.Engines, s.paths.Engines)
		} else {
			workspace := str(u.WorkspaceRoot)
			if workspace == "" {
				return "", Conflict("settings_incomplete")
			}
			root, err = Resolve(workspace, "engines")
		}
		if err != nil {
			return "", Err("invalid_request")
		}
		if err := os.MkdirAll(root, 0755); err != nil {
			return "", Err("internal_error")
		}
		return root, nil
	}
	models := s.modelsRoot(u)
	if models == nil {
		return "", Conflict("settings_incomplete")
	}
	if err := os.MkdirAll(*models, 0700); err != nil {
		return "", Err("internal_error")
	}
	return *models, nil
}

func (s *Service) prepareDownloadEnv(kind string) (UserSettings, string, *ApiError) {
	u := s.userSettings()
	root, apiErr := s.downloadRoot(kind, u)
	if apiErr != nil {
		return u, "", apiErr
	}
	return u, root, nil
}

func (s *Service) registerDownloadLocked(d *downloadEntry) DownloadTask {
	s.downloads = append(s.downloads, d)
	snap := clone(d.Task)
	s.Bus.Publish("download.state", map[string]any{"task": snap})
	return snap
}

func (s *Service) resolveManagedDataDir(u UserSettings, explicit, outDir, modelsSubdir, fallbackSubdir string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if models := s.modelsRoot(u); models != nil && strings.TrimSpace(*models) != "" {
		return filepath.Join(*models, modelsSubdir)
	}
	return filepath.Join(filepath.Dir(outDir), fallbackSubdir)
}

func (s *Service) activeDownloadLocked(kind, root, sourceURL, requestedSource string) (DownloadTask, bool) {
	return s.activeDownloadMatchLocked("", kind, root, sourceURL, requestedSource)
}

func (s *Service) activeDownloadMatchLocked(retryOf, kind, root, sourceURL, requestedSource string) (DownloadTask, bool) {
	inRoot := func(d *downloadEntry) bool {
		if root == "" {
			return true
		}
		if !filepath.IsAbs(d.Task.OutDir) {
			return false
		}
		_, err := Resolve(root, d.Task.OutDir)
		return err == nil
	}
	if retryOf != "" {
		for _, d := range s.downloads {
			if d.Task.State == "downloading" && d.retryOf == retryOf && inRoot(d) {
				return clone(d.Task), true
			}
		}
	}
	for _, d := range s.downloads {
		if d.Task.Kind != kind || d.Task.State != "downloading" || !inRoot(d) {
			continue
		}
		for _, want := range []string{sourceURL, requestedSource} {
			if want != "" && (d.Task.SourceUrl == want || (d.Task.RequestedSourceUrl != "" && d.Task.RequestedSourceUrl == want)) {
				return clone(d.Task), true
			}
		}
	}
	return DownloadTask{}, false
}

func (s *Service) resolveOutputWithRetryLocked(root, kind string, u UserSettings, sourceURL, reqOutName, base string, retry *downloadRetrySpec) (outName, outDir string, resume bool, partBytes int64, failure *ApiError) {
	if retry != nil && retry.prevOutDir != "" {
		if resolvedPrev, err := Resolve(root, retry.prevOutDir); err == nil {
			activeWriter, hasDone := false, false
			for _, other := range s.downloads {
				if other.Task.OutDir != resolvedPrev {
					continue
				}
				if other.Task.State == "downloading" {
					activeWriter = true
					break
				}
				if other.Task.State == "done" {
					hasDone = true
				}
			}
			canReuse := false
			if !activeWriter {
				if kind == "polystrata" {
					if hasDone {
						canReuse = isManagedPolystrataDir(root, u, resolvedPrev, sourceURL)
					} else if info, statErr := os.Lstat(resolvedPrev); os.IsNotExist(statErr) || (statErr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir()) {
						canReuse = true
					}
				} else if !hasDone {
					canReuse, partBytes = inspectResumeDirectory(resolvedPrev)
				}
			}
			if canReuse && ValidDownloadName(retry.prevOutName) {
				return retry.prevOutName, resolvedPrev, true, partBytes, nil
			}
		}
	}
	outName, outDir, failure = s.downloadOutputLocked(root, reqOutName, base)
	return outName, outDir, false, 0, failure
}

func retryTaskID(retry *downloadRetrySpec) string {
	if retry == nil {
		return ""
	}
	return retry.retryOf
}

func (s *Service) RetryDownload(taskID string) (DownloadTask, *ApiError) {
	origCopy, retry, apiErr := s.prepareRetryEntry(taskID)
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	return s.dispatchRetryDownload(origCopy, retry)
}

type retryEntrySnapshot struct {
	task            DownloadTask
	strata          *StrataSetupRequest
	polystrata      *PolystrataSetupRequest
	polystrataModel *PolystrataModelRequest
	followUpModel   *PolystrataModelRequest
	tokenEnv        string
	replaced        *replacedEngineTarget
}

func (s *Service) prepareRetryEntry(taskID string) (retryEntrySnapshot, *downloadRetrySpec, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var orig *downloadEntry
	for _, d := range s.downloads {
		if d.Task.TaskId == taskID {
			orig = d
			break
		}
	}
	if orig == nil {
		return retryEntrySnapshot{}, nil, Err("not_found")
	}
	if orig.Task.State != "failed" && orig.Task.State != "cancelled" {
		return retryEntrySnapshot{}, nil, Conflict("invalid_state")
	}
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return retryEntrySnapshot{}, nil, apiErr
	}
	snap := retryEntrySnapshot{
		task: clone(orig.Task), strata: clone(orig.strata), polystrata: clone(orig.polystrata),
		polystrataModel: clone(orig.polystrataModel), followUpModel: clone(orig.followUpModel),
		tokenEnv: orig.tokenEnv, replaced: orig.replacedEngine,
	}
	retry := &downloadRetrySpec{
		retryOf: taskID, prevOutName: snap.task.OutName, prevOutDir: snap.task.OutDir,
		displayName: snap.task.DisplayName, totalBytes: snap.task.TotalBytes, dataDir: orig.dataDir,
		modelSource: strings.TrimSpace(snap.task.ModelSource),
	}
	return snap, retry, nil
}

func (s *Service) dispatchRetryDownload(snap retryEntrySnapshot, retry *downloadRetrySpec) (DownloadTask, *ApiError) {
	switch snap.task.Kind {
	case ManagedStrataInstallMode:
		var req StrataSetupRequest
		if snap.strata != nil {
			req = *snap.strata
		}
		return s.createStrataSetup(req, snap.replaced, snap.task.OutDir)
	case "polystrata_model":
		if snap.polystrataModel != nil {
			return s.CreatePolystrataModelAcquire(*snap.polystrataModel)
		}
		return DownloadTask{}, Err("invalid_request")
	case "polystrata":
		var req PolystrataSetupRequest
		if snap.polystrata != nil {
			req = *snap.polystrata
			if retry.modelSource == "" {
				retry.modelSource = strings.TrimSpace(req.ModelSource)
			}
		} else {
			req.Source = snap.task.SourceUrl
		}
		return s.createPolystrataSetupWithRetry(req, "", snap.replaced, snap.followUpModel, retry)
	case "engine":
		if managedReq, ok := managedEngineRequestFromTask(snap.task); ok {
			return s.createManagedEngineInstallWithRetry(s.ctx, managedReq, retry)
		}
		return s.createEngineDownloadTaskWithRetry(engineDownloadSpec{
			source: snap.task.SourceUrl, displayName: snap.task.DisplayName, replaced: snap.replaced, retry: retry,
		})
	default:
		return s.createModelDownloadWithRetry(CreateDownloadRequest{SourceUrl: snap.task.SourceUrl}, snap.task.RequestedSourceUrl, snap.tokenEnv, retry)
	}
}
