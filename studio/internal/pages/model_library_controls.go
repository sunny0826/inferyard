package pages

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

type modelLibraryUIState struct {
	installedQuery     string
	installedLastQuery string
	installedPage      int
	catalogQuery       string
	catalogLastQuery   string
	catalogPage        int
}

func (st *modelLibraryUIState) syncInstalledQuery() {
	if st.installedQuery != st.installedLastQuery {
		st.installedLastQuery = st.installedQuery
		st.installedPage = 0
	}
}

func (st *modelLibraryUIState) syncCatalogQuery() {
	if st.catalogQuery != st.catalogLastQuery {
		st.catalogLastQuery = st.catalogQuery
		st.catalogPage = 0
	}
}

func modelCardPageSize(cols int) int {
	if cols >= 3 {
		return 6
	}
	return 4
}

func paginateModelSlice[T any](items []T, page *int, pageSize int) ([]T, int, int) {
	if pageSize <= 0 {
		pageSize = 4
	}
	totalPages := max(1, (len(items)+pageSize-1)/pageSize)
	cur := min(max(0, *page), totalPages-1)
	*page = cur
	if len(items) == 0 {
		return nil, 0, 1
	}
	start := cur * pageSize
	end := min(start+pageSize, len(items))
	return items[start:end], cur, totalPages
}

func (s *viewState) filterInstalledModels(models []core.ModelAsset, query string) []core.ModelAsset {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return models
	}
	out := make([]core.ModelAsset, 0, len(models))
	for _, m := range models {
		parts := []string{
			m.Name,
			modelLabel(m),
			m.Format,
			core.ModelFormatLabel(m.Format),
			m.Architecture,
			formatModelBrandArch(m.Architecture),
			inferModelQuantBadge(m.Name),
			m.Path,
		}
		if entry, ok := s.matchCatalogEntryForModel(m); ok {
			parts = append(parts, entry.Publisher, entry.Parameters, entry.Quantization, entry.Summary, modelCatalogEngineLabel(entry))
		}
		if strings.Contains(strings.ToLower(strings.Join(parts, " ")), q) {
			out = append(out, m)
		}
	}
	return out
}

func filterCatalogModels(entries []core.CatalogEntry, query string) []core.CatalogEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return entries
	}
	out := make([]core.CatalogEntry, 0, len(entries))
	for _, e := range entries {
		parts := []string{
			e.ID,
			e.Title,
			modelCatalogTitle(e),
			e.Publisher,
			e.Architecture,
			e.Parameters,
			e.Quantization,
			e.Family,
			modelCatalogEngineLabel(e),
			core.ModelFormatLabel(modelCatalogFormat(e)),
			e.Summary,
			e.URL,
		}
		if strings.Contains(strings.ToLower(strings.Join(parts, " ")), q) {
			out = append(out, e)
		}
	}
	return out
}

func modelCardSearchControl(c *ui.Context, key string, query *string, placeholder string) {
	t := tokens(c)
	hasQuery := strings.TrimSpace(*query) != ""
	ui.Box(c.Key(key)).Width(236).MaxWidthPercent(100).Shrink(0).Children(func() {
		box := studioTextBox(c, query, components.TextBoxOptions{
			LeadingIcon: remixicon.Search(),
		}).FillWidth().Placeholder(placeholder).Label(placeholder).
			Padding(c.Theme().Space(1.75), 30, c.Theme().Space(1.75), c.Theme().Space(8.5))
		if box.Focused() && *query != "" && box.Shortcut(0, ui.KeyEscape) {
			*query = ""
		}
		if hasQuery {
			ui.Row(c).Absolute().Top(0).Bottom(0).Right(7).AlignItems(ui.Center).Justify(ui.Center).PassThrough().Children(func() {
				clearBtn := ui.Box(c.Key(key+"-clear")).Size(20, 20).Radius(t.Radius.Full).
					AlignItems(ui.Center).Justify(ui.Center).
					Role(ui.RoleButton).Focusable().
					Label(tr(c, "models.search.clear") + " · " + placeholder)
				fg := t.Color.FgSecondary
				bg := t.Color.Sunken
				switch {
				case clearBtn.Pressed():
					bg = t.Color.SurfacePressed
					fg = t.Color.FgPrimary
				case clearBtn.Hovered():
					bg = t.Color.SurfaceHover
					fg = t.Color.FgPrimary
				}
				clearBtn.Background(bg).Children(func() {
					components.Icon(c, remixicon.X).Size(12, 12).TextColor(fg)
				})
				studioTooltipVisual(c, clearBtn, tr(c, "models.search.clear"))
				if clearBtn.Clicked() {
					*query = ""
				}
			})
		}
	})
}

func modelCardSearchNoMatch(c *ui.Context, onClear func()) {
	emptyGuideCard(c, emptyGuideOptions{
		Icon:        remixicon.FileSearch,
		Title:       tr(c, "models.search.no_match_title"),
		Description: tr(c, "models.search.no_match_desc"),
		Surface:     emptySunken,
		Action: func() {
			if onClear != nil {
				ghostButton(c, tr(c, "models.search.clear")).OnClick(onClear)
			}
		},
	})
}

// modelCardPaginationBar renders fixed-width page controls (motion-13, interactivity-3).
func modelCardPaginationBar(c *ui.Context, key string, page *int, totalPages, totalCount int) {
	collapseReveal(c, key+"-wrap", totalPages > 1, 0, func() {
		t := tokens(c)
		cur := min(max(0, *page), totalPages-1)
		*page = cur
		ui.Row(c.Key(key)).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Tight, 0, 0, 0).Children(func() {
			ui.Text(c, trf(c, "models.pagination.status", "page", cur+1, "totalPages", totalPages, "count", totalCount)).
				FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
			ui.Box(c).Grow(1)
			studioTooltipGroup(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight), func() {
				if compactPaginationIconButton(c, remixicon.ArrowLeft, tr(c, "models.pagination.prev")).
					Label(tr(c, "models.pagination.prev") + " · " + key).
					Disabled(cur == 0).Clicked() {
					*page = cur - 1
				}
				for i := 0; i < totalPages; i++ {
					idx := i
					active := idx == cur
					btn := ui.Box(c.Key(key + "-p-" + strconv.Itoa(idx))).Width(t.Control.SM).Height(t.Control.SM).
						Radius(t.Radius.SM).AlignItems(ui.Center).Justify(ui.Center).
						Role(ui.RoleButton).Focusable().
						Label(trf(c, "models.pagination.page_btn_label", "page", idx+1) + " · " + key)
					fg := t.Color.FgSecondary
					if active {
						btn.Background(t.Color.AccentSubtleBg).Border(1, t.Color.Accent)
						fg = t.Color.FgPrimary
					} else if btn.Pressed() {
						btn.Background(t.Color.SurfacePressed)
						fg = t.Color.FgPrimary
					} else if btn.Hovered() {
						btn.Background(t.Color.SurfaceHover)
						fg = t.Color.FgPrimary
					}
					btn.Children(func() {
						txt := ui.Text(c, strconv.Itoa(idx+1)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(fg).SingleLine()
						if active {
							txt.Bold()
						}
					})
					if btn.Clicked() {
						*page = idx
					}
				}
				if compactPaginationIconButton(c, remixicon.ArrowRight, tr(c, "models.pagination.next")).
					Label(tr(c, "models.pagination.next") + " · " + key).
					Disabled(cur >= totalPages-1).Clicked() {
					*page = cur + 1
				}
			})
		})
	})
}

type dirHoverPopoverState struct {
	open        bool
	pinned      bool
	panelBounds ui.Rect
	leaveAt     time.Time
	copiedUntil time.Time
}

func expandRect(r ui.Rect, pad float32) ui.Rect {
	if r.W <= 0 || r.H <= 0 {
		return r
	}
	return ui.Rect{X: r.X - pad, Y: r.Y - pad, W: r.W + pad*2, H: r.H + pad*2}
}

// modelCardDirHoverButton renders a bottom-right folder icon with generous hit area (interactivity-3),
// state-mirroring open/closed folder icon (motion-4), interruptible hover grace (motion-11),
// concentric popover geometry (design-1), and inline check feedback on path copy (motion-1).
func (s *viewState) modelCardDirHoverButton(c *ui.Context, key, name, fullPath string, isLocal bool) {
	if fullPath == "" && s.preview == nil {
		return
	}
	t := tokens(c)
	coord := syncHoverCoordinator(c)
	now := frameNow(c)

	anchor := ui.Box(c.Key("dir-trigger-"+key)).Size(28, 28).Radius(max(t.Radius.SM, t.Radius.Control-2)).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).
		Role(ui.RoleButton).Focusable().
		Label(trf(c, "models.card.dir_popover_label", "name", name))
	st := ui.Local(anchor, "dir-hover-popover", func() dirHoverPopoverState { return dirHoverPopoverState{} })

	inAnchor := anchor.Hovered() || (coord.inWin && pointInRect(coord.px, coord.py, expandRect(anchor.Bounds(), 6)))
	inPanel := st.open && coord.inWin && pointInRect(coord.px, coord.py, expandRect(st.panelBounds, 12))

	if anchor.Clicked() {
		if st.open && st.pinned {
			st.open = false
			st.pinned = false
		} else {
			st.open = true
			st.pinned = true
		}
		st.leaveAt = time.Time{}
	} else if inAnchor {
		st.open = true
		st.leaveAt = time.Time{}
	} else if st.open && !st.pinned {
		if inPanel {
			st.leaveAt = time.Time{}
		} else {
			if st.leaveAt.IsZero() {
				st.leaveAt = now
			}
			const closeGrace = 240 * time.Millisecond
			if elapsed := now.Sub(st.leaveAt); elapsed >= closeGrace {
				st.open = false
				st.leaveAt = time.Time{}
			} else {
				c.After(closeGrace - elapsed)
			}
		}
	}
	if !st.open {
		st.pinned = false
		st.panelBounds = ui.Rect{}
	}

	copiedActive := !st.copiedUntil.IsZero() && now.Before(st.copiedUntil)
	if copiedActive {
		c.After(st.copiedUntil.Sub(now))
	} else if !st.copiedUntil.IsZero() {
		st.copiedUntil = time.Time{}
	}

	fg := t.Color.FgSecondary
	iconFn := remixicon.Folder
	if st.open {
		iconFn = remixicon.FolderOpen
		fg = t.Color.FgPrimary
		anchor.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
	} else if anchor.Pressed() {
		fg = t.Color.FgPrimary
		anchor.Background(t.Color.SurfacePressed)
	} else if anchor.Hovered() {
		iconFn = remixicon.FolderOpen
		fg = t.Color.FgPrimary
		anchor.Background(t.Color.SurfaceHover)
	}
	anchor.Children(func() {
		components.Icon(c, iconFn).Size(15, 15).TextColor(fg)
	})

	if st.open {
		const popWidth float32 = 308
		outerR := t.Radius.Floating
		innerR := max(t.Radius.SM, outerR-4)
		studioPopover(c, anchor, &st.open, popoverMotion{kind: motionMenu, width: popWidth}, func(panel ui.Element) {
			panel.Width(popWidth).MaxWidthPercent(90).Padding(10, 12).Gap(8).Radius(outerR)
			st.panelBounds = panel.Bounds()
			side := attachedSide(panel)
			panel.Children(func() {
				body := ui.Column(c).FillWidth().Gap(8)
				contentEntrance(c, body, motionMenu, 0, -side.dy*6)
				body.Children(func() {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tr(c, "models.card.path_title")).FontSize(t.Type.ShellDetail).Bold().TextColor(t.Color.FgTertiary).SingleLine()
						applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(6).Padding(6, 6, 6, 10), materialSunken).
							Radius(innerR).Border(1, t.Color.BorderSubtle.Alpha(0.85)).Children(func() {
							displayPath := fullPath
							if displayPath == "" {
								displayPath = tr(c, "models.card.local_file")
							}
							ui.Text(c, displayPath).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
								TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).Selectable()
							copyIcon := remixicon.Copy
							copyTint := t.Color.FgSecondary
							if copiedActive {
								copyIcon = remixicon.Check
								copyTint = stateColor(c, stateSuccess)
							}
							copyBtn := ui.Box(c.Key("dir-copy-"+key)).Size(24, 24).Radius(max(4, innerR-2)).Shrink(0).
								AlignItems(ui.Center).Justify(ui.Center).
								Role(ui.RoleButton).Focusable().
								Label(trf(c, "models.card.copy_path_label", "name", name))
							copyBtn.Disabled(fullPath == "")
							switch {
							case copyBtn.Pressed():
								copyBtn.Background(t.Color.SurfacePressed)
							case copyBtn.Hovered():
								copyBtn.Background(t.Color.SurfaceHover)
								if !copiedActive {
									copyTint = t.Color.FgPrimary
								}
							}
							copyBtn.Children(func() {
								components.Icon(c, copyIcon).Size(13, 13).TextColor(copyTint)
							})
							studioTooltipVisual(c, copyBtn, tr(c, "models.card.copy_path"))
							if copyBtn.Clicked() {
								s.copyDownloadTextThen(c, tr(c, "models.card.path_title"), fullPath, func() {
									st.copiedUntil = time.Now().Add(1600 * time.Millisecond)
								})
							}
						})
					})
					if isLocal {
						ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle.Alpha(0.75))
						openRow := ui.Row(c).FillWidth().Height(30).Padding(0, 8).
							AlignItems(ui.Center).Gap(t.Density.Row).Radius(innerR).
							Role(ui.RoleButton).Focusable().
							Label(trf(c, "models.action.open_dir_label", "name", name))
						openRow.Disabled(s.busy)
						hovered := openRow.Hovered()
						switch {
						case openRow.Pressed():
							openRow.Background(t.Color.SurfacePressed)
						case hovered:
							openRow.Background(t.Color.SurfaceHover)
						}
						openRow.Children(func() {
							components.Icon(c, remixicon.FolderOpen).Size(14, 14).TextColor(t.Color.Accent)
							ui.Text(c, tr(c, "models.card.open_dir_action")).FontSize(t.Type.Caption).Bold().TextColor(t.Color.FgPrimary).Grow(1).SingleLine()
							arrow := components.Icon(c, remixicon.ArrowUpRight).Size(13, 13).TextColor(t.Color.FgTertiary)
							if hovered && !c.Preferences().ReduceMotion {
								arrow.Translate(1.5, -1.5)
							}
						})
						if openRow.Clicked() {
							st.open = false
							st.pinned = false
							s.revealAsset("model", name)
						}
					}
				})
			})
		})
	}
}
