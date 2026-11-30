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
)

// SweepHardware freezes the target node's hardware at sweep start.
type SweepHardware struct {
	Hardware      json.RawMessage `json:"hardware"`
	CapturedAt    string          `json:"captured_at"`
	OS            string          `json:"os"`
	Arch          string          `json:"arch"`
	EngineVersion string          `json:"engine_version,omitempty"`
}

type SweepItem struct {
	SweepPlanItem
	Command     []string              `json:"command,omitempty"`
	ServiceID   string                `json:"service_id,omitempty"`
	TaskID      string                `json:"task_id,omitempty"`
	RunPath     string                `json:"run_path,omitempty"`
	ReportPath  string                `json:"report_path,omitempty"`
	Metrics     *ReportCompareMetrics `json:"metrics,omitempty"`
	Exclusivity string                `json:"exclusivity,omitempty"`
	Error       *ApiError             `json:"error,omitempty"`
	LogTail     []string              `json:"log_tail,omitempty"`
	StartedAt   string                `json:"started_at,omitempty"`
	FinishedAt  string                `json:"finished_at,omitempty"`
}

type SweepRecord struct {
	SchemaVersion int                    `json:"schema_version"`
	ID            string                 `json:"id"`
	NodeID        string                 `json:"node_id"`
	State         string                 `json:"state"`
	CreatedAt     string                 `json:"created_at"`
	UpdatedAt     string                 `json:"updated_at"`
	Family        string                 `json:"family"`
	Base          StandaloneStartRequest `json:"base"`
	Axes          []SweepAxis            `json:"axes"`
	Bundle        string                 `json:"bundle"`
	ReasoningMode string                 `json:"reasoning_mode,omitempty"`
	SpeedFloorTPS float64                `json:"speed_floor_tps"`
	Hardware      SweepHardware          `json:"hardware"`
	Items         []SweepItem            `json:"items"`
}

func (s *Service) sweepsRoot() (string, *ApiError) {
	root := workspaceRoot(s.userSettings())
	if root == nil || *root == "" {
		return "", Conflict("settings_incomplete")
	}
	return filepath.Join(*root, "sweeps"), nil
}

func (s *Service) sweepPath(id string) (string, *ApiError) {
	root, apiErr := s.sweepsRoot()
	if apiErr != nil {
		return "", apiErr
	}
	if id == "" || filepath.Base(id) != id {
		return "", Err("invalid_input")
	}
	path, err := Resolve(root, filepath.Join(id, "sweep.json"))
	if err != nil {
		return "", Err("invalid_input")
	}
	return path, nil
}

func (s *Service) saveSweep(rec *SweepRecord) *ApiError {
	path, apiErr := s.sweepPath(rec.ID)
	if apiErr != nil {
		return apiErr
	}
	rec.SchemaVersion = sweepSchemaVersion
	rec.UpdatedAt = now()
	raw, err := json.MarshalIndent(rec, "", "  ")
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
	return nil
}

// LoadSweep reads one persisted sweep batch.
func (s *Service) LoadSweep(id string) (SweepRecord, *ApiError) {
	path, apiErr := s.sweepPath(id)
	if apiErr != nil {
		return SweepRecord{}, apiErr
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SweepRecord{}, Err("not_found")
	}
	if err != nil {
		return SweepRecord{}, Err("io_error")
	}
	var rec SweepRecord
	if json.Unmarshal(raw, &rec) != nil || rec.SchemaVersion != sweepSchemaVersion || rec.ID != id {
		return SweepRecord{}, Err("sweep_corrupt")
	}
	return rec, nil
}

// ListSweeps returns readable batches newest first; unreadable directories are skipped.
func (s *Service) ListSweeps() ([]SweepRecord, *ApiError) {
	root, apiErr := s.sweepsRoot()
	if apiErr != nil {
		return nil, apiErr
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []SweepRecord{}, nil
	}
	if err != nil {
		return nil, Err("io_error")
	}
	out := []SweepRecord{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		rec, apiErr := s.LoadSweep(e.Name())
		if apiErr != nil {
			log.Printf("sweep list: skip %s: %s", e.Name(), apiErr.Code)
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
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

// captureSweepHardware runs a fresh device check and freezes its hardware section.
func (s *Service) captureSweepHardware(ctx context.Context, engineName string) (SweepHardware, *ApiError) {
	if apiErr := s.RefreshDevice(); apiErr != nil && apiErr.Code != "refresh_in_progress" {
		return SweepHardware{}, apiErr
	}
	for {
		device := s.Device()
		if !device.Refreshing {
			if device.LastError != nil {
				return SweepHardware{}, device.LastError
			}
			hw := extractHardware(device.Snapshot)
			if hw == nil || device.CapturedAt == nil {
				return SweepHardware{}, Err("device_check_unavailable")
			}
			out := SweepHardware{Hardware: hw, CapturedAt: *device.CapturedAt, OS: runtime.GOOS, Arch: runtime.GOARCH}
			if engine, ok := findRegistryEntry(s.registry().engines, engineName); ok {
				out.EngineVersion = engine.engine.Version
			}
			return out, nil
		}
		select {
		case <-ctx.Done():
			return SweepHardware{}, stopContextError(ctx)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
