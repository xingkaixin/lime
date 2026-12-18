package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// prefs is the settings dialog of a window. Its changes show at once, and
// settings.json keeps them.
type prefs struct {
	open    bool
	page    string
	offset  ui.Point
	preview *editor.State
	rulers  string
	ruler   ui.Element

	query     string
	conflicts bool
	rec       recording

	openSig      *ui.Signal[bool]
	pageSig      *ui.Signal[string]
	offsetSig    *ui.Signal[ui.Point]
	querySig     *ui.Signal[string]
	conflictsSig *ui.Signal[bool]
	recRev       *ui.Signal[uint64]
}

func (p *prefs) ensure() {
	if p.openSig != nil {
		return
	}
	page := p.page
	if page == "" {
		page = pageGeneral
	}
	p.openSig = ui.NewSignal(p.open)
	p.pageSig = ui.NewSignal(page)
	p.offsetSig = ui.NewSignal(p.offset)
	p.querySig = ui.NewSignal(p.query)
	p.conflictsSig = ui.NewSignal(p.conflicts)
	p.recRev = ui.NewSignal[uint64](0)
}

func (p *prefs) bumpRec() {
	if p.recRev != nil {
		p.recRev.Set(p.recRev.Peek() + 1)
	}
}

const (
	pageGeneral    = "general"
	pageEditor     = "editor"
	pageAppearance = "appearance"
	pageFonts      = "fonts"
	pageShortcuts  = "shortcuts"
)

const (
	prefsW, prefsH = 720, 500
	prefsSideW     = 180
	prefsBandH     = 48
	prefsControlW  = 200
)

var (
	generalIcon    = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M2.5 4.5h6M11.5 4.5h2M2.5 8h2M7.5 8h6M2.5 11.5h7M12.5 11.5h1"/><circle cx="10" cy="4.5" r="1.5"/><circle cx="6" cy="8" r="1.5"/><circle cx="11" cy="11.5" r="1.5"/></svg>`))
	editorIcon     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2.5 3.5h11M2.5 6.75h6M2.5 10h3.5M2.5 13.25h2.5"/><path d="M13.25 7.75 9.5 11.5 9 13.5l2-.5 3.75-3.75z"/></svg>`))
	appearanceIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5"><circle cx="8" cy="8" r="5.75"/><path d="M8 2.25a5.75 5.75 0 0 1 0 11.5z" fill="currentColor" stroke="none"/></svg>`))
	fontsIcon      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12.5 5.25 3.5 8.5 12.5M3.2 9.5h4.1"/><circle cx="11.75" cy="10.25" r="2.25"/><path d="M14 8v4.5"/></svg>`))
	systemIcon     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><rect x="2" y="3" width="12" height="8.5" rx="1.5"/><path d="M5.5 14h5M8 11.5V14"/></svg>`))
	lightIcon      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><circle cx="8" cy="8" r="2.75"/><path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M3.6 12.4l1.05-1.05M11.35 4.65l1.05-1.05"/></svg>`))
	darkIcon       = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"><path d="M13.25 9.6A5.5 5.5 0 1 1 6.4 2.75a4.5 4.5 0 0 0 6.85 6.85z"/></svg>`))
	closeIcon      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M4 4l8 8M12 4l-8 8"/></svg>`))
	checkIcon      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-7"/></svg>`))
	minusIcon      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round"><path d="M4 8h8"/></svg>`))
	plusIcon       = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round"><path d="M4 8h8M8 4v8"/></svg>`))
)

const previewText = `// saveSettings keeps the settings in settings.json.
func (l *lime) saveSettings() {
	b, err := json.MarshalIndent(l.set, "", "\t")
	if err != nil {
		return
	}
	os.WriteFile(path, b, 0o644)
}
`

func (a *app) showSettings() {
	p := &a.prefs
	p.ensure()
	p.open = true
	if p.page == "" {
		p.page = pageGeneral
	}
	p.pageSig.Set(p.page)
	p.querySig.Set(p.query)
	p.openSig.Set(true)
	// The system's fonts take a while to list the first time.
	go ui.FontFamilies()
}

// fontLists are the families of the font settings, the system's font
// first, whose name the view says.
type fontLists struct{ all, monoFirst []string }

func (l *lime) fontNames(monoFirst bool) []string {
	if l.fonts == nil {
		all, mono, rest := []string{""}, []string{""}, []string(nil)
		for _, f := range ui.FontFamilies() {
			all = append(all, f.Name)
			if f.Monospaced {
				mono = append(mono, f.Name)
			} else {
				rest = append(rest, f.Name)
			}
		}
		l.fonts = &fontLists{all: all, monoFirst: append(mono, rest...)}
	}
	if monoFirst {
		return l.fonts.monoFirst
	}
	return l.fonts.all
}

func (a *app) settingsView() {
	c := ui.Current()
	p := &a.prefs
	p.ensure()
	ui.Watch(func() [2]any {
		return [2]any{p.openSig.Get(), p.pageSig.Get()}
	}, func(v, _ [2]any) {
		open := v[0].(bool)
		page := v[1].(string)
		p.open = open
		p.page = page
		if p.rec.id != "" && (!open || page != pageShortcuts) {
			a.stopRecording()
		}
	})
	ui.DialogBase(p.openSig, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			dim := float32(0.25)
			if a.scheme.dark {
				dim = 0.45
			}
			return style.Background(black.Alpha(dim))
		}))
		panel.Style(
			style.Direction(style.Horizontal),
			style.Radius(10),
			style.BorderWidth(1),
			style.Overflow(style.Clip),
			style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: 0, Color: black.Alpha(0.35)}),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				ch := a.scheme.chrome()
				sz := c.Size().Get()
				w, h := sz.Width, sz.Height
				pw, ph := min(float32(prefsW), w-32), min(float32(prefsH), h-32)
				mx, my := max(float32(0), (w-pw)/2), max(float32(0), (h-ph)/2)
				off := p.offsetSig.Get()
				ox, oy := max(-mx, min(off.X, mx)), max(-my, min(off.Y, my))
				return style.Of(
					style.Width(pw),
					style.Height(ph),
					style.BorderColor(ch.line),
					style.Background(ch.panel),
					style.Translate(ox, oy),
				)
			}),
		).Label(func() string {
			a.l.rev.Get()
			return locales.SettingsTitle()
		})
		ui.Column().Style(
			style.Width(prefsSideW),
			style.Height(style.Fill),
			style.NoShrink(true),
			style.BorderWidth(0, 1, 0, 0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				ch := a.scheme.chrome()
				return style.Of(style.Background(ch.bg), style.BorderColor(ch.hair))
			}),
		).Children(func() {
			a.dragBand(ui.Row()).Style(style.Padding(0, 18)).Children(func() {
				ui.Text(func() string {
					a.l.rev.Get()
					return locales.SettingsTitle()
				}).Style(style.FontWeight(style.Bold))
			})
			ui.DynamicOn(func() string {
				a.l.rev.Get()
				return i18n.Locale()
			}, func(string) {
				ui.Sidebar(p.pageSig, func() {
					ui.SidebarItem(pageGeneral, generalIcon, locales.SettingsGeneral())
					ui.SidebarItem(pageEditor, editorIcon, locales.SettingsEditor())
					ui.SidebarItem(pageAppearance, appearanceIcon, locales.SettingsAppearance())
					ui.SidebarItem(pageFonts, fontsIcon, locales.SettingsFonts())
					ui.SidebarItem(pageShortcuts, shortcutsIcon, locales.SettingsShortcuts())
				}).Style(style.Grow(1), style.Width(style.Fill), style.Padding(0, 8), style.Background(style.Transparent)).Label(locales.SettingsTitle())
			})
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
			a.dragBand(ui.Row()).Style(style.Padding(0, 12, 0, 24), style.Justify(style.SpaceBetween)).Children(func() {
				ui.Text(func() string {
					a.l.rev.Get()
					return a.pageTitle(p.pageSig.Get())
				}).Style(style.FontWeight(style.Bold), style.FontSize(func() float32 {
					a.l.rev.Get()
					return a.uiFontSize(2)
				}))
				ui.ButtonBase().Style(
					style.Width(28),
					style.Height(28),
					style.Radius(6),
					style.Align(style.Center),
					style.Justify(style.Center),
					colorFadeAnim,
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						return style.Hover(style.Background(a.scheme.chrome().hover))
					}),
				).Label(func() string {
					a.l.rev.Get()
					return locales.SettingsClose()
				}).OnClick(func() {
					p.open = false
					p.openSig.Set(false)
				}).Children(func() {
					ui.Icon(closeIcon).Style(
						style.Width(14),
						style.Height(14),
						style.TextColor(func() style.Color {
							a.l.rev.Get()
							return a.scheme.chrome().muted
						}),
					)
				})
			})
			ui.Show(func() bool {
				return p.pageSig.Get() == pageShortcuts
			}, func() {
				a.shortcutsBar()
			})
			ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(20), style.Padding(4, 24, 24)).Children(func() {
					type pageKey struct{ page, lang string }
					ui.DynamicOn(func() pageKey {
						a.l.rev.Get()
						return pageKey{page: p.pageSig.Get(), lang: i18n.Locale()}
					}, func(k pageKey) {
						switch k.page {
						case pageEditor:
							a.editorPage()
						case pageAppearance:
							a.appearancePage()
						case pageFonts:
							a.fontsPage()
						case pageShortcuts:
							a.shortcutsPage()
						default:
							a.generalPage()
						}
					})
				})
			})
		})
	})
}

func (a *app) dragBand(e ui.Element) ui.Element {
	var dragging bool
	var last ui.Point
	return e.Style(
		style.Width(style.Fill),
		style.NoShrink(true),
		style.Align(style.Center),
		style.Height(func() float32 {
			a.l.rev.Get()
			return max(float32(prefsBandH), a.uiFontSize(2)+24)
		}),
	).OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				dragging = true
				last = ev.Window
			}
		case ui.PointerMove:
			if !dragging {
				return
			}
			dx, dy := ev.Window.X-last.X, ev.Window.Y-last.Y
			last = ev.Window
			off := a.prefs.offsetSig.Peek()
			off.X += dx
			off.Y += dy
			a.prefs.offset = off
			a.prefs.offsetSig.Set(off)
		case ui.PointerRelease, ui.PointerCancel:
			dragging = false
		}
	})
}

func (a *app) pageTitle(page string) string {
	switch page {
	case pageEditor:
		return locales.SettingsEditor()
	case pageAppearance:
		return locales.SettingsAppearance()
	case pageFonts:
		return locales.SettingsFonts()
	case pageShortcuts:
		return locales.SettingsShortcuts()
	}
	return locales.SettingsGeneral()
}

func (a *app) settingsGroup(rows func()) {
	ui.Column().Style(
		style.Width(style.Fill),
		style.Gap(1),
		style.Radius(8),
		style.Overflow(style.Clip),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			ch := a.scheme.chrome()
			return style.Background(ch.panel.Mix(ch.text, 0.035))
		}),
	).Dividers(style.Rule{Width: 1, Color: style.Palette.Text.Alpha(0.09)}).Children(rows)
}

func (a *app) settingsRow(label, detail string, control func()) {
	minH := float32(44)
	if detail != "" {
		minH = 52
	}
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(minH), style.Padding(8, 14), style.Gap(16), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(label)
			if detail != "" {
				ui.Text(detail).Style(style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
				}))
			}
		})
		control()
	})
}

func (a *app) heading(title string, inUse func() bool) {
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Text(title).Style(
			style.FontWeight(style.Semibold),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().sub))
			}),
		)
		if inUse != nil {
			ui.Show(inUse, func() {
				a.tag(locales.SettingsInUse())
			})
		}
	})
}

func (a *app) tag(text string) {
	ui.Text(text).Style(
		style.Padding(1, 6),
		style.Radius(4),
		style.NoShrink(true),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			return style.Of(
				style.FontSize(a.uiFontSize(-2)),
				style.Background(a.scheme.accent.Alpha(0.16)),
				style.TextColor(a.scheme.chrome().text),
			)
		}),
	)
}

func (a *app) settingSwitch(label string, get func() bool, set func(bool)) {
	sig := ui.NewSignal(get())
	ui.Watch(func() bool {
		a.l.rev.Get()
		return get()
	}, func(v, _ bool) {
		sig.Set(v)
	})
	ui.Switch(sig, "").Label(label).OnChange(func() {
		set(sig.Peek())
		a.l.saveSettings()
	})
}

func (a *app) settingSelect(label string, options []string, get func() string, set func(string)) {
	sig := ui.NewSignal(get())
	ui.Watch(func() string {
		a.l.rev.Get()
		return get()
	}, func(v, _ string) {
		sig.Set(v)
	})
	ui.Select(sig, options).Style(style.Width(prefsControlW)).Label(label).OnChange(func() {
		set(sig.Peek())
	})
}

func (a *app) generalPage() {
	a.settingsGroup(func() {
		a.settingsRow(locales.SettingsLanguage(), locales.SettingsLanguageDesc(), func() {
			tags := mygo.App.Languages()
			options := []string{locales.SettingsFollowSystem()}
			for _, t := range tags {
				options = append(options, i18n.Autonym(t))
			}
			a.settingSelect(locales.SettingsLanguage(), options, func() string {
				if i := slices.Index(tags, a.set.locale()); i >= 0 {
					return options[i+1]
				}
				return options[0]
			}, func(choice string) {
				tag := followSystem
				if i := slices.Index(options, choice); i > 0 {
					tag = tags[i-1]
				}
				a.l.setLanguage(tag)
			})
		})
		a.settingsRow(locales.SettingsFallbackEncoding(), "", func() {
			m := locales.In(i18n.Locale())
			var list []*fileEncoding
			var options []string
			for _, e := range encodings {
				if e.codec != nil && e.bom == "" {
					list = append(list, e)
					options = append(options, e.title(m))
				}
			}
			a.settingSelect(locales.SettingsFallbackEncoding(), options, func() string {
				cur := cmp.Or(encodingNamed(a.set.FallbackEncoding), encodingNamed(defaultFallback))
				return cur.title(m)
			}, func(choice string) {
				if i := slices.Index(options, choice); i >= 0 && list[i].name != a.set.FallbackEncoding {
					a.set.FallbackEncoding = list[i].name
					a.l.saveSettings()
				}
			})
		})
	})
	if a.l.dir == "" {
		return
	}
	a.settingsGroup(func() {
		a.settingsRow(locales.SettingsFile(), locales.SettingsFileDesc(), func() {
			a.button(locales.SettingsOpenFile(), func() {
				a.prefs.open = false
				a.prefs.openSig.Set(false)
				a.l.saveSettings()
				a.open([]string{settingsPath(a.l.dir)})
			})
		})
	})
}

func (a *app) button(label string, click func()) ui.Element {
	c := ui.Current()
	btn := ui.ButtonBase().Style(
		style.Padding(0, 12),
		style.NoShrink(true),
		style.Radius(6),
		style.BorderWidth(1),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			ch := a.scheme.chrome()
			return style.Of(
				style.Height(max(28, c.Theme().FontSize+15)),
				style.BorderColor(ch.line),
				style.Background(ch.panel),
				style.Hover(style.Background(ch.panel.Mix(ch.text, 0.06))),
			)
		}),
	).Label(label).OnClick(click)
	btn.Children(func() { ui.Text(label) })
	return btn
}

var modes = []string{followSystem, lightMode, darkMode}

func (a *app) appearancePage() {
	a.settingsGroup(func() {
		a.settingsRow(locales.SettingsMode(), locales.SettingsModeDesc(), func() {
			atSig := ui.NewSignal(max(slices.Index(modes, a.set.Appearance), 0))
			ui.Watch(func() int {
				a.l.rev.Get()
				return max(slices.Index(modes, a.set.Appearance), 0)
			}, func(v, _ int) {
				atSig.Set(v)
			})
			seg := ui.SegmentedBase(atSig)
			seg.Group.Style(
				style.Gap(2),
				style.Padding(2),
				style.NoShrink(true),
				style.Radius(7),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					ch := a.scheme.chrome()
					return style.Background(ch.text.Alpha(0.06))
				}),
			).Label(locales.SettingsMode()).OnChange(func() {
				a.set.Appearance = modes[atSig.Peek()]
				a.l.saveSettings()
			}).Children(func() {
				labels := []string{locales.SettingsSystem(), locales.Light(), locales.Dark()}
				for i, ic := range []*ui.SVG{systemIcon, lightIcon, darkIcon} {
					idx := i
					fgOf := func() style.Color {
						a.l.rev.Get()
						ch := a.scheme.chrome()
						if atSig.Get() == idx {
							return ch.text
						}
						return ch.muted
					}
					seg.Segment().Style(
						style.Padding(0, 10),
						style.Gap(6),
						style.Radius(5),
						style.Align(style.Center),
						style.Dynamic(func() style.Attr {
							a.l.rev.Get()
							ch := a.scheme.chrome()
							small := a.uiFontSize(-1)
							attrs := []style.Attr{style.Height(max(24, small+12))}
							if atSig.Get() == idx {
								bg := ch.panel
								if a.scheme.dark {
									bg = ch.panel.Mix(ch.text, 0.14)
								}
								attrs = append(attrs, style.Background(bg), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: black.Alpha(0.15)}))
							}
							return style.Of(attrs...)
						}),
					).Label(labels[i]).Children(func() {
						ui.Icon(ic).Style(style.Width(14), style.Height(14), style.TextColor(fgOf))
						ui.Text(labels[i]).Style(style.Dynamic(func() style.Attr {
							a.l.rev.Get()
							return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fgOf()))
						}))
					})
				}
			})
		})
		a.settingsRow(locales.SettingsLayoutStyle(), "", func() {
			m := locales.In(i18n.Locale())
			var options []string
			for _, s := range layoutStyles {
				options = append(options, s.label(m))
			}
			a.settingSelect(locales.SettingsLayoutStyle(), options, func() string {
				return a.set.layoutStyle().label(m)
			}, func(choice string) {
				a.set.LayoutStyle = layoutStyles[slices.Index(options, choice)].name
				a.l.saveSettings()
			})
		})
		a.settingsRow(locales.SettingsFileIcons(), "", func() {
			m := locales.In(i18n.Locale())
			var options []string
			for _, s := range fileIconSets {
				options = append(options, s.label(m))
			}
			a.settingSelect(locales.SettingsFileIcons(), options, func() string {
				return a.set.fileIcons().label(m)
			}, func(choice string) {
				a.set.FileIcons = fileIconSets[slices.Index(options, choice)].name
				a.l.saveSettings()
			})
		})
	})
	a.themes(false)
	a.themes(true)
}

func (a *app) themes(dark bool) {
	title := locales.SettingsLightTheme()
	if dark {
		title = locales.SettingsDarkTheme()
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		a.heading(title, func() bool {
			a.l.rev.Get()
			return a.scheme.dark == dark
		})
		ui.Box().Style(style.Width(style.Fill), style.Columns(style.Repeat(4, style.Fr(1))), style.Gap(12)).Children(func() {
			for _, sc := range schemes {
				if sc.dark != dark {
					continue
				}
				s := sc
				a.choiceCard(s.name, func() bool {
					a.l.rev.Get()
					return a.set.theme(dark) == s
				}, func() {
					if a.set.theme(dark) == s {
						return
					}
					if dark {
						a.set.DarkTheme = s.name
					} else {
						a.set.LightTheme = s.name
					}
					a.l.saveSettings()
				}, func() { themePicture(s) })
			}
		})
	})
}

func (a *app) choiceCard(name string, on func() bool, choose func(), picture func()) {
	card := ui.ButtonBase().Key(name).Style(
		style.Direction(style.Vertical),
		style.Radius(8),
		style.BorderWidth(1),
		style.Overflow(style.Clip),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			ch := a.scheme.chrome()
			if on() {
				return style.Of(
					style.Background(ch.panel),
					style.BorderColor(a.scheme.accent),
					style.Shadow(style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 1, Color: a.scheme.accent}),
				)
			}
			return style.Of(style.Background(ch.panel), style.BorderColor(ch.hair))
		}),
	).Label(name).OnClick(choose)
	card.Children(func() {
		ui.Column().Style(
			style.Width(style.Fill),
			style.BorderWidth(0, 0, 1, 0),
			style.BorderColor(func() style.Color {
				a.l.rev.Get()
				return a.scheme.chrome().hair
			}),
		).Children(func() {
			picture()
			ui.Show(on, func() {
				ui.Box().Style(
					style.Position(style.Absolute),
					style.Top(6),
					style.Right(6),
					style.Width(16),
					style.Height(16),
					style.Radius(8),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Background(func() style.Color {
						a.l.rev.Get()
						return a.scheme.accent
					}),
				).Children(func() {
					ui.Icon(checkIcon).Style(style.Width(10), style.Height(10), style.TextColor(style.RGB(255, 255, 255)))
				})
			})
		})
		ui.Text(name).Style(
			style.Padding(7, 10),
			style.MaxLines(2),
			style.Ellipsis("…"),
			style.FontSize(func() float32 {
				a.l.rev.Get()
				return a.uiFontSize(-1)
			}),
		)
	})
}

func themePicture(sc *scheme) {
	tok := func(k editor.TokenKind) style.Color { return sc.tokens[k].Color }
	lines := [][]struct {
		color style.Color
		w     float32
	}{
		{{tok(editor.TokenKeyword), 14}, {tok(editor.TokenFunction), 34}},
		{{tok(editor.TokenType), 20}, {tok(editor.TokenString), 28}},
		{{tok(editor.TokenComment), 44}},
	}
	ui.Column().Style(style.Width(style.Fill), style.Height(58), style.Padding(12, 10), style.Gap(7), style.Background(sc.bg)).Children(func() {
		for _, l := range lines {
			ui.Row().Style(style.Gap(4)).Children(func() {
				for _, t := range l {
					ui.Box().Style(style.Width(t.w), style.Height(4), style.Radius(2), style.Background(t.color))
				}
			})
		}
	})
}

func (a *app) fontsPage() {
	colHeadStyle := style.Dynamic(func() style.Attr {
		a.l.rev.Get()
		return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(0, 14), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Text(locales.SettingsFontArea()).Style(style.Width(76), style.NoShrink(true), colHeadStyle)
			ui.Text(locales.SettingsFontFamily()).Style(style.Grow(1), style.MinWidth(0), colHeadStyle)
			ui.Text(locales.SettingsFontSize()).Style(style.Width(96), style.NoShrink(true), style.TextAlign(style.End), colHeadStyle)
		})
		a.settingsGroup(func() {
			a.fontRow("ui", locales.SettingsFontUI(), &a.set.UIFont, locales.SettingsUIFont(), locales.SettingsSystemDefault(), false,
				func() float32 { return a.set.uiFontSize() }, locales.SettingsUIFontSmaller(), locales.SettingsUIFontLarger(), func(by int) {
					a.setUIFontSize(a.set.uiFontSize() + float32(by))
				})
			a.fontRow("content", locales.SettingsFontContent(), &a.set.ContentFont, locales.SettingsContentFont(), locales.SettingsSystemMono(), true,
				func() float32 { return a.set.fontSize() }, locales.SettingsContentFontSmaller(), locales.SettingsContentFontLarger(), func(by int) {
					a.setFontSize(a.set.fontSize() + float32(by))
				})
			if terminalSupported {
				a.fontRow("terminal", locales.SettingsFontTerminal(), &a.set.TerminalFont, locales.SettingsTerminalFont(), locales.SettingsSystemMono(), true,
					func() float32 { return a.set.terminalFontSize() }, locales.SettingsTerminalFontSmaller(), locales.SettingsTerminalFontLarger(), func(by int) {
						a.setTerminalFontSize(a.set.terminalFontSize() + float32(by))
					})
			}
		})
	})
	p := &a.prefs
	if p.preview == nil {
		buf := editor.NewBuffer(previewText)
		buf.SetLanguage(editor.LanguageFor("main.go"))
		p.preview = &editor.State{Buffer: buf, ReadOnly: true, NoActiveLine: true, NoFolding: true}
	}
	st := p.preview
	ui.Effect(func() {
		a.l.rev.Get()
		st.Theme, st.Font, st.LineHeight = a.scheme.editorTheme(), a.set.font(), a.set.lineHeight()
		st.Refresh()
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		a.heading(locales.SettingsPreview(), nil)
		ui.Column().Style(
			style.Width(style.Fill),
			style.Height(168),
			style.Padding(8, 0, 8, 0),
			style.Radius(8),
			style.BorderWidth(1),
			style.Overflow(style.Clip),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				return style.Of(style.BorderColor(a.scheme.chrome().hair), style.Background(a.scheme.bg))
			}),
		).Children(func() {
			editor.View(st).Key("preview").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		})
	})
}

func (a *app) fontRow(id, title string, family *string, familyLabel, system string, monoFirst bool, size func() float32, smaller, larger string, step func(by int)) {
	ui.Row().Key(id).Style(style.Width(style.Fill), style.MinHeight(46), style.Padding(8, 14), style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Text(title).Style(style.Width(76), style.NoShrink(true), style.FontWeight(style.Medium), style.SingleLine(true), style.Ellipsis("…"))
		a.fontChoice(family, familyLabel, system, monoFirst)
		a.stepper(func() string {
			a.l.rev.Get()
			return fmt.Sprintf("%g", size())
		}, smaller, larger, step)
	})
}

func (a *app) fontChoice(family *string, label, system string, monoFirst bool) {
	names := slices.Clone(a.l.fontNames(monoFirst))
	names[0] = system
	cur := func() string {
		if *family == "" {
			return system
		}
		return *family
	}
	sig := ui.NewSignal(cur())
	ui.Watch(func() string {
		a.l.rev.Get()
		return cur()
	}, func(v, _ string) {
		sig.Set(v)
	})
	ui.Combobox(sig, names).Label(label).OnChange(func() {
		choice := sig.Peek()
		if choice == system {
			choice = ""
		}
		*family = choice
		a.l.saveSettings()
	}).Style(style.Grow(1), style.MinWidth(0))
}

func (a *app) stepper(value func() string, less, more string, step func(by int)) {
	c := ui.Current()
	height := func() float32 {
		a.l.rev.Get()
		return max(float32(26), c.Theme().FontSize+13)
	}
	button := func(ic *ui.SVG, label string, by int) {
		ui.ButtonBase().Style(
			style.Align(style.Center),
			style.Justify(style.Center),
			colorFadeAnim,
			style.Dynamic(func() style.Attr {
				h := height()
				ch := a.scheme.chrome()
				return style.Of(
					style.Width(max(float32(28), h+2)),
					style.Height(h),
					style.Hover(style.Background(ch.panel.Mix(ch.text, 0.06))),
				)
			}),
		).Label(label).OnClick(func() { step(by) }).Children(func() {
			ui.Icon(ic).Style(
				style.Width(12),
				style.Height(12),
				style.TextColor(func() style.Color {
					a.l.rev.Get()
					return a.scheme.chrome().text
				}),
			)
		})
	}
	ui.Row().Style(
		style.NoShrink(true),
		style.Align(style.Center),
		style.Radius(6),
		style.BorderWidth(1),
		style.Overflow(style.Clip),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			ch := a.scheme.chrome()
			return style.Of(style.BorderColor(ch.line), style.Background(ch.panel))
		}),
	).Children(func() {
		button(minusIcon, less, -1)
		ui.Box().Style(
			style.MinWidth(40),
			style.Padding(0, 6),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.BorderWidth(0, 1, 0, 1),
			style.Dynamic(func() style.Attr {
				return style.Of(style.Height(height()), style.BorderColor(a.scheme.chrome().hair))
			}),
		).Children(func() {
			ui.Text(value).Style(style.FontFeatures("tnum"))
		})
		button(plusIcon, more, 1)
	})
}

var indentStyles = []editor.IndentStyle{editor.IndentAuto, editor.IndentTabs, editor.IndentSpaces}

var whiteSpaces = []whiteSpace{{}, {"selection"}, {"trailing", "isolated"}, {"all"}}

func (a *app) editorPage() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		a.heading(locales.SettingsDisplay(), nil)
		a.settingsGroup(func() {
			a.settingsRow(locales.MenuWordWrap(), "", func() {
				a.settingSwitch(locales.MenuWordWrap(), func() bool { return a.set.WordWrap }, func(v bool) { a.set.WordWrap = v })
			})
			a.settingsRow(locales.SettingsLineNumbers(), "", func() {
				a.settingSwitch(locales.SettingsLineNumbers(), func() bool { return a.set.LineNumbers }, func(v bool) { a.set.LineNumbers = v })
			})
			a.settingsRow(locales.SettingsHighlightLine(), "", func() {
				a.settingSwitch(locales.SettingsHighlightLine(), func() bool { return a.set.HighlightLine }, func(v bool) { a.set.HighlightLine = v })
			})
			a.settingsRow(locales.SettingsIndentGuides(), "", func() {
				a.settingSwitch(locales.SettingsIndentGuides(), func() bool { return a.set.DrawIndentGuides }, func(v bool) { a.set.DrawIndentGuides = v })
			})
			a.settingsRow(locales.SettingsScrollPastEnd(), "", func() {
				a.settingSwitch(locales.SettingsScrollPastEnd(), func() bool { return bool(a.set.ScrollPastEnd) }, func(v bool) { a.set.ScrollPastEnd = pastEnd(v) })
			})
			a.settingsRow(locales.SettingsScrollBars(), "", func() {
				a.settingSwitch(locales.SettingsScrollBars(), func() bool { return a.set.ShowScrollBars }, func(v bool) { a.set.ShowScrollBars = v })
			})
			a.settingsRow(locales.SettingsWhiteSpace(), "", func() {
				options := []string{locales.SettingsWhiteSpaceNone(), locales.SettingsWhiteSpaceSelection(), locales.SettingsWhiteSpaceTrailing(), locales.SettingsWhiteSpaceAll()}
				a.settingSelect(locales.SettingsWhiteSpace(), options, func() string {
					i := slices.IndexFunc(whiteSpaces, func(w whiteSpace) bool { return w.mode() == a.set.DrawWhiteSpace.mode() })
					return options[i]
				}, func(choice string) {
					a.set.DrawWhiteSpace = whiteSpaces[slices.Index(options, choice)]
					a.l.saveSettings()
				})
			})
			a.settingsRow(locales.SettingsRulers(), "", func() {
				p := &a.prefs
				rulersSig := ui.NewSignal(formatRulers(a.set.Rulers))
				ui.Watch(func() string {
					a.l.rev.Get()
					return formatRulers(a.set.Rulers)
				}, func(v, _ string) {
					if !p.ruler.Focused() {
						p.rulers = v
						rulersSig.Set(v)
					}
				})
				ui.TextInput(rulersSig).Label(locales.SettingsRulers()).OnChange(func() {
					p.rulers = rulersSig.Peek()
					next := parseRulers(p.rulers)
					if !slices.Equal(a.set.Rulers, next) {
						a.set.Rulers = next
						a.l.saveSettings()
					}
				}).Style(style.Width(prefsControlW)).Ref(&p.ruler)
			})
		})
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		a.heading(locales.SettingsCursorAndInput(), nil)
		a.settingsGroup(func() {
			a.settingsRow(locales.SettingsCursorStyle(), "", func() {
				m := locales.In(i18n.Locale())
				var options []string
				for _, s := range cursorStyles {
					options = append(options, s.label(m))
				}
				a.settingSelect(locales.SettingsCursorStyle(), options, func() string {
					return a.set.cursorStyle().label(m)
				}, func(choice string) {
					a.set.CursorStyle = cursorStyles[slices.Index(options, choice)].name
					a.l.saveSettings()
				})
			})
			a.settingsRow(locales.SettingsAutoComplete(), "", func() {
				a.settingSwitch(locales.SettingsAutoComplete(), func() bool { return a.set.AutoComplete }, func(v bool) { a.set.AutoComplete = v })
			})
			a.settingsRow(locales.SettingsTypingMode(), "", func() {
				options := []string{locales.TypingNormal(), locales.TypingRampage()}
				a.settingSelect(locales.SettingsTypingMode(), options, func() string {
					if a.set.rampage() {
						return options[1]
					}
					return options[0]
				}, func(choice string) {
					a.set.TypingMode = []string{normalTyping, rampageTyping}[slices.Index(options, choice)]
					a.l.saveSettings()
				})
			})
		})
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		a.heading(locales.SettingsIndentation(), nil)
		a.settingsGroup(func() {
			a.settingsRow(locales.SettingsTabSize(), locales.SettingsTabSizeDesc(), func() {
				a.stepper(func() string {
					a.l.rev.Get()
					return strconv.Itoa(a.set.TabSize)
				}, locales.SettingsTabSizeSmaller(), locales.SettingsTabSizeLarger(), func(by int) {
					next := max(1, min(a.set.TabSize+by, 8))
					if next != a.set.TabSize {
						a.set.TabSize = next
						a.l.saveSettings()
					}
				})
			})
			a.settingsRow(locales.SettingsIndentWith(), locales.SettingsIndentWithDesc(), func() {
				options := []string{locales.SettingsFollowLanguage(), locales.SettingsTabs(), locales.SettingsSpaces()}
				a.settingSelect(locales.SettingsIndentWith(), options, func() string {
					return options[slices.Index(indentStyles, a.set.indent())]
				}, func(choice string) {
					a.set.setIndent(indentStyles[slices.Index(options, choice)])
					a.l.saveSettings()
				})
			})
			a.settingsRow(locales.SettingsDetectIndentation(), locales.SettingsDetectIndentationDesc(), func() {
				a.settingSwitch(locales.SettingsDetectIndentation(), func() bool { return a.set.DetectIndentation }, func(v bool) { a.set.DetectIndentation = v })
			})
		})
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		a.heading(locales.SettingsOnSave(), nil)
		a.settingsGroup(func() {
			a.settingsRow(locales.SettingsTrimWhiteSpace(), locales.SettingsTrimWhiteSpaceDesc(), func() {
				a.settingSwitch(locales.SettingsTrimWhiteSpace(), func() bool { return a.set.TrimTrailingWhiteSpaceOnSave }, func(v bool) { a.set.TrimTrailingWhiteSpaceOnSave = v })
			})
			a.settingsRow(locales.SettingsEnsureNewline(), locales.SettingsEnsureNewlineDesc(), func() {
				a.settingSwitch(locales.SettingsEnsureNewline(), func() bool { return a.set.EnsureNewlineAtEOFOnSave }, func(v bool) { a.set.EnsureNewlineAtEOFOnSave = v })
			})
		})
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		a.heading(locales.ShortcutGroupGit(), nil)
		a.settingsGroup(func() {
			a.settingsRow(locales.SettingsInlineBlame(), "", func() {
				a.settingSwitch(locales.SettingsInlineBlame(), func() bool { return a.set.InlineBlame }, func(v bool) { a.set.InlineBlame = v })
			})
			a.settingsRow(locales.SettingsGitDiffTarget(), "", func() {
				options := []string{locales.SettingsGitDiffIndex(), locales.SettingsGitDiffHead()}
				a.settingSelect(locales.SettingsGitDiffTarget(), options, func() string {
					if a.set.GitDiffTarget == "head" {
						return options[1]
					}
					return options[0]
				}, func(choice string) {
					target := "index"
					if slices.Index(options, choice) == 1 {
						target = "head"
					}
					if a.set.GitDiffTarget != target {
						a.set.GitDiffTarget = target
						a.l.saveSettings()
						for _, w := range a.l.wins {
							w.reloadChanged()
						}
					}
				})
			})
		})
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		a.heading(locales.SettingsDiffLayout(), nil)
		ui.Box().Style(style.Width(style.Fill), style.Columns(style.Repeat(2, style.Fr(1))), style.Gap(12)).Children(func() {
			for _, unified := range []bool{false, true} {
				u := unified
				name, picture := locales.CompareSideBySide(), splitPicture
				if u {
					name, picture = locales.CompareUnified(), unifiedPicture
				}
				a.choiceCard(name, func() bool {
					a.l.rev.Get()
					return a.set.DiffUnified == u
				}, func() {
					if a.set.DiffUnified != u {
						a.set.DiffUnified = u
						a.l.saveSettings()
					}
				}, func() {
					ui.Box().Style(
						style.Width(style.Fill),
						style.Height(96),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Background(func() style.Color {
							a.l.rev.Get()
							return a.scheme.bg
						}),
					).Children(func() {
						ui.Image(picture).Style(style.TextColor(func() style.Color {
							a.l.rev.Get()
							return a.scheme.chrome().text
						}))
					})
				})
			}
		})
	})
}

func formatRulers(cols []int) string {
	s := make([]string, len(cols))
	for i, n := range cols {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

func parseRulers(s string) []int {
	cols := []int{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if n, err := strconv.Atoi(f); err == nil && n > 0 {
			cols = append(cols, n)
		}
	}
	return cols
}

var (
	splitPicture = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="176" height="76" viewBox="0 0 176 76">
	<rect x="4" y="6" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="6" width="34" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="4" y="18" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="18" width="52" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="26" width="87" height="11" fill="#e5534b" fill-opacity=".22"/>
	<rect x="4" y="30" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="30" width="44" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="38" width="87" height="11" fill="#e5534b" fill-opacity=".22"/>
	<rect x="4" y="42" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="42" width="28" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="4" y="66" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="66" width="40" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="87.5" y="0" width="1" height="76" fill="currentColor" fill-opacity=".15"/>
	<rect x="93" y="6" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="6" width="34" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="93" y="18" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="18" width="52" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="89" y="26" width="87" height="11" fill="#2da44e" fill-opacity=".22"/>
	<rect x="93" y="30" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="30" width="50" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="89" y="38" width="87" height="11" fill="#2da44e" fill-opacity=".22"/>
	<rect x="93" y="42" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="42" width="36" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="89" y="50" width="87" height="11" fill="#2da44e" fill-opacity=".22"/>
	<rect x="93" y="54" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="54" width="24" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="93" y="66" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="104" y="66" width="40" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
</svg>`))
	unifiedPicture = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="176" height="76" viewBox="0 0 176 76">
	<rect x="4" y="6" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="6" width="34" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="4" y="18" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="18" width="52" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="26" width="176" height="11" fill="#e5534b" fill-opacity=".22"/>
	<rect x="4" y="30" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="30" width="44" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="38" width="176" height="11" fill="#e5534b" fill-opacity=".22"/>
	<rect x="4" y="42" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="42" width="28" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="50" width="176" height="11" fill="#2da44e" fill-opacity=".22"/>
	<rect x="4" y="54" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="54" width="50" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
	<rect x="0" y="62" width="176" height="11" fill="#2da44e" fill-opacity=".22"/>
	<rect x="4" y="66" width="6" height="3" rx="1.5" fill="currentColor" fill-opacity=".3"/>
	<rect x="15" y="66" width="36" height="3" rx="1.5" fill="currentColor" fill-opacity=".6"/>
</svg>`))
)
