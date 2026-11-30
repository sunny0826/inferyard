package core

import (
	"testing"

	"inferyard/studio/internal/inferyard"
)

func TestRemoteEngineNamesStayStableAcrossCPUAndCUDABuilds(t *testing.T) {
	cpu := inferyard.ScannedEngine{Family: "llama-cpp", Version: "b1", Distribution: "b1-cpu", Path: "/e/cpu/llama-server"}
	cuda := inferyard.ScannedEngine{Family: "llama-cpp", Version: "b1", Distribution: "b1-cuda", Path: "/e/cuda/llama-server"}
	vllm := inferyard.ScannedEngine{Family: "vllm", Version: "0.31.0", Path: "/e/vllm/venv/bin/python3"}
	for _, order := range [][]inferyard.ScannedEngine{{cpu, cuda}, {cuda, cpu}} {
		seen := map[string]int{}
		names := map[string]string{}
		for _, eng := range order {
			names[eng.Path] = remoteEngineDisplayName(eng, seen)
		}
		if names[cpu.Path] != "llama-cpp · b1-cpu" || names[cuda.Path] != "llama-cpp · b1-cuda" {
			t.Fatalf("names depend on scan order: %v", names)
		}
	}
	if got := remoteEngineDisplayName(vllm, map[string]int{}); got != "vllm · 0.31.0" {
		t.Fatalf("engine without distribution = %q", got)
	}
}
