package core

import (
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func sampleStudioReportForCloneTest() inferyard.StudioReport {
	return inferyard.StudioReport{
		SchemaVersion: inferyard.StudioReportSchemaVersion,
		Kind:          inferyard.StudioReportKind,
		Runs: []inferyard.StudioRun{
			{
				Source:      inferyard.StudioSource{RunID: "run-1", Path: "/tmp/run-1"},
				Model:       "Qwen3-8B.gguf",
				Threads:     ptr(int64(8)),
				ContextSize: ptr(int64(8192)),
				Facets:      inferyard.StudioFacets{BundleLabel: "zh-core"},
				Profile: inferyard.StudioProfile{
					Title: ptr("demo"),
					Engine: inferyard.StudioEngine{
						BinaryPath: ptr("/opt/llama-server"),
						Adapter:    "llama.cpp",
						Backend:    "metal",
						Family:     ptr("llama-cpp"),
					},
					Machine: inferyard.StudioMachine{
						CPU:              ptr("Apple M4"),
						LogicalCPUs:      ptr(int64(14)),
						MemoryTotalBytes: ptr(int64(64 << 30)),
					},
				},
				Summary: inferyard.StudioSummary{
					CompletionRate: inferyard.StudioCounts{Numerator: ptr(int64(1)), Denominator: ptr(int64(1)), Excluded: ptr(int64(0))},
					StopReason:     "completed",
				},
				Dashboard: inferyard.StudioDashboard{
					Quality: inferyard.StudioQuality{
						StudioCounts: inferyard.StudioCounts{Numerator: ptr(int64(1)), Denominator: ptr(int64(1)), Excluded: ptr(int64(0))},
						Complete:     true,
					},
					Categories: []inferyard.StudioCategory{
						{ID: "qa", Label: "QA", Rate: inferyard.StudioCounts{Numerator: ptr(int64(1)), Denominator: ptr(int64(1)), Excluded: ptr(int64(0))}},
					},
					Latency: inferyard.StudioLatency{
						SampleCount: ptr(int64(1)), Excluded: ptr(int64(0)),
						Min: ptr(10.0), P50: ptr(20.0), Max: ptr(40.0),
					},
					SampledPeakRSSBytes:          ptr(1024.0),
					SampledMinimumAvailableBytes: ptr(2048.0),
					Throughput: &inferyard.StudioThroughput{
						RequestsPerSecond:     ptr(1.5),
						OutputTokensPerSecond: ptr(42.5),
						GoodputPerSecond:      ptr(1.4),
						DecodeTokensPerSecond: ptr(55.0),
					},
					OutputBlockIntervals: &inferyard.StudioOutputBlockIntervals{
						IntervalCount: 20, RequestCount: 10,
						Min: ptr(1.0), P50: ptr(2.0), P95: ptr(3.0), Max: ptr(4.0),
					},
				},
				Requests: []inferyard.StudioRequest{
					{
						CaseID: "c1", CategoryLabel: "QA", State: "completed",
						Quality: ptr("pass"), LatencyMS: ptr(12.3),
						Prompt: ptr("hi"), Response: ptr("hello"), ReferenceAnswer: ptr("hello"),
					},
				},
				SVGOutputs: []inferyard.StudioSVGOutput{
					{CaseID: "svg1", Prompt: "pelican", Status: "ok", SVG: ptr("<svg/>"), Bytes: 6},
				},
			},
		},
	}
}

func TestCacheCloneDeepCopyIsolation(t *testing.T) {
	t.Run("StudioReport", func(t *testing.T) {
		orig := sampleStudioReportForCloneTest()
		cp := cloneStudioReport(orig)

		*cp.Runs[0].Threads = 99
		*cp.Runs[0].Profile.Engine.Family = "mutated"
		*cp.Runs[0].Dashboard.Throughput.DecodeTokensPerSecond = 999
		*cp.Runs[0].Dashboard.Categories[0].Rate.Numerator = 0
		*cp.Runs[0].Requests[0].Quality = "fail"
		*cp.Runs[0].SVGOutputs[0].SVG = "<mutated/>"
		cp.Runs[0].Requests[0].CaseID = "changed"

		if *orig.Runs[0].Threads != 8 || *orig.Runs[0].Profile.Engine.Family != "llama-cpp" ||
			*orig.Runs[0].Dashboard.Throughput.DecodeTokensPerSecond != 55.0 ||
			*orig.Runs[0].Dashboard.Categories[0].Rate.Numerator != 1 ||
			*orig.Runs[0].Requests[0].Quality != "pass" || orig.Runs[0].Requests[0].CaseID != "c1" ||
			*orig.Runs[0].SVGOutputs[0].SVG != "<svg/>" {
			t.Fatalf("cloneStudioReport mutated original: %+v", orig.Runs[0])
		}
	})

	t.Run("ContextSpeedResult", func(t *testing.T) {
		orig := inferyard.ContextSpeedResult{
			ReadError: &inferyard.SpeedReadError{Code: "err", SourcePath: ptr("/tmp/a")},
			Source: inferyard.SpeedSource{
				Plan: inferyard.SpeedRef{Path: "plan.json", Member: json.RawMessage(`{"k":"v"}`)},
			},
			Measurement: inferyard.SpeedMeasurement{Status: "valid", Reasons: []string{"ok"}},
			Samples: []inferyard.SpeedSample{
				{
					TrialID: "t1",
					Run:     &inferyard.SpeedRunRef{RunID: "r1", ManifestSHA256: ptr("abc")},
					Columns: inferyard.SpeedColumns{
						Decode: inferyard.SpeedValue[float64]{
							Value:        ptr(72.5),
							EvidenceRefs: []inferyard.SpeedRef{{Path: "ev", Member: json.RawMessage(`[1,2]`)}},
						},
					},
					Proof: inferyard.SpeedProof{
						TokenBudget: &inferyard.SpeedRef{Path: "tb", Member: json.RawMessage(`"x"`)},
					},
				},
			},
			Summary: &inferyard.SpeedSummary{TrialIDs: []string{"t1"}},
		}
		cp := cloneContextSpeedResult(orig)

		*cp.ReadError.SourcePath = "/tmp/mut"
		cp.Source.Plan.Member[2] = 'Z'
		cp.Measurement.Reasons[0] = "bad"
		*cp.Samples[0].Run.ManifestSHA256 = "zzz"
		*cp.Samples[0].Columns.Decode.Value = 1.0
		cp.Samples[0].Columns.Decode.EvidenceRefs[0].Member[1] = '9'
		cp.Samples[0].Proof.TokenBudget.Member[1] = 'y'
		cp.Summary.TrialIDs[0] = "t9"

		if *orig.ReadError.SourcePath != "/tmp/a" || string(orig.Source.Plan.Member) != `{"k":"v"}` ||
			orig.Measurement.Reasons[0] != "ok" || *orig.Samples[0].Run.ManifestSHA256 != "abc" ||
			*orig.Samples[0].Columns.Decode.Value != 72.5 || string(orig.Samples[0].Columns.Decode.EvidenceRefs[0].Member) != `[1,2]` ||
			string(orig.Samples[0].Proof.TokenBudget.Member) != `"x"` || orig.Summary.TrialIDs[0] != "t1" {
			t.Fatalf("cloneContextSpeedResult mutated original: %+v", orig)
		}
	})

	t.Run("CandidateDescription", func(t *testing.T) {
		orig := inferyard.CandidateDescription{
			Launch: inferyard.CandidateLaunch{
				Argv:             []string{"llama-server", "--port", "8080"},
				WorkingDirectory: ptr("/tmp/wd"),
				Environment:      map[string]string{"A": "1"},
				BackgroundArgv:   []string{"lms", "server"},
			},
			Assets: inferyard.CandidateAssets{
				Installation: &inferyard.CandidateInstallationAsset{Path: "/inst"},
				Engine:       &inferyard.CandidateFileAsset{Path: "/eng"},
			},
		}
		cp := cloneCandidateDescription(orig)

		cp.Launch.Argv[0] = "mutated"
		*cp.Launch.WorkingDirectory = "/mut"
		cp.Launch.Environment["A"] = "2"
		cp.Launch.Environment["B"] = "3"
		cp.Launch.BackgroundArgv[0] = "mut"
		cp.Assets.Installation.Path = "/mut-inst"
		cp.Assets.Engine.Path = "/mut-eng"

		if orig.Launch.Argv[0] != "llama-server" || *orig.Launch.WorkingDirectory != "/tmp/wd" ||
			orig.Launch.Environment["A"] != "1" || len(orig.Launch.Environment) != 1 ||
			orig.Launch.BackgroundArgv[0] != "lms" || orig.Assets.Installation.Path != "/inst" ||
			orig.Assets.Engine.Path != "/eng" {
			t.Fatalf("cloneCandidateDescription mutated original: %+v", orig)
		}
	})

	t.Run("RunSummaryAndProgressResponse", func(t *testing.T) {
		origScan := cachedRunScan{
			planTrialIDs: []string{"tr-1"},
			baseSummary: RunSummary{
				RunId: "r1", ModelName: ptr("Qwen"),
				Score: &RunScore{Passed: 9, Valid: 10, Rate: ptr(0.9)},
			},
		}
		cpScan := cloneCachedRunScan(origScan)
		cpScan.planTrialIDs[0] = "tr-mut"
		*cpScan.baseSummary.ModelName = "Mut"
		*cpScan.baseSummary.Score.Rate = 0.1
		if origScan.planTrialIDs[0] != "tr-1" || *origScan.baseSummary.ModelName != "Qwen" || *origScan.baseSummary.Score.Rate != 0.9 {
			t.Fatalf("cloneCachedRunScan mutated original: %+v", origScan)
		}

		origProg := ProgressResponse{
			ExitCode: 0,
			Progress: &inferyard.WorkspaceProgress{
				DevicePreflight: inferyard.ProgressPreflight{Path: ptr("/pf")},
				Bundles: []inferyard.BundleProgress{
					{
						Bundle:        "zh-core",
						DisplayName:   json.RawMessage(`"Core"`),
						CandidatePath: ptr("/cand"),
						Runs:          []inferyard.ProgressRun{{Path: "/r1", Complete: true}},
					},
				},
				Report:      inferyard.ProgressReport{Path: ptr("/rep"), Runs: []string{"/r1"}},
				NextCommand: ptr("inferyard run"),
			},
		}
		cpProg := cloneProgressResponse(origProg)
		*cpProg.Progress.DevicePreflight.Path = "/mut"
		cpProg.Progress.Bundles[0].DisplayName[1] = 'X'
		*cpProg.Progress.Bundles[0].CandidatePath = "/mut-cand"
		cpProg.Progress.Bundles[0].Runs[0].Path = "/mut-run"
		cpProg.Progress.Report.Runs[0] = "/mut-rep-run"
		*cpProg.Progress.NextCommand = "mut"
		if *origProg.Progress.DevicePreflight.Path != "/pf" || string(origProg.Progress.Bundles[0].DisplayName) != `"Core"` ||
			*origProg.Progress.Bundles[0].CandidatePath != "/cand" || origProg.Progress.Bundles[0].Runs[0].Path != "/r1" ||
			origProg.Progress.Report.Runs[0] != "/r1" || *origProg.Progress.NextCommand != "inferyard run" {
			t.Fatalf("cloneProgressResponse mutated original: %+v", origProg.Progress)
		}
	})
}

func TestCacheCloneConcurrentCacheHitsUnderRace(t *testing.T) {
	s := newTestService(t, Options{})
	dir := t.TempDir()
	batchFile := filepath.Join(dir, "batch.json")
	mustWriteFile(t, batchFile, []byte(`{}`), 0o600)

	seed := inferyard.ContextSpeedResult{
		Measurement: inferyard.SpeedMeasurement{Status: "valid", Reasons: []string{"seed"}},
		Summary:     &inferyard.SpeedSummary{TrialIDs: []string{"t1"}},
	}
	s.cachedSpeedResultPut(dir, "/cli", "sha", seed)

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 25 {
				got, ok := s.cachedSpeedResultGet(dir, "/cli", "sha")
				if !ok || len(got.Measurement.Reasons) != 1 || got.Measurement.Reasons[0] != "seed" {
					t.Errorf("worker %d got corrupted cache hit: ok=%v got=%+v", id, ok, got)
					return
				}
				got.Measurement.Reasons[0] = "caller-mutated"
				got.Summary.TrialIDs[0] = "caller-mutated"
				if id%4 == 0 {
					s.cachedSpeedResultPut(dir, "/cli", "sha", seed)
				}
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkCloneStudioReportTyped(b *testing.B) {
	report := sampleStudioReportForCloneTest()
	for i := 0; i < b.N; i++ {
		_ = cloneStudioReport(report)
	}
}

func BenchmarkCloneStudioReportReflect(b *testing.B) {
	report := sampleStudioReportForCloneTest()
	for i := 0; i < b.N; i++ {
		_ = clone(report)
	}
}

func TestReportCacheHitIsolationFromDisk(t *testing.T) {
	s := newTestService(t, Options{})
	repDir := t.TempDir()
	studioJSON := filepath.Join(repDir, "studio.json")
	raw, err := json.Marshal(sampleStudioReportForCloneTest())
	must(t, err)
	mustWriteFile(t, studioJSON, raw, 0o600)

	first, _, err := s.loadStudioReport(studioJSON)
	must(t, err)
	*first.Runs[0].Dashboard.Throughput.DecodeTokensPerSecond = 1.0
	first.Runs[0].Requests[0].CaseID = "tampered"

	second, _, err := s.loadStudioReport(studioJSON)
	must(t, err)
	if *second.Runs[0].Dashboard.Throughput.DecodeTokensPerSecond != 55.0 || second.Runs[0].Requests[0].CaseID != "c1" {
		t.Fatalf("cache hit leaked caller mutation: %+v", second.Runs[0])
	}
	_ = os.Remove(studioJSON)
}
