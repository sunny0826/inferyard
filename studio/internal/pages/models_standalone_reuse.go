package pages

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

const (
	defaultBenchmarkContextSize      int64 = 8192
	reasoningSVGDefaultContextSize   int64 = 32768
	polystrataMinReusableContextSize int64 = 4096
)

func (s *viewState) svgBundleSelected() bool {
	return s != nil && slices.Contains(s.checkedBundles(), inferyard.DefaultBundlePelican)
}

func (s *viewState) reasoningSVGBundleSelected() bool {
	return s.svgBundleSelected() && s.effectiveReasoningMode() == core.ReasoningModeOn
}

func (s *viewState) benchmarkDefaultContext(modelAsset core.ModelAsset, hasModel bool, floor int64) int64 {
	var target int64
	switch {
	case s.reasoningSVGBundleSelected():
		target = reasoningSVGDefaultContextSize
	case s.svgBundleSelected():
		target = defaultBenchmarkContextSize
	default:
		return floor
	}
	if target <= floor {
		return floor
	}
	// For strata_pack, ContextLength holds the pack's launch --max-context rather than a training cap.
	if hasModel && modelAsset.Format != "strata_pack" && modelAsset.ContextLength != nil && *modelAsset.ContextLength > 0 && *modelAsset.ContextLength < target {
		return max(floor, *modelAsset.ContextLength)
	}
	return target
}

func (s *viewState) minReusableStandaloneContext(family string, modelAsset core.ModelAsset, hasModel bool) int64 {
	if inferyard.IsStrataServerFamily(family) {
		return s.benchmarkDefaultContext(modelAsset, hasModel, polystrataMinReusableContextSize)
	}
	return s.benchmarkDefaultContext(modelAsset, hasModel, defaultBenchmarkContextSize)
}

func (s *viewState) reusableStandaloneService(modelName, engineName string) (core.EngineState, bool) {
	if s == nil || modelName == "" || engineName == "" {
		return core.EngineState{}, false
	}
	eng, hasEng := s.findEngineAsset(engineName)
	if !hasEng {
		return core.EngineState{}, false
	}
	family := eng.Family
	if family == "" && eng.Kind != "local_installation" {
		family = "llama-cpp"
	}
	if family == "lmstudio" || family == "mlx-lm" || family == "ninfer" {
		return core.EngineState{}, false
	}
	active := s.activeStandaloneServices()
	if len(active) != 1 {
		return core.EngineState{}, false
	}
	modelAsset, hasModel := s.findModelAsset(modelName)
	st := active[0]
	if st.State != "running" || st.Pid <= 0 || st.LANAccess || core.HasForbiddenStandaloneExtraArgs(st.ExtraArgs) {
		return core.EngineState{}, false
	}
	modelMatch := (st.ModelName != "" && st.ModelName == modelName) ||
		displayName(st.Model) == modelName ||
		(hasModel && standaloneServiceMatchesModel(st, modelAsset))
	stFamily := st.Family
	if stFamily == "" {
		stFamily = "llama-cpp"
	}
	exeMatch := eng.Kind == "local_installation" || eng.Path == "" || st.Executable == "" ||
		filepath.Base(eng.Path) == filepath.Base(st.Executable)
	engineMatch := st.EngineName == engineName || (st.EngineName == "" && stFamily == family && exeMatch)
	if !modelMatch || !engineMatch {
		return core.EngineState{}, false
	}
	minCtx := s.minReusableStandaloneContext(family, modelAsset, hasModel)
	if inferyard.IsStrataServerFamily(family) {
		effectiveCtx := st.ContextSize
		if effectiveCtx <= 0 {
			effectiveCtx = polystrataMinReusableContextSize
		}
		if effectiveCtx < minCtx {
			return core.EngineState{}, false
		}
	} else if st.ContextSize < minCtx {
		return core.EngineState{}, false
	}
	port := st.Port
	if port <= 0 {
		if localURL, ok := serviceLocalURL(st); ok {
			if idx := strings.LastIndex(localURL, ":"); idx >= 0 {
				port, _ = strconv.Atoi(localURL[idx+1:])
			}
		}
	}
	if port <= 0 {
		return core.EngineState{}, false
	}
	reused := st
	reused.Port = port
	reused.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", port)
	return reused, true
}

func (s *viewState) standaloneRunningForBenchmarkConflict() bool {
	return len(s.activeStandaloneServices()) > 0
}

func (s *viewState) guardStandaloneForBenchmark(action func()) bool {
	if !s.standaloneRunningForBenchmarkConflict() {
		return true
	}
	s.standalone.benchmarkConfirm = true
	s.standalone.benchmarkAction = action
	return false
}
