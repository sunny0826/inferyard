package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	sweepSchemaVersion = 1
	SweepBundle        = "zh-core"

	SweepStateRunning     = "running"
	SweepStateInterrupted = "interrupted"
	SweepStateCompleted   = "completed"
	SweepStateCancelled   = "cancelled"

	SweepItemRunning = "running"
	SweepItemDone    = "done"
	SweepItemFailed  = "failed"
	SweepItemSkipped = "skipped"

	// SweepModeCombo is the two-round engine × model funnel; "" is the single-combo parameter grid.
	SweepModeCombo = "combo"

	sweepComboRound = 1
)

// SweepHardware freezes the target node's hardware at sweep start.
type SweepHardware struct {
	Hardware      json.RawMessage `json:"hardware"`
	CapturedAt    string          `json:"captured_at"`
	OS            string          `json:"os"`
	Arch          string          `json:"arch"`
	EngineVersion string          `json:"engine_version,omitempty"`
	// EngineVersions maps engine name to version for combo batches spanning several engines.
	EngineVersions map[string]string `json:"engine_versions,omitempty"`
}

type SweepItem struct {
	SweepPlanItem
	Command       []string              `json:"command,omitempty"`
	Round         int                   `json:"round"`
	Parent        *int                  `json:"parent,omitempty"`
	ServiceID     string                `json:"service_id,omitempty"`
	TaskID        string                `json:"task_id,omitempty"`
	RunID         string                `json:"run_id,omitempty"`
	RunPath       string                `json:"run_path,omitempty"`
	PriorTaskIDs  []string              `json:"prior_task_ids,omitempty"`
	PriorRunIDs   []string              `json:"prior_run_ids,omitempty"`
	PriorRunPaths []string              `json:"prior_run_paths,omitempty"`
	ReportPath    string                `json:"report_path,omitempty"`
	Metrics       *ReportCompareMetrics `json:"metrics,omitempty"`
	Exclusivity   string                `json:"exclusivity,omitempty"`
	Error         *ApiError             `json:"error,omitempty"`
	LogTail       []string              `json:"log_tail,omitempty"`
	StartedAt     string                `json:"started_at,omitempty"`
	FinishedAt    string                `json:"finished_at,omitempty"`
}

type SweepRecord struct {
	SchemaVersion  int                    `json:"schema_version"`
	ID             string                 `json:"id"`
	NodeID         string                 `json:"node_id"`
	State          string                 `json:"state"`
	CreatedAt      string                 `json:"created_at"`
	UpdatedAt      string                 `json:"updated_at"`
	Family         string                 `json:"family"`
	Base           StandaloneStartRequest `json:"base"`
	Axes           []SweepAxis            `json:"axes"`
	Bundle         string                 `json:"bundle"`
	ReasoningMode  string                 `json:"reasoning_mode,omitempty"`
	SpeedFloorTPS  float64                `json:"speed_floor_tps"`
	Hardware       SweepHardware          `json:"hardware"`
	Items          []SweepItem            `json:"items"`
	Mode           string                 `json:"mode,omitempty"`
	Combo          *SweepCombo            `json:"combo,omitempty"`
	Recommendation *SweepRecommendation   `json:"recommendation,omitempty"`
}

// SweepCombo holds the round-1 inputs and, once round 1 ends, the frozen promotion list.
type SweepCombo struct {
	Engines      []string          `json:"engines"`
	Models       []string          `json:"models"`
	ContextSize  int64             `json:"context_size"`
	PromoteK     int               `json:"promote_k"`
	TieQuestions int               `json:"tie_questions"`
	Round2Axes   []SweepFamilyAxes `json:"round2_axes,omitempty"`
	Promoted     []int             `json:"promoted,omitempty"`
	PromotedAt   string            `json:"promoted_at,omitempty"`
	// PromotedSpeedMetric is the speed metric round 1 was ranked by when Promoted froze.
	PromotedSpeedMetric string `json:"promoted_speed_metric,omitempty"`
}

// SweepFamilyAxes is the round-2 grid applied to every promoted combo of one engine family.
type SweepFamilyAxes struct {
	Family string      `json:"family"`
	Axes   []SweepAxis `json:"axes"`
}

func (rec SweepRecord) IsCombo() bool { return rec.Mode == SweepModeCombo && rec.Combo != nil }

func (c *SweepCombo) round2Axes(family string) []SweepAxis {
	for _, fa := range c.Round2Axes {
		if fa.Family == family {
			return fa.Axes
		}
	}
	return nil
}

func (s *Service) sweepsWorkspace() (string, *ApiError) {
	root := workspaceRoot(s.userSettings())
	if root == nil || *root == "" {
		return "", Conflict("settings_incomplete")
	}
	return *root, nil
}

func validSweepID(id string) bool {
	return id != "" && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

// realEntry reports whether path is absent or an existing non-symlink of the wanted kind.
func realEntry(path string, wantDir bool) bool {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return info.IsDir() == wantDir && (wantDir || info.Mode().IsRegular())
}

func (s *Service) sweepsRootDir() (string, string, *ApiError) {
	ws, apiErr := s.sweepsWorkspace()
	if apiErr != nil {
		return "", "", apiErr
	}
	canonWs, err := canonical(ws)
	if err != nil {
		return "", "", Err("invalid_input")
	}
	root := filepath.Join(canonWs, "sweeps")
	if !realEntry(root, true) {
		return "", "", Err("invalid_input")
	}
	return canonWs, root, nil
}

// sweepPath rejects any symlink on sweeps/<id>/sweep.json so files stay where ListSweeps looks.
func (s *Service) sweepPath(id string) (string, *ApiError) {
	if !validSweepID(id) {
		return "", Err("invalid_input")
	}
	canonWs, root, apiErr := s.sweepsRootDir()
	if apiErr != nil {
		return "", apiErr
	}
	dir := filepath.Join(root, id)
	path := filepath.Join(dir, "sweep.json")
	if !realEntry(dir, true) || !realEntry(path, false) {
		return "", Err("invalid_input")
	}
	if resolved, err := Resolve(canonWs, filepath.Join("sweeps", id, "sweep.json")); err != nil || resolved != path {
		return "", Err("invalid_input")
	}
	return path, nil
}

func validSweepItem(it SweepItem) bool {
	switch it.Status {
	case SweepItemPending, SweepItemExcluded, SweepItemRunning, SweepItemDone, SweepItemFailed, SweepItemSkipped:
	default:
		return false
	}
	r := it.Request
	if r.LANAccess || r.Port != 0 || r.PresetName != "" {
		return false
	}
	return validateStoredSweepRequest(r) == nil && validateEngineArgsCredentials(it.Params.ExtraArgs) == nil &&
		validateEngineArgsCredentials(it.Command) == nil
}

func validSweepRecord(rec SweepRecord, id string) bool {
	switch rec.State {
	case SweepStateRunning, SweepStateInterrupted, SweepStateCompleted, SweepStateCancelled:
	default:
		return false
	}
	_, createdErr := time.Parse(time.RFC3339Nano, rec.CreatedAt)
	hw := bytes.TrimSpace(rec.Hardware.Hardware)
	if rec.SchemaVersion != sweepSchemaVersion || rec.ID != id || createdErr != nil || len(rec.Items) == 0 ||
		validateStoredSweepRequest(rec.Base) != nil ||
		len(hw) == 0 || hw[0] != '{' || !json.Valid(hw) {
		return false
	}
	switch rec.Mode {
	case "":
	case SweepModeCombo:
		if c := rec.Combo; c == nil || len(c.Engines) == 0 || len(c.Models) == 0 || c.PromoteK <= 0 {
			return false
		}
	default:
		return false
	}
	for _, it := range rec.Items {
		if !validSweepItem(it) {
			return false
		}
	}
	if r := rec.Recommendation; r != nil && r.Index != nil {
		if _, ok := rec.ItemByIndex(*r.Index); !ok {
			return false
		}
	}
	return true
}

// ItemByIndex finds an item by its stable Index rather than slice position.
func (rec SweepRecord) ItemByIndex(idx int) (SweepItem, bool) {
	for _, it := range rec.Items {
		if it.Index == idx {
			return it, true
		}
	}
	return SweepItem{}, false
}

// saveSweep validates like LoadSweep before touching disk, then updates rec on success.
func (s *Service) saveSweep(rec *SweepRecord) *ApiError {
	if rec == nil {
		return Err("invalid_input")
	}
	next := *rec
	next.SchemaVersion = sweepSchemaVersion
	next.UpdatedAt = now()
	if !validSweepRecord(next, next.ID) {
		return Err("invalid_input")
	}
	path, apiErr := s.sweepPath(next.ID)
	if apiErr != nil {
		return apiErr
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return Err("internal_error")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Err("io_error")
	}
	if err := writeFileAtomic(dir, path, raw, 0o644); err != nil {
		return Err("io_error")
	}
	*rec = next
	return nil
}

// LoadSweep reads one persisted sweep batch, backfilling legacy QualityComplete from reports on demand.
func (s *Service) LoadSweep(id string) (SweepRecord, *ApiError) {
	return s.loadSweep(id, true)
}

func (s *Service) loadSweep(id string, backfillMetrics bool) (SweepRecord, *ApiError) {
	return s.loadSweepInterleaved(id, backfillMetrics, nil)
}

// loadSweepInterleaved reads one batch; interleave runs after the first read so tests can
// reproduce a batch that writes its terminal state and releases the lock mid-load.
func (s *Service) loadSweepInterleaved(id string, backfillMetrics bool, interleave func()) (SweepRecord, *ApiError) {
	path, apiErr := s.sweepPath(id)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	// Sample the active lock before reading: a batch that releases it while we read has
	// already written its terminal state, so a stale "running" must not become interrupted.
	wasActive := s.ActiveSweepID() == id
	rec, apiErr := readSweepRecord(path, id)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	if interleave != nil {
		interleave()
	}
	if rec.State == SweepStateRunning && s.ActiveSweepID() != id {
		if wasActive {
			if reread, err := readSweepRecord(path, id); err == nil {
				rec = reread
			}
		}
		if rec.State == SweepStateRunning && s.ActiveSweepID() != id {
			rec.State = SweepStateInterrupted
		}
	}
	if backfillMetrics {
		s.backfillSweepQualityComplete(&rec)
	}
	return rec, nil
}

func readSweepRecord(path, id string) (SweepRecord, *ApiError) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SweepRecord{}, Err("not_found")
	}
	if err != nil {
		return SweepRecord{}, Err("io_error")
	}
	var rec SweepRecord
	if json.Unmarshal(raw, &rec) != nil || !validSweepRecord(rec, id) {
		return SweepRecord{}, Err("sweep_corrupt")
	}
	return rec, nil
}

func (s *Service) backfillSweepQualityComplete(rec *SweepRecord) {
	for i := range rec.Items {
		it := &rec.Items[i]
		if it.Metrics == nil || it.Metrics.QualityComplete != nil || strings.TrimSpace(it.ReportPath) == "" {
			continue
		}
		rep, apiErr := s.ReportIndex(it.ReportPath)
		if apiErr != nil || rep == nil || len(rep.Runs) == 0 {
			continue
		}
		var matched *ReportRun
		if id := strings.TrimSpace(it.RunID); id != "" {
			for j := range rep.Runs {
				if rep.Runs[j].Source.RunID == id {
					matched = &rep.Runs[j]
					break
				}
			}
		} else if len(rep.Runs) == 1 {
			matched = &rep.Runs[0]
		}
		if matched == nil {
			continue
		}
		complete := matched.Dashboard.Quality.Complete
		it.Metrics.QualityComplete = &complete
		if !complete {
			it.Metrics.Rate = nil
		} else if it.Metrics.Rate == nil && it.Metrics.Passed != nil && it.Metrics.Valid != nil && *it.Metrics.Valid > 0 {
			rate := float64(*it.Metrics.Passed) / float64(*it.Metrics.Valid)
			it.Metrics.Rate = &rate
		}
	}
}

// ListSweeps returns readable batches newest first; unreadable directories are skipped.
func (s *Service) ListSweeps() ([]SweepRecord, *ApiError) {
	out, _, apiErr := s.ListSweepsStatus()
	return out, apiErr
}

// ListSweepsStatus returns readable batches newest first along with the count of skipped unreadable batch directories.
func (s *Service) ListSweepsStatus() ([]SweepRecord, int, *ApiError) {
	_, root, apiErr := s.sweepsRootDir()
	if apiErr != nil {
		return nil, 0, apiErr
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []SweepRecord{}, 0, nil
	}
	if err != nil {
		return nil, 0, Err("io_error")
	}
	out := []SweepRecord{}
	skipped := 0
	for _, e := range entries {
		if !e.IsDir() || !validSweepID(e.Name()) {
			continue
		}
		rec, apiErr := s.loadSweep(e.Name(), false)
		if apiErr != nil {
			skipped++
			log.Printf("sweep list: skip %s: %s", e.Name(), apiErr.Code)
			continue
		}
		out = append(out, rec)
	}
	created := func(r SweepRecord) time.Time { t, _ := time.Parse(time.RFC3339Nano, r.CreatedAt); return t }
	sort.SliceStable(out, func(i, j int) bool { return created(out[i]).After(created(out[j])) })
	return out, skipped, nil
}

func extractHardware(snapshot json.RawMessage) json.RawMessage {
	var doc struct {
		Hardware json.RawMessage `json:"hardware"`
	}
	if json.Unmarshal(snapshot, &doc) != nil || len(bytes.TrimSpace(doc.Hardware)) == 0 || bytes.Equal(bytes.TrimSpace(doc.Hardware), []byte("null")) {
		return nil
	}
	return doc.Hardware
}

func sweepContextError(ctx context.Context) *ApiError {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Err("device_check_timeout")
	}
	return Err("cancelled")
}

func isRefreshInProgress(apiErr *ApiError) bool {
	return apiErr != nil && apiErr.Code == "conflict" && apiErr.Details["reason"] == "refresh_in_progress"
}

// captureSweepHardware waits out any in-flight check, then freezes a fresh one started at or after `after`.
func (s *Service) captureSweepHardware(ctx context.Context, engineNames []string, after time.Time) (SweepHardware, *ApiError) {
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	versions := map[string]string{}
	for _, name := range engineNames {
		engine, ok := findRegistryEntry(s.registry().engines, name)
		if !ok {
			return SweepHardware{}, Err("not_found")
		}
		versions[name] = engine.engine.Version
	}
	if len(versions) == 0 {
		return SweepHardware{}, Err("not_found")
	}
	if _, apiErr := s.awaitDeviceRefresh(ctx); apiErr != nil {
		return SweepHardware{}, apiErr
	}
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	if apiErr := s.RefreshDevice(); apiErr != nil && !isRefreshInProgress(apiErr) {
		return SweepHardware{}, apiErr
	}
	device, apiErr := s.awaitDeviceRefresh(ctx)
	if apiErr != nil {
		return SweepHardware{}, apiErr
	}
	if device.LastError != nil {
		return SweepHardware{}, device.LastError
	}
	hw := extractHardware(device.Snapshot)
	if hw == nil || device.CapturedAt == nil {
		return SweepHardware{}, Err("device_check_unavailable")
	}
	if at, err := time.Parse(time.RFC3339Nano, *device.CapturedAt); err != nil || at.Before(after) {
		return SweepHardware{}, Err("device_check_unavailable")
	}
	out := SweepHardware{Hardware: hw, CapturedAt: *device.CapturedAt, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if len(engineNames) == 1 {
		out.EngineVersion = versions[engineNames[0]]
	} else {
		out.EngineVersions = versions
	}
	return out, nil
}

// awaitDeviceRefresh waits until no device check is running.
func (s *Service) awaitDeviceRefresh(ctx context.Context) (DeviceResponse, *ApiError) {
	var wake <-chan struct{}
	if s.Bus != nil {
		var unsub func()
		wake, unsub, _ = s.Bus.Subscribe()
		defer unsub()
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return DeviceResponse{}, sweepContextError(ctx)
		}
		if device := s.Device(); !device.Refreshing {
			return device, nil
		}
		select {
		case <-ctx.Done():
			return DeviceResponse{}, sweepContextError(ctx)
		case <-wake:
		case <-ticker.C:
		}
	}
}
