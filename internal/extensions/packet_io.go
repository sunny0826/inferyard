package extensions

import (
	"io"
	"os"
	"path/filepath"
	"sort"

	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/reporting"
)

// SavePacket validates, reduces, and seals an offline fixture extension packet.
func SavePacket(outDir string, packet map[string]any, origin, sourceIdentity string) (string, map[string]any, error) {
	if origin == "" {
		origin = "offline_fixture"
	}
	summary, err := reporting.ReduceExtensionPacket(packet)
	if err != nil {
		return "", nil, err
	}
	store, err := OpenExtensionJournal(outDir, nil, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = store.Close() }()
	runDoc := map[string]any{
		"kind":               "extension_packet.v2",
		"origin":             origin,
		"tool_source_sha256": sourceIdentity,
		"evidence_kind":      packet["evidence_kind"],
	}
	if err := store.Snapshot("run.json", runDoc); err != nil {
		return "", nil, err
	}
	if err := store.Snapshot("packet.json", packet); err != nil {
		return "", nil, err
	}
	if err := store.Snapshot("summary.json", summary); err != nil {
		return "", nil, err
	}
	if err := store.Seal(nil); err != nil {
		return "", nil, err
	}
	return store.Path(), summary, nil
}

func writeLiveSnapshots(
	store *ExtensionJournal,
	sourceID string,
	plan, cfg, bundle, identity map[string]any,
	extra ...[2]any,
) error {
	items := [][2]any{
		{"run.json", map[string]any{
			"kind":               "extension_packet.v2",
			"origin":             "live_driver",
			"evidence_kind":      "live",
			"tool_source_sha256": sourceID,
		}},
		{"plan.json", plan},
		{"config.frozen.json", cfg},
		{"bundle.json", bundle},
		{"identity.json", identity},
	}
	items = append(items, extra...)
	for _, pair := range items {
		if err := store.Snapshot(pair[0].(string), pair[1]); err != nil {
			return err
		}
	}
	return nil
}

func collectChildEvidence(packetRoot string) ([]map[string]any, error) {
	armsDir := filepath.Join(packetRoot, "observer-arms")
	entries, err := os.ReadDir(armsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []map[string]any{}, nil
		}
		return nil, err
	}
	children := []map[string]any{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		manifestPath := filepath.Join(armsDir, entry.Name(), "manifest.json")
		if info, sErr := os.Lstat(manifestPath); sErr != nil || !info.Mode().IsRegular() {
			continue
		}
		sha, _, hErr := evidence.SHA256File(manifestPath)
		if hErr != nil {
			return nil, hErr
		}
		rel := filepath.ToSlash(filepath.Join("observer-arms", entry.Name()))
		children = append(children, map[string]any{
			"path":            rel,
			"manifest_sha256": sha,
		})
	}
	sort.Slice(children, func(i, j int) bool {
		return asString(children[i]["path"]) < asString(children[j]["path"])
	})
	return children, nil
}

func finalizeLivePacket(
	store *ExtensionJournal,
	lock *hostlock.Lock,
	packet map[string]any,
) (string, map[string]any, error) {
	summary, err := reporting.ReduceExtensionPacket(packet)
	if err != nil {
		return "", nil, err
	}
	if err := store.Snapshot("packet.json", packet); err != nil {
		return "", nil, err
	}
	if err := store.Snapshot("summary.json", summary); err != nil {
		return "", nil, err
	}
	children, err := collectChildEvidence(store.Path())
	if err != nil {
		return "", nil, err
	}
	if err := store.Snapshot("child-evidence.json", children); err != nil {
		return "", nil, err
	}
	if err := store.Seal(nil); err != nil {
		return "", nil, err
	}
	if err := lock.MarkClean(); err != nil {
		return "", nil, err
	}
	return store.Path(), summary, nil
}

func writeStopSnapshot(store *ExtensionJournal, drained bool, extra map[string]any) error {
	doc := map[string]any{
		"completed":            false,
		"drain_confirmed":      drained,
		"raw_events_preserved": true,
		"automatic_retries":    int64(0),
	}
	for k, v := range extra {
		doc[k] = v
	}
	if err := store.Snapshot("stop.json", doc); err != nil {
		return err
	}
	return store.Seal(nil)
}

func writeAllBytes(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
