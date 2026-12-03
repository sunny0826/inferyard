package pages

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func TestLiveLocaleErrorResolutionAndRemoteRPCMessageDetail(t *testing.T) {
	restoreEn := l10n.SetTestLocale(l10n.LanguageEn)
	frozenCoreErr := core.Err("cli_blocked")
	restoreEn()

	restoreZh := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restoreZh()

	headline, lines := resolveErrorBannerCopy(frozenCoreErr)
	wantZhBlocked := l10n.T(l10n.LanguageZhHans, "err.cli_blocked")
	if headline != wantZhBlocked {
		t.Fatalf("expected live zh-Hans headline %q for frozen core.Err, got %q", wantZhBlocked, headline)
	}
	if len(lines) != 0 {
		t.Fatalf("expected frozen English core.Err boilerplate suppressed from detail lines, got %v", lines)
	}

	rpcErr := &core.ApiError{
		Code:    "local_engine_startup_mismatch",
		Message: "reuse_service_id flag -ngl mismatch: expected 99, got 0",
	}
	zhHeadline, zhLines := resolveErrorBannerCopy(rpcErr)
	wantZhMismatch := l10n.T(l10n.LanguageZhHans, "err.local.startup_mismatch")
	if zhHeadline != wantZhMismatch {
		t.Fatalf("expected zh-Hans headline %q instead of English RPC message, got %q", wantZhMismatch, zhHeadline)
	}
	if len(zhLines) != 1 || zhLines[0] != rpcErr.Message {
		t.Fatalf("expected distinct RPC diagnostic message surfaced as secondary detail, got %v", zhLines)
	}
	dlTextZh := remoteDownloadErrorText(rpcErr)
	if !strings.Contains(dlTextZh, wantZhMismatch) || !strings.Contains(dlTextZh, rpcErr.Message) {
		t.Fatalf("expected remoteDownloadErrorText to keep zh-Hans headline + RPC detail, got %q", dlTextZh)
	}

	// Switch live locale to English and re-resolve the exact same ApiError pointer.
	restoreSwitchEn := l10n.SetTestLocale(l10n.LanguageEn)
	enHeadline, enLines := resolveErrorBannerCopy(rpcErr)
	restoreSwitchEn()
	wantEnMismatch := l10n.T(l10n.LanguageEn, "err.local.startup_mismatch")
	if enHeadline != wantEnMismatch {
		t.Fatalf("expected live English headline %q after locale switch, got %q", wantEnMismatch, enHeadline)
	}
	if len(enLines) != 1 || enLines[0] != rpcErr.Message {
		t.Fatalf("expected RPC detail preserved in English locale too, got %v", enLines)
	}
}

func TestNewlyMappedErrorCodesContextLimitsAndConflictSubreasons(t *testing.T) {
	codes := []string{
		"local_engine_startup_mismatch",
		"local_engine_model_argument_mismatch",
		"local_engine_context_argument_mismatch",
		"local_engine_observation_unavailable",
		"local_engine_executable_mismatch",
		"local_engine_discovery_failed",
		"model_context_unsupported",
		"initial_service_not_idle",
		"service_not_idle",
		"protocol_probe_failed",
		"warmup_failed",
		"service_stop_unconfirmed",
		"preflight_blocked",
		"evidence_error",
		"tool_internal_error",
		"sampler_failed",
		"adapter_cleanup_failed",
		"report_export_failed",
		"verify_requires_artifact_directory",
		"invalid_verify_artifact",
		"unreadable_verify_artifact",
		"conflicting_verify_artifacts",
		"context_budget_exceeded",
		"unsupported_engine_build",
		"service_properties_mismatch",
		"experiment_wall_budget_exhausted",
		"operation_failed",
		"invalid_params",
		"unauthorized",
		"host_key_changed",
		"tunnel_port_exhausted",
		"task_record_write_failed",
		"output_root_outside_workspace",
		"run_identity_mismatch",
		"cli_forced_or_unfinished_exit",
		"batch_not_created",
		"context_speed_invalid_response",
		"batch_identity_mismatch",
		"plan_identity_mismatch",
		"trial_identity_mismatch",
		"context_speed_unreadable",
		"model_unavailable",
		"engine_init_invalid_response",
		"context_speed_report_forbidden",
	}
	for _, loc := range []string{l10n.LanguageZhHans, l10n.LanguageEn} {
		restore := l10n.SetTestLocale(loc)
		for _, code := range codes {
			msg, ok := humanKnown(code)
			if !ok || strings.TrimSpace(msg) == "" || strings.Contains(msg, code) {
				restore()
				t.Fatalf("[%s] expected known localized copy for %q, got ok=%v msg=%q", loc, code, ok, msg)
			}
		}

		ctxErr := &core.ApiError{
			Code:    "model_context_unsupported",
			Message: "requested context exceeds model max",
			Details: map[string]any{
				"requested_context_size": json.Number("131072"),
				"max_context_size":       int64(32768),
			},
		}
		ctxHeadline, ctxLines := resolveErrorBannerCopy(ctxErr)
		if ctxHeadline != l10n.T(loc, "err.model_context_unsupported") {
			restore()
			t.Fatalf("[%s] unexpected model_context_unsupported headline: %q", loc, ctxHeadline)
		}
		foundLimitLine := false
		for _, line := range ctxLines {
			if strings.Contains(line, "131072") && strings.Contains(line, "32768") {
				foundLimitLine = true
				break
			}
		}
		if !foundLimitLine {
			restore()
			t.Fatalf("[%s] expected context limit line with 131072 and 32768, got %v", loc, ctxLines)
		}

		conflictReasons := []string{
			"refresh_in_progress",
			"queue_duplicate",
			"output_root_outside_results",
			"cli_binding_failed",
			"request_rejected",
			"node_upgrade_not_needed",
		}
		for _, reason := range conflictReasons {
			ce := core.Conflict(reason)
			gotHead, _ := resolveErrorBannerCopy(ce)
			wantReason := conflictReasonLabel(reason)
			if wantReason == "" || gotHead != wantReason {
				restore()
				t.Fatalf("[%s] conflict(%q) headline = %q, want %q", loc, reason, gotHead, wantReason)
			}
		}

		speedErr := &core.ApiError{
			Code:    "context_speed_invalid_response",
			Message: "unexpected token at byte 42",
		}
		speedText := formatSpeedErrorText(speedErr)
		if !strings.Contains(speedText, l10n.T(loc, "err.context_speed_invalid_response")) || !strings.Contains(speedText, "unexpected token at byte 42") {
			restore()
			t.Fatalf("[%s] unexpected formatSpeedErrorText: %q", loc, speedText)
		}
		restore()
	}
}

func TestToastDangerAndWarningStylesInsteadOfSuccessCheckmark(t *testing.T) {
	s := readyState("services")
	s.enqueueErrorToast("Failed to copy endpoint")
	if len(s.pendingToasts) != 1 {
		t.Fatalf("expected 1 pending toast, got %d", len(s.pendingToasts))
	}
	errSpec := s.pendingToasts[0]
	if errSpec.Kind != toastKindDanger || errSpec.Duration != 5*time.Second {
		t.Fatalf("expected danger toast with 5s duration, got kind=%v duration=%v", errSpec.Kind, errSpec.Duration)
	}

	s.enqueueWarningToast("Near memory limit")
	warnSpec := s.pendingToasts[len(s.pendingToasts)-1]
	if warnSpec.Kind != toastKindWarning || warnSpec.Duration != 4500*time.Millisecond {
		t.Fatalf("expected warning toast with 4.5s duration, got kind=%v duration=%v", warnSpec.Kind, warnSpec.Duration)
	}

	var dangerBg, statusBg ui.Color
	var dangerGlyphPtr, checkGlyphPtr uintptr
	tt := ui.NewTester(func(c *ui.Context) {
		tok := tokens(c)
		dbg, dfg, dIcon := toastIconColorsAndGlyph(tok, toastKindDanger)
		sbg, _, sIcon := toastIconColorsAndGlyph(tok, toastKindStatus)
		wbg, wfg, wIcon := toastIconColorsAndGlyph(tok, toastKindWarning)
		dangerBg, statusBg = dbg, sbg
		dangerGlyphPtr = reflect.ValueOf(dIcon).Pointer()
		checkGlyphPtr = reflect.ValueOf(sIcon).Pointer()
		if dbg != tok.Color.Danger.SubtleBg || dfg != tok.Color.Danger.Fg {
			t.Fatalf("danger toast colors = (%v, %v), want (%v, %v)", dbg, dfg, tok.Color.Danger.SubtleBg, tok.Color.Danger.Fg)
		}
		if wbg != tok.Color.Warning.SubtleBg || wfg != tok.Color.Warning.Fg || reflect.ValueOf(wIcon).Pointer() != reflect.ValueOf(remixicon.TriangleAlert).Pointer() {
			t.Fatalf("unexpected warning toast style")
		}
		s.consumeFeedback(c)
		studioToasts(c)
	}, 900, 600)
	tt.Frame()

	if dangerBg == statusBg {
		t.Fatal("expected danger toast background to differ from success status toast")
	}
	if dangerGlyphPtr != reflect.ValueOf(remixicon.CircleAlert).Pointer() || dangerGlyphPtr == checkGlyphPtr {
		t.Fatal("expected danger toast icon to use CircleAlert instead of Check")
	}
}

func TestWorkAsBindsFailurePageToOriginAndNotificationsClearNeedsDecision(t *testing.T) {
	s := readyState("services")
	updates := make(chan func(), 2)
	s.updateWindow = func(fn func()) { updates <- fn }
	proceed := make(chan struct{})

	s.workAs("slow-service-op", func() (string, *core.ApiError) {
		<-proceed
		return "", &core.ApiError{Code: "engine_port_in_use", Message: "port 8080 busy"}
	})
	// User switches page before slow-service-op finishes.
	s.selected = "reports"
	close(proceed)

	select {
	case apply := <-updates:
		apply()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for workAs completion")
	}
	if s.failurePage != "services" {
		t.Fatalf("expected failurePage bound to origin 'services', got %q", s.failurePage)
	}

	tt := ui.NewTester(s.view, 1120, 800)
	tt.Frame()
	if _, ok := tt.Find(human("engine_port_in_use")); ok {
		t.Fatal("expected origin-bound 'services' error banner NOT to slap onto 'reports' page")
	}

	// Standalone engine failure notification should route to "services" and be clearable via bell × or mark-all-read.
	s.engineState = core.EngineState{State: "failed", Origin: core.EngineOriginStandalone}
	rawEvt, _ := json.Marshal(map[string]any{
		"engine": map[string]any{"state": "failed", "origin": core.EngineOriginStandalone},
	})
	s.ingestCoreEvents([]core.Event{{Type: "engine.state", Data: rawEvt}})
	s.pushNotification(studioNotification{
		Key:           "dl:failed:1",
		Title:         "Model download failed",
		Body:          "Network timeout",
		Kind:          stateDanger,
		NeedsDecision: true,
	})

	nc := s.notifications()
	if nc.unreadCount() != 2 {
		t.Fatalf("expected 2 unread NeedsDecision notifications, got %d", nc.unreadCount())
	}
	// Verify standalone engine failure primary action routes to "services".
	var engineNotif *studioNotification
	for _, it := range nc.items {
		if it.Key == "engine:failed" {
			engineNotif = it
			break
		}
	}
	if engineNotif == nil || engineNotif.Primary == nil {
		t.Fatal("expected engine:failed notification with primary action")
	}
	engineNotif.Primary.OnClick()
	if s.selected != "services" {
		t.Fatalf("expected standalone engine failure notification to route to 'services', got %q", s.selected)
	}

	// Open bell inbox and click × on the first notification inside the inbox.
	nc.bellOpen = true
	tt.Frame()
	settleMotion(tt)
	dismissOneLabel := l10n.TRf("notif.dismiss_title", "title", "Model download failed")
	click(t, tt, dismissOneLabel)
	tt.Frame()
	if nc.unreadCount() != 1 {
		t.Fatalf("expected inbox × dismiss to clear NeedsDecision unread count from 2 to 1, got %d", nc.unreadCount())
	}

	// Mark all read must clear remaining NeedsDecision notification too.
	click(t, tt, l10n.TR("notif.mark_all_read"))
	tt.Frame()
	if nc.unreadCount() != 0 || len(nc.inboxItems()) != 0 {
		t.Fatalf("expected markAllNotificationsRead to clear all unread & inbox items, got unread=%d inbox=%d", nc.unreadCount(), len(nc.inboxItems()))
	}
}

func TestBannerDiagnosticsStandaloneCardErrorNodeErrorAndDownloadDismiss(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	diagErr := &core.ApiError{
		Code:        "cli_blocked",
		Limitations: []string{"ac_power_required"},
		Details: map[string]any{
			"detail":   "stderr line 1",
			"log_tail": "llama-server exited with code 1",
		},
	}
	diag := formatErrorDiagnostics(diagErr, "")
	for _, want := range []string{"code: cli_blocked", "limitations: ac_power_required", "stderr line 1", "llama-server exited with code 1"} {
		if !strings.Contains(diag, want) {
			t.Fatalf("formatErrorDiagnostics missing %q in:\n%s", want, diag)
		}
	}

	// Standalone model card shows lastErrors[m.Name] and × clears it.
	s := readyState("library")
	s.libraryTab = libraryTabModels
	s.registry = core.Registry{
		Models: []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Format: "gguf", Path: "/models/Qwen3-8B-Q4_K_M.gguf", Available: true}},
	}
	s.standalone.setLastError("Qwen3-8B-Q4_K_M.gguf", &core.ApiError{Code: "engine_port_in_use"})
	// Also include a failed engine_update download with output_tail.
	s.downloads = []core.DownloadTask{
		{
			TaskId:      "upd-1",
			Kind:        "engine_update",
			OutName:     "vllm",
			DisplayName: "vLLM",
			State:       "failed",
			Error: &core.ApiError{
				Code: "engine_install_failed",
				Details: map[string]any{
					"output_tail": "uv pip install failed: No matching distribution",
				},
			},
		},
	}

	tt := ui.NewTester(s.view, 1280, 960)
	tt.Frame()
	settleMotion(tt)

	if _, ok := tt.Find(human("engine_port_in_use")); !ok {
		t.Fatal("expected standalone model card to render localized lastErrors summary")
	}
	click(t, tt, l10n.TR("models.serve.action.dismiss_error")+" · Qwen3-8B-Q4_K_M.gguf")
	tt.Frame()
	if s.standalone.lastErrors["Qwen3-8B-Q4_K_M.gguf"] != nil {
		t.Fatal("expected clicking dismiss on model card to clear standalone.lastErrors")
	}

	// Verify output_tail rendered cleanly without raw "output_tail" key and failed engine_update is dismissible.
	if _, ok := tt.Find("uv pip install failed: No matching distribution"); !ok {
		t.Fatal("expected downloadErrorView to render output_tail content")
	}
	if _, ok := tt.Find("output_tail"); ok {
		t.Fatal("expected raw English key 'output_tail' NOT to be dumped via kvview")
	}
	click(t, tt, l10n.TR("downloads.action.dismiss")+" · vLLM")
	tt.Frame()
	if len(s.orderedDownloads()) != 0 || len(s.activeDownloads()) != 0 {
		t.Fatal("expected failed engine_update task to be hidden after clicking dismiss")
	}

	// Node config drawer renders node.LastProbeErr (e.g. host_key_changed).
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Mac"}, Online: true},
		{
			Record:       core.NodeRecord{NodeID: "node-ssh", DisplayName: "SSH Box", Platform: "linux/amd64"},
			Online:       false,
			LastProbeErr: &core.ApiError{Code: "host_key_changed", Message: "REMOTE HOST IDENTIFICATION HAS CHANGED"},
		},
	}
	s.openNodeConfig("node-ssh")
	tt.Frame()
	settleMotion(tt)
	if _, ok := tt.Find(human("host_key_changed")); !ok {
		t.Fatal("expected node config drawer to render localized host_key_changed banner")
	}
}

func TestFailedManagedCardSweepDetailAndDismissibleBanners(t *testing.T) {
	restore := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restore()

	// 1. Failed managed card renders one banner with title, localized error, detail, and Copy Diagnostics.
	svcState := readyState("services")
	svcState.engineState = core.EngineState{
		State: "failed",
		Error: &core.ApiError{
			Code:    "engine_start_failed",
			Message: "CUDA error: out of memory",
		},
	}
	ttSvc := ui.NewTester(svcState.view, 1120, 800)
	ttSvc.Frame()
	if _, ok := ttSvc.Find(l10n.TR("services.failed.title")); !ok {
		t.Fatal("expected failed managed card title")
	}
	if _, ok := ttSvc.Find(human("engine_start_failed")); !ok {
		t.Fatal("expected localized engine_start_failed headline")
	}
	if _, ok := ttSvc.Find("CUDA error: out of memory"); !ok {
		t.Fatal("expected distinct diagnostic message inside failed managed card")
	}
	if _, ok := ttSvc.AccessByRole(ui.RoleButton, l10n.TR("common.error.copy_diagnostics")); !ok {
		t.Fatal("expected Copy Diagnostics icon button on errorRecoveryBanner")
	}

	// 2. Top-level s.failure banner renders details and × clears s.failure.
	svcState.engineState = core.EngineState{State: "stopped"}
	svcState.failure = &core.ApiError{
		Code:    "cli_error",
		Details: map[string]any{"detail": "stderr: invalid config"},
	}
	svcState.failurePage = "services"
	ttSvc.Frame()
	settleMotion(ttSvc)
	if _, ok := ttSvc.Find("stderr: invalid config"); !ok {
		t.Fatal("expected s.failure banner to surface CLI detail")
	}
	click(t, ttSvc, l10n.TR("dashboard.feedback.close"))
	ttSvc.Frame()
	if svcState.failure != nil {
		t.Fatal("expected clicking × on s.failure banner to clear s.failure")
	}

	// 3. Context speed readError banner shows Retry + × dismiss.
	spdState := readyState("reports")
	spdState.speed = &speedWorkspace{
		opened:    &speedTask{id: "spd-1", model: "Qwen3-8B", engine: "llama-cpp", stage: speedFailed},
		readError: "corrupt result",
		readErr:   &core.ApiError{Code: "context_speed_unreadable", Message: "truncated json"},
	}
	ttSpd := ui.NewTester(spdState.view, 1120, 800)
	ttSpd.Frame()
	if _, ok := ttSpd.AccessByRole(ui.RoleButton, l10n.TR("speed.action.retry_read")); !ok {
		t.Fatal("expected retry button on speed readError banner when id is non-empty")
	}
	click(t, ttSpd, l10n.TR("dashboard.feedback.close"))
	ttSpd.Frame()
	if spdState.speed.readError != "" || spdState.speed.readErr != nil {
		t.Fatal("expected clicking × on speed readError banner to clear readError and readErr")
	}

	// 4. renderSweepItemDetail surfaces conflictReasonLabel, Limitations, detail, and log_tail.
	swpState := readyState("benchmarks")
	rec := core.SweepRecord{
		ID:            "swp-test-1",
		State:         core.SweepStateCompleted,
		Bundle:        "zh-core",
		SpeedFloorTPS: 10,
		Axes:          []core.SweepAxis{{Field: "context_size"}},
		Items: []core.SweepItem{
			{
				Index:  0,
				Status: core.SweepItemFailed,
				Values: map[core.RunParamField]string{"context_size": "32768"},
				Error: &core.ApiError{
					Code:        "conflict",
					Limitations: []string{"ac_power_required"},
					Details: map[string]any{
						"reason":   "cli_binding_failed",
						"detail":   "bind check failed on port 8081",
						"log_tail": "server exited before ready",
					},
				},
			},
		},
	}
	swpState.sweeps = []core.SweepRecord{rec}
	swpState.sweepResultUI().openedID = rec.ID
	ttSwp := ui.NewTester(func(c *ui.Context) { swpState.sweepResultView(c) }, 1120, 800)
	ttSwp.Frame()
	for _, want := range []string{
		conflictReasonLabel("cli_binding_failed"),
		human("ac_power_required"),
		"bind check failed on port 8081",
		"server exited before ready",
	} {
		if _, ok := ttSwp.Find(want); !ok {
			t.Fatalf("expected renderSweepItemDetail to show %q", want)
		}
	}
}
