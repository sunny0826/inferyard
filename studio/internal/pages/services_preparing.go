package pages

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
)

type pendingServicePrep struct {
	model       string
	engine      string
	contextSize int64
}

func (s *viewState) pendingStandalonePreparations() []pendingServicePrep {
	if len(s.standalone.preparing) == 0 {
		return nil
	}
	services := s.effectiveManagedServices()
	var out []pendingServicePrep
	for model, active := range s.standalone.preparing {
		if !active || strings.TrimSpace(model) == "" {
			continue
		}
		modelAsset, hasModel := s.findModelAsset(model)
		attempt := s.standalone.lastParams[model]
		wantID := ""
		if attempt.engine != "" {
			wantID = core.ServiceIDFor(model, attempt.engine)
		}
		alreadyShown := false
		for _, st := range services {
			if wantID != "" && st.ServiceID != "" {
				if st.ServiceID == wantID {
					alreadyShown = true
					break
				}
				continue
			}
			modelMatch := (st.ModelName != "" && st.ModelName == model) || displayName(st.Model) == model ||
				(hasModel && standaloneServiceMatchesModel(st, modelAsset))
			engineMatch := attempt.engine == "" || st.EngineName == "" || st.EngineName == attempt.engine
			if modelMatch && engineMatch {
				alreadyShown = true
				break
			}
		}
		if alreadyShown {
			continue
		}
		out = append(out, pendingServicePrep{
			model:       model,
			engine:      attempt.engine,
			contextSize: attempt.context,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].model < out[j].model
	})
	return out
}

func (s *viewState) renderPreparingServiceCard(c *ui.Context, prep pendingServicePrep) {
	t := tokens(c)
	outerR := t.Radius.Surface
	pad := t.Card.Padding
	innerR := concentricRadius(outerR, pad)
	cardKey := core.ServiceIDFor(prep.model, prep.engine)
	ctxStr := formatContextTokens(prep.contextSize)

	applyMaterial(c, ui.Column(c.Key("preparing-service-card-"+cardKey)).FillWidth().MinHeight(140).Padding(pad).Gap(t.Density.Row), materialCard).Radius(outerR).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			modelIconBox(c, s.modelIconHint(prep.model), 28, innerR)
			ui.Text(c, prep.model).Bold().FontSize(t.Type.CardTitle).SingleLine()
			if prep.engine != "" {
				s.enginePill(c, prep.engine)
			}
			if ctxStr != "" {
				inlineBadge(c, ctxStr, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				inlineBadge(c, tr(c, "models.serve.badge.preparing"), stateActive, badgeOptions{Size: sizeSM, Style: badgeSoft})
			})
		})
		progressBar(c, -1, tr(c, "sidebar.status.service_starting"))
	})
}

func applyAccentBorderOverlay(el ui.Element, accent ui.Color, radius float32) {
	el.Border(1, accent).DrawOver(func(p *ui.Painter, r ui.Rect) {
		inset := ui.Rect{X: r.X + 0.75, Y: r.Y + 0.75, W: max(0, r.W-1.5), H: max(0, r.H-1.5)}
		p.Stroke(inset, accent, max(0, radius-0.75), 1.5)
	})
}

func serviceStateBadgeMinWidth(c *ui.Context) float32 {
	t := tokens(c)
	loc := contextLocale(c)
	fontSize := c.Theme().Rem(.86)
	var maxW float32
	for _, st := range []string{"running", "starting", "stopping", "orphaned", "stopped", "failed"} {
		if w := tabularSampleWidth(c, stateLabelFor(loc, st), fontSize, 400); w > maxW {
			maxW = w
		}
	}
	return 12 + t.Density.Tight + maxW
}
