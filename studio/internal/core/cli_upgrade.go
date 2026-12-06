package core

import (
	"cmp"
	"context"
	"strings"
	"time"
)

var autoCLIUpgradeRetryDelays = []time.Duration{3 * time.Second, 6 * time.Second, 12 * time.Second}

const (
	CLIUpgradeIdle      = "idle"
	CLIUpgradeChecking  = "checking"
	CLIUpgradeUpgrading = "upgrading"
	CLIUpgradeFailed    = "failed"
)

type CLIUpgradeState struct {
	Seq           uint64    `json:"seq,omitempty"`
	State         string    `json:"state"`
	TargetVersion string    `json:"target_version,omitempty"`
	Message       string    `json:"message,omitempty"`
	Error         *ApiError `json:"error,omitempty"`
}

func (s *Service) cloneCLIUpgradeLocked() CLIUpgradeState {
	out := clone(s.cliUpgrade)
	out.State = cmp.Or(out.State, CLIUpgradeIdle)
	return out
}

func (s *Service) publishCLIUpgradeLocked() {
	s.cliUpgrade.Seq++
	if s.Bus != nil {
		_ = s.Bus.Publish("cli.upgrade", map[string]any{"cli_upgrade": s.cloneCLIUpgradeLocked()})
	}
}

func (s *Service) CLIUpgradeStatus() CLIUpgradeState {
	if s == nil {
		return CLIUpgradeState{State: CLIUpgradeIdle}
	}
	s.cliUpgradeMu.Lock()
	defer s.cliUpgradeMu.Unlock()
	return s.cloneCLIUpgradeLocked()
}

func (s *Service) setCLIUpgradeLocked(state, target, msg string, apiErr *ApiError) {
	s.cliUpgrade.State, s.cliUpgrade.TargetVersion, s.cliUpgrade.Message, s.cliUpgrade.Error = state, target, msg, clone(apiErr)
	s.publishCLIUpgradeLocked()
}

func (s *Service) clearCLIUpgradeState() {
	if s == nil {
		return
	}
	s.cliUpgradeMu.Lock()
	cancel := s.cliUpgradeCancel
	s.cliUpgradeCancel = nil
	if s.cliUpgrade.State != "" && !(s.cliUpgrade.State == CLIUpgradeIdle && s.cliUpgrade.Error == nil && s.cliUpgrade.Message == "" && s.cliUpgrade.TargetVersion == "") {
		s.setCLIUpgradeLocked(CLIUpgradeIdle, "", "", nil)
	}
	s.cliUpgradeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) warmCompatibleCLI(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = s.ctx
	}
	if ctx == nil || ctx.Err() != nil {
		return
	}
	if p := s.probe(s.userSettings()); p.Status == "ok" && p.Path != nil && *p.Path != "" {
		_ = s.checkServeSupported(ctx, *p.Path)
	}
}

func (s *Service) publishCLIUpgradedAndClear() {
	if s == nil {
		return
	}
	if s.Bus != nil {
		_ = s.Bus.Publish("sync.reset", map[string]string{"reason": "cli_upgraded"})
	}
	s.clearCLIUpgradeState()
}

func (s *Service) finishDirectCLIInstall(ctx context.Context) {
	if s == nil {
		return
	}
	s.evictProgressCache()
	s.warmCompatibleCLI(ctx)
	s.publishCLIUpgradedAndClear()
}

func (s *Service) recoverAfterCLICompatible(u UserSettings) {
	s.clearProbeCache()
	s.evictProgressCache()
	s.mu.Lock()
	refreshDevice := (s.device.LastError != nil && s.device.LastError.Code == "cli_outdated") || s.device.Refreshing
	refreshAssets := (s.assets.AssetsError != nil && s.assets.AssetsError.Code == "cli_outdated") || s.assets.AssetsRefreshing
	if refreshDevice {
		s.deviceGeneration++
		if s.device.LastError != nil && s.device.LastError.Code == "cli_outdated" {
			s.device.Snapshot, s.device.CapturedAt, s.device.LastError = nil, nil, nil
		}
		s.device.Refreshing = false
	}
	if refreshAssets {
		s.assetsGen++
		if s.assets.AssetsError != nil && s.assets.AssetsError.Code == "cli_outdated" {
			s.assets = AssetsState{}
		} else {
			s.assets.AssetsRefreshing = false
		}
	}
	s.mu.Unlock()
	s.warmCompatibleCLI(s.ctx)
	if len(s.allModelsRoots(u)) > 0 {
		if refreshAssets {
			s.RefreshAssets()
		}
		if refreshDevice {
			s.RefreshDevice()
		}
	}
	s.publishCLIUpgradedAndClear()
}

func (s *Service) StartAutoCLIUpgrade() {
	if s == nil || s.paths != nil {
		return
	}
	targetVersion := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := parseSemver(targetVersion); !ok {
		return
	}
	s.cliUpgradeOnce.Do(func() {
		s.cliUpgradeMu.Lock()
		if s.cliUpgrade.State == "" || s.cliUpgrade.State == CLIUpgradeIdle {
			s.setCLIUpgradeLocked(CLIUpgradeChecking, targetVersion, "", nil)
		}
		s.cliUpgradeMu.Unlock()
		go func() {
			if s.ctx.Err() != nil || s.probe(s.userSettings()).Status != "outdated" {
				s.clearCLIUpgradeState()
				return
			}
			_, _ = s.upgradeCLI(s.ctx, nil, autoCLIUpgradeRetryDelays)
		}()
	})
}

func isRetryableCLIUpgradeError(e *ApiError) bool {
	return e != nil && (e.Code == "cli_upgrade_failed" || e.Code == "install_failed" || e.Code == "download_failed")
}

func (s *Service) UpgradeCLI(ctx context.Context, onStatus func(string)) (string, *ApiError) {
	return s.upgradeCLI(ctx, onStatus, nil)
}

func (s *Service) upgradeCLI(ctx context.Context, onStatus func(string), retryDelays []time.Duration) (string, *ApiError) {
	if ctx == nil {
		ctx = cmp.Or[context.Context](s.ctx, context.Background())
	}
	s.cliInstallMu.Lock()
	defer s.cliInstallMu.Unlock()

	u := s.userSettings()
	if p := s.probe(u); p.Status == "ok" && p.Path != nil {
		s.recoverAfterCLICompatible(u)
		return *p.Path, nil
	}

	targetVersion := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := parseSemver(targetVersion); !ok {
		targetVersion = ""
	}
	upgradeCtx, cancel := context.WithCancel(ctx)
	s.cliUpgradeMu.Lock()
	s.cliUpgradeCancel = cancel
	s.setCLIUpgradeLocked(CLIUpgradeUpgrading, targetVersion, "", nil)
	s.cliUpgradeMu.Unlock()
	defer func() {
		s.cliUpgradeMu.Lock()
		s.cliUpgradeCancel = nil
		s.cliUpgradeMu.Unlock()
		cancel()
	}()

	reportStatus := func(message string) {
		s.cliUpgradeMu.Lock()
		if s.cliUpgrade.State == CLIUpgradeUpgrading {
			s.cliUpgrade.Message = message
			s.publishCLIUpgradeLocked()
		}
		s.cliUpgradeMu.Unlock()
		if onStatus != nil {
			onStatus(message)
		}
	}

	var path string
	var apiErr *ApiError
	for attempt := 0; ; attempt++ {
		if path, apiErr = s.installCLILocked(upgradeCtx, reportStatus); apiErr == nil {
			break
		}
		if upgradeCtx.Err() != nil {
			s.clearCLIUpgradeState()
			return "", apiErr
		}
		if cur := s.userSettings(); s.probe(cur).Status == "ok" {
			s.recoverAfterCLICompatible(cur)
			return "", nil
		}
		if attempt >= len(retryDelays) || !isRetryableCLIUpgradeError(apiErr) {
			s.cliUpgradeMu.Lock()
			s.setCLIUpgradeLocked(CLIUpgradeFailed, targetVersion, "", apiErr)
			s.cliUpgradeMu.Unlock()
			return "", apiErr
		}
		if !sleepContext(upgradeCtx, retryDelays[attempt]) {
			s.clearCLIUpgradeState()
			return "", apiErr
		}
		if cur := s.userSettings(); s.probe(cur).Status == "ok" {
			s.recoverAfterCLICompatible(cur)
			return "", nil
		}
	}
	s.finishDirectCLIInstall(upgradeCtx)
	return path, nil
}
