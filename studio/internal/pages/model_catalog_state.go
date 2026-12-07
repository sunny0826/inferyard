package pages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type modelCatalogUIState struct {
	snapshots       map[string]inferyard.ModelCatalogSnapshot
	snapshotHashes  map[string]string
	loadingHashes   map[string]string
	curationFilter  string // "all", "verified", "pending"
	intentFilter    string // "all", "balanced", "coding", "fast", "quality", "long_context"
	engineFilter    string // "all", "mlx-lm", "llama-cpp", "strata", "ninfer", "vllm"
	onlyCompatible  bool
	batchPlanOpen   bool
	drawerOpen      bool
	drawerNodeKey   string
	drawerFamilyID  string
	drawerVariantID string
}

func (s *viewState) ensureModelCatalogUI() *modelCatalogUIState {
	st := &s.modelCatalog
	if st.snapshots == nil {
		st.snapshots = map[string]inferyard.ModelCatalogSnapshot{}
	}
	if st.snapshotHashes == nil {
		st.snapshotHashes = map[string]string{}
	}
	if st.loadingHashes == nil {
		st.loadingHashes = map[string]string{}
	}
	if st.curationFilter == "" {
		st.curationFilter = "all"
	}
	if st.intentFilter == "" {
		st.intentFilter = "all"
	}
	if st.engineFilter == "" {
		st.engineFilter = "all"
	}
	return st
}

type gpuSelection struct {
	backend   string
	vramBytes int64
	gpuLabel  string
}

func parseDeviceHardwareMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	if hw, _ := doc["hardware"].(map[string]any); hw != nil {
		return hw
	}
	return doc
}

func applyGPUDevice(dev map[string]any, platform string, ramBytes int64, sel *gpuSelection) bool {
	if dev == nil {
		return false
	}
	vendor := strings.ToLower(stringFromAny(dev["vendor"]))
	name := stringFromAny(dev["name"])
	mem := int64FromAny(dev["memory_total_bytes"])
	if platform == "Darwin" && (vendor == "apple" || dev["metal_supported"] == true) {
		sel.backend = "metal"
		sel.vramBytes = int64(float64(ramBytes) * 0.75)
		sel.gpuLabel = name
		return true
	}
	if vendor == "nvidia" && mem > sel.vramBytes {
		sel.backend = "cuda"
		sel.vramBytes = mem
		sel.gpuLabel = name
	} else if vendor == "amd" && sel.backend != "cuda" && mem > sel.vramBytes {
		sel.backend = "hip"
		sel.vramBytes = mem
		sel.gpuLabel = name
	}
	return false
}

func detectGPUFromHardwareMap(hw map[string]any, platform, defaultBackend string, ramBytes int64) gpuSelection {
	sel := gpuSelection{backend: defaultBackend}
	gpuMap, _ := hw["gpu"].(map[string]any)
	if devs, ok := gpuMap["devices"].([]any); ok {
		for _, item := range devs {
			dev, _ := item.(map[string]any)
			if applyGPUDevice(dev, platform, ramBytes, &sel) {
				break
			}
		}
	}
	if platform == "Darwin" && sel.backend == "metal" && sel.vramBytes == 0 && ramBytes > 0 {
		sel.vramBytes = int64(float64(ramBytes) * 0.75)
	}
	return sel
}

func hardwareProfileFromDeviceJSON(raw json.RawMessage) (platform, backend string, vramBytes, ramBytes, diskFree int64, gpuLabel string) {
	platform = defaultPlatformName()
	backend = "cpu"
	hw := parseDeviceHardwareMap(raw)
	if hw == nil {
		if platform == "Darwin" && runtime.GOARCH == "arm64" {
			backend = "metal"
		}
		return
	}
	if p, ok := hw["platform"].(string); ok && strings.TrimSpace(p) != "" {
		platform = p
	}
	if platform == "Darwin" {
		if arch := strings.ToLower(stringFromAny(hw["architecture"])); arch == "" || arch == "arm64" || arch == "aarch64" {
			backend = "metal"
		}
	}
	ramBytes = int64FromAny(hw["memory_total_bytes"])
	diskFree = int64FromAny(hw["models_disk_free_bytes"])
	if diskFree == 0 {
		diskFree = int64FromAny(hw["disk_free_bytes"])
	}
	sel := detectGPUFromHardwareMap(hw, platform, backend, ramBytes)
	backend, vramBytes, gpuLabel = sel.backend, sel.vramBytes, sel.gpuLabel
	return
}

func defaultPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Darwin"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

func int64FromAny(v any) int64 {
	switch x := v.(type) {
	case float64:
		if x > 0 {
			return int64(x)
		}
	case int64:
		if x > 0 {
			return x
		}
	}
	return 0
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func hardwareSnapshotHash(trimmed []byte) string {
	if len(trimmed) == 0 {
		return "empty"
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:8])
}

func (s *viewState) requestAsyncModelCatalog(st *modelCatalogUIState, nodeKey, hwHash string, trimmed []byte) {
	if s.service == nil || s.preview != nil || s.ready.CLI.Status != "ok" || st.loadingHashes[nodeKey] == hwHash {
		return
	}
	st.loadingHashes[nodeKey] = hwHash
	hwArg := append(json.RawMessage(nil), trimmed...)
	svc := s.service
	go func() {
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := svc.ModelCatalogForHardware(ctx, hwArg)
		s.runOnUI(func() {
			cur := s.ensureModelCatalogUI()
			if cur.loadingHashes[nodeKey] != hwHash {
				return
			}
			delete(cur.loadingHashes, nodeKey)
			if err == nil && len(snap.Families) > 0 {
				cur.snapshots[nodeKey] = snap
				cur.snapshotHashes[nodeKey] = hwHash
			}
		})
	}()
}

func (s *viewState) modelCatalogSnapshotFor(nodeKey string, rawDeviceJSON json.RawMessage) inferyard.ModelCatalogSnapshot {
	st := s.ensureModelCatalogUI()
	trimmed := bytes.TrimSpace(rawDeviceJSON)
	isRemoteNode := nodeKey != "" && nodeKey != "local"
	hwHash := hardwareSnapshotHash(trimmed)

	if snap, ok := st.snapshots[nodeKey]; ok && len(snap.Families) > 0 {
		if st.snapshotHashes[nodeKey] == hwHash || (st.snapshotHashes[nodeKey] == "" && (s.service == nil || s.preview != nil)) {
			return snap
		}
	}
	// Never probe local host hardware to evaluate a remote node whose snapshot is missing.
	if isRemoteNode && len(trimmed) == 0 {
		return inferyard.ModelCatalogSnapshot{}
	}
	s.requestAsyncModelCatalog(st, nodeKey, hwHash, trimmed)
	if len(trimmed) == 0 {
		return inferyard.ModelCatalogSnapshot{}
	}
	plat, backend, vram, ram, disk, gpuLabel := hardwareProfileFromDeviceJSON(trimmed)
	return core.BuildFallbackModelCatalogSnapshot(plat, backend, vram, ram, disk, gpuLabel)
}

func catalogFitStateKind(level string) stateKind {
	switch level {
	case "optimal":
		return stateSuccess
	case "fits":
		return stateInfo
	case "tight":
		return stateWarning
	case "hybrid":
		return stateActive
	default:
		return stateNeutral
	}
}

func catalogFitLabel(c *ui.Context, level string) string {
	switch level {
	case "optimal", "fits", "tight", "hybrid", "incompatible":
		return tr(c, "models.catalog.fit."+level)
	default:
		return tr(c, "models.catalog.fit.incompatible")
	}
}

func catalogFitReasonText(c *ui.Context, fit inferyard.ModelCatalogFit) string {
	switch fit.ReasonCode {
	case "optimal_headroom", "fits_recommended_context", "tight_memory", "hybrid_offload", "cpu_runs", "smaller_tier_available":
		return tr(c, "models.catalog.reason."+fit.ReasonCode)
	case "platform_unsupported", "backend_unsupported":
		return trf(c, "models.catalog.reason."+fit.ReasonCode, "val", fit.ReasonText)
	case "insufficient_vram", "insufficient_ram", "insufficient_disk":
		val := ""
		if fit.ReasonBytes != nil && *fit.ReasonBytes > 0 {
			val = catalogHumanSize(*fit.ReasonBytes)
		}
		return trf(c, "models.catalog.reason."+fit.ReasonCode, "val", val)
	default:
		return catalogFitLabel(c, fit.Level)
	}
}

func renderCatalogCurationBadge(c *ui.Context, tier string) {
	if tier == "verified" {
		inlineBadge(c, tr(c, "models.catalog.curation_badge.verified"), stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
		return
	}
	inlineBadge(c, tr(c, "models.catalog.curation_badge.pending"), stateWarning, badgeOptions{Size: sizeSM, Style: badgeOutline})
}

func renderCatalogMemoryBar(c *ui.Context, fit inferyard.ModelCatalogFit) {
	if fit.MemUsedBytes <= 0 || fit.MemCapBytes <= 0 {
		return
	}
	t := tokens(c)
	barColor := stateColor(c, catalogFitStateKind(fit.Level))
	fill := float32(fit.MemRatio)
	if fill < 0.06 {
		fill = 0.06
	}
	if fill > 1 {
		fill = 1
	}
	rest := 1 - fill
	usedGiB := float64(fit.MemUsedBytes) / float64(1<<30)
	capGiB := float64(fit.MemCapBytes) / float64(1<<30)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Row(c).Grow(1).Height(5).Radius(t.Radius.Full).Background(t.Color.BorderSubtle).Children(func() {
			ui.Box(c).Grow(fill).FillHeight().Radius(t.Radius.Full).Background(barColor)
			if rest > 0.005 {
				ui.Box(c).Grow(rest).FillHeight()
			}
		})
		mutedNum(c, trf(c, "models.catalog.mem_bar",
			"used", fmt.Sprintf("%.1f", usedGiB),
			"cap", fmt.Sprintf("%.0f", capGiB),
		)).FontSize(t.Type.ShellDetail).SingleLine()
	})
}
