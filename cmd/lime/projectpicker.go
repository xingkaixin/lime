package main

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

type projectPicker struct {
	query    string
	querySig *ui.Signal[string]
	sel      int
	reveal   bool
}

var (
	pickerCheckIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5 6.5 11.5 12.5 4.5"/></svg>`))
	pickerSwitchIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><rect x="2.25" y="3" width="11.5" height="10" rx="1.75"/><path d="M5.5 8h5M8.5 6l2 2-2 2"/></svg>`))
	pickerNewWinIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M5 11 11 5M6 5h5v5"/></svg>`))
	pickerCloseIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>`))
	pickerFolderIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.5 1.5h4.5A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5z"/></svg>`))
)

func (a *app) uiTitleBarHeight() float32 {
	return max(float32(34), a.uiFontSize(-1)+22)
}

func (a *app) titleBarHeight() float32 {
	return max(a.titleBand(), a.uiTitleBarHeight())
}

func (a *app) openProjectPicker() {
	if a.panel != nil {
		a.cancelPanel()
	}
	if a.projPicker != nil {
		a.projPicker.query = ""
		a.projPicker.querySig.Set("")
		a.projPicker.sel = 0
		a.projPicker.reveal = true
		a.touchPicker()
		return
	}
	a.projPicker = &projectPicker{querySig: ui.NewSignal("")}
	a.touchPicker()
}

func (a *app) closeProjectPicker() {
	if a.projPicker == nil {
		return
	}
	a.projPicker = nil
	a.touchPicker()
}

func (a *app) toggleProjectPicker() {
	if a.projPicker != nil {
		a.closeProjectPicker()
		return
	}
	a.openProjectPicker()
}

func (a *app) projectPickerMatches(query string) (curKey string, showCur bool, recents []string) {
	curKey = a.projectKey()
	q := strings.TrimSpace(query)
	match := func(p string) bool {
		if q == "" {
			return true
		}
		_, okName := fuzzy(projectLabel(p), q)
		if okName {
			return true
		}
		_, okPath := fuzzy(tildePath(p), q)
		return okPath
	}
	showCur = curKey != "" && match(curKey)
	for _, p := range a.l.recent.Folders {
		if p == curKey {
			continue
		}
		if match(p) {
			recents = append(recents, p)
		}
	}
	return curKey, showCur, recents
}

func (a *app) moveProjectPicker(step int) {
	p := a.projPicker
	if p == nil {
		return
	}
	_, _, recents := a.projectPickerMatches(p.query)
	n := len(recents) + 1 // +1 for Open Local Folder footer action
	p.sel = ((p.sel+step)%n + n) % n
	p.reveal = true
	a.touchPicker()
}

func (a *app) pickProjectPicker() {
	p := a.projPicker
	if p == nil {
		return
	}
	_, _, recents := a.projectPickerMatches(p.query)
	if p.sel >= 0 && p.sel < len(recents) {
		a.switchProject(recents[p.sel])
		return
	}
	a.closeProjectPicker()
	a.promptOpenFolder()
}

// titleBar is the window's unified top bar, modeled on Zed's: traffic lights,
// the project switcher button, and the active repository's worktree, branch
// and sync status.
func (a *app) titleBar() {
	c := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Gap(4), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(
					s.Height(a.titleBarHeight()),
					s.Background(a.shell().bg),
				)
			}),
		).Children(func() {
		lead := ui.Box().Style(
			s.NoShrink(true), s.Height(s.Fill),
			s.Width(func() s.Length {
				if left := c.TitleBar().Get().Left; left > 0 {
					return s.Px(left + controlsGap/2)
				}
				return s.Px(8)
			}),
		)
		ui.Show(func() bool { return a.titleBand() > 0 }, func() {
			lead.DragWindow()
		})

		projBtn := ui.ButtonBase().Style(
			s.AlignSelf(s.Center), s.Padding(0, 8), s.Gap(4), s.Radius(4),
			s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.MaxWidth(220), s.Overflow(s.ClipX),
			colorFadeAnim,
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				a.pickerRev.Get()
				c.Theme()
				h := max(22, a.uiFontSize(-1)+10)
				if a.projPicker != nil {
					return s.Of(s.Height(h), s.Background(a.scheme.accent.Alpha(0.14)))
				}
				return s.Of(s.Height(h), s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
			}),
		).Label(locales.MenuQuickSwitchProject()).Tooltip(func() string {
			a.l.rev.Get()
			a.sideRev.Get()
			tip := locales.TitleOpenRecentProject()
			if key := a.projectKey(); key != "" {
				tip = tildePath(key)
			}
			if k := a.l.keys.text("prompt_select_workspace"); k != "" {
				tip += "  " + k
			}
			return tip
		}).OnClick(a.toggleProjectPicker)
		projBtn.Children(func() {
			ui.Text(func() string {
				a.sideRev.Get()
				if name := a.projectName(); name != "" {
					return name
				}
				return locales.TitleOpenRecentProject()
			}).Style(
				s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					a.sideRev.Get()
					a.pickerRev.Get()
					c.Theme()
					col := a.shell().text
					if a.projPicker != nil {
						col = a.scheme.accent
					} else if a.projectKey() == "" {
						col = a.shell().muted
					}
					return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(col))
				}),
			)
		})

		ui.Show(func() bool {
			a.sideRev.Get()
			return a.git.root != ""
		}, func() {
			a.gitButton(worktreeIcon, func() string {
				a.sideRev.Get()
				return a.git.tree
			}, locales.GitSwitchWorktree(), a.showWorktrees).Style(s.NoShrink(true), s.MaxWidth(120))
			ui.Text("/").Style(
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().muted.Alpha(0.5)))
				}),
			)
			a.gitButton(branchIcon, func() string {
				a.sideRev.Get()
				return a.git.branch
			}, locales.GitSwitchBranch(), a.showBranches).Style(s.MaxWidth(220))
			a.syncButton()
		})

		spacer := ui.Box().Style(s.Grow(1), s.Height(s.Fill))
		ui.Show(func() bool { return a.titleBand() > 0 }, func() {
			spacer.DragWindow()
		})
		})
		ui.Box().Style(
			s.Width(s.Fill), s.Height(1), s.NoShrink(true),
			s.Background(func() s.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().line
			}),
		)
	})
}

func (a *app) projectPickerView() {
	c := ui.Current()
	ui.Show(func() bool {
		a.pickerRev.Get()
		return a.projPicker != nil
	}, func() {
		p := a.projPicker
		if p == nil {
			return
		}
		if p.querySig == nil {
			p.querySig = ui.NewSignal(p.query)
		}
		ui.Watch(func() string { return p.querySig.Get() }, func(q, _ string) {
			if p.query != q {
				p.query = q
				p.sel = 0
				p.reveal = true
				a.touchPicker()
			}
		})
		ui.Overlay(func() {
			box := ui.Column().Style(
				s.Position(s.Absolute),
				s.Padding(6), s.Gap(4), s.Radius(8), s.BorderWidth(1),
				s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 30, Spread: 0, Color: black.Alpha(0.3)}),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					ch := a.scheme.chrome()
					left := float32(8)
					if tbLeft := c.TitleBar().Get().Left; tbLeft > 0 {
						left = tbLeft + controlsGap/2
					}
					w := c.Size().Get().Width
					width := min(float32(320), max(w-left-16, 220))
					return s.Of(
						s.Left(left), s.Top(a.titleBarHeight()+4), s.Width(width),
						s.Background(ch.panel), s.BorderColor(ch.line),
					)
				}),
			).OnPressOutside(a.closeProjectPicker).
				OverlayShortcut(0, ui.KeyEscape, a.closeProjectPicker).
				OnShortcut(0, ui.KeyUp, func() { a.moveProjectPicker(-1) }).
				OnShortcut(0, ui.KeyDown, func() { a.moveProjectPicker(1) })

			box.Children(func() {
				ui.TextInput(p.querySig).Placeholder(locales.ProjectSearchPlaceholder()).
					OnSubmit(a.pickProjectPicker).AutoFocus().
					Style(s.Width(s.Fill)).Label(locales.ProjectSearchPlaceholder())

				ui.Dynamic(func() {
					a.pickerRev.Get()
					a.sideRev.Get()
					a.l.rev.Get()
					c.Theme()
					sc, ch := a.scheme, a.scheme.chrome()
					curKey, showCur, recents := a.projectPickerMatches(p.query)
					if p.sel > len(recents) {
						p.sel = max(len(recents), 0)
					}

					iconBtn := func(icon *ui.SVG, label, tip string, danger bool, onClick func()) {
						btn := ui.ButtonBase().Style(
							s.Width(22), s.Height(22), s.NoShrink(true), s.Radius(4),
							s.Align(s.Center), s.Justify(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).Label(label).Tooltip(tip).OnClick(onClick)
						btn.Children(func() {
							col := ch.muted
							if danger {
								col = sc.danger()
							}
							ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(col))
						})
					}

					heading := func(title string) {
						ui.Text(title).Style(
							s.Padding(4, 8, 2, 8),
							s.FontSize(a.uiFontSize(-2)),
							s.TextColor(ch.muted),
						)
					}

					divider := func() {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(2, 0), s.Background(ch.line))
					}

					if showCur {
						heading(locales.ProjectThisWindow())
						curHover := ui.NewSignal(false)
						curRow := ui.Row().Style(
							s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(6), s.Radius(5), s.Align(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).Label(projectLabel(curKey)).Tooltip(tildePath(curKey)).
							OnHover(func(in bool) { curHover.Set(in) }).
							OnClick(a.closeProjectPicker)
						curRow.Children(func() {
							ui.Text(projectLabel(curKey)).Style(
								s.FontSize(a.uiFontSize(-1)), s.TextColor(ch.text),
								s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
							)
							ui.Icon(pickerCheckIcon).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(sc.accent))
							ui.Box().Style(s.Grow(1))
							ui.Show(curHover, func() {
								iconBtn(pickerCloseIcon, locales.MenuCloseProject(), locales.MenuCloseProject(), true, func() {
									a.closeProjectPicker()
									a.closeProject()
								})
							})
						})
						divider()
					}

					heading(locales.ProjectRecentProjects())
					if len(recents) == 0 {
						if strings.TrimSpace(p.query) != "" {
							ui.Text(locales.ProjectNoMatches()).Style(
								s.Padding(6, 8), s.FontSize(a.uiFontSize(-1)), s.TextColor(ch.muted),
							)
						}
					} else {
						ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
							for i, path := range recents {
								idx, projPath := i, path
								name, displayPath := projectLabel(projPath), tildePath(projPath)
								hovered := ui.NewSignal(false)
								selected := idx == p.sel
								bg := s.Transparent
								if selected {
									bg = ch.panel.Mix(sc.accent, 0.22)
								}
								var rowEl ui.Element
								row := ui.Row().Key(projPath).Ref(&rowEl).Style(
									s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 8), s.Gap(4), s.Radius(5), s.Align(s.Center),
									s.Background(bg),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).Label(name).Tooltip(displayPath).
									OnHover(func(in bool) { hovered.Set(in) }).
									OnClick(func() { a.switchProject(projPath) })
								if selected && p.reveal {
									p.reveal = false
									c.Post(func() { rowEl.ScrollIntoView(ui.ScrollIntoViewOptions{}) })
								}
								row.Children(func() {
									ui.Text(name).Style(
										s.FontSize(a.uiFontSize(-1)), s.TextColor(ch.text),
										s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0),
									)
									ui.Show(func() bool { return hovered.Get() || selected }, func() {
										ui.Row().Style(s.Gap(2), s.NoShrink(true), s.Align(s.Center)).Children(func() {
											iconBtn(pickerSwitchIcon, locales.ProjectOpenInThisWindow(), locales.ProjectOpenInThisWindow()+"\n"+displayPath, false, func() {
												a.switchProject(projPath)
											})
											iconBtn(pickerNewWinIcon, locales.ProjectOpenInNewWindow(), locales.ProjectOpenInNewWindow()+"\n"+displayPath, false, func() {
												a.openProjectInNewWindow(projPath)
											})
											iconBtn(pickerCloseIcon, locales.ProjectRemoveFromRecent(), locales.ProjectRemoveFromRecent(), true, func() {
												a.l.removeRecentFolder(projPath)
											})
										})
									})
								})
							}
						})
					}

					divider()
					footerSelected := p.sel == len(recents) && len(recents) > 0
					footerBg := s.Transparent
					if footerSelected {
						footerBg = ch.panel.Mix(sc.accent, 0.22)
					}
					footer := ui.Row().Style(
						s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(7), s.Radius(5), s.Align(s.Center),
						s.Background(footerBg),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).Label(locales.ProjectOpenLocalFolder()).OnClick(func() {
						a.closeProjectPicker()
						a.promptOpenFolder()
					})
					footer.Children(func() {
						ui.Icon(pickerFolderIcon).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(ch.muted))
						ui.Text(locales.ProjectOpenLocalFolder()).Style(
							s.FontSize(a.uiFontSize(-1)), s.TextColor(ch.text), s.SingleLine(true),
						)
					})
				})
			})
		})
	})
}
