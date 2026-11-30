package pages

import (
	"slices"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
)

func TestSweepLauncherValidationAndEdgeCases(t *testing.T) {
	s := sweepLauncherState()
	l := s.sweepState()
	for _, bad := range []string{"--model /models/B", "-m /models/B", "--host 0.0.0.0", "-H 0.0.0.0", "--max_model_len 32768"} {
		l.baseExtraArgs = bad
		if reason := s.sweepStartBlockReason(); reason == "" {
			t.Fatalf("forbidden extra args %q not blocked", bad)
		}
	}
	l.baseExtraArgs = ""

	// Clearing invalid baseContext recomputes plan instead of hitting stale empty cache.
	l.baseContext = "abc"
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true}
	s.refreshSweepPlan()
	if l.plan != nil || l.planKey != "" {
		t.Fatalf("invalid input polluted cache: plan=%+v key=%q", l.plan, l.planKey)
	}
	l.baseContext = ""
	s.refreshSweepPlan()
	if l.plan == nil || sweepPendingCount(l.plan) != 1 || s.sweepStartBlockReason() != "" {
		t.Fatalf("clearing invalid baseContext did not recover plan: plan=%+v reason=%q", l.plan, s.sweepStartBlockReason())
	}

	// Restarting a service with a newer StartedAt invalidates the preview cache key.
	req := core.SweepPlanRequest{Base: s.sweepBaseRequest(), Axes: s.sweepAxes()}
	tOld, tNew := "2026-11-30T10:00:00Z", "2026-11-30T10:05:00Z"
	s.managedServices = []core.EngineState{{ServiceID: "svc-a", State: "running", StartedAt: tOld, EstimatedMemoryGB: 4}}
	kOld := s.sweepPlanCacheKey(req)
	s.managedServices = []core.EngineState{{ServiceID: "svc-a", State: "running", StartedAt: tNew, EstimatedMemoryGB: 4}}
	if kNew := s.sweepPlanCacheKey(req); kNew == kOld {
		t.Fatal("restarted service with new StartedAt did not invalidate preview cache")
	}
	s.managedServices = nil

	// Applying memory tier strips prior manual -fa off; editing after selecting a tier keeps the edit.
	l.baseExtraArgs = "-fa off --batch-size 128"
	s.applySweepTier(serviceParamsTierMemory)
	base := s.sweepBaseRequest()
	if got := strings.Join(base.ExtraArgs, " "); got != "-fa on -ctk q8_0 -ctv q8_0 --batch-size 128" {
		t.Fatalf("tier did not strip manual -fa off: %q", got)
	}
	s.applySweepTier(serviceParamsTierThroughput)
	l.baseExtraArgs = "-np 2"
	afterEdit := s.sweepBaseRequest()
	if _, fixed, ok := sweepFixedSlotInfo("llama-cpp", afterEdit); !ok || fixed != "-np 2" {
		t.Fatalf("manual -np 2 after throughput tier lost: fixed=%q extra=%v", fixed, afterEdit.ExtraArgs)
	}
	if got := strings.Join(afterEdit.ExtraArgs, " "); strings.Contains(got, "-np 4") || !strings.Contains(got, "-np 2") {
		t.Fatalf("throughput tier overrode subsequent -np 2 edit: %q", got)
	}
	l.tier, l.baseExtraArgs = "", ""

	// Custom numeric axes support arbitrary valid candidates, canonical dedup, and reject invalid tokens.
	l.values = map[core.RunParamField]map[string]bool{}
	l.customValues[core.RunParamThreads] = "1, 2"
	l.customValues[core.RunParamGPULayers] = "24, 48"
	l.values[core.RunParamGPULayers] = map[string]bool{"24": true}
	axes, errMsg := s.sweepAxesAndError()
	if errMsg != "" || len(axes) != 2 || !slices.Equal(axes[0].Values, []string{"24", "48"}) || !slices.Equal(axes[1].Values, []string{"1", "2"}) {
		t.Fatalf("custom numeric axes: %+v err=%q", axes, errMsg)
	}
	l.customValues[core.RunParamThreads] = "1, abc"
	if _, badErr := s.sweepAxesAndError(); badErr == "" {
		t.Fatal("invalid custom axis token was silently accepted")
	}
	l.customValues = map[core.RunParamField]string{}

	// Windows drive, UNC, and unquoted trailing-backslash paths survive splitExtraArgs + joinExtraArgs.
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{`--mmproj "C:\Models\Vision Kit\mmproj.gguf"`, []string{"--mmproj", `C:\Models\Vision Kit\mmproj.gguf`}},
		{`--mmproj "\\nas\share\Vision Kit\mmproj.gguf"`, []string{"--mmproj", `\\nas\share\Vision Kit\mmproj.gguf`}},
		{`--dir "C:\Models\\"`, []string{"--dir", `C:\Models\`}},
		{`--models-dir \\nas\share\ --threads 4`, []string{"--models-dir", `\\nas\share\`, "--threads", "4"}},
	} {
		toks, ok := splitExtraArgs(tc.raw)
		if !ok || !slices.Equal(toks, tc.want) {
			t.Fatalf("splitExtraArgs(%q): ok=%v toks=%#v want=%#v", tc.raw, ok, toks, tc.want)
		}
		toks2, ok2 := splitExtraArgs(joinExtraArgs(toks))
		if !ok2 || !slices.Equal(toks2, tc.want) {
			t.Fatalf("round-trip(%q): ok=%v toks=%#v want=%#v", tc.raw, ok2, toks2, tc.want)
		}
	}
	// POSIX shell command preview quotes backslashes so bash/zsh preserves them verbatim.
	if got := formatShellCommand([]string{"llama-server", "--alias", `A\B`}, false); got != `llama-server --alias 'A\B'` {
		t.Fatalf("POSIX shell preview lost backslash quoting: %q", got)
	}
	// Switching to throughput tier strips whitespace-padded old "-np " 2.
	l.baseExtraArgs = `"-np " 2`
	s.applySweepTier(serviceParamsTierThroughput)
	if _, fixed, ok := sweepFixedSlotInfo("llama-cpp", s.sweepBaseRequest()); !ok || fixed != "-np 4" {
		t.Fatalf("padded -np 2 survived throughput tier switch: fixed=%q extra=%v", fixed, s.sweepBaseRequest().ExtraArgs)
	}
	l.tier, l.baseExtraArgs = "", ""
	// Remote drawer rejects -C to match remote node CLI validation, while local drawer allows it.
	if hasForbiddenExtraPrimaryFlagsForTarget("-C 0xff", false) || !hasForbiddenExtraPrimaryFlagsForTarget("-C 0xff", true) {
		t.Fatal("remote/local -C extra flag validation mismatch")
	}

	// -C affinity mask allowed; 0x1p-1 hex float rejected; different ModelPath excluded from ETA.
	l.customValues[core.RunParamThreads] = "4"
	l.baseExtraArgs = "-C 0xff"
	s.refreshSweepPlan()
	if reason := s.sweepStartBlockReason(); reason != "" {
		t.Fatalf("-C 0xff falsely blocked: %q", reason)
	}
	l.baseExtraArgs, l.customValues = "", map[core.RunParamField]string{}
	if core.ValidSweepValue(core.RunParamGPUMemoryUtil, "0x1p-1") {
		t.Fatal("hex float 0x1p-1 accepted")
	}
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	t1 := time.Date(2026, 11, 30, 10, 2, 0, 0, time.UTC).Format(time.RFC3339Nano)
	mName, otherPath, eFam, bName := "tiny.gguf", "/models/old/tiny.gguf", "llama-cpp", core.SweepBundle
	s.history.StandaloneRuns = []core.RunSummary{{
		Status: "complete", ModelName: &mName, ModelPath: &otherPath, EngineFamily: &eFam, Bundle: &bName, StartedAt: &t0, FinishedAt: &t1,
	}}
	if eta, ok := s.sweepEstimatedDuration(3); ok {
		t.Fatalf("different ModelPath matched ETA by ModelName: %v", eta)
	}

	// Whitespace-padded flag resolves fixed slot; checking engine & orphaned service use localized text.
	l.baseExtraArgs = `"-np " 4`
	if _, fixed, ok := sweepFixedSlotInfo("llama-cpp", s.sweepBaseRequest()); !ok || fixed != "-np 4" {
		t.Fatalf("padded -np not shown as fixed slot: %q ok=%v", fixed, ok)
	}
	l.baseExtraArgs = ""
	l.values[core.RunParamFlashAttn] = map[string]bool{"on": true}
	s.refreshSweepPlan()
	s.checks.Engines["llama.cpp"] = core.EngineEligibility{State: core.EngineCheckChecking}
	if reason := s.sweepStartBlockReason(); reason == "" || strings.Contains(reason, "speed.block.") {
		t.Fatalf("checking engine returned raw key or empty: %q", reason)
	}
	s.checks.Engines["llama.cpp"] = core.EngineEligibility{State: core.EngineCheckEligible}
	s.managedServices = []core.EngineState{{ServiceID: "svc-orphan", State: "orphaned"}}
	if reason := s.sweepStartBlockReason(); reason == "" || strings.Contains(reason, "speed benchmark") || strings.Contains(reason, "sweep.block.") {
		t.Fatalf("orphaned service block text wrong: %q", reason)
	}
}
