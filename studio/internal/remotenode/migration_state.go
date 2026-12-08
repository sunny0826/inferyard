package remotenode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/studio/internal/core/proctree"
)

// MigrationFileName is the shared state file written by Python RuntimeMigrator
// and updated atomically to committed by the Go candidate upon Hub commit.
const MigrationFileName = "migration.json"

// MarkMigrationCommitted atomically updates <state_dir>/migration.json with
// state="committed", committed_at, and candidate_pid while preserving existing fields.
func MarkMigrationCommitted(stateDir, migrationID string) error {
	if err := requireRealDir(stateDir); err != nil {
		return err
	}
	if strings.TrimSpace(migrationID) == "" {
		return errors.New("migration_id is required")
	}
	path := filepath.Join(stateDir, MigrationFileName)
	doc, err := readExistingJSONMap(path)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	pid := os.Getpid()
	doc["migration_id"] = migrationID
	doc["state"] = "committed"
	doc["committed_at"] = now
	doc["updated_at"] = now
	doc["candidate_pid"] = pid
	if ticks, err := proctree.StartTicks(int64(pid)); err == nil && ticks > 0 {
		doc["candidate_start_ticks"] = ticks
	}
	return writeAtomicPrivateJSON(path, doc)
}

func readExistingJSONMap(path string) (map[string]any, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]any), nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", filepath.Base(path), err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular non-symlink file", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return make(map[string]any), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}
	return doc, nil
}

func readJSONStringField(path, key string) string {
	doc, err := readExistingJSONMap(path)
	if err != nil {
		return ""
	}
	raw, ok := doc[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(raw)
}

func writeAtomicPrivateJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := writeAndSyncTempFile(tmp, tmpName, data); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeAndSyncTempFile(tmp *os.File, tmpName string, data []byte) error {
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, 0o600); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	return tmp.Close()
}
