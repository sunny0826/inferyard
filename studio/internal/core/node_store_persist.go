package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const nodePersistDebounce = 150 * time.Millisecond

func (m *NodeManager) snapshotStoreLocked() (uint64, []byte, error) {
	records := make([]NodeRecord, 0, len(m.records))
	for _, r := range m.records {
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].NodeID < records[j].NodeID })
	raw, err := json.MarshalIndent(nodeStoreFile{Version: 1, Nodes: records, LocalDisplayName: m.localDisplayName}, "", "  ")
	if err != nil {
		return 0, nil, err
	}
	m.persistGen++
	return m.persistGen, append(raw, '\n'), nil
}

func (m *NodeManager) writeStoreBytes(gen uint64, raw []byte) error {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	if gen < m.writtenGen {
		return nil
	}
	dir := filepath.Dir(m.storePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(dir, m.storePath, raw, 0o600); err != nil {
		return err
	}
	m.writtenGen = gen
	return nil
}

func (m *NodeManager) schedulePersistLocked() {
	m.persistDirty = true
	if m.persistWake != nil {
		select {
		case m.persistWake <- struct{}{}:
		default:
		}
	}
}

func (m *NodeManager) flushPendingPersist() {
	m.mu.Lock()
	if !m.persistDirty {
		m.mu.Unlock()
		return
	}
	gen, raw, err := m.snapshotStoreLocked()
	if err == nil {
		m.persistDirty = false
	}
	m.mu.Unlock()
	if err == nil {
		_ = m.writeStoreBytes(gen, raw)
	}
}

func (m *NodeManager) runPersistLoop() {
	var timer *time.Timer
	var timerCh <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		m.flushPendingPersist()
	}()
	for {
		select {
		case <-m.done:
			return
		case <-m.service.ctx.Done():
			return
		case <-m.persistWake:
			if timer == nil {
				timer = time.NewTimer(nodePersistDebounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(nodePersistDebounce)
			}
			timerCh = timer.C
		case <-timerCh:
			timerCh = nil
			m.flushPendingPersist()
		}
	}
}
