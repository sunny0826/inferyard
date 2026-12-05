package core

import (
	"testing"

	"inferyard/studio/internal/inferyard"
)

func TestStartupFromDescriptionPreservesStrataModelKind(t *testing.T) {
	workspace := "/workspace"
	startup := startupFromDescription(inferyard.CandidateDescription{
		Definition: "local-engine-description.v2",
		Family:     inferyard.PolystrataFamily,
		Launch: inferyard.CandidateLaunch{
			Kind: "direct_process", Argv: []string{"/strata/python", "/strata/server.py"},
			WorkingDirectory: &workspace, Environment: map[string]string{},
		},
		Assets: inferyard.CandidateAssets{
			Model: inferyard.CandidateModelAsset{Path: "/models/Qwen4.strata", Kind: "strata"},
		},
	})
	if startup.ModelKind != "strata" || startup.ModelPath != "/models/Qwen4.strata" {
		t.Fatalf("strata model was not preserved: %+v", startup)
	}
}
