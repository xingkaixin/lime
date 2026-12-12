package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

func (a *app) view() {
	c := ui.Current()
	a.ctx = c
	if a.gitTabSig == nil {
		a.gitTabSig = ui.NewSignal(a.gitTab)
	}

	sysDark := ui.Untrack(c.Theme).Dark
	applyTheme := func() {
		a.syncThemeSource()
		uiSize := a.set.uiFontSize()
		makeUITheme := func(dark bool) *ui.Theme {
			base := ui.LightTheme()
			if dark {
				base = ui.DarkTheme()
			}
			sc := a.set.theme(dark)
			th := sc.uiTheme(base)
			th.Font = a.set.UIFont
			th.FontSize = uiSize
			return th
		}
		switch a.set.Appearance {
		case lightMode:
			th := makeUITheme(false)
			a.scheme = a.set.theme(false)
			a.uiThemeBase = ui.LightTheme()
			a.uiThemeCached = th
			c.SetTheme(th)
		case darkMode:
			th := makeUITheme(true)
			a.scheme = a.set.theme(true)
			a.uiThemeBase = ui.DarkTheme()
			a.uiThemeCached = th
			c.SetTheme(th)
		default:
			lightTh, darkTh := makeUITheme(false), makeUITheme(true)
			if a.win == nil {
				if sysDark {
					c.SetTheme(darkTh)
				} else {
					c.SetTheme(lightTh)
				}
			}
			c.SetThemes(lightTh, darkTh)
			dark := c.Theme().Dark
			a.scheme = a.set.scheme(dark)
			if dark {
				a.uiThemeBase = ui.DarkTheme()
				a.uiThemeCached = darkTh
			} else {
				a.uiThemeBase = ui.LightTheme()
				a.uiThemeCached = lightTh
			}
		}
	}
	applyTheme()
	ui.Watch(func() uint64 { return a.l.rev.Get() }, func(uint64, uint64) {
		prev := a.scheme
		applyTheme()
		if a.scheme != prev {
			c.DisableAnimations()
		}
	})
	ui.Watch(func() bool { return c.Theme().Dark }, func(dark, _ bool) {
		if a.set.Appearance == followSystem {
			sysDark = dark
		}
		s := a.set.scheme(dark)
		if s != a.scheme {
			c.DisableAnimations()
			a.scheme = s
		}
	})

	type focusSnap struct {
		ctrl    bool
		focused place
		tabs    uint64
		term    uint64
	}
	ui.Watch(func() focusSnap {
		return focusSnap{
			ctrl:    c.Modifiers()&ui.Ctrl != 0,
			focused: a.focusedSig.Get(),
			tabs:    a.tabsRev.Get(),
			term:    a.termRev.Get(),
		}
	}, func(v, _ focusSnap) {
		a.focused = v.focused
		a.syncFocus(v.ctrl)
		panelFocused := a.term.panelFocused()
		if panelFocused && !a.termPanelFocused {
			a.setFocused(place{})
		}
		termFocused := a.term.viewFocused()
		if termFocused != a.termFocused {
			a.termFocused = termFocused
			a.touchTerm()
		}
		a.termPanelFocused = panelFocused
	})

	ui.Watch(func() [2]uint64 {
		return [2]uint64{a.tabsRev.Get(), a.sideRev.Get()}
	}, func([2]uint64, [2]uint64) {
		if a.gitDir() != a.git.dir {
			a.readGit()
		}
	})

	type jumpSnap struct {
		tabs    uint64
		layout  uint64
		panel   uint64
		ver     uint64
		cur     *doc
		pos     int
		focused bool
		open    bool
	}
	ui.Watch(func() jumpSnap {
		tabs := a.tabsRev.Get()
		layout := a.layoutRev.Get()
		panel := a.panelRev.Get()
		a.focusedSig.Get()
		d := a.current()
		var ver uint64
		var pos int
		var focused bool
		if d != nil && d.st != nil {
			pos = d.st.Selection().Head
			ver = d.st.Version()
			focused = d.editorEl.Focused()
		}
		return jumpSnap{tabs: tabs, layout: layout, panel: panel, ver: ver, cur: d, pos: pos, focused: focused, open: a.panel != nil}
	}, func(jumpSnap, jumpSnap) {
		a.trackJumps()
	})
	a.trackJumps()

	ui.Effect(func() {
		a.tabsRev.Get()
		a.layoutRev.Get()
		a.l.rev.Get()
		a.sideRev.Get()
		a.termRev.Get()
		a.chordSig.Get()
		if d := a.current(); d != nil && d.st != nil {
			d.st.Version()
		}
		a.syncTitle()
		a.syncMenu()
	})

	ui.Watch(func() float32 { return a.sideBarW.Get() }, func(w, _ float32) {
		a.set.SideBarWidth = w
	})

	ui.Watch(func() float32 { return a.termSplitSig.Get() }, func(v, _ float32) {
		a.set.TerminalSplit = v
	})

	c.Root().Style(style.Background(func() style.Color {
		if c.Vibrancy().Get() {
			return style.Transparent
		}
		a.l.rev.Get()
		c.Theme()
		return a.shell().bg
	}))

	c.Root().ObserveInput(func(ev ui.InputEvent) {
		if !a.chord {
			return
		}
		switch ev.Kind {
		case ui.InputPointerDown:
			a.setChord(false)
		case ui.InputKeyDown:
			if ev.Key == ui.KeyUnknown && ev.Physical == ui.KeyUnknown {
				return
			}
			if !a.isChordKey(ev.Mods, ev.Key) && !(ev.Mods == 0 && (ev.Key == ui.KeyEscape || ev.Key == ui.KeyK)) {
				c.Post(func() { a.setChord(false) })
			}
		}
	})
	ui.Watch(func() ui.Key {
		if !a.chordSig.Get() {
			return ui.KeyUnknown
		}
		mods := c.Modifiers()
		for _, k := range c.KeysDown() {
			if k != ui.KeyK && !a.isChordKey(mods, k) && !(mods == 0 && k == ui.KeyEscape) {
				return k
			}
		}
		return ui.KeyUnknown
	}, func(k, _ ui.Key) {
		if k != ui.KeyUnknown && a.chord {
			c.Post(func() { a.setChord(false) })
		}
	})

	a.shortcuts()

	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill),
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			return a.shell().bg
		}),
	).OnFileDrop(func(files []string) {
		a.open(files)
	})

	if mac {
		// MyGo leaves Option characters to text inputs before window shortcuts.
		root.OnKey(func(k ui.KeyEvent) bool {
			return !a.termFocused && k.Mods&ui.Alt != 0 && c.FocusTakesText() && a.optionShortcut(k.Mods, k.Key)
		})
	}

	root.Children(func() {
		ui.Show(func() bool {
			a.layoutRev.Get()
			return a.side != noPanel
		}, func() {
			// The window controls sit over the side bar's top.
			ui.Watch(func() float32 { return c.TitleBar().Get().Left }, func(w, _ float32) {
				if w > 0 && a.sideBarW.Peek() < w+controlsGap {
					a.set.SideBarWidth = max(a.set.SideBarWidth, w+controlsGap)
					a.sideBarW.Set(a.set.SideBarWidth)
				}
			})
			swapOn(func() bool {
				a.l.rev.Get()
				return a.comfortable()
			}, func(comfortable bool) {
				sp := ui.Split(a.sideBarW, func() { a.sideBar() }, func() { a.workspaceView() })
				if comfortable {
					sp.Gap(0)
				}
				sp.Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
			})
		}, func() {
			a.workspaceView()
		})
		a.findInFilesBar()
		a.statusBar()
		a.draggedTab()
	})
	a.panelView()
	a.tabSwitcherView()
	a.settingsView()
}

const (
	tabBarHeight = 34
	tabMinW      = 92
	tabIcon      = 14
	tabBtnSize   = 24
	tabNavBtnW   = 22
	tabNavGap    = 2
	tabNavMargin = 4
	tabNavWidth  = tabNavMargin + 3*tabNavBtnW + 2*tabNavGap
	newTabSlotW  = 4 + tabBtnSize
	tabFadeW     = 16
	controlsGap  = 12
)

var (
	tabLeftIcon  = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M10 3.5 5.5 8 10 12.5"/></svg>`))
	tabRightIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3.5 10.5 8 6 12.5"/></svg>`))
	tabListIcon  = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 6 8 10.5 12.5 6"/></svg>`))
)

const cardGap, cardRadius = 6, 8

// titleBand is the height of the band along the window's top that the
// window controls sit in, over the side bar and the top groups' tab bars;
// zero where the window has its own title bar, or in full screen.
func (a *app) uiTabBarHeight() float32 {
	return max(float32(tabBarHeight), a.uiFontSize(-1)+22)
}

func (a *app) titleBand() float32 {
	if a.ctx != nil {
		if h := a.ctx.TitleBar().Get().Height; h > 0 {
			return max(h, a.uiTabBarHeight())
		}
	}
	return 0
}

func themeSource(appearance string) mygo.ThemeSource {
	switch appearance {
	case lightMode:
		return mygo.ThemeLight
	case darkMode:
		return mygo.ThemeDark
	}
	return mygo.ThemeSystem
}

func (a *app) syncThemeSource() {
	if src := themeSource(a.set.Appearance); src != a.l.themeSource && a.win != nil {
		a.l.themeSource = src
		mygo.Theme.SetSource(src)
	}
}

func (a *app) ensureSplitSigs() {
	l := a.layout
	if len(a.cols) != l.cols-1 {
		a.cols = even(l.cols)
	}
	if len(a.rows) != l.rows-1 {
		a.rows = even(l.rows)
	}
	syncSlice := func(vals []float32, sigs *[]*ui.Signal[float32]) {
		if len(*sigs) != len(vals) {
			next := make([]*ui.Signal[float32], len(vals))
			for i, v := range vals {
				next[i] = ui.NewSignal(v)
			}
			*sigs = next
		} else {
			for i, v := range vals {
				if (*sigs)[i].Peek() != v {
					(*sigs)[i].Set(v)
				}
			}
		}
	}
	syncSlice(a.cols, &a.colSigs)
	syncSlice(a.rows, &a.rowSigs)
}

// groupsView lays out the groups in rows and columns, with dividers that
// the user drags. The rows share the columns' dividers, as Sublime Text's
// grid does.
// swapOn is ui.DynamicOn that disposes the previous subtree before mounting
// the next, so shared stateful widgets (like editor.State) are not cleared by
// the outgoing branch's cleanup after the incoming branch mounts.
func swapOn[K comparable](key func() K, fn func(K)) {
	cur := key()
	flip := ui.NewSignal(false)
	ui.Watch(key, func(next, _ K) {
		cur = next
		flip.Set(!flip.Peek())
	})
	ui.Show(flip, func() { fn(cur) }, func() { fn(cur) })
}

func (a *app) groupsView() {
	type layoutKey struct {
		cols, rows  int
		nGroups     int
		comfortable bool
	}
	swapOn(func() layoutKey {
		a.layoutRev.Get()
		a.l.rev.Get()
		return layoutKey{
			cols:        a.layout.cols,
			rows:        a.layout.rows,
			nGroups:     len(a.groups),
			comfortable: a.comfortable(),
		}
	}, func(k layoutKey) {
		a.ensureSplitSigs()
		for i, sig := range a.colSigs {
			idx := i
			ui.Watch(func() float32 { return sig.Get() }, func(v, _ float32) {
				if idx < len(a.cols) {
					a.cols[idx] = v
				}
			})
		}
		for i, sig := range a.rowSigs {
			idx := i
			ui.Watch(func() float32 { return sig.Get() }, func(v, _ float32) {
				if idx < len(a.rows) {
					a.rows[idx] = v
				}
			})
		}
		attrs := []style.Attr{style.Grow(1), style.Width(style.Fill), style.MinHeight(0)}
		if k.comfortable {
			attrs = append(attrs, style.Padding(0, cardGap/2, cardGap/2, cardGap/2))
		}
		ui.Column().Style(attrs...).Children(func() {
			splits(a.rowSigs, true, k.comfortable, func(r int) {
				splits(a.colSigs, false, k.comfortable, func(col int) {
					gi := r*k.cols + col
					if gi < len(a.groups) {
						a.groupView(gi)
					}
				})
			})
		})
	})
}

func (a *app) comfortable() bool { return a.set.LayoutStyle == comfortableLayout }

// even places the dividers of n panes of the same size: each percentage
// is of the room the panes before it leave.
func even(n int) []float32 {
	p := make([]float32, max(n-1, 0))
	for i := range p {
		p[i] = 100 / float32(n-i)
	}
	return p
}

func splits(p []*ui.Signal[float32], vertical, comfortable bool, pane func(i int)) {
	var from func(i int)
	from = func(i int) {
		if i == len(p) {
			pane(i)
			return
		}
		split := ui.SplitPercent
		if vertical {
			split = ui.SplitVerticalPercent
		}
		sp := split(p[i], func() { pane(i) }, func() { from(i + 1) })
		if comfortable {
			sp.Gap(0)
		}
		sp.Style(style.Width(style.Fill), style.Height(style.Fill))
	}
	from(0)
}

func (a *app) groupView(gi int) {
	c := ui.Current()
	g := a.groups[gi]
	attrs := []style.Attr{style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0)}
	if a.comfortable() {
		attrs = append(attrs, style.Padding(0, cardGap/2, cardGap/2, cardGap/2))
	}
	col := ui.Column().Key(key(g)).Style(attrs...).OnFileDrop(func(files []string) {
		a.focusGroup(gi)
		a.open(files)
	})
	col.Children(func() {
		a.tabBar(g, gi)
		cardAttrs := []style.Attr{
			style.Grow(1), style.Width(style.Fill), style.MinHeight(0),
			style.Background(func() style.Color {
				if c.Vibrancy().Get() {
					return style.Transparent
				}
				a.l.rev.Get()
				c.Theme()
				return a.scheme.bg
			}),
		}
		if a.comfortable() {
			cardAttrs = append(cardAttrs, style.Radius(cardRadius), style.Overflow(style.Clip))
		}
		ui.Column().Style(cardAttrs...).Children(func() {
			a.groupContent(g, gi)
		})
	})
}

func (a *app) configureEditor(d *doc, g *group) {
	s := a.scheme
	d.st.Theme, d.st.Bindings = s.editorTheme(), a.l.keys.editor
	d.st.SoftWrap = a.set.WordWrap
	a.applyIndent(d)
	d.st.Font, d.st.LineHeight = a.set.font(), a.set.lineHeight()
	d.st.RenderFindBar = func(bar ui.Element, f *editor.FindBar) { a.findBar(bar, f, d) }
	if d.kind == textDoc && d.cmp == nil && d.commit == nil && d.results == nil && d.md == nil {
		a.set.display(d.st)
		if d == g.blank {
			d.st.LineNumbers = editor.LineNumbersOff
		}
		d.st.OnDefinition = func(off int) { a.gotoDefinition(d, off) }
		d.st.OnCompletion = func(r editor.CompletionRequest) { a.complete(d, r) }
		d.st.NoInputMethod = a.chord
		d.st.NoScrollbars = !a.set.ShowScrollBars
		d.st.ContextMenu = nil
		if d.linkable() {
			d.st.ContextMenu = func(m *ui.Menu) { a.permalinkMenu(m, d) }
		}
		a.bindInput(d)
	}
	d.st.Refresh()
}

func (a *app) groupContent(g *group, gi int) {
	c := ui.Current()
	type docViewKey struct {
		d          *doc
		kind       docKind
		hasCmp     bool
		hasCommit  bool
		hasResults bool
		hasMD      bool
	}
	swapOn(func() docViewKey {
		a.tabsRev.Get()
		d := g.current()
		if d == nil {
			d = g.placeholder()
		}
		d.rev.Get()
		return docViewKey{
			d:          d,
			kind:       d.kind,
			hasCmp:     d.cmp != nil,
			hasCommit:  d.commit != nil,
			hasResults: d.results != nil,
			hasMD:      d.md != nil,
		}
	}, func(k docViewKey) {
		d := k.d
		a.configureEditor(d, g)
		if k.hasCmp {
			a.diffView(gi, d)
			return
		}
		if k.hasCommit {
			a.commitTab(gi, d)
			return
		}
		if k.hasResults {
			a.resultsView(g, d)
			return
		}
		if k.hasMD {
			a.previewTab(d)
			return
		}
		if k.kind != textDoc {
			a.preview(gi, d)
			return
		}
		if d == g.blank {
			ui.Watch(func() uint64 { return d.st.Version() }, func(v, _ uint64) {
				if v > 0 && d == g.blank {
					a.adopt(g)
				}
			})
		}
		ui.Effect(func() {
			a.l.rev.Get()
			c.Theme()
			a.chordSig.Get()
			d.rev.Get()
			a.configureEditor(d, g)
		})
		a.withBlame(d, func() {
			e := editor.View(d.st).Key(key(d)).Ref(&d.editorEl).
				Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).
				FocusBind(a.focusedSig, place{g, d})
			ui.Watch(func() bool { return d.editorEl.Focused() }, func(in, _ bool) {
				if in {
					a.trackJumps()
				}
			})
			e.DrawOver(func(p *ui.Painter, box ui.Rect) {
				a.drawRampage(p, d, box)
				a.drawCarets(p, d, box)
			})
			if a.focused == (place{g, d}) {
				e.AutoFocus()
			}
			a.scrollBackFor(d)
		})
		type blameKey struct {
			focused bool
			cur     bool
			sel     editor.Selection
			nsel    int
			ver     uint64
			lrev    uint64
			drev    uint64
		}
		ui.Watch(func() blameKey {
			a.tabsRev.Get()
			a.focusedSig.Get()
			sels := d.st.Selections()
			var sel editor.Selection
			if len(sels) > 0 {
				sel = sels[0]
			}
			return blameKey{
				focused: d.editorEl.Focused(),
				cur:     a.current() == d,
				sel:     sel,
				nsel:    len(sels),
				ver:     d.st.Version(),
				lrev:    a.l.rev.Get(),
				drev:    d.rev.Get(),
			}
		}, func(blameKey, blameKey) {
			a.syncBlame(d)
		})
		a.syncBlame(d)
	})
}

func (a *app) tabBar(g *group, gi int) {
	c := ui.Current()
	row := ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Align(style.Stretch),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			a.layoutRev.Get()
			c.Theme()
			var band float32
			if gi < a.layout.cols {
				band = a.titleBand()
			}
			attrs := []style.Attr{
				style.Height(max(band, a.uiTabBarHeight())),
				style.Background(a.shell().bg),
			}
			if a.comfortable() {
				attrs = append(attrs, style.Padding(0, 0, 0, cardRadius))
			}
			return style.Of(attrs...)
		}),
	)
	row.Children(func() {
		// Without the side bar, the window controls sit before the first
		// group's tabs, apart from them and outside the bar that dragged
		// tabs measure.
		ui.Show(func() bool {
			a.layoutRev.Get()
			return gi == 0 && c.TitleBar().Get().Left > 0 && a.side == noPanel
		}, func() {
			ui.Box().Style(
				style.NoShrink(true),
				style.Width(func() style.Length {
					return style.Px(c.TitleBar().Get().Left + controlsGap)
				}),
			).DragWindow()
		})
		// Pressing a tab leaves the keyboard in the editor, as in Sublime Text.
		bar := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Stretch)).KeepFocus()
		g.barEl = bar
		if g.scrollSig == nil {
			g.scrollSig = ui.NewSignal(g.scroll)
		}
		barSize := bar.Size()
		measureBar := func() (avail, room, over float32, overflow bool) {
			sz := barSize.Get()
			g.bar = bar.LayoutBounds()
			if sz.Width > 0 {
				g.bar.W = sz.Width
			}
			avail = g.bar.W - newTabSlotW
			overflow = avail > 0 && float32(len(g.docs))*tabMinW > avail
			room = avail
			if overflow {
				room = max(avail-tabNavWidth, 0)
			}
			over = float32(len(g.docs))*tabMinW - room
			return avail, room, over, overflow
		}
		type barSnap struct {
			tabs uint64
			sz   ui.Size
		}
		ui.Watch(func() barSnap {
			return barSnap{tabs: a.tabsRev.Get(), sz: barSize.Get()}
		}, func(v, prev barSnap) {
			if v.sz.Width != prev.sz.Width && prev.sz.Width > 0 {
				c.DisableAnimations()
			}
			_, room, _, _ := measureBar()
			a.scrollTabs(g, room)
			g.setScroll(g.scroll)
		})
		calcOverflow := func() (avail, room, over float32, overflow bool) {
			a.tabsRev.Get()
			g.scrollVal()
			return measureBar()
		}
		bar.Children(func() {
			tabs := ui.Row().Style(
				style.Shrink(1), style.MinWidth(0), style.Align(style.Stretch),
				style.Dynamic(func() style.Attr {
					_, _, over, overflow := calcOverflow()
					if overflow && over > 0 {
						return style.Overflow(style.ClipX)
					}
					return style.Of()
				}),
			).OnScroll(func(ev ui.ScrollEvent) bool {
				_, _, over, overflow := calcOverflow()
				if !overflow || over <= 0 {
					return false
				}
				if g.wheel(ev, over) {
					g.setScroll(g.scroll)
					a.touchTabs()
					return true
				}
				return false
			})

			ui.Effect(func() {
				_, room, over, overflow := calcOverflow()
				if overflow && over > 0 {
					maskTabEdges(tabs, g.scrollVal(), over, room)
				} else {
					tabs.Mask()
				}
			})

			tabs.Children(func() {
				ui.For(func() []*doc {
					a.tabsRev.Get()
					return slices.Clone(g.docs)
				}, func(d *doc) any {
					return key(d)
				}, func(d *doc) {
					a.tab(g, gi, d)
				})
			})

			ui.Show(func() bool {
				_, _, over, overflow := calcOverflow()
				return overflow && over > 0
			}, func() {
				a.tabOverflowControls(g, calcOverflow)
			})

			a.newTabButton(gi)

			// Along the window's top, the room past the tabs is the title bar,
			// which drags the window. Elsewhere a double click there opens a
			// new tab, as in Sublime Text.
			ui.Show(func() bool {
				a.layoutRev.Get()
				return gi < a.layout.cols && a.titleBand() > 0
			}, func() {
				ui.Box().Style(style.Grow(1)).Label(locales.TabBar()).DragWindow()
			}, func() {
				ui.Box().Style(style.Grow(1)).Label(locales.TabBar()).OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
						a.focusGroup(gi)
						a.newFile()
					}
				})
			})
		})
	})
}

func maskTabEdges(tabs ui.Element, scroll, over, room float32) {
	if room <= 0 {
		tabs.Mask()
		return
	}
	canLeft, canRight := scroll > 0.5, scroll < over-0.5
	if !canLeft && !canRight {
		tabs.Mask()
		return
	}
	fade := min(tabFadeW/room, 0.2)
	var stops [4]ui.GradientStop
	n := 0
	if canLeft {
		stops[n] = ui.GradientStop{Color: style.Transparent, At: 0}
		stops[n+1] = ui.GradientStop{Color: black, At: fade}
		n += 2
	} else {
		stops[n] = ui.GradientStop{Color: black, At: 0}
		n++
	}
	if canRight {
		stops[n] = ui.GradientStop{Color: black, At: 1 - fade}
		stops[n+1] = ui.GradientStop{Color: style.Transparent, At: 1}
		n += 2
	} else {
		stops[n] = ui.GradientStop{Color: black, At: 1}
		n++
	}
	tabs.Mask(ui.Mask{Image: ui.LinearGradient{Angle: 90, Stops: stops[:n]}})
}

func (a *app) tabOverflowControls(g *group, calcOverflow func() (avail, room, over float32, overflow bool)) {
	c := ui.Current()
	scrollBtn := func(icon *ui.SVG, label string, disabled func() bool, onClick func()) {
		btn := ui.ButtonBase().Style(
			style.Width(tabNavBtnW), style.Height(tabBtnSize), style.NoShrink(true),
			style.Radius(4), style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(label).Tooltip(label).Disabled(disabled).OnClick(onClick)
		btn.Children(func() {
			ui.Icon(icon).Style(style.Width(12), style.Height(12), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				ch := a.shell()
				if disabled() {
					return ch.muted.Alpha(0.35)
				}
				return ch.muted
			}))
		})
	}
	ui.Row().Style(style.NoShrink(true), style.AlignSelf(style.Center), style.Align(style.Center), style.Margin(0, 0, 0, tabNavMargin), style.Gap(tabNavGap)).Children(func() {
		scrollBtn(tabLeftIcon, locales.TabScrollLeft(), func() bool {
			return g.scrollVal() <= 0.5
		}, func() {
			_, room, _, _ := calcOverflow()
			step := max(room-tabMinW, tabMinW)
			g.setScroll(max(g.scroll-step, 0))
			a.touchTabs()
		})
		scrollBtn(tabRightIcon, locales.TabScrollRight(), func() bool {
			_, _, over, _ := calcOverflow()
			return g.scrollVal() >= over-0.5
		}, func() {
			_, room, over, _ := calcOverflow()
			step := max(room-tabMinW, tabMinW)
			g.setScroll(min(g.scroll+step, over))
			a.touchTabs()
		})
		listBtn := ui.ButtonBase().Style(
			style.Width(tabNavBtnW), style.Height(tabBtnSize), style.NoShrink(true),
			style.Radius(4), style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(locales.TabList()).Tooltip(locales.TabList())
		listBtn.Menu(func(m *ui.Menu) {
			m.MaxWidth(320)
			dirs := g.tabDirs()
			for i, d := range g.docs {
				docItem := d
				title := docItem.name()
				if dir := dirs[docItem]; dir != "" {
					title += " — " + dir
				}
				if docItem.dirty() {
					title += " •"
				}
				it := m.Item(title).Checked(i == g.active).OnClick(func() {
					g.shown = nil
					a.show(docItem)
				})
				if docItem.path != "" {
					it.Tooltip(docItem.path)
				}
			}
		})
		listBtn.Children(func() {
			ui.Icon(tabListIcon).Style(style.Width(12), style.Height(12), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().muted
			}))
		})
	})
}

func (a *app) tabSwitcherView() {
	c := ui.Current()
	ui.Show(func() bool {
		a.panelRev.Get()
		return len(a.cycle) >= 2
	}, func() {
		ui.Overlay(func() {
			box := ui.Column().Style(
				style.Position(style.Absolute), style.Top(48),
				style.Padding(6), style.Gap(2), style.Radius(8), style.BorderWidth(1),
				style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: 0, Color: black.Alpha(0.35)}),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					ch := a.scheme.chrome()
					w := c.Size().Get().Width
					width := min(float32(480), w-32)
					return style.Of(
						style.Left((w-width)/2), style.Width(width),
						style.Background(ch.panel), style.BorderColor(ch.line),
					)
				}),
			).KeepFocus().Label(locales.TabSwitcher()).OnPressOutside(func() {
				a.commitCycle()
			})
			box.Children(func() {
				ui.ScrollView().Style(
					style.Width(style.Fill),
					style.MaxHeight(func() style.Length {
						h := c.Size().Get().Height
						return style.Px(min(float32(360), max(h-120, 120)))
					}),
				).Children(func() {
					ui.For(func() []*doc {
						a.panelRev.Get()
						return slices.Clone(a.cycle)
					}, func(d *doc) any {
						return key(d)
					}, func(d *doc) {
						isSelected := func() bool {
							a.panelRev.Get()
							return a.cycleAt >= 0 && a.cycleAt < len(a.cycle) && a.cycle[a.cycleAt] == d
						}
						var rowEl ui.Element
						row := ui.Row().Ref(&rowEl).Style(
							style.Width(style.Fill), style.Padding(6, 10), style.Gap(8), style.Radius(4), style.Align(style.Center),
							style.Dynamic(func() style.Attr {
								a.l.rev.Get()
								c.Theme()
								s, ch := a.scheme, a.scheme.chrome()
								if isSelected() {
									return style.Background(ch.panel.Mix(s.accent, 0.28))
								}
								return style.Background(style.Transparent)
							}),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
						).Label(d.name()).OnClick(func() {
							if idx := slices.Index(a.cycle, d); idx >= 0 {
								a.cycleAt = idx
								a.commitCycle()
							}
						})
						ui.Effect(func() {
							a.panelRev.Get()
							if isSelected() && a.cycleReveal {
								rowEl.ScrollIntoView(ui.ScrollIntoViewOptions{})
								a.cycleReveal = false
							}
						})
						row.Children(func() {
							fg := func() style.Color {
								a.l.rev.Get()
								c.Theme()
								ch := a.scheme.chrome()
								if isSelected() {
									return ch.text
								}
								return ch.muted
							}
							a.tabIcon(d, fg)
							ui.Text(func() string {
								a.tabsRev.Get()
								return d.name()
							}).Style(
								style.TextColor(func() style.Color {
									a.l.rev.Get()
									c.Theme()
									return a.scheme.chrome().text
								}),
								style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0),
							)
							ui.Show(func() bool {
								a.tabsRev.Get()
								return a.tabDirLabel(d) != ""
							}, func() {
								ui.Text(func() string {
									a.tabsRev.Get()
									return a.tabDirLabel(d)
								}).Style(
									style.Dynamic(func() style.Attr {
										a.l.rev.Get()
										c.Theme()
										return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
									}),
									style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0),
								)
							}, func() {
								ui.Box().Style(style.Grow(1))
							})
							ui.Show(func() bool {
								a.tabsRev.Get()
								if d.st != nil {
									d.st.Version()
								}
								return d.dirty()
							}, func() {
								ui.Text("●").Style(
									style.NoShrink(true),
									style.Dynamic(func() style.Attr {
										a.l.rev.Get()
										c.Theme()
										return style.Of(style.FontSize(a.uiFontSize(-3)), style.TextColor(a.scheme.chrome().muted))
									}),
								)
							})
						})
					})
				})
			})
		})
	})
}

func (a *app) tabDirLabel(d *doc) string {
	if d.path == "" {
		return ""
	}
	rel := a.proj.rel(d.path)
	if dir := filepath.Dir(rel); dir != "." {
		return dir
	}
	return ""
}

// scrollTabs scrolls the tabs of g that do not fit in room, the width the
// bar has for them: to show the current tab once it changes or moves, as
// tabs before it close, and along while the tab dragged is held at either
// end (dragScroll). It returns how far they scroll.
func (a *app) scrollTabs(g *group, room float32) float32 {
	// Tabs that do not fit have all shrunk to tabMinW.
	over := float32(len(g.docs))*tabMinW - room
	// The first frame has not laid the bar out yet.
	if d := g.current(); (d != g.shown || g.active != g.at) && (room > 0 || d == nil) {
		g.shown, g.at = d, g.active
		x := float32(g.active) * tabMinW
		g.scroll = min(max(g.scroll, x+tabMinW-room), x)
	}
	g.scroll = max(min(g.scroll, over), 0)
	return over
}

// wheel scrolls the tabs of g, over DIPs wider than the room they show in,
// either way a wheel or touchpad turns, as in Sublime Text and Zed.
func (g *group) wheel(ev ui.ScrollEvent, over float32) bool {
	d := ev.DX
	if math.Abs(float64(ev.DY)) > math.Abs(float64(ev.DX)) {
		d = ev.DY
	}
	next := max(min(g.scroll+d, over), 0)
	if next == g.scroll {
		return false
	}
	g.scroll = next
	return true
}

func (a *app) newTabButton(gi int) {
	c := ui.Current()
	btn := ui.Box().Style(
		style.Width(24), style.Height(24), style.NoShrink(true),
		style.AlignSelf(style.Center), style.Margin(0, 0, 0, 4), style.Radius(4),
		style.Align(style.Center), style.Justify(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut}, Position: true, Colors: true}),
	).Label(locales.MenuNewFile()).Tooltip(locales.MenuNewFile()).OnClick(func() {
		a.focusGroup(gi)
		a.newFile()
	})
	btn.Children(func() {
		ui.Text("+").Style(style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(style.FontSize(a.uiFontSize(3)), style.TextColor(a.shell().muted))
		}))
	})
}

var (
	colorFadeAnim = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	})
	// Omit Size: true because MyGo 1.0-beta.2's flex shrink freezes
	// sizing items (kidFixed), preventing existing tabs from shrinking on overflow.
	tabMotionAnim = style.Of(
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
			Position:  true,
		}),
	)
)

func (a *app) tab(g *group, gi int, d *doc) {
	c := ui.Current()
	hovered := ui.NewSignal(false)
	isActive := func() bool {
		a.tabsRev.Get()
		return g.current() == d
	}
	isFocused := func() bool {
		a.tabsRev.Get()
		return gi == a.focus
	}
	isDragged := func() bool {
		a.dragRev.Get()
		t := a.drag
		return t != nil && t.d == d && t.on && !a.alone()
	}
	fgColor := func() style.Color {
		a.l.rev.Get()
		c.Theme()
		ch := a.shell()
		if isActive() && isFocused() {
			return ch.text
		}
		return ch.muted
	}

	var row ui.Element
	row = ui.Row().Ref(&d.tabEl).Style(
		style.Align(style.Center), style.Gap(6), style.Padding(0, 6, 0, 14),
		style.Width(200), style.Shrink(1), style.MinWidth(tabMinW),
		tabMotionAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			a.tabsRev.Get()
			c.Theme()
			ch := a.shell()
			active := isActive()
			focused := isFocused()
			bg := ch.bg
			switch {
			case active && focused:
				bg = ch.tab
			case active:
				bg = ch.tab
			case hovered.Get():
				bg = ch.hover
			}
			opacity := float32(1)
			if isDragged() {
				opacity = 0
			}
			return style.Of(
				style.Background(bg),
				style.Translate(-g.scrollVal(), 0),
				style.Opacity(opacity),
			)
		}),
	).Label(func() string {
		a.tabsRev.Get()
		return d.name()
	}).Tooltip(func() string {
		a.tabsRev.Get()
		return d.path
	}).OnHover(func(in bool) {
		hovered.Set(in)
	}).OnClick(func() {
		a.show(d)
	}).ContextMenu(func(m *ui.Menu) {
		a.tabMenu(m, g, d)
	}).OnPointer(func(ev ui.PointerEvent) {
		a.handleTabPointer(row, g, d, ev)
	})

	rowSize := row.Size()
	ui.Watch(func() ui.Size { return rowSize.Get() }, func(sz, _ ui.Size) {
		if len(g.docs) > 0 && g.docs[0] == d && sz.Width > 0 {
			g.tabW = sz.Width
		}
	})

	row.Children(func() {
		a.tabIcon(d, fgColor)
		a.tabTitle(d, func() string {
			a.tabsRev.Get()
			return g.tabDirs()[d]
		}, fgColor)
		btn := ui.Box().Style(
			style.Width(18), style.Height(18), style.Radius(4),
			style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(func() string {
			a.tabsRev.Get()
			return locales.TabClose(d.name())
		}).OnClick(func() {
			a.closeDoc(d)
		})
		btn.Children(func() {
			ui.Text(func() string {
				a.tabsRev.Get()
				if d.st != nil {
					d.st.Version()
				}
				if d.dirty() && !hovered.Get() {
					return "●"
				}
				return "×"
			}).Style(style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fgColor()))
			})).ContentTransition(ui.ContentTransition{})
		})
	})
}

func (a *app) tabTitle(d *doc, dir func() string, fg func() style.Color) {
	c := ui.Current()
	ui.Text(func() string {
		a.tabsRev.Get()
		return d.name()
	}).Style(
		style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			attrs := []style.Attr{style.FontSize(a.uiFontSize(-1)), style.TextColor(fg())}
			if dir() == "" {
				attrs = append(attrs, style.Grow(1))
			}
			return style.Of(attrs...)
		}),
	)
	ui.Show(func() bool { return dir() != "" }, func() {
		ui.Text(dir).Style(
			style.SingleLine(true), style.Ellipsis("…"), style.Basis(0), style.Grow(1), style.MinWidth(0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fg().Alpha(0.6)))
			}),
		)
	})
}

func (a *app) tabIcon(d *doc, fg func() style.Color) {
	c := ui.Current()
	ui.Dynamic(func() {
		a.l.rev.Get()
		a.tabsRev.Get()
		c.Theme()
		ic := rowIcon{svg: commitIcon}
		if d.commit == nil {
			ic = a.fileIcon(d.source().path)
		}
		ic.view(tabIcon, ic.tint(fg()))
	})
}

func (a *app) statusBar() {
	c := ui.Current()
	leftText := func() string {
		a.tabsRev.Get()
		a.statusRev.Get()
		d := a.current()
		if d == nil {
			return ""
		}
		d.rev.Get()
		if d.img != nil {
			w, h := d.img.Size()
			return fmt.Sprintf("%d × %d", w, h)
		}
		if d.kind != textDoc {
			return ""
		}
		st := d.st
		sels := st.Selections()
		if n := len(sels); n > 1 {
			return locales.StatusSelections(n)
		}
		pos := st.CursorPos()
		ver := st.Version()
		loc := i18n.Locale()
		if a.posText == "" || a.posDoc != d || a.posVer != ver || a.posLine != pos.Line+1 || a.posByteCol != pos.Col {
			snap := st.Buffer.Snapshot()
			start := snap.LineStart(pos.Line)
			end := min(start+pos.Col, snap.Len())
			col := 1
			snap.Chunks(start, end, func(chunk string) bool {
				col += utf8.RuneCountInString(chunk)
				return true
			})
			a.posDoc, a.posVer, a.posLine, a.posByteCol = d, ver, pos.Line+1, pos.Col
			a.posCol, a.posLocale = col, loc
			a.posText = locales.StatusPosition(a.posLine, a.posCol)
		} else if a.posLocale != loc {
			a.posLocale = loc
			a.posText = locales.StatusPosition(a.posLine, a.posCol)
		}
		return a.posText
	}
	selText := func() string {
		a.tabsRev.Get()
		a.statusRev.Get()
		d := a.current()
		if d == nil || d.kind != textDoc || d.img != nil {
			return ""
		}
		st := d.st
		sels := st.Selections()
		st.Version()
		return d.selectionStatus(st, sels)
	}
	mutedTextStyle := style.Dynamic(func() style.Attr {
		a.l.rev.Get()
		c.Theme()
		return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.shell().muted))
	})

	ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 6), style.Gap(8), style.Align(style.Center),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			small := a.uiFontSize(-1)
			return style.Of(style.Height(max(24, small+12)), style.Background(a.shell().bg))
		}),
	).Children(func() {
		a.panelButtons()
		ui.Text(leftText).Style(mutedTextStyle, style.SingleLine(true), style.NoShrink(true))
		ui.Show(func() bool { return selText() != "" }, func() {
			ui.Text(selText).Style(mutedTextStyle, style.SingleLine(true), style.NoShrink(true))
		})
		ui.Show(a.chordSig, func() {
			ui.Text(shortcutText(ui.Cmd, ui.KeyK)+"…").Style(
				style.SingleLine(true), style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.accent))
				}),
			)
		})
		ui.Show(func() bool {
			a.statusRev.Get()
			a.sideRev.Get()
			return a.remote != ""
		}, func() {
			ui.Text(func() string {
				a.statusRev.Get()
				a.sideRev.Get()
				return a.remote
			}).Style(mutedTextStyle, style.SingleLine(true), style.NoShrink(true))
		})
		ui.DynamicOn(func() *comparison {
			a.tabsRev.Get()
			if d := a.current(); d != nil {
				return d.cmp
			}
			return nil
		}, func(cmp *comparison) {
			if cmp != nil {
				a.diffCounts(cmp)
			}
		})
		ui.Show(func() bool {
			a.statusRev.Get()
			return a.notice.text != ""
		}, func() {
			noticeColor := func() style.Color {
				a.l.rev.Get()
				a.statusRev.Get()
				c.Theme()
				if a.notice.err {
					return a.scheme.danger()
				}
				return a.shell().muted
			}
			ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool {
					a.statusRev.Get()
					return a.notice.err
				}, func() {
					ui.Icon(warningIcon).Style(style.Width(12), style.Height(12), style.NoShrink(true), style.TextColor(noticeColor))
				})
				ui.Text(func() string {
					a.statusRev.Get()
					return a.notice.text
				}).Style(
					style.SingleLine(true), style.Ellipsis("…"),
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(noticeColor()))
					}),
				)
			})
		})
		ui.Box().Style(style.Grow(1))
		ui.Dynamic(func() {
			a.tabsRev.Get()
			a.statusRev.Get()
			a.l.rev.Get()
			d := a.current()
			switch {
			case d == nil:
			case d.cmp != nil:
				a.diffLayoutButton(d.cmp)
			case d.kind == textDoc:
				d.rev.Get()
				a.encodingButton(d)
				a.lineEndingButton(d)
				a.indentButton(d)
				a.syntaxButton(d)
			}
		})
	})
}

const noticeTime = 4 * time.Second

type notice struct {
	text string
	err  bool
	n    int // counts the notices, so that only the last one's timer clears it
}

func (a *app) notify(text string) {
	a.notice.n++
	a.notice.text, a.notice.err = text, false
	a.touchStatus()
	n := a.notice.n
	// A window that never opened, as in tests, has no frames to update.
	if a.win == nil {
		return
	}
	time.AfterFunc(noticeTime, func() {
		a.win.Update(func() {
			if a.notice.n == n {
				a.notice.text = ""
				a.touchStatus()
			}
		})
	})
}

func (a *app) notifyError(text string) {
	a.notify(text)
	a.notice.err = true
	a.touchStatus()
}

func (a *app) syntaxButton(d *doc) {
	lang := d.st.Buffer.Language()
	a.statusMenu(syntaxName(lang), locales.StatusSyntax(syntaxName(lang)), func(m *ui.Menu) {
		for i, l := range syntaxes() {
			langOpt := l
			m.Item(syntaxName(langOpt)).Checked(langOpt == lang).OnClick(func() {
				d.st.Buffer.SetLanguage(langOpt)
				bump(d.rev)
				a.touchStatus()
			})
			if i == 0 {
				m.Separator()
			}
		}
	})
}

func (a *app) statusMenu(text, label string, menu func(m *ui.Menu)) ui.Element {
	c := ui.Current()
	btn := ui.ButtonBase().Style(
		style.Padding(0, 8), style.Radius(4),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Height(max(20, a.uiFontSize(-1)+8))
		}),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		colorFadeAnim,
	).Label(label).Menu(menu)
	btn.Children(func() {
		ui.Text(text).Style(
			style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.shell().muted))
			}),
		)
	})
	return btn
}

func formatSelectionStatus(chars, lines int) string {
	if chars == 0 {
		return ""
	}
	if lines > 1 {
		return locales.StatusSelectedLines(lines, chars)
	}
	return locales.StatusSelectedChars(chars)
}

func selectionCounts(st *editor.State, sels []editor.Selection) (chars, lines int) {
	anyNonEmpty := false
	for _, s := range sels {
		if s.Anchor != s.Head {
			anyNonEmpty = true
			break
		}
	}
	if !anyNonEmpty {
		return 0, 0
	}
	snap := st.Buffer.Snapshot()
	lastLine := -1
	for _, s := range sels {
		a, z := min(s.Anchor, s.Head), max(s.Anchor, s.Head)
		if a == z {
			continue
		}
		snap.Chunks(a, z, func(chunk string) bool {
			chars += utf8.RuneCountInString(chunk)
			return true
		})
		from, to := snap.LineOf(a), snap.LineOf(z)
		if to > from && z == snap.LineStart(to) {
			to--
		}
		if from <= lastLine {
			from = lastLine + 1
		}
		if from <= to {
			lines += to - from + 1
			lastLine = to
		}
	}
	return chars, lines
}

func (d *doc) selectionStatus(st *editor.State, sels []editor.Selection) string {
	if len(sels) == 0 || (len(sels) == 1 && sels[0].Anchor == sels[0].Head) {
		d.selStatValid = false
		return ""
	}
	ver := st.Buffer.Version()
	loc := i18n.Locale()
	if !d.selStatValid || d.selStatVer != ver || !slices.Equal(d.selStatSels, sels) {
		d.selStatVer = ver
		d.selStatSels = append(d.selStatSels[:0], sels...)
		d.selStatValid = true
		d.selStatChars, d.selStatLines = selectionCounts(st, sels)
		d.selStatLocale = loc
		d.selStatText = formatSelectionStatus(d.selStatChars, d.selStatLines)
	} else if d.selStatLocale != loc {
		d.selStatLocale = loc
		d.selStatText = formatSelectionStatus(d.selStatChars, d.selStatLines)
	}
	return d.selStatText
}

func selectionStatus(st *editor.State, sels []editor.Selection) string {
	chars, lines := selectionCounts(st, sels)
	return formatSelectionStatus(chars, lines)
}

func (a *app) isChordKey(mods ui.Modifiers, key ui.Key) bool {
	for _, k := range a.l.keys.window {
		if k.chord && k.mods == mods && k.key == key {
			return true
		}
	}
	return false
}

func (a *app) runChordKey(mods ui.Modifiers, key ui.Key) bool {
	a.ensureBoundShortcuts()
	for _, b := range a.boundChordKeys {
		if b.mods == mods && b.key == key {
			b.fn()
			return true
		}
	}
	return false
}

func (a *app) ensureBoundShortcuts() {
	if a.boundKM == a.l.keys {
		return
	}
	a.boundKM = a.l.keys
	a.boundKeys = a.boundKeys[:0]
	a.boundChordKeys = a.boundChordKeys[:0]
	for _, k := range a.l.keys.window {
		id := k.id
		if k.chord {
			a.boundChordKeys = append(a.boundChordKeys, boundShortcut{
				id:   id,
				mods: k.mods,
				key:  k.key,
				fn: func() {
					a.setChord(false)
					a.run(id)
				},
			})
		} else {
			a.boundKeys = append(a.boundKeys, boundShortcut{
				id:   id,
				mods: k.mods,
				key:  k.key,
				fn:   func() { a.run(id) },
			})
		}
	}
}

// shortcuts binds the window's keys: tabs, groups, panels, and the
// chords after Cmd+K, which go before the editor's.
func (a *app) shortcuts() {
	type scKey struct {
		km          *keymap
		chord       bool
		cycling     bool
		termFocused bool
	}
	ui.DynamicOn(func() scKey {
		a.l.rev.Get()
		a.panelRev.Get()
		a.termRev.Get()
		return scKey{
			km:          a.l.keys,
			chord:       a.chordSig.Get(),
			cycling:     len(a.cycle) > 1,
			termFocused: a.termFocused,
		}
	}, func(k scKey) {
		a.ensureBoundShortcuts()
		if k.chord {
			for _, b := range a.boundChordKeys {
				ui.Shortcut(b.mods, b.key, b.fn)
			}
			ui.Shortcut(0, ui.KeyEscape, func() { a.setChord(false) })
			ui.Shortcut(0, ui.KeyK, func() { a.setChord(false) })
			return
		}
		if k.cycling {
			ui.Shortcut(ui.Ctrl, ui.KeyDown, func() { a.cycleTabs(1) })
			ui.Shortcut(ui.Ctrl, ui.KeyUp, func() { a.cycleTabs(-1) })
			ui.Shortcut(0, ui.KeyDown, func() { a.cycleTabs(1) })
			ui.Shortcut(0, ui.KeyUp, func() { a.cycleTabs(-1) })
			ui.Shortcut(ui.Ctrl, ui.KeyEscape, a.cancelCycle)
			ui.Shortcut(0, ui.KeyEscape, a.cancelCycle)
			ui.Shortcut(ui.Ctrl, ui.KeyEnter, a.commitCycle)
			ui.Shortcut(0, ui.KeyEnter, a.commitCycle)
		}
		if !k.termFocused {
			ui.Shortcut(ui.Cmd, ui.KeyK, func() { a.setChord(true) })
			// A mouse's side buttons, as in Zed: Sublime Text's switch tabs.
			ui.Shortcut(0, ui.KeyBack, func() { a.run("jump_back") })
			ui.Shortcut(0, ui.KeyForward, func() { a.run("jump_forward") })
		}
		for _, b := range a.boundKeys {
			if k.termFocused && !terminalAllowsShortcut(b.id, b.mods, b.key) {
				continue
			}
			ui.Shortcut(b.mods, b.key, b.fn)
		}
	})
}

func (a *app) optionShortcut(mods ui.Modifiers, key ui.Key) bool {
	if !mac || a.chord || mods&^ui.Shift != ui.Alt {
		return false
	}
	for _, b := range a.boundKeys {
		if b.mods == mods && b.key == key && (!a.termFocused || terminalAllowsShortcut(b.id, mods, key)) {
			b.fn()
			return true
		}
	}
	return false
}

func terminalAllowsShortcut(id string, mods ui.Modifiers, key ui.Key) bool {
	if isTerminalCommand(id) {
		return true
	}
	if mac {
		if mods&ui.Super != 0 {
			return true
		}
		return id == "toggle_git_panel" && mods&ui.Shift != 0
	}
	if mods == ui.Ctrl && key >= ui.KeyA && key <= ui.KeyZ {
		return false
	}
	switch id {
	case "show_command_palette", "toggle_files_panel", "toggle_git_panel",
		"show_panel find_in_files", "show_settings", "new_window", "close_window",
		"increase_font_size", "decrease_font_size", "reset_font_size",
		"next_view", "prev_view", "close":
		return true
	}
	return false
}

func (a *app) syncTitle() {
	if a.win == nil {
		return
	}
	d := a.current()
	if d == nil {
		if a.title != "Lime" {
			a.titleDoc, a.title = nil, "Lime"
			a.win.SetTitle("Lime")
		}
		return
	}
	dirty := d.dirty()
	if d == a.titleDoc && d.path == a.titlePath && dirty == a.titleDirty && (d.path != "" || d.name() == a.titleName) {
		return
	}
	name := d.name()
	a.titleDoc, a.titlePath, a.titleName, a.titleDirty = d, d.path, name, dirty
	title := name
	if d.path != "" {
		title = tildePath(d.path)
	}
	if dirty {
		title += " •"
	}
	if title != a.title {
		a.title = title
		a.win.SetTitle(title)
	}
}

// key is the identity of p as an element's key. MyGo keys a pointer by
// what it points to as printed, which changes as the struct does.
func key(p any) any {
	switch v := p.(type) {
	case *doc:
		if v.keyAny == nil {
			v.keyAny = docElemKey(nextElemID.Add(1))
		}
		return v.keyAny
	case *group:
		if v.keyAny == nil {
			v.keyAny = groupElemKey(nextElemID.Add(1))
		}
		return v.keyAny
	case *termTab:
		if v.keyAny == nil {
			v.keyAny = termTabElemKey(nextElemID.Add(1))
		}
		return v.keyAny
	default:
		return fmt.Sprintf("%p", p)
	}
}
