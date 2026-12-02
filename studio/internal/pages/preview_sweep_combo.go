//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"fmt"
	"time"

	"inferyard/studio/internal/core"
)

const (
	previewComboLlama = "preview-engine · llama-server"
	previewComboMLX   = "preview-mlx · mlx_lm.server"
	previewComboDir   = "Qwen3-4B-MLX-4bit"
)

// previewComboAssets adds an MLX engine and an MLX model so incompatible pairs show up as excluded.
func previewComboAssets(s *viewState) {
	s.registry.Engines = append(s.registry.Engines, core.EngineAsset{Name: previewComboMLX, Family: "mlx-lm", Kind: "local_installation", Version: "0.26.3"})
	s.checks.Engines[previewComboMLX] = core.EngineEligibility{State: core.EngineCheckEligible, Family: "mlx-lm", VerificationScope: "installation"}
	s.registry.Models = append(s.registry.Models, core.ModelAsset{Name: previewComboDir, Format: "directory", Available: true})
}

func previewSweepComboConfigScene(s *viewState) {
	previewSweepConfigScene(s)
	previewComboAssets(s)
	l := s.sweepState()
	l.mode = sweepModeCombo
	cl := &l.combo
	cl.init()
	for _, e := range s.sweepComboEngineAssets() {
		cl.engines[e.Name] = true
	}
	for _, m := range s.sweepComboModelAssets() {
		cl.models[m.Name] = true
	}
	values, _ := cl.familyState("llama-cpp")
	values[core.RunParamFlashAttn] = map[string]bool{"on": true, "off": true}
	values[core.RunParamKVCacheType] = map[string]bool{"f16": true, "q8_0": true}
}

type previewComboRow struct {
	engine, family, model string
	parent                *int
	values                map[core.RunParamField]string
	status                string
	reason                string
	passed                int64
	tps, peak             float64
}

func previewComboItem(i int, r previewComboRow) core.SweepItem {
	req := core.StandaloneStartRequest{Model: r.model, Engine: r.engine, ContextSize: 8192}
	if fa, ok := r.values[core.RunParamFlashAttn]; ok {
		kv := r.values[core.RunParamKVCacheType]
		req.ExtraArgs = []string{"-fa", fa, "-ctk", kv, "-ctv", kv}
	}
	round := 1
	if r.parent != nil {
		round = 2
	}
	it := core.SweepItem{SweepPlanItem: core.SweepPlanItem{Index: i, Family: r.family, Values: r.values, Request: req, Status: r.status, Reason: r.reason},
		Round: round, Parent: r.parent}
	switch r.status {
	case core.SweepItemDone:
		it.RunID = fmt.Sprintf("preview-combo-run-%d", i)
		it.RunPath = "/preview/results/" + it.RunID
		it.ReportPath = fmt.Sprintf("preview-combo-report-%d", i)
		it.Command = previewSweepCommand(req)
		it.StartedAt, it.FinishedAt = "2026-11-30T11:00:00Z", "2026-11-30T11:01:30Z"
		it.Metrics = previewSweepMetrics(r.passed, 120, true, r.tps, r.peak)
	case core.SweepItemRunning:
		it.Command = previewSweepCommand(req)
	case core.SweepItemFailed:
		it.Command = previewSweepCommand(req)
		it.Error = core.Err("engine_start_failed")
		it.LogTail = []string{"llama_model_load: error loading model: unsupported tensor type"}
	}
	return it
}

// previewComboRecord builds a 2 × 3 batch; stage picks how far it has progressed.
func previewComboRecord(s *viewState, id, stage string, floor float64) core.SweepRecord {
	previewComboAssets(s)
	small, q4 := "Preview-Small.gguf", "Preview-Model-Q4.gguf"
	ll, mlx := previewComboLlama, previewComboMLX
	at := func(i int) *int { return &i }
	kv := func(fa, kv string) map[core.RunParamField]string {
		return map[core.RunParamField]string{core.RunParamFlashAttn: fa, core.RunParamKVCacheType: kv}
	}
	done, run, pend, excl := core.SweepItemDone, core.SweepItemRunning, core.SweepItemPending, core.SweepItemExcluded
	rows := []previewComboRow{
		{engine: ll, family: "llama-cpp", model: q4, status: done, passed: 106, tps: 38.4, peak: 7.2},
		{engine: ll, family: "llama-cpp", model: small, status: done, passed: 98, tps: 61.2, peak: 3.1},
		{engine: ll, family: "llama-cpp", model: previewComboDir, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: q4, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: small, status: excl, reason: core.SweepExcludeIncompatible},
		{engine: mlx, family: "mlx-lm", model: previewComboDir, status: done, passed: 104, tps: 14.2, peak: 3.4},
	}
	state, promoted := core.SweepStateCompleted, []int{0, 1, 5}
	switch stage {
	case "round1":
		state, promoted = core.SweepStateRunning, nil
		rows[1].status, rows[5].status = core.SweepItemFailed, run
	case "slow":
		for i := range rows {
			rows[i].tps /= 3
		}
	}
	if promoted != nil {
		r2 := []struct {
			parent int
			fa, kv string
			status string
			passed int64
			tps    float64
		}{
			{0, "on", "f16", done, 107, 41.9}, {0, "on", "q8_0", done, 105, 47.3}, {0, "off", "f16", done, 104, 33.0}, {0, "off", "q8_0", excl, 0, 0},
			{1, "on", "f16", done, 99, 66.8}, {1, "on", "q8_0", done, 97, 72.5}, {1, "off", "f16", done, 96, 55.1}, {1, "off", "q8_0", excl, 0, 0},
		}
		for j, r := range r2 {
			status := r.status
			if stage == "round2" && status == done && j >= 2 {
				status = pend
				if j == 2 {
					status = run
				}
			}
			tps := r.tps
			if stage == "slow" {
				tps /= 3
			}
			row := previewComboRow{engine: ll, family: "llama-cpp", model: rows[r.parent].model, parent: at(r.parent), values: kv(r.fa, r.kv),
				status: status, passed: r.passed, tps: tps, peak: rows[r.parent].peak - 0.4}
			if r.status == excl {
				row.reason = core.SweepExcludeInvalidCombo
			}
			rows = append(rows, row)
		}
		if stage == "round2" {
			state = core.SweepStateRunning
		}
	}
	items := make([]core.SweepItem, len(rows))
	for i, r := range rows {
		items[i] = previewComboItem(i, r)
		previewSweepRegisterReport(s, items[i], r.model)
	}
	hw := previewSweepHardware()
	hw.EngineVersion, hw.EngineVersions = "", map[string]string{ll: "b5123", mlx: "0.26.3"}
	createdAt, updatedAt := "2026-11-30T11:00:00Z", "2026-11-30T11:24:00Z"
	if state == core.SweepStateRunning {
		now := time.Now().UTC()
		elapsed := 4*time.Minute + 10*time.Second
		if stage == "round2" {
			elapsed = 11*time.Minute + 30*time.Second
		}
		createdAt = now.Add(-elapsed).Format(time.RFC3339)
		updatedAt = now.Format(time.RFC3339)
	}
	rec := core.SweepRecord{SchemaVersion: 1, ID: id, NodeID: core.LocalNodeID, State: state, CreatedAt: createdAt,
		UpdatedAt: updatedAt, Bundle: core.SweepBundle, ReasoningMode: core.ReasoningModeOff, SpeedFloorTPS: floor,
		Base: items[0].Request, Hardware: hw, Items: items, Mode: core.SweepModeCombo,
		Combo: &core.SweepCombo{Engines: []string{ll, mlx}, Models: []string{q4, small, previewComboDir}, ContextSize: 8192, PromoteK: 3,
			TieQuestions: core.SweepTieQuestions, Promoted: promoted,
			Round2Axes: []core.SweepFamilyAxes{{Family: "llama-cpp", Axes: []core.SweepAxis{
				{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}}, {Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}}}}}}}
	if promoted != nil {
		rec.Combo.PromotedAt = "2026-11-30T11:10:00Z"
	}
	if state == core.SweepStateCompleted {
		r := core.RecommendSweep(rec.Items, floor)
		rec.Recommendation = &r
	}
	return rec
}

func previewOpenCombo(s *viewState, rec core.SweepRecord) {
	s.downloads = nil
	s.sweeps = []core.SweepRecord{rec}
	s.openSweep(rec.ID)
}

func previewSweepComboRound1Scene(s *viewState) {
	previewOpenCombo(s, previewComboRecord(s, "previewcombor1", "round1", 20))
}

func previewSweepComboRound2Scene(s *viewState) {
	previewOpenCombo(s, previewComboRecord(s, "previewcombor2", "round2", 20))
}

func previewSweepComboRecommendedScene(s *viewState) {
	previewOpenCombo(s, previewComboRecord(s, "previewcomboreco", "done", 20))
}

func previewSweepComboNoQualifiedScene(s *viewState) {
	previewOpenCombo(s, previewComboRecord(s, "previewcomboslow", "slow", 30))
}

// previewSweepRemotePausedScene shows a remote batch paused by a node drop whose node hardware has since changed.
func previewSweepRemotePausedScene(s *viewState) {
	seedPreviewNodes(s)
	s.nodes.activeID = previewWinNodeID
	rows := []previewComboRow{
		{engine: "llama.cpp", family: "llama-cpp", model: "Qwen3-32B-Q4_K_M", values: map[core.RunParamField]string{core.SweepAxisContextSize: "8192"},
			status: core.SweepItemDone, passed: 108, tps: 41.2, peak: 21.4},
		{engine: "llama.cpp", family: "llama-cpp", model: "Qwen3-32B-Q4_K_M", values: map[core.RunParamField]string{core.SweepAxisContextSize: "16384"},
			status: core.SweepItemFailed},
		{engine: "llama.cpp", family: "llama-cpp", model: "Qwen3-32B-Q4_K_M", values: map[core.RunParamField]string{core.SweepAxisContextSize: "32768"},
			status: core.SweepItemPending},
	}
	items := make([]core.SweepItem, len(rows))
	for i, r := range rows {
		items[i] = previewComboItem(i, r)
		items[i].Round, items[i].Request.ContextSize = 2, int64(8192<<i)
	}
	items[1].Error, items[1].LogTail = core.Err("node_offline"), nil
	previewSweepRegisterReport(s, items[0], rows[0].model)
	hw := previewSweepHardware()
	hw.Hardware = json.RawMessage(`{"cpu_model":"AMD Ryzen 9 7950X","memory_total_bytes":68719476736,"gpu":{"devices":[{"name":"NVIDIA GeForce RTX 4090","memory_total_bytes":25757220864}]}}`)
	hw.OS, hw.Arch = "windows", "amd64"
	rec := core.SweepRecord{SchemaVersion: 1, ID: "previewremote001", NodeID: previewWinNodeID, State: core.SweepStateInterrupted,
		CreatedAt: "2026-11-30T12:00:00Z", UpdatedAt: "2026-11-30T12:06:00Z", Family: "llama-cpp", Bundle: core.SweepBundle,
		ReasoningMode: core.ReasoningModeOff, SpeedFloorTPS: 20, Base: items[0].Request, Hardware: hw, Items: items,
		Axes: []core.SweepAxis{{Field: core.SweepAxisContextSize, Values: []string{"8192", "16384", "32768"}}}}
	previewOpenCombo(s, rec)
	r := s.sweepResultUI()
	r.staleIDs = map[string]bool{rec.ID: true}
	r.table.selectedKey = 1
}
