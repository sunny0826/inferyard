package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

var knownErrorKeys = map[string]string{
	"sweep_too_large":                                      "sweep.err.too_large",
	"sweep_engine_unsupported":                             "sweep.block.engine_unsupported",
	"sweep_nothing_to_run":                                 "sweep.block.nothing_to_run",
	"sweep_corrupt":                                        "sweep.err.corrupt",
	"device_check_timeout":                                 "sweep.err.device_check_timeout",
	"device_check_unavailable":                             "sweep.err.device_check_unavailable",
	"run_stop_timeout":                                     "sweep.err.run_stop_timeout",
	"run_unreadable":                                       "sweep.err.run_unreadable",
	"candidate_description_invalid":                        "err.candidate_description_invalid",
	"candidate_endpoint_mismatch":                          "err.candidate_endpoint_mismatch",
	"service_identity_unavailable":                         "err.service_identity_unavailable",
	"previous_scope_incomplete":                            "err.previous_scope_incomplete",
	"candidate_binding_invalid":                            "err.candidate_binding_invalid",
	"engine_working_directory_invalid":                     "err.engine_isolation_invalid",
	"engine_environment_invalid":                           "err.engine_isolation_invalid",
	"engine_process_isolation_failed":                      "err.engine_isolation_invalid",
	"engine_candidate_mismatch":                            "err.engine_candidate_mismatch",
	"model_discovery_limit":                                "err.model_discovery_limit",
	"model_discovery_unreadable":                           "err.model_discovery_unreadable",
	"service_closing":                                      "err.service_closing",
	"run_active":                                           "err.run_active",
	"engine_orphaned":                                      "core.engine.err.handle_orphan_first",
	"engine_owner_invalid":                                 "err.engine_owner_invalid",
	"engine_owner_write_failed":                            "core.engine.err.owner_write_failed",
	"engine_owner_remove_failed":                           "err.engine_owner_remove_failed",
	"engine_stop_failed":                                   "core.engine.err.orphan_stop_failed",
	"engine_stopping":                                      "common.conflict.engine_stopping",
	"workspace_artifact_unreadable":                        "err.workspace_artifact_unreadable",
	"workspace_busy":                                       "err.workspace_busy",
	"engine_host_not_loopback":                             "err.engine_host_not_loopback",
	"engine_credentials_forbidden":                         "err.engine_credentials_forbidden",
	"engine_not_executable":                                "err.engine_not_executable",
	"service_identity_unreadable":                          "err.service_identity_unreadable",
	"unsupported_platform":                                 "err.unsupported_platform",
	"device_preflight_blocked":                             "err.device_preflight_blocked",
	"dirty_service_requires_bound_recovery":                "err.dirty_service_recovery_required",
	"native_dirty_requires_bound_recovery":                 "err.dirty_service_recovery_required",
	"old_service_still_alive":                              "err.old_service_still_alive",
	"previous_local_process_still_alive":                   "err.old_service_still_alive",
	"recovery_requires_new_process":                        "err.recovery_requires_new_process",
	"no_local_model":                                       "err.no_local_model",
	"blocked":                                              "err.blocked",
	"preflight_missing":                                    "err.blocked",
	"incomplete":                                           "err.incomplete",
	"run_incomplete":                                       "err.incomplete",
	"single_run_resume_not_supported":                      "err.single_run_resume_not_supported",
	"not_resumable":                                        "common.conflict.not_resumable",
	"duration_resume_requires_new_window":                  "err.duration_resume_requires_new_window",
	"batch_plan_not_finished":                              "err.batch_plan_not_finished",
	"cancelled":                                            "err.cancelled",
	"output_name_exhausted":                                "core.err.output_name_exhausted",
	"cli_blocked":                                          "err.cli_blocked",
	"output_exists":                                        "common.conflict.output_exists",
	"settings_incomplete":                                  "err.settings_incomplete",
	"cli_unavailable":                                      "err.cli_unavailable",
	"install_unsupported":                                  "err.install_unsupported",
	"download_failed":                                      "core.install.err.download_failed",
	"engine_install_failed":                                "err.engine_install_failed",
	"install_checksum_failed":                              "err.install_checksum_failed",
	"install_unpack_failed":                                "err.install_unpack_failed",
	"install_failed":                                       "core.install.err.auto_install_failed",
	"cli_upgrade_failed":                                   "core.install.err.auto_upgrade_failed",
	"install_version_unknown":                              "err.install_version_unknown",
	"ac_power_required":                                    "err.ac_power_required",
	"chat_template_unavailable":                            "err.chat_template_unavailable",
	"model_acquire_incomplete":                             "err.model_acquire_incomplete",
	"engine_acquire_incomplete":                            "err.engine_acquire_incomplete",
	"engine_checksum_mismatch":                             "err.engine_checksum_mismatch",
	"token_env_missing":                                    "err.token_env_missing",
	"auth_required":                                        "err.auth_required",
	"rate_limited":                                         "err.rate_limited",
	"upstream_http_error":                                  "err.upstream_http_error",
	"unexpected_content_encoding":                          "err.unexpected_content_encoding",
	"network_timeout":                                      "err.network_timeout",
	"connection_error":                                     "err.connection_error",
	"transfer_error":                                       "err.transfer_error",
	"disk_full":                                            "err.disk_full",
	"disk_safety_budget_reached":                           "err.disk_safety_budget_reached",
	"memory_safety_budget_reached":                         "err.memory_safety_budget_reached",
	"permission_denied":                                    "err.permission_denied",
	"engine_unpack_failed":                                 "err.engine_unpack_failed",
	"engine_binary_missing":                                "err.engine_binary_missing",
	"cli_outdated":                                         "err.cli_outdated",
	"engine_check_error":                                   "err.engine_check_error",
	"engine_check_invalid_response":                        "err.engine_check_invalid_response",
	"invalid_library_manifest":                             "err.invalid_library_manifest",
	"unsupported_engine_build":                             "err.unsupported_engine_build",
	"unsupported_engine_build_requires_adapter_validation": "err.unsupported_engine_build",
	"unsupported_runtime_profile":                          "err.unsupported_runtime_profile",
	"runtime_receipt_invalid":                              "err.runtime_receipt_invalid",
	"runtime_profile_mismatch":                             "err.runtime_profile_mismatch",
	"runtime_asset_mismatch":                               "err.runtime_asset_mismatch",
	"runtime_receipt_missing":                              "err.runtime_receipt_missing",
	"engine_version_query_failed":                          "err.engine_version_query_failed",
	"package_resource_invalid":                             "err.package_resource_invalid",
	"io_error":                                             "err.io_error",
	"invalid_input":                                        "err.invalid_input",
	"invalid_params":                                       "err.invalid_params",
	"candidate_mismatch":                                   "err.candidate_mismatch",
	"engine_exited":                                        "err.engine_exited",
	"engine_start_timeout":                                 "err.engine_start_timeout",
	"startup_timeout":                                      "err.engine_start_timeout",
	"engine_start_failed":                                  "err.engine_start_failed",
	"engine_port_in_use":                                   "err.engine_port_in_use",
	"service_discovery_invalid_response":                   "err.service_discovery_invalid_response",
	"service_discovery_error":                              "err.service_discovery_error",
	"service_discovery_unsupported_platform":               "err.service_discovery_unsupported_platform",
	"listener_enumeration_failed":                          "err.listener_enumeration_failed",
	"listener_table_incomplete":                            "err.listener_table_incomplete",
	"listener_ownership_incomplete":                        "err.listener_ownership_incomplete",
	"process_identity_unavailable":                         "err.process_identity_unavailable",
	"models_timeout":                                       "err.models_timeout",
	"models_unreachable":                                   "err.models_unreachable",
	"models_http_1xx":                                      "err.models_http_1xx",
	"models_http_3xx":                                      "err.models_http_3xx",
	"models_http_4xx":                                      "err.models_http_4xx",
	"models_http_5xx":                                      "err.models_http_5xx",
	"models_invalid_response":                              "err.models_invalid_response",
	"models_empty":                                         "err.models_empty",
	"models_response_too_large":                            "err.models_response_too_large",
	"health_timeout":                                       "err.health_timeout",
	"health_unreachable":                                   "err.health_unreachable",
	"startup_arguments_mismatch":                           "err.startup_arguments_mismatch",
	"service_properties_mismatch":                          "err.service_properties_mismatch",
	"service_process_unavailable":                          "err.service_process_unavailable",
	"binding_progress_changed":                             "err.binding_progress_changed",
	"report_unreadable":                                    "err.report_unreadable",
	"report_export_failed":                                 "err.report_export_failed",
	"unsupported_report_format":                            "core.report.err.unsupported_format",
	"model_context_unsupported":                            "err.model_context_unsupported",
	"initial_service_not_idle":                             "err.initial_service_not_idle",
	"service_not_idle":                                     "err.service_not_idle",
	"protocol_probe_failed":                                "err.protocol_probe_failed",
	"warmup_failed":                                        "err.warmup_failed",
	"service_stop_unconfirmed":                             "err.service_stop_unconfirmed",
	"preflight_blocked":                                    "err.preflight_blocked",
	"evidence_error":                                       "err.evidence_error",
	"tool_internal_error":                                  "err.tool_internal_error",
	"sampler_failed":                                       "err.sampler_failed",
	"adapter_cleanup_failed":                               "err.adapter_cleanup_failed",
	"verify_requires_artifact_directory":                   "err.verify_requires_artifact_directory",
	"invalid_verify_artifact":                              "err.invalid_verify_artifact",
	"unreadable_verify_artifact":                           "err.unreadable_verify_artifact",
	"conflicting_verify_artifacts":                         "err.conflicting_verify_artifacts",
	"context_budget_exceeded":                              "err.context_budget_exceeded",
	"experiment_wall_budget_exhausted":                     "err.experiment_wall_budget_exhausted",
	"operation_failed":                                     "err.operation_failed",
	"unauthorized":                                         "err.unauthorized",
	"host_key_changed":                                     "err.host_key_changed",
	"tunnel_port_exhausted":                                "err.tunnel_port_exhausted",
	"task_record_write_failed":                             "err.task_record_write_failed",
	"output_root_outside_workspace":                        "err.output_root_outside_workspace",
	"run_identity_mismatch":                                "err.run_identity_mismatch",
	"cli_forced_or_unfinished_exit":                        "err.cli_forced_or_unfinished_exit",
	"batch_not_created":                                    "err.batch_not_created",
	"context_speed_invalid_response":                       "err.context_speed_invalid_response",
	"batch_identity_mismatch":                              "err.batch_identity_mismatch",
	"plan_identity_mismatch":                               "err.plan_identity_mismatch",
	"trial_identity_mismatch":                              "err.trial_identity_mismatch",
	"context_speed_unreadable":                             "err.context_speed_unreadable",
	"model_unavailable":                                    "err.model_unavailable",
	"engine_init_invalid_response":                         "err.engine_init_invalid_response",
	"context_speed_report_forbidden":                       "err.context_speed_report_forbidden",
	"node_upgrade_timeout":                                 "err.node_upgrade_timeout",
	"node_upgrade_version_mismatch":                        "err.node_upgrade_version_mismatch",
	"plan_invalid":                                         "err.plan_invalid",
	"plan_unreadable":                                      "err.plan_unreadable",
	"task_history_unreadable":                              "err.task_history_unreadable",
	"task_interrupted":                                     "err.task_interrupted",
	"task_record_invalid":                                  "err.task_record_invalid",
	"invalid_or_unreadable_gguf":                           "err.invalid_or_unreadable_gguf",
	"invalid_or_unreadable_ninfer":                         "err.invalid_or_unreadable_ninfer",
	"serve_family_unsupported":                             "err.serve_family_unsupported",
	"service_identity_changed":                             "err.service_identity_changed",
	"serialization_mismatch":                               "err.serialization_mismatch",
	"method_not_found":                                     "err.method_not_found",
	"upgrade_in_progress":                                  "err.upgrade_in_progress",
	"matrix_already_running":                               "err.matrix_already_running",
	"matrix_plan_mismatch":                                 "err.matrix_plan_mismatch",
	"output_not_empty":                                     "err.output_not_empty",
	"too_many_trials":                                      "err.too_many_trials",
	"version_mismatch":                                     "err.version_mismatch",
	"host_lock_unavailable":                                "err.host_lock_unavailable",
	"host_lock_dirty":                                      "err.host_lock_dirty",
	"residual_process":                                     "err.residual_process",
	"available_ram_below_threshold":                        "err.available_ram_below_threshold",
	"vram_unobservable":                                    "err.vram_unobservable",
	"free_vram_below_threshold":                            "err.free_vram_below_threshold",
	"unsupported_format":                                   "core.report.err.unsupported_format",
	"node_offline":                                         "core.err.node_offline",
	"node_platform_unknown":                                "core.err.node_platform_unknown",
	"remote_rpc_failed":                                    "core.err.remote_rpc_failed",
	"cli_error":                                            "err.cli_error",
	"invalid_request":                                      "err.invalid_request",
	"not_found":                                            "err.not_found",
	"conflict":                                             "err.conflict",
	"internal_error":                                       "err.internal_error",
	"error":                                                "err.error",
	"unknown":                                              "err.unknown",
}

func human(code string) string {
	if msg, ok := humanKnown(code); ok {
		return msg
	}
	return l10n.TRf("err.unknown_code", "code", code)
}

func humanKnown(code string) (string, bool) {
	return humanKnownFor("", code)
}

func (s *viewState) guideWork(fn func() (string, *core.ApiError)) {
	s.guideWorkAs("", fn)
}

func (s *viewState) guideWorkAs(action string, fn func() (string, *core.ApiError)) {
	if s.busy {
		return
	}
	s.workAs(action, func() (string, *core.ApiError) {
		message, e := fn()
		if e != nil {
			mapped := *e
			headline, matched := resolveErrorHeadline(e)
			if matched && strings.TrimSpace(stringDetail(e.Details, "detail")) == "" && !isBoilerplateErrorMessage(e.Code, e.Message, e.Details) {
				details := make(map[string]any, len(e.Details)+1)
				for k, v := range e.Details {
					details[k] = v
				}
				details["detail"] = strings.TrimSpace(e.Message)
				mapped.Details = details
			}
			mapped.Message = headline
			return "", &mapped
		}
		return message, nil
	})
}

func (s *viewState) feedback(c *ui.Context) {
	t := tokens(c)
	if s.failure != nil && s.failurePage != "" && s.failurePage != s.selected {
		s.failure = nil
		s.failurePage = ""
	}
	showFailure := s.failure != nil && !s.stepOwnsError(s.failure)
	collapseReveal(c, "feedback-failure-banner", showFailure, t.Density.Tight, func() {
		errorRecoveryBanner(c, s.failure, func() {
			if s.failure.Code == "workspace_artifact_unreadable" {
				s.cleanWorkspaceArtifactsButton(c)
			}
			if outlineIconButton(c, remixicon.X, tr(c, "dashboard.feedback.close")).Clicked() {
				s.failure = nil
				s.failurePage = ""
			}
		})
	})
	collapseReveal(c, "feedback-refresh-failure", s.failure == nil && s.refreshFailure != "", t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Size:    bannerCompact,
			Message: s.refreshFailure,
			Actions: func() {
				if s.refreshFailureCode == "workspace_artifact_unreadable" {
					s.cleanWorkspaceArtifactsButton(c)
				}
				refreshIconButton(c, tr(c, "common.retry"), s.refreshing).OnClick(s.refreshAction)
				if outlineIconButton(c, remixicon.X, tr(c, "dashboard.feedback.close")).Clicked() {
					s.refreshFailure = ""
					s.refreshFailureCode = ""
				}
			},
		})
	})
	s.cliUpgradeBanner(c)
}

func (s *viewState) applyCLIUpgradeState(next core.CLIUpgradeState) {
	if next.State == "" {
		return
	}
	if s.cliUpgrade.State == "" || next.Seq >= s.cliUpgrade.Seq {
		s.cliUpgrade = next
		if next.State != core.CLIUpgradeFailed {
			s.cliUpgradeDismissedSeq = 0
		}
	}
}

func (s *viewState) cliAutoUpgradeActive() bool {
	return s.cliUpgrade.State == core.CLIUpgradeChecking || s.cliUpgrade.State == core.CLIUpgradeUpgrading
}

func (s *viewState) suppressOutdatedCLIError(e *core.ApiError) bool {
	return e != nil && e.Code == "cli_outdated" && (s.cliAutoUpgradeActive() || s.cliUpgradeErrorVisible())
}

func (s *viewState) cliUpgradeErrorVisible() bool {
	if s.cliUpgrade.State != core.CLIUpgradeFailed || s.cliUpgrade.Error == nil {
		return false
	}
	if s.cliUpgrade.Seq != 0 && s.cliUpgradeDismissedSeq == s.cliUpgrade.Seq {
		return false
	}
	if s.cliUpgrade.Seq == 0 && s.cliUpgradeDismissedSeq != 0 {
		return false
	}
	return true
}

func (s *viewState) cliUpgradeErrorMessage(c *ui.Context, e *core.ApiError) string {
	if e == nil {
		return ""
	}
	if e.Code == "cli_upgrade_failed" {
		return tr(c, "core.install.err.auto_upgrade_failed")
	}
	detail := resolveErrorHeadlineText(e)
	return trf(c, "onboarding.cli.auto_upgrade_failed", "error", detail)
}

func (s *viewState) cliUpgradeBanner(c *ui.Context) {
	t := tokens(c)
	showErr := s.cliUpgradeErrorVisible()
	collapseReveal(c, "cli-upgrade-error-banner", showErr, t.Density.Tight, func() {
		headline := s.cliUpgradeErrorMessage(c, s.cliUpgrade.Error)
		errorRecoveryBannerWithHeadline(c, "", headline, s.cliUpgrade.Error, func() {
			upgrading := s.actionBusy("upgrade-cli") || s.cliAutoUpgradeActive()
			if primaryActionButton(c, tr(c, "common.retry"), upgrading).Disabled(s.busy || upgrading).Clicked() {
				s.upgradeCLI()
			}
			if s.selected != "settings" {
				if button(c, tr(c, "common.action.go_settings")).Disabled(s.busy).Clicked() {
					s.openGeneralSettings()
				}
			}
			if ghostButton(c, tr(c, "dashboard.feedback.close")).Clicked() {
				if s.cliUpgrade.Seq != 0 {
					s.cliUpgradeDismissedSeq = s.cliUpgrade.Seq
				} else {
					s.cliUpgradeDismissedSeq = 1
				}
			}
		})
	})
	bound := s.service != nil && s.service.BoundPaths() != nil
	curPage := canonicalPageID(s.selected)
	showOutdated := !showErr && bound && s.loaded && s.ready.CLI.Status == "outdated" && !((curPage == "benchmarks" && s.detailID == "") || curPage == "services")
	collapseReveal(c, "cli-outdated-banner", showOutdated, t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateWarning,
			Size:    bannerCompact,
			Message: cliOutdatedSummary(s.ready.CLI.Version),
		})
	})
}
