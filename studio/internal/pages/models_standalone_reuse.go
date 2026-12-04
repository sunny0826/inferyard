package pages

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
)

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
	if family == "polystrata" {
		if st.ContextSize > 0 && st.ContextSize < 4096 {
			return core.EngineState{}, false
		}
	} else if st.ContextSize < 8192 {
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
