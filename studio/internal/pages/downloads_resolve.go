package pages

import (
	"context"
	"path"
	"strings"
	"sync"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

type modelResolveOutcome struct {
	reqID    uint64
	source   string
	tokenEnv string
	resolved *inferyard.ModelResolve
	errText  string
}

type modelResolveMailbox struct {
	mu      sync.Mutex
	latest  uint64
	pending *modelResolveOutcome
}

type modelResolveState struct {
	reqID     uint64
	source    string
	tokenEnv  string
	resolving bool
	resolved  *inferyard.ModelResolve
	errText   string
	cancel    context.CancelFunc
	mailbox   *modelResolveMailbox
}

func (st *modelResolveState) invalidate(source, tokenEnv string) {
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.reqID++
	st.source = source
	st.tokenEnv = tokenEnv
	st.resolving = false
	st.resolved = nil
	st.errText = ""
	if st.mailbox != nil {
		st.mailbox.mu.Lock()
		st.mailbox.latest = st.reqID
		st.mailbox.pending = nil
		st.mailbox.mu.Unlock()
	}
}

func customModelURLError(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if err := downloadURLError(trimmed); err != "" {
		return err
	}
	if !core.IsSupportedModelURL(trimmed) {
		return l10n.TR("downloads.validation.model_url")
	}
	return ""
}

func (s *viewState) acquireStarterBundle(engineURL, modelURL string) {
	if s.preview != nil {
		s.simulate(previewDownload{kind: "engine", source: engineURL})
		s.simulate(previewDownload{kind: "model", source: modelURL})
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		if _, e := s.service.CreateEngineDownload(engineURL, ""); e != nil {
			return "", e
		}
		if _, e := s.service.CreateOrResolveModelDownload(s.ctx, core.CreateDownloadRequest{SourceUrl: modelURL}, ""); e != nil {
			return "", e
		}
		return l10n.TR("downloads.toast.starter_queued"), nil
	})
}

func (s *viewState) acquirePolystrataSetup(req core.PolystrataSetupRequest) {
	if s.simulate(previewPolystrataSetup{req: req}) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreatePolystrataSetup(req)
		return l10n.TR("downloads.toast.polystrata_started"), e
	})
}

func polystrataEngineRequestForBuild(rel core.EngineRelease, build core.EnginePlatformBuild) core.PolystrataSetupRequest {
	req := core.PolystrataSetupRequest{
		EngineOnly:     true,
		DisplayVersion: strings.TrimSpace(rel.Version),
	}
	for _, art := range build.Artifacts {
		switch art.Role {
		case "source":
			if req.Source == "" {
				req.Source = strings.TrimSpace(art.URL)
			}
		case "engine":
			if req.PrebuiltSource == "" {
				req.PrebuiltSource = strings.TrimSpace(art.URL)
				req.PrebuiltSHA256 = strings.TrimSpace(art.SHA256)
			}
		}
	}
	if strings.HasPrefix(build.Platform, "darwin/") {
		req.Backend = "metal"
	} else {
		req.Backend = "cuda"
	}
	return req
}

func (s *viewState) acquirePolystrataEngine(rel core.EngineRelease, build core.EnginePlatformBuild) {
	s.acquirePolystrataSetup(polystrataEngineRequestForBuild(rel, build))
}

// acquireManagedSetupEngine routes a managed_setup catalog build to its family-specific installer.
func (s *viewState) acquireManagedSetupEngine(family core.EngineFamilyCatalog, rel core.EngineRelease, build core.EnginePlatformBuild) {
	if family.ID == inferyard.StrataFamily {
		s.acquireStrataEngine(rel, build)
		return
	}
	s.acquirePolystrataEngine(rel, build)
}

func strataEngineRequestForBuild(rel core.EngineRelease, build core.EnginePlatformBuild) core.StrataSetupRequest {
	req := core.StrataSetupRequest{DisplayVersion: strings.TrimSpace(rel.Version)}
	for _, art := range build.Artifacts {
		switch art.Role {
		case "engine":
			req.TerminalURL = strings.TrimSpace(art.URL)
			req.TerminalSHA256 = strings.TrimSpace(art.SHA256)
		case "update_feed":
			if dir, _ := path.Split(strings.TrimSpace(art.URL)); dir != "" {
				req.FeedURL = strings.TrimSuffix(dir, "/")
			}
		}
	}
	return req
}

func (s *viewState) acquireStrataEngine(rel core.EngineRelease, build core.EnginePlatformBuild) {
	req := strataEngineRequestForBuild(rel, build)
	if s.simulate(previewStrataSetup{req: req}) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreateStrataSetup(req, nil)
		return l10n.TR("downloads.toast.queued"), e
	})
}

func (s *viewState) acquirePolystrataModel(req core.PolystrataModelRequest) {
	if s.simulate(previewPolystrataModel{req: req}) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreatePolystrataModelAcquire(req)
		return l10n.TR("downloads.toast.queued"), e
	})
}

func (s *viewState) acquirePolystrataModelEntry(entry core.CatalogEntry, modelSource string) {
	req := core.PolystrataModelRequest{
		CatalogID:   entry.ID,
		Title:       modelCatalogTitle(entry),
		Family:      entry.PolystrataFamily,
		Model:       entry.PolystrataModel,
		Context:     int(entry.RecommendedContext),
		ModelSource: modelSource,
		TotalBytes:  entry.Bytes,
	}
	s.acquirePolystrataModel(req)
}

func (s *viewState) triggerModelResolve(st *modelResolveState, source, tokenEnv string) {
	if st.mailbox == nil {
		st.mailbox = &modelResolveMailbox{}
	}
	st.invalidate(source, tokenEnv)
	if s.preview != nil {
		res := s.preview.resolveModelURL(source)
		st.resolved = &res
		return
	}
	if s.service == nil {
		st.errText = l10n.TR("downloads.resolve.service_not_ready")
		return
	}
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	reqCtx, cancel := context.WithCancel(parent)
	st.cancel = cancel
	st.resolving = true
	reqID := st.reqID
	mailbox := st.mailbox
	update := s.updateWindow
	if update == nil && s.win != nil {
		update = s.win.Update
	}
	go func() {
		defer cancel()
		res, apiErr := s.service.ResolveModelURL(reqCtx, source, tokenEnv)
		outcome := &modelResolveOutcome{reqID: reqID, source: source, tokenEnv: tokenEnv}
		if apiErr != nil {
			msg := apiErr.Message
			if msg == "" {
				msg = human(apiErr.Code)
			}
			if cause, ok := apiErr.Details["failure_cause"].(string); ok && cause != "" {
				msg = l10n.TRf("downloads.resolve.error_with_cause", "message", msg, "cause", human(cause))
			}
			outcome.errText = msg
		} else {
			outcome.resolved = &res
		}
		mailbox.mu.Lock()
		stale := mailbox.latest != reqID
		if !stale {
			mailbox.pending = outcome
		}
		mailbox.mu.Unlock()
		if !stale && update != nil {
			update(func() {})
		}
	}()
}
