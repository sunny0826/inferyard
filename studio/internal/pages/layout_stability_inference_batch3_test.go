package pages

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func assertClose(t *testing.T, label string, want, got, tol float32) {
	t.Helper()
	if !almostEq(want, got, tol) {
		t.Fatalf("%s shifted: %.1f -> %.1f", label, want, got)
	}
}

func columnTailTester(w, h int, colW, gap float32, render func(*ui.Context)) (*ui.Tester, *ui.Rect) {
	var tail ui.Rect
	tt := testUI(func(c *ui.Context) {
		ui.Column(c).Width(colW).Gap(gap).Children(func() {
			render(c)
			tail = ui.Box(c).FillWidth().Height(12).LayoutBounds()
		})
	}, w, h)
	return tt, &tail
}

func TestBatch3ChatContextPillUserHoverAndControlsStability(t *testing.T) {
	s := readyState("chat")
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-chat-1", State: "running", ModelName: "Qwen3-8B",
		EngineName: "llama.cpp", Family: "llama-cpp", Endpoint: "http://127.0.0.1:8080", ContextSize: 32768,
	}}
	s.chat.activeSessionID = "sess-1"
	s.chat.sessions = []core.ChatSession{{
		ID: "sess-1", TargetID: "svc-svc-chat-1", Title: "Stability check",
		Params: core.DefaultChatParams(),
		Messages: []core.ChatMessage{
			{ID: "u1", Role: "user", Content: strings.Repeat("Long prompt text that could reflow if the action slot collapses. ", 3)},
		},
	}}

	// Context pill keeps constant width as token usage grows 0 -> 10.3K -> 30.3K.
	var sib ui.Rect
	ttCtx := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			s.renderChatContextPill(c, 32768)
			sib = ui.Box(c).Size(24, 24).LayoutBounds()
		})
	}, 480, 80)
	ttCtx.Frame()
	baseX := sib.X
	for _, tok := range []int{10500, 31000} {
		s.chat.sessions[0].Messages[0].Metrics.PromptTokens = tok
		ttCtx.Frame()
		assertClose(t, "context pill", baseX, sib.X, 1.0)
	}

	// User message bubble stays fixed height when streaming toggles (hover slot stays reserved).
	ttUser, userTail := columnTailTester(480, 320, 420, 0, func(c *ui.Context) {
		s.renderChatUserMessage(c, &s.chat.sessions[0].Messages[0], 0)
	})
	ttUser.Frame()
	idleY := userTail.Y
	s.chat.streamingSessionID, s.chat.streamingMsgID = "sess-1", "a1"
	ttUser.Frame()
	assertClose(t, "user message reflow", idleY, userTail.Y, 0.5)

	// Composer Clear stays mounted & disabled during streaming; history & nav reserve trailing slots.
	var compSib ui.Rect
	s.chat.streamingSessionID, s.chat.streamingMsgID = "", ""
	ttCtrl := testUI(func(c *ui.Context) {
		ui.Column(c).Width(360).Gap(8).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				s.renderChatComposerLeadingControls(c, &s.chat.sessions[0])
				compSib = ui.Box(c).Size(16, 16).LayoutBounds()
			})
			s.renderChatHistoryRow(c, s.chat.sessions[0], s.chatTargets())
			ui.Box(c).Width(220).Children(func() { s.renderChatNavRow(c) })
		})
	}, 420, 320)
	ttCtrl.Frame()
	compX0 := compSib.X
	histPrefix := s.chat.sessions[0].Title + " · "
	findHistBtn := func() ui.Rect {
		for _, n := range ttCtrl.AccessAll() {
			if n.Role == ui.RoleButton && strings.HasPrefix(n.Name, histPrefix) {
				return n.Bounds
			}
		}
		t.Fatalf("missing history button %q", histPrefix)
		return ui.Rect{}
	}
	hist0 := findHistBtn()
	nav0 := requireRole(t, ttCtrl, ui.RoleButton, l10n.TR("chat.nav.label")).Bounds
	if requireRole(t, ttCtrl, ui.RoleButton, l10n.TR("chat.action.clear")).Disabled {
		t.Fatal("expected clear button enabled when idle")
	}

	s.chat.streamingSessionID, s.chat.streamingMsgID = "sess-1", "a1"
	ttCtrl.Frame()
	assertClose(t, "composer toolbar", compX0, compSib.X, 1.0)
	if !requireRole(t, ttCtrl, ui.RoleButton, l10n.TR("chat.action.clear")).Disabled {
		t.Fatal("expected clear button mounted and disabled during streaming")
	}
	assertClose(t, "history row select width", hist0.W, findHistBtn().W, 1.0)
	assertClose(t, "chat nav height", nav0.H, requireRole(t, ttCtrl, ui.RoleButton, l10n.TR("chat.nav.label")).Bounds.H, 0.5)
}

func TestBatch3ChatAssistantStatusCollapseAndFooterMinHeight(t *testing.T) {
	s := readyState("chat")
	msg := core.ChatMessage{ID: "a-1", Role: "assistant", Status: core.ChatStatusStreaming}

	// Footer stays constant height across empty -> TTFT -> Copy -> Regenerate + metrics at 340px.
	ttFoot, footTail := columnTailTester(380, 120, 340, 0, func(c *ui.Context) {
		s.renderChatMessageFooter(c, &msg, true)
	})
	ttFoot.Frame()
	footY0 := footTail.Y
	if footY0 < 24 {
		t.Fatalf("expected footer MinHeight >= 24, got %.1f", footY0)
	}
	msg.Metrics.TTFTMs = ptr(int64(210))
	ttFoot.Frame()
	assertClose(t, "footer on TTFT", footY0, footTail.Y, 0.5)

	msg.Content = "Short reply."
	ttFoot.Frame()
	assertClose(t, "footer on Copy", footY0, footTail.Y, 0.5)

	msg.Metrics.DecodeTokPerSec, msg.Metrics.CompletionTokens, msg.Status = ptr(84.6), 128, core.ChatStatusDone
	ttFoot.Frame()
	assertClose(t, "footer on Regenerate+metrics at 340px", footY0, footTail.Y, 0.5)

	// Status row stays identical height Streaming -> Stopped, and collapses smoothly Streaming -> Done.
	var msgBelow ui.Rect
	s.chat.streamingSessionID, s.chat.streamingMsgID, msg.Status = "sess-1", "a-1", core.ChatStatusStreaming
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(340).Children(func() {
			s.renderChatAssistantMessage(c, &msg, true)
			msgBelow = ui.Box(c).FillWidth().Height(12).LayoutBounds()
		})
	}, 380, 420)
	settle := func() {
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}
	settle()
	yStreaming := msgBelow.Y

	s.chat.streamingSessionID, s.chat.streamingMsgID, msg.Status = "", "", core.ChatStatusStopped
	settle()
	assertClose(t, "status row Streaming->Stopped", yStreaming, msgBelow.Y, 1.0)

	s.chat.streamingSessionID, s.chat.streamingMsgID, msg.Status = "sess-1", "a-1", core.ChatStatusStreaming
	settle()
	copyLabel := l10n.TR("chat.action.copy")
	yBefore := requireRole(t, tt, ui.RoleButton, copyLabel).Bounds.Y

	s.chat.streamingSessionID, s.chat.streamingMsgID, msg.Status = "", "", core.ChatStatusDone
	tt.Frame()
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	yMid := requireRole(t, tt, ui.RoleButton, copyLabel).Bounds.Y
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	yAfter := requireRole(t, tt, ui.RoleButton, copyLabel).Bounds.Y
	if !(yBefore > yAfter+15 && yMid < yBefore && yMid > yAfter) {
		t.Fatalf("status row did not collapse smoothly: before=%.1f mid=%.1f after=%.1f", yBefore, yMid, yAfter)
	}
}

func TestBatch3OverviewHardwareBadgeAndSpotlightSkeletonStability(t *testing.T) {
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		s := readyState("overview")
		tt, below := columnTailTester(920, 320, 860, 12, func(c *ui.Context) {
			s.overviewHardwareStrip(c, false, core.NodeSnapshot{})
		})
		tt.Frame()
		yPick := below.Y
		if b, ok := tt.Access(l10n.T(loc, "overview.hw.ready_to_pick")); !ok || b.Bounds.H < 20 {
			restore()
			t.Fatalf("%s expected settled soft pill badge height >= 20, got ok=%v bounds=%+v", loc, ok, b.Bounds)
		}
		s.device.Refreshing = true
		tt.Frame()
		yDetect := below.Y
		s.device.Refreshing = false
		s.registry.Engines = []core.EngineAsset{{Name: "llama-cpp", Family: "llama-cpp"}}
		s.registry.Models = []core.ModelAsset{{Name: "Qwen3-8B-Q4_K_M.gguf", Path: "/m/qwen.gguf"}}
		tt.Frame()
		yReady := below.Y
		restore()
		assertClose(t, loc+" hw strip Pick->Detect", yPick, yDetect, 1.0)
		assertClose(t, loc+" hw strip Pick->Ready", yPick, yReady, 1.0)
	}

	s := readyState("overview")
	s.device.Refreshing = true
	ttSpot, belowSpot := columnTailTester(960, 600, 900, 12, func(c *ui.Context) {
		s.renderOverviewModelSpotlight(c, false, core.NodeSnapshot{})
	})
	ttSpot.Frame()
	if belowSpot.Y < 240 {
		t.Fatalf("expected spotlight skeleton height >= 240 while refreshing, got %.1f", belowSpot.Y)
	}
	s.device.Refreshing = false
	ttSpot.Frame()
	if belowSpot.Y > 30 {
		t.Fatalf("expected empty idle spotlight to collapse cleanly, got %.1f", belowSpot.Y)
	}
}

func TestBatch3ServicesAgoMinWidthMemoryBarAndSpeedStability(t *testing.T) {
	now := time.Now()
	offsets := []time.Duration{20 * time.Second, 59 * time.Minute, 23 * time.Hour, 36 * time.Hour, 29 * 24 * time.Hour, 400 * 24 * time.Hour}
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		s := readyState("overview")
		idx := 0
		var sib ui.Rect
		tt := testUI(func(c *ui.Context) {
			ago, full := s.formatRecentStartedAgo(c, now.Add(-offsets[idx]).Format(time.RFC3339), false)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				renderRecentServiceAgo(c, ago, full, false)
				sib = ui.Box(c).Size(24, 24).LayoutBounds()
			})
		}, 420, 80)
		tt.Frame()
		baseX := sib.X
		for i := 1; i < len(offsets); i++ {
			idx = i
			tt.Frame()
			if !almostEq(baseX, sib.X, 1.0) {
				restore()
				t.Fatalf("locale=%s agoMinW shifted for %v: %.1f -> %.1f", loc, offsets[i], baseX, sib.X)
			}
		}
		restore()
	}

	s := readyState("services")
	budget := core.ServiceMemoryBudget{TotalGB: 64, AvailableGB: 48, UsedGB: 4, EstimatedGB: 6, RemainingGB: 44, Enough: true, Known: true}
	ttMem, memBelow := columnTailTester(420, 260, 360, 8, func(c *ui.Context) {
		s.serviceMemoryBreakdownBar(c, budget, 4.5, 1.5)
	})
	ttMem.Frame()
	yHeadroom := memBelow.Y
	budget.UsedGB, budget.EstimatedGB, budget.RemainingGB = 34, 8, 14
	ttMem.Frame()
	assertClose(t, "memory bar headroom->tight", yHeadroom, memBelow.Y, 1.0)

	evKey := core.NormalizeModelEvidenceKey("Qwen3-8B")
	setSpeed := func(tps float64) {
		rec := core.EngineSpeedRecord{Engine: "llama-cpp", TokensPerSecond: tps, ReportRef: "r-1"}
		s.modelEvidence = map[string]core.ModelEvidenceSummary{evKey: {Model: "Qwen3-8B", Best: &rec, ByEngine: []core.EngineSpeedRecord{rec}}}
	}
	setSpeed(8.4)
	svc := core.EngineState{State: "running", ModelName: "Qwen3-8B", EngineName: "llama.cpp", Family: "llama-cpp"}
	ttSpd, spdBelow := columnTailTester(320, 120, 280, 4, func(c *ui.Context) {
		s.renderRunningServiceSpeedMetric(c, svc, "Qwen3-8B")
	})
	ttSpd.Frame()
	reportLbl := l10n.TRf("services.card.metric.view_report_label", "model", "Qwen3-8B")
	btn0, spdY0 := requireRole(t, ttSpd, ui.RoleButton, reportLbl).Bounds, spdBelow.Y
	setSpeed(142.8)
	ttSpd.Frame()
	btn1 := requireRole(t, ttSpd, ui.RoleButton, reportLbl).Bounds
	assertClose(t, "speed metric View report X", btn0.X, btn1.X, 1.0)
	assertClose(t, "speed metric height", spdY0, spdBelow.Y, 0.5)
}

func TestBatch3ServiceDiscoveryKeyedFoldAndEngineStatusCardStability(t *testing.T) {
	// Service Discovery keyed fold stays open when model count changes 2 -> 3.
	s := readyState("services")
	s.discoveryLoaded = true
	s.discovery = inferyard.ServiceDiscovery{Services: []inferyard.DiscoveredService{{
		PID: 4242, ProcessName: "ollama",
		Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:11434/v1", Models: []string{"qwen3:8b", "llama3:8b"}}},
	}}}
	ttDisc := testUI(func(c *ui.Context) {
		ui.Column(c).Width(720).Gap(8).Children(func() { s.discoveredServicesSection(c) })
	}, 780, 500)
	ttDisc.Frame()
	click(t, ttDisc, l10n.TRf("engine.discovery.model_catalog_count", "count", "2"))
	ttDisc.Frame()
	requireTexts(t, ttDisc, "qwen3:8b", "llama3:8b")

	s.discovery.Services[0].Endpoints[0].Models = []string{"qwen3:8b", "llama3:8b", "deepseek-r1:14b"}
	ttDisc.Frame()
	requireTexts(t, ttDisc, "qwen3:8b", "llama3:8b", "deepseek-r1:14b")

	// Empty discovered section keeps constant height across s.discovering toggle.
	s.discovery = inferyard.ServiceDiscovery{}
	ttEmpty, discBelow := columnTailTester(480, 220, 420, 8, func(c *ui.Context) { s.discoveredServicesSection(c) })
	ttEmpty.Frame()
	ey0 := discBelow.Y
	s.discovering = true
	ttEmpty.Frame()
	assertClose(t, "discovered empty height", ey0, discBelow.Y, 1.0)

	// Engine status card header pill width is constant across all 6 states (including orphaned).
	states := []string{"stopped", "starting", "running", "stopping", "failed", "orphaned"}
	for _, loc := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(loc)
		se := readyState("services")
		var pillW float32
		ttEng := testUI(func(c *ui.Context) {
			ui.Column(c).Width(360).Children(func() { se.engineStatusPanel(c, false, func() {}) })
		}, 400, 420)
		for i, st := range states {
			se.engineState = core.EngineState{State: st, Origin: core.EngineOriginStandalone, Endpoint: "http://127.0.0.1:8080"}
			ttEng.Frame()
			var gotW float32
			if st == "orphaned" {
				node, ok := ttEng.Access(stateLabelFor(loc, st))
				if !ok {
					restore()
					t.Fatalf("locale=%s missing orphaned badge", loc)
				}
				gotW = node.Bounds.W
			} else {
				btnKey := "engine.action.start"
				if st == "starting" || st == "running" || st == "stopping" {
					btnKey = "shell.header.stop_engine.label"
				} else if st == "failed" {
					btnKey = "common.retry"
				}
				gotW = requireRole(t, ttEng, ui.RoleButton, l10n.T(loc, btnKey)).Bounds.W
			}
			if i == 0 {
				pillW = gotW
			} else if !almostEq(pillW, gotW, 1.0) {
				restore()
				t.Fatalf("locale=%s engine pill width shifted on %s: %.1f -> %.1f", loc, st, pillW, gotW)
			}
		}
		restore()
	}

	// Engine endpoint bar height stays identical starting (canOpen=false) -> running (canOpen=true).
	se := readyState("services")
	se.engineState = core.EngineState{State: "starting", Family: "llama-cpp", Endpoint: "http://127.0.0.1:8080"}
	ttEP, epBelow := columnTailTester(400, 140, 360, 8, func(c *ui.Context) { se.engineEndpointBar(c, se.engineState) })
	ttEP.Frame()
	epY0 := epBelow.Y
	se.engineState.State = "running"
	ttEP.Frame()
	assertClose(t, "engineEndpointBar height", epY0, epBelow.Y, 0.5)
}
