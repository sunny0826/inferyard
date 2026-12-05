package pages

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

type localEngineWizardState struct {
	family          string
	executable      string
	workingDir      string
	modelsRoot      string
	dataDir         string
	runtimeRoots    []string
	candidateFamily string
	candidateExec   string
	detecting       bool
	detectedLoaded  bool
	detectError     *core.ApiError
	candidates      []inferyard.DetectedEngine
}

var localEngineFamilyOptions = []components.NativeSelectOption[string]{
	{Value: "strata", Label: "Strata"},
	{Value: "polystrata", Label: "PolyStrata"},
	{Value: "llama-cpp", Label: "llama.cpp"},
	{Value: "mlx-lm", Label: "mlx-lm"},
	{Value: "vllm", Label: "vLLM"},
	{Value: "lmstudio", Label: "LM Studio"},
}

func (s *viewState) localEngineWizardView(c *ui.Context) {
	t := tokens(c)
	container := ui.Column(c.Key("local-engine-wizard")).FillWidth().Gap(t.Density.CardGap)
	w := ui.Local(container, "wizard-state", func() localEngineWizardState {
		return localEngineWizardState{family: "llama-cpp"}
	})
	if s.wizardPresetFamily != "" {
		for _, opt := range localEngineFamilyOptions {
			if opt.Value == s.wizardPresetFamily {
				w.family = s.wizardPresetFamily
				break
			}
		}
		s.wizardPresetFamily = ""
	}
	if w.family == "" {
		w.family = "llama-cpp"
	}
	container.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "engine.wizard.family_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0)
			if secondaryActionButton(c, tr(c, "engine.wizard.detect_button"), w.detecting).Disabled(s.busy || w.detecting).Clicked() {
				s.detectWizardEngines(w)
			}
		})
		segmentedControl(c, tr(c, "engine.wizard.family_label"), &w.family, localEngineFamilyOptions).AlignSelf(ui.Start)
		collapseReveal(c, "wizard-detect-error", w.detectError != nil, t.Density.Tight, func() {
			errorView(c, w.detectError)
		})
		collapseReveal(c, "wizard-detect-empty", w.detectError == nil && w.detectedLoaded && len(w.candidates) == 0, t.Density.Tight, func() {
			ui.Text(c, tr(c, "engine.wizard.detect_empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		collapseReveal(c, "wizard-detect-found", len(w.candidates) > 0, t.Density.Row, func() {
			ui.Text(c, tr(c, "engine.wizard.detect_found")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				for _, cand := range w.candidates {
					cand := cand
					selected := w.family == cand.Family && strings.TrimSpace(w.executable) == cand.Executable
					var b ui.Element
					if selected {
						b = primaryButton(c, cand.Label)
					} else {
						b = outlineButton(c, cand.Label)
					}
					if b.Disabled(s.busy).Clicked() {
						applyDetectedEngine(w, cand)
					}
				}
			})
		})
		submitWizard := func() {
			if !s.busy && wizardCanSubmit(w) {
				s.initAndRegisterWizardEngine(w)
			}
		}
		execLabel, execDesc := wizardExecutableLabels(w.family)
		validatedPathField(c, s, execLabel, execDesc, s.browseError(browseExecutable.key, pathError(w.executable)), &w.executable, browseExecutable, submitWizard)
		collapseReveal(c, "wizard-lmstudio-models-root", w.family == "lmstudio", t.Density.Tight, func() {
			validatedPathField(c, s, tr(c, "engine.wizard.lmstudio_models_root"), "", s.browseError(browseModelsRootDir.key, pathError(w.modelsRoot)), &w.modelsRoot, browseModelsRootDir, submitWizard)
		})
		collapseReveal(c, "wizard-polystrata-data-dir", inferyard.IsStrataServerFamily(w.family), t.Density.Tight, func() {
			monoFieldWithSubmit(c, tr(c, "engine.wizard.polystrata_data_dir"), tr(c, "engine.wizard.polystrata_data_dir_desc"), "", pathError(w.dataDir), &w.dataDir, submitWizard)
		})
		monoFieldWithSubmit(c, tr(c, "engine.wizard.working_dir"), tr(c, "engine.wizard.working_dir_desc"), "", pathError(w.workingDir), &w.workingDir, submitWizard)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if secondaryActionButton(c, tr(c, "engine.wizard.recheck"), s.actionBusy("install-recheck")).Disabled(s.busy).Clicked() {
				s.changeInstallation("recheck", "")
			}
			ui.Box(c).Grow(1)
			if busyHoldButton(c, components.ButtonPrimary, tr(c, "engine.wizard.submit_visible"), s.actionBusy("install-init")).
				Label(tr(c, "engine.wizard.submit_accessible")).
				Disabled(s.busy || !wizardCanSubmit(w)).Clicked() {
				s.initAndRegisterWizardEngine(w)
			}
		})
	})
}

func wizardExecutableLabels(family string) (string, string) {
	switch family {
	case "polystrata":
		return l10n.TR("engine.wizard.exec.polystrata_label"), l10n.TR("engine.wizard.exec.polystrata_desc")
	case "mlx-lm", "vllm":
		return l10n.TR("engine.wizard.exec.venv_label"), l10n.TR("engine.wizard.exec.venv_desc")
	case "lmstudio":
		return l10n.TR("engine.wizard.exec.lmstudio_label"), ""
	default:
		return l10n.TR("engine.wizard.exec.default_label"), l10n.TR("engine.wizard.exec.default_desc")
	}
}

func wizardCanSubmit(w *localEngineWizardState) bool {
	exe := strings.TrimSpace(w.executable)
	if exe == "" || pathError(exe) != "" {
		return false
	}
	if strings.TrimSpace(w.workingDir) != "" && pathError(strings.TrimSpace(w.workingDir)) != "" {
		return false
	}
	if inferyard.IsStrataServerFamily(w.family) && strings.TrimSpace(w.dataDir) != "" && pathError(strings.TrimSpace(w.dataDir)) != "" {
		return false
	}
	if w.family == "lmstudio" {
		modelsRoot := strings.TrimSpace(w.modelsRoot)
		if modelsRoot == "" || pathError(modelsRoot) != "" {
			return false
		}
	}
	return true
}

func applyDetectedEngine(w *localEngineWizardState, cand inferyard.DetectedEngine) {
	w.family = cand.Family
	w.executable = cand.Executable
	w.workingDir = cand.WorkingDirectory
	w.runtimeRoots = slices.Clone(cand.RuntimeRoots)
	w.candidateFamily = cand.Family
	w.candidateExec = cand.Executable
	if cand.ModelsRoot != nil {
		w.modelsRoot = *cand.ModelsRoot
	} else {
		w.modelsRoot = ""
	}
	if cand.DataDir != nil {
		w.dataDir = *cand.DataDir
	} else {
		w.dataDir = ""
	}
}

func (s *viewState) detectWizardEngines(w *localEngineWizardState) {
	if s.preview != nil {
		w.candidates = s.preview.detectedEngines()
		w.detectedLoaded = true
		w.detectError = nil
		w.detecting = false
		s.enqueueStatusToast(l10n.TR("engine.wizard.toast.detect_preview"))
		return
	}
	if s.service == nil || w.detecting {
		return
	}
	w.detecting = true
	w.detectError = nil
	apply := func(res inferyard.EngineDetectResult, err *core.ApiError) {
		w.detecting = false
		w.detectedLoaded = true
		w.detectError = err
		if err == nil {
			w.candidates = res.Candidates
		} else {
			w.candidates = nil
		}
	}
	update := s.updateWindow
	if update == nil && s.win != nil {
		update = s.win.Update
	}
	if update == nil {
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := s.service.DetectLocalEngines(ctx)
		apply(res, err)
		return
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		res, err := s.service.DetectLocalEngines(ctx)
		if ctx.Err() != nil {
			return
		}
		update(func() { apply(res, err) })
	}()
}

func (s *viewState) initAndRegisterWizardEngine(w *localEngineWizardState) {
	if !wizardCanSubmit(w) {
		return
	}
	if s.preview != nil {
		slug := strings.TrimSpace(filepath.Base(strings.TrimSpace(w.executable)))
		if slug == "" || slug == "." || slug == string(filepath.Separator) {
			slug = "wizard"
		}
		path := "/preview/" + w.family + "-" + slug + ".json"
		if s.simulate(previewInstallation{action: "register", path: path}) && s.failure == nil {
			s.enqueueStatusToast(l10n.TR("engine.wizard.toast.registered_preview"))
		}
		return
	}
	if s.service == nil {
		return
	}
	req := core.InitLocalEngineRequest{
		Family:           w.family,
		Executable:       strings.TrimSpace(w.executable),
		WorkingDirectory: strings.TrimSpace(w.workingDir),
	}
	if w.family == "lmstudio" {
		req.ModelsRoot = strings.TrimSpace(w.modelsRoot)
	}
	if inferyard.IsStrataServerFamily(w.family) {
		req.DataDir = strings.TrimSpace(w.dataDir)
	}
	if w.family == w.candidateFamily && strings.TrimSpace(w.executable) == w.candidateExec {
		req.RuntimeRoots = slices.Clone(w.runtimeRoots)
	}
	s.workAs("install-init", func() (string, *core.ApiError) {
		_, err := s.service.InitAndRegisterLocalEngine(s.ctx, req)
		return l10n.TR("engine.wizard.toast.registered"), err
	})
}
