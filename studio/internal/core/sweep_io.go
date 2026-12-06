package core

import (
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"time"
)

func renameRetryWindows(oldPath, newPath string) error {
	var err error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 6
	}
	for i := range attempts {
		if err = os.Rename(oldPath, newPath); err == nil {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
		}
	}
	return err
}

func readFileRetryWindows(path string) ([]byte, error) {
	var raw []byte
	var err error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 6
	}
	for i := range attempts {
		raw, err = os.ReadFile(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return raw, err
		}
		if i+1 < attempts {
			time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
		}
	}
	return nil, err
}

func (s *Service) writeSweepFile(dir, path string, raw []byte) *ApiError {
	s.sweepIOMu.Lock()
	defer s.sweepIOMu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Err("io_error")
	}
	if err := writeFileAtomic(dir, path, raw, 0o644); err != nil {
		return Err("io_error")
	}
	return nil
}

func (s *Service) readSweepRecord(path, id string) (SweepRecord, *ApiError) {
	s.sweepIOMu.RLock()
	raw, err := readFileRetryWindows(path)
	s.sweepIOMu.RUnlock()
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
