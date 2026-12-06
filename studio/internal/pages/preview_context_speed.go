//go:build ui_debug && !release

package pages

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func seedPreviewSpeedHistory(s *viewState) {
	if s.speed == nil {
		s.speed = &speedWorkspace{context: inferyard.ContextSpeed64K}
	}
	mk := func(id, model string, ctx, count int, stage speedStage, missing bool, started, reason string) *speedTask {
		t := &speedTask{id: id, model: model, engine: s.engine, context: ctx, stage: stage, completed: count, reason: reason, startedAt: started, selectionModel: model, selectionEngine: s.engine}
		for i := range count {
			sample := previewSpeedSample(ctx, i)
			if missing && i == 4 {
				sample.seconds, sample.prefill, sample.decode = nil, nil, nil
				sample.reason = l10n.TR("preview.speed.missing_timing_reason")
			}
			t.samples = append(t.samples, sample)
		}
		applySpeedResult(t, previewSpeedResult(t, count, missing))
		return t
	}
	s.speed.history = []*speedTask{
		mk("preview-speed-64k", s.model, inferyard.ContextSpeed64K, 5, speedDone, false, "2026-10-16T23:40:00Z", ""),
		mk("preview-speed-128k-gap", s.model, inferyard.ContextSpeed128K, 5, speedDone, true, "2026-10-16T23:48:00Z", ""),
		mk("preview-speed-256k-cancelled", "Preview-Small.gguf", inferyard.ContextSpeed256K, 2, speedCancelled, false, "2026-10-16T23:52:00Z", l10n.TR("speed.result.cancelled_notice")),
	}
}

func (p *previewSession) startSpeed(op previewSpeedStart) {
	s := p.state
	if s.speed == nil || s.busy || s.running() != nil || s.environmentMissing() || !s.preflightReady() ||
		op.model == "" || op.engine == "" || op.model != s.model || op.engine != s.engine ||
		s.eligibility(op.engine).State != core.EngineCheckEligible || !inferyard.ValidContextSpeedContext(op.context) ||
		engineLocked(s.engineState.State) || s.engineState.State == "orphaned" {
		p.showNotice()
		return
	}
	r := &speedTask{id: p.nextID("speed"), model: op.model, engine: op.engine, context: op.context, stage: speedPreparing, selectionModel: op.model, selectionEngine: op.engine}
	s.speed.current, s.speed.opened, s.benchFlowOpen, s.busy = r, nil, true, true
	fail, missing := p.takeFailure(), p.speedMissingTiming
	failureStage, failure := p.speedFailureStage, p.speedFailure
	p.speedFailureStage, p.speedFailure = "", nil
	reject := func(stage string) bool {
		if failureStage != stage || failure == nil {
			return false
		}
		proj := speedFromTask(core.RunTask{TaskId: r.id, State: "failed", Error: failure, ContextSpeed: &core.ContextSpeedTask{Stage: "failed", Model: r.model, Engine: r.engine, Context: r.context}})
		r.stage, r.reason = speedFailed, proj.reason
		if stage == "binding" {
			s.engineState.State = "failed"
		}
		p.finishSpeed(r)
		return true
	}
	p.after("speed", 400*time.Millisecond, func() {
		if reject("preparing") {
			p.cancelEvents("speed")
			return
		}
		r.stage = speedBinding
		s.engineState = p.previewEngineMetadata("starting", 42, false, "")
	})
	p.after("speed", 1100*time.Millisecond, func() {
		if reject("binding") {
			return
		}
		if fail {
			r.stage, r.reason = speedFailed, core.Err("engine_start_failed").Message
			if r.reason == "" {
				r.reason = "engine_start_failed"
			}
			s.engineState.State = "failed"
			p.finishSpeed(r)
			return
		}
		s.engineState.State, r.stage = "running", speedPlanning
		p.after("speed", 400*time.Millisecond, func() {
			if reject("planning") {
				return
			}
			r.stage = speedQueued
			p.after("speed", 400*time.Millisecond, func() {
				r.stage, r.startedAt, p.speedMissingTiming = speedMeasuring, p.timestamp(), false
				p.tickSpeed(r, missing)
			})
		})
	})
}

func (p *previewSession) tickSpeed(r *speedTask, missing bool) {
	p.after("speed", time.Second, func() {
		sample := previewSpeedSample(r.context, len(r.samples))
		if missing && len(r.samples) == 4 {
			sample.seconds, sample.prefill, sample.decode = nil, nil, nil
			sample.reason = l10n.TR("preview.speed.missing_timing_reason")
		}
		r.samples = append(r.samples, sample)
		r.completed = len(r.samples)
		if len(r.samples) < 5 {
			p.tickSpeed(r, missing)
			return
		}
		r.stage = speedReading
		p.after("speed", 600*time.Millisecond, func() {
			r.stage = speedDone
			applySpeedResult(r, previewSpeedResult(r, 5, missing))
			p.finishSpeed(r)
		})
	})
}

func previewSpeedSample(context, index int) speedSample {
	prompt := map[int]int{inferyard.ContextSpeed64K: 52625, inferyard.ContextSpeed128K: 106294, inferyard.ContextSpeed256K: 213612}[context]
	seconds := float64(prompt)/2000 + float64(index-2)*0.2
	return speedSample{context: previewValue(context), prompt: previewValue(prompt), seconds: previewValue(seconds), prefill: previewValue(float64(prompt) / seconds), decode: previewValue(42.0)}
}

func (p *previewSession) finishSpeed(r *speedTask) {
	p.state.busy = false
	p.state.speed.history = append(p.state.speed.history, r)
}

func (p *previewSession) cancelSpeed(after func()) {
	s := p.state
	if s.speed == nil || s.speed.current == nil || !s.speed.current.active() {
		return
	}
	r := s.speed.current
	if r.stage == speedCancelling {
		if after != nil {
			p.after("speed", 500*time.Millisecond, after)
		}
		return
	}
	p.cancelEvents("speed")
	r.stage = speedCancelling
	p.after("speed", 500*time.Millisecond, func() {
		r.stage, r.reason = speedCancelled, l10n.TR("speed.result.cancelled_notice")
		if s.engineState.State == "starting" {
			s.engineState.State = "stopped"
		}
		p.finishSpeed(r)
		if after != nil {
			after()
		}
	})
}

func (p *previewSession) readSpeed(id string) {
	w := p.state.speed
	if w == nil {
		p.showNotice()
		return
	}
	for _, r := range w.history {
		if r.id != id {
			continue
		}
		if r.stage == speedCancelled && r.result == nil {
			applySpeedResult(r, previewSpeedResult(r, r.completed, false))
		}
		w.opened, w.readError, w.table, w.samples = r, "", pageTableState{}, pageTableState{}
		if p.takeFailure() {
			cp := *r
			cp.samples, cp.summary, cp.result = nil, nil, nil
			w.opened, w.readError = &cp, l10n.TR("preview.speed.read_failed")
		}
		return
	}
	p.showNotice()
}

func previewSpeedResult(r *speedTask, completed int, missing bool) inferyard.ContextSpeedResult {
	hash := strings.Repeat("a", 64)
	ref := func(path string) inferyard.SpeedRef { return inferyard.SpeedRef{Path: path, SHA256: hash} }
	res := inferyard.ContextSpeedResult{SchemaVersion: 3, Kind: "context_speed_result.v1", ReadState: "readable", Profile: "context-speed.v1"}
	res.Source = inferyard.SpeedSource{BatchMetadata: ref("batch.json"), Plan: ref("frozen-plan/plan.json"), Config: ref("frozen-plan/config.json"), Bundle: ref("frozen-plan/bundle.json"), PlanSHA256: hash, ExperimentID: "preview", WorkloadID: "speed"}
	res.Metadata.Model.DisplayName, res.Metadata.Model.TemplateSHA256 = r.model, hash
	res.Metadata.Engine.Adapter, res.Metadata.Engine.Release, res.Metadata.Engine.BinarySHA256 = inferyard.ContextSpeedAdapter, r.engine, hash
	res.Metadata.Bundle.BundleID, res.Metadata.Bundle.Version = inferyard.ContextSpeedBundleID, inferyard.ContextSpeedBundleVersion
	res.Metadata.SelectedContextTokens = r.context
	res.Execution.Counts.Planned, res.Execution.Counts.Completed, res.Execution.Counts.NotExecuted = 5, completed, 5-completed
	res.Execution.StopReason = previewMissing[string]("unknown")
	if completed > 0 {
		stop := "user_cancelled"
		if completed == 5 {
			stop = "plan_finished"
		}
		res.Execution.StopReason = previewMeasured(stop, ref("batch.json"))
	}
	res.Measurement = inferyard.SpeedMeasurement{Status: "incomplete", ValidCount: completed, Reasons: []string{"five_valid_samples_required", "cohort_unknown", "aggregate_context_mismatch", "aggregate_prompt_length_mismatch"}}
	caseID, _ := inferyard.ContextSpeedCaseID(r.context)
	for i := range 5 {
		sample := inferyard.SpeedSample{TrialID: fmt.Sprintf("trial-%d", i), RepeatIndex: i, CaseID: caseID, ExecutionState: "not_executed", StopReason: previewMissing[string]("unknown")}
		sample.Proof.Identity, sample.Proof.FixedOutput = []inferyard.SpeedRef{}, []inferyard.SpeedRef{}
		sample.Columns = inferyard.SpeedColumns{Context: previewMissing[int64]("not_executed"), PromptLength: previewMissing[int64]("not_executed"), Time: previewMissing[float64]("not_executed"), Prefill: previewMissing[float64]("not_executed"), Decode: previewMissing[float64]("not_executed")}
		sample.Measurement.Reasons = []string{"request_not_completed", "sealed_run_required", "request_missing", "identity_evidence_missing", "token_budget_evidence_missing", "request_evidence_missing", "fixed_output_evidence_missing", "context_unverified", "actual_input_unknown", "final_timing_missing", "metric_missing"}
		if i < completed {
			sample = previewCompletedSample(r, i, caseID, ref, hash)
		}
		if missing && i == 4 && i < completed {
			sample.Proof.FinalTiming = nil
			sample.Columns.Time, sample.Columns.Prefill, sample.Columns.Decode = previewMissing[float64]("final_timing_missing"), previewMissing[float64]("final_timing_missing"), previewMissing[float64]("final_timing_missing")
			sample.Measurement.Valid, sample.Measurement.Reasons = false, []string{"final_timing_missing", "metric_missing"}
			res.Measurement.ValidCount--
		}
		res.Samples = append(res.Samples, sample)
	}
	if completed == 5 {
		res.Measurement.Reasons = []string{"five_valid_samples_required"}
		if !missing {
			res.Measurement.Status, res.Measurement.Reasons = "complete", []string{}
			summary := &inferyard.SpeedSummary{TrialIDs: make([]string, 0, len(res.Samples))}
			for _, s := range res.Samples {
				summary.TrialIDs = append(summary.TrialIDs, s.TrialID)
			}
			summary.Columns.Context, summary.Columns.PromptLength = res.Samples[0].Columns.Context, res.Samples[0].Columns.PromptLength
			summary.Columns.Time = inferyard.SpeedStatistics{Min: *res.Samples[0].Columns.Time.Value, Median: *res.Samples[2].Columns.Time.Value, Max: *res.Samples[4].Columns.Time.Value}
			summary.Columns.Prefill = inferyard.SpeedStatistics{Min: *res.Samples[4].Columns.Prefill.Value, Median: *res.Samples[2].Columns.Prefill.Value, Max: *res.Samples[0].Columns.Prefill.Value}
			summary.Columns.Decode = inferyard.SpeedStatistics{Min: 42, Median: 42, Max: 42}
			res.Summary = summary
		}
	}
	return res
}

func previewCompletedSample(r *speedTask, i int, caseID string, ref func(string) inferyard.SpeedRef, hash string) inferyard.SpeedSample {
	vals := previewSpeedSample(r.context, i)
	p, reqID := fmt.Sprintf("runs/preview-%d", i), fmt.Sprintf("request-%d", i)
	sample := inferyard.SpeedSample{TrialID: fmt.Sprintf("trial-%d", i), RepeatIndex: i, CaseID: caseID, ExecutionState: "completed", RequestID: &reqID}
	sample.Run = &inferyard.SpeedRunRef{Path: p, RunID: fmt.Sprintf("run-%d", i), Inputs: ref(p + "/inputs.json"), ManifestSHA256: &hash, Integrity: "sealed"}
	sample.StopReason = previewMeasured("completed", ref(p+"/events.jsonl"))
	sample.Columns = inferyard.SpeedColumns{Context: previewMeasured(int64(r.context), ref(p+"/inputs.json")), PromptLength: previewMeasured(int64(*vals.prompt), ref(p+"/events.jsonl")), Time: previewMeasured(*vals.seconds, ref(p+"/events.jsonl")), Prefill: previewMeasured(*vals.prefill, ref(p+"/events.jsonl")), Decode: previewMeasured(*vals.decode, ref(p+"/events.jsonl"))}
	sample.Measurement.Valid, sample.Measurement.Reasons, sample.Measurement.CohortSHA256 = true, []string{}, &hash
	sample.Proof.Identity, sample.Proof.FixedOutput = []inferyard.SpeedRef{ref(p + "/inputs.json")}, []inferyard.SpeedRef{ref(p + "/events.jsonl")}
	token, req := ref(p+"/events.jsonl"), ref(p+"/requests.jsonl")
	sample.Proof.TokenBudget = &token
	req.Member, _ = json.Marshal(map[string]string{"kind": "request", "request_id": reqID, "sha256": hash})
	sample.Proof.Request = &req
	raw, _ := json.Marshal(map[string]any{"file": ref(p + "/events.jsonl"), "event_seq": 1, "record": inferyard.SpeedTiming{Definition: "prism.adfffbe41.timings.v1", Final: true, CacheN: previewValue(int64(0)), PromptN: previewValue(int64(*vals.prompt)), PredictedN: previewValue(int64(256)), PromptMS: previewValue(*vals.seconds * 1000), PredictedMS: previewValue(255.0 / 42 * 1000)}})
	_ = json.Unmarshal(raw, &sample.Proof.FinalTiming)
	return sample
}

func previewMissing[T any](reason string) inferyard.SpeedValue[T] {
	return inferyard.SpeedValue[T]{MissingReason: &reason, EvidenceRefs: []inferyard.SpeedRef{}}
}

func previewMeasured[T any](value T, ref inferyard.SpeedRef) inferyard.SpeedValue[T] {
	return inferyard.SpeedValue[T]{Value: &value, EvidenceRefs: []inferyard.SpeedRef{ref}}
}
