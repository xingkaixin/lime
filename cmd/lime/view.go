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
	"github.com/egoist/mygo/transfer"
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
	type uiThemeKey struct {
		sc   *scheme
		dark bool
		font string
		size float32
	}
	themeCache := map[uiThemeKey]*ui.Theme{}
	makeUITheme := func(dark bool) *ui.Theme {
		sc := a.set.theme(dark)
		k := uiThemeKey{sc: sc, dark: dark, font: a.set.UIFont, size: a.set.uiFontSize()}
		if th, ok := themeCache[k]; ok {
			return th
		}
		base := ui.LightTheme()
		if dark {
			base = ui.DarkTheme()
		}
		th := sc.uiTheme(base)
		th.Font = k.font
		th.FontSize = k.size
		themeCache[k] = th
		return th
	}
	var appliedMode string
	var appliedLight, appliedDark *ui.Theme
	applyTheme := func() {
		a.syncThemeSource()
		switch a.set.Appearance {
		case lightMode:
			th := makeUITheme(false)
			a.scheme = a.set.theme(false)
			a.uiThemeBase = ui.LightTheme()
			a.uiThemeCached = th
			if appliedMode != lightMode || appliedLight != th {
				appliedMode, appliedLight, appliedDark = lightMode, th, nil
				c.SetTheme(th)
			}
		case darkMode:
			th := makeUITheme(true)
			a.scheme = a.set.theme(true)
			a.uiThemeBase = ui.DarkTheme()
			a.uiThemeCached = th
			if appliedMode != darkMode || appliedDark != th {
				appliedMode, appliedLight, appliedDark = darkMode, nil, th
				c.SetTheme(th)
			}
		default:
			lightTh, darkTh := makeUITheme(false), makeUITheme(true)
			if appliedMode != followSystem || appliedLight != lightTh || appliedDark != darkTh {
				appliedMode, appliedLight, appliedDark = followSystem, lightTh, darkTh
				if a.win == nil {
					if sysDark {
						c.SetTheme(darkTh)
					} else {
						c.SetTheme(lightTh)
					}
				}
				c.SetThemes(lightTh, darkTh)
			}
			dark := ui.Untrack(c.Theme).Dark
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
	}).
		// Refuse sidebar drags outside tree rows so they don't fall through to OnFileDrop.
		OnDrop[treeDrag](func(treeDrag, ui.Point) {}).
		OnDropOperation[treeDrag](func(treeDrag, transfer.Offer) transfer.Operation { return transfer.None })

	if mac {
		// MyGo leaves Option characters to text inputs before window shortcuts.
		root.OnKey(func(k ui.KeyEvent) bool {
			return !a.termFocused && k.Mods&ui.Alt != 0 && c.FocusTakesText() && a.optionShortcut(k.Mods, k.Key)
		})
	}

	root.Children(func() {
		a.titleBar()
		ui.Show(func() bool {
			a.layoutRev.Get()
			return a.side != noPanel
		}, func() {
			sp := ui.Split(a.sideBarW, func() { a.sideBar() }, func() { a.workspaceView() })
			sp.Gap(0)
			sp.Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		}, func() {
			a.workspaceView()
		})
		a.findInFilesBar()
		a.statusBar()
		a.draggedTab()
	})
	a.panelView()
	a.projectPickerView()
	a.tabSwitcherView()
	a.settingsView()
}

const (
	tabBarHeight = 36
	tabHeight    = 34
	tabMinW      = 148
	tabMaxW      = 240
	tabIcon      = 15
	tabBtnSize   = 26
	tabNavBtnW   = 24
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
	tabListIcon  = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 6.5 8 10l3.5-3.5"/></svg>`))
	tabCloseIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M4 4l8 8M4 12l8-8"/></svg>`))
)

const cardGap, cardRadius = 6, 8

// titleBand is the height of the band along the window's top that the
// window controls sit in, over the side bar and the top groups' tab bars;
// zero where the window has its own title bar, or in full screen.
func (a *app) uiTabBarHeight() float32 {
	return max(float32(tabBarHeight), a.uiFontSize(-1)+24)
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

func splitSigs(vals []float32) []*ui.Signal[float32] {
	sigs := make([]*ui.Signal[float32], len(vals))
	for i, v := range vals {
		sigs[i] = ui.NewSignal(v)
	}
	return sigs
}

// groupsView lays out the groups in rows and columns, with dividers that
// the user drags. The rows share the columns' dividers, as Sublime Text's
// grid does.
// swapOn is ui.DynamicOn that disposes the previous subtree before mounting
// the next, so shared stateful widgets (like editor.State) are not cleared by
// the outgoing branch's cleanup after the incoming branch mounts.
func swapOn[K comparable](key func() K, fn func(K)) {
	cur := ui.Untrack(key)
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
		root        *group
		comfortable bool
	}
	swapOn(func() layoutKey {
		a.layoutRev.Get()
		a.l.rev.Get()
		var root *group
		if len(a.groups) > 0 {
			root = a.groups[0]
		}
		return layoutKey{
			cols:        a.layout.cols,
			rows:        a.layout.rows,
			nGroups:     len(a.groups),
			root:        root,
			comfortable: a.comfortable(),
		}
	}, func(k layoutKey) {
		if len(a.cols) != k.cols-1 {
			a.cols = even(k.cols)
		}
		if len(a.rows) != k.rows-1 {
			a.rows = even(k.rows)
		}
		colSigs := splitSigs(a.cols)
		rowSigs := splitSigs(a.rows)
		for i, sig := range colSigs {
			idx := i
			ui.Watch(func() float32 { return sig.Get() }, func(v, _ float32) {
				if idx < len(a.cols) {
					a.cols[idx] = v
				}
			})
		}
		for i, sig := range rowSigs {
			idx := i
			ui.Watch(func() float32 { return sig.Get() }, func(v, _ float32) {
				if idx < len(a.rows) {
					a.rows[idx] = v
				}
			})
		}
		attrs := []style.Attr{style.Grow(1), style.Width(style.Fill), style.MinHeight(0)}
		if k.comfortable && k.nGroups > 1 {
			attrs = append(attrs, style.Padding(0, 0, cardGap/2, 0))
		}
		ui.Column().Style(attrs...).Children(func() {
			splits(rowSigs, true, k.comfortable, func(r int) {
				splits(colSigs, false, k.comfortable, func(col int) {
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
			sp.Gap(cardGap + 2)
		}
		sp.Style(style.Width(style.Fill), style.Height(style.Fill))
	}
	from(0)
}

func (a *app) groupView(gi int) {
	c := ui.Current()
	g := a.groups[gi]
	col := ui.Column().Key(key(g)).Ref(&g.el).Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0),
	).OnFileDrop(func(files []string) {
		a.focusGroup(gi)
		a.open(files)
	})
	col.Children(func() {
		ui.Show(func() bool {
			a.tabsRev.Get()
			a.layoutRev.Get()
			return a.docCount() > 0
		}, func() {
			a.tabBar(g, gi)
		})
		cardAttrs := []style.Attr{
			style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Overflow(style.Clip),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				a.tabsRev.Get()
				c.Theme()
				bg := a.scheme.bg
				if c.Vibrancy().Get() {
					bg = style.Transparent
				}
				if !a.comfortable() {
					return style.Background(bg)
				}
				rad := style.Radius(cardRadius)
				if g.active == 0 && len(g.docs) > 0 && g.scrollVal() <= 0.5 {
					rad = style.Radius(0, cardRadius, cardRadius, cardRadius)
				}
				return style.Of(style.Background(bg), rad)
			}),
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
		d.st.Theme = s.plainEditorTheme()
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
		type occKey struct {
			sel         editor.Selection
			nsel        int
			ver         uint64
			first, last int
			color       style.Color
		}
		readOcc := func() occKey {
			a.l.rev.Get()
			c.Theme()
			sels := d.st.Selections()
			var sel editor.Selection
			if len(sels) > 0 {
				sel = sels[0]
			}
			first, last := d.st.VisibleLines()
			return occKey{
				sel:   sel,
				nsel:  len(sels),
				ver:   d.st.Version(),
				first: first,
				last:  last,
				color: a.scheme.occurrenceColor(),
			}
		}
		ui.Watch(readOcc, func(occ, _ occKey) {
			a.syncSelectionHighlights(d, occ.sel, occ.nsel, occ.first, occ.last, occ.color)
		})
		occ := ui.Untrack(readOcc)
		a.syncSelectionHighlights(d, occ.sel, occ.nsel, occ.first, occ.last, occ.color)
	})
}

const tabListWidth = tabNavMargin + tabNavBtnW

func showNewTab(width float32, count int) bool {
	return count == 0 || width >= tabMinW+newTabSlotW+tabListWidth
}

// A narrow split keeps the tab list before reserving room for arrows.
func tabSpace(width float32, count int) (avail, room, over float32, overflow bool) {
	if width <= 0 {
		return 0, 0, 0, false
	}
	avail = width
	if showNewTab(width, count) {
		avail -= newTabSlotW
	}
	room = max(avail, 0)
	if count > 1 && float32(count)*tabMinW+2*cardRadius > avail {
		overflow = true
		room = max(avail-tabListWidth, 0)
		if avail >= tabNavWidth+tabMinW {
			room = avail - tabNavWidth
		}
		over = float32(count)*min(room, tabMinW) - room
	}
	return
}

type tabBarReactive struct {
	minWidth     *ui.Memo[style.Length]
	showIcon     *ui.Memo[bool]
	metaVer      *ui.Memo[uint64]
	dirtyVer     *ui.Memo[uint64]
	dirs         *ui.Memo[tabDirsSnap]
	groupFocused *ui.Memo[bool]
	scrollPast   *ui.Memo[bool]
	activeSel    *ui.Selector[*doc]
	firstSel     *ui.Selector[*doc]
	afterActive  *ui.Selector[*doc]
	draggedSel   *ui.Selector[*doc]
}

type tabDirsSnap struct {
	ver  uint64
	dirs map[*doc]string
}

type tabOverflowState struct {
	avail    float32
	room     float32
	over     float32
	overflow bool
}

func (a *app) tabBar(g *group, gi int) {
	c := ui.Current()
	var (
		prevDocs                            []*doc
		prevPaths                           []string
		prevSrcPaths                        []string
		prevCommits                         []*commitView
		prevSpecialNames                    []string
		prevDirty                           []bool
		prevLocale                          string
		cachedDirs                          map[*doc]string
		listVer, metaVer, dirsVer, dirtyVer uint64
	)
	ui.OnCleanup(func() {
		a.stopDragScroll(g)
		g.bar = ui.Rect{}
		g.shown = nil
		clear(prevDocs)
		prevDocs = nil
		clear(prevPaths)
		prevPaths = nil
		clear(prevSrcPaths)
		prevSrcPaths = nil
		clear(prevCommits)
		prevCommits = nil
		clear(prevSpecialNames)
		prevSpecialNames = nil
		prevDirty = nil
		cachedDirs = nil
		if len(g.docs) < 2 {
			g.tabDirs()
		}
	})
	row := ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Align(style.Stretch),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			a.layoutRev.Get()
			c.Theme()
			return style.Of(
				style.Height(a.uiTabBarHeight()),
				style.Background(a.shell().bg),
			)
		}),
	)
	row.Children(func() {
		// Pressing a tab leaves the keyboard in the editor, as in Sublime Text.
		bar := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Stretch)).KeepFocus()
		g.barEl = bar
		if g.scrollSig == nil {
			g.scrollSig = ui.NewSignal(g.scroll)
		}
		barSize := bar.Size()
		measureWidth := func(w float32) tabOverflowState {
			g.bar = bar.LayoutBounds()
			if w > 0 {
				g.bar.W = w
			}
			avail, room, over, overflow := tabSpace(g.bar.W, len(g.docs))
			return tabOverflowState{avail: avail, room: room, over: over, overflow: overflow}
		}
		measureBar := func() (avail, room, over float32, overflow bool) {
			ov := measureWidth(barSize.Get().Width)
			return ov.avail, ov.room, ov.over, ov.overflow
		}
		measureBarPeek := func() (avail, room, over float32, overflow bool) {
			ov := measureWidth(barSize.Peek().Width)
			return ov.avail, ov.room, ov.over, ov.overflow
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
			if v.sz.Width != prev.sz.Width {
				g.shown = nil
			}
			_, room, _, _ := measureBarPeek()
			a.scrollTabs(g, room)
			g.setScroll(g.scroll)
		})
		overflowMemo := ui.NewMemo(func() tabOverflowState {
			a.tabsRev.Get()
			return measureWidth(barSize.Get().Width)
		})
		scrollPast := ui.NewMemo(func() bool {
			return g.scrollVal() > 0.5
		})
		activeDoc := ui.NewMemo(func() *doc {
			a.tabsRev.Get()
			return g.current()
		})
		firstDoc := ui.NewMemo(func() *doc {
			a.tabsRev.Get()
			if len(g.docs) > 0 {
				return g.docs[0]
			}
			return nil
		})
		afterActiveDoc := ui.NewMemo(func() *doc {
			a.tabsRev.Get()
			if g.active >= 0 && g.active+1 < len(g.docs) {
				return g.docs[g.active+1]
			}
			return nil
		})
		draggedDoc := ui.NewMemo(func() *doc {
			a.dragRev.Get()
			t := a.drag
			if t != nil && t.on && !a.alone() {
				return t.d
			}
			return nil
		})
		groupFocused := ui.NewMemo(func() bool {
			a.tabsRev.Get()
			return gi == a.focus
		})
		minWidth := ui.NewMemo(func() style.Length {
			room := overflowMemo.Get().room
			if room <= 0 {
				return style.Px(tabMinW)
			}
			return style.Px(min(room, tabMinW))
		})
		showIcon := ui.NewMemo(func() bool {
			return minWidth.Get() >= 120
		})

		barVersions := ui.NewMemo(func() [4]uint64 {
			a.tabsRev.Get()
			a.l.rev.Get()
			docs := g.docs
			loc := i18n.Locale()
			listChanged := !slices.Equal(prevDocs, docs)
			metaChanged := listChanged || loc != prevLocale
			dirsChanged := listChanged
			dirtyChanged := listChanged
			if !listChanged {
				for i, d := range docs {
					if d.path != prevPaths[i] {
						metaChanged = true
						dirsChanged = true
					}
					srcPath := d.source().path
					if srcPath != prevSrcPaths[i] || d.commit != prevCommits[i] {
						metaChanged = true
					}
					if d.path == "" || d.cmp != nil || d.commit != nil || d.results != nil || d.md != nil {
						if d.name() != prevSpecialNames[i] {
							metaChanged = true
						}
					} else if prevSpecialNames[i] != "" {
						metaChanged = true
					}
					dirty := d.st != nil && d.dirty()
					if dirty != prevDirty[i] {
						dirtyChanged = true
					}
				}
			}
			if listChanged {
				listVer++
				prevDocs = slices.Clone(docs)
			}
			if metaChanged || dirtyChanged {
				n := len(docs)
				if len(prevPaths) != n {
					clear(prevPaths)
					prevPaths = make([]string, n)
					clear(prevSrcPaths)
					prevSrcPaths = make([]string, n)
					clear(prevCommits)
					prevCommits = make([]*commitView, n)
					clear(prevSpecialNames)
					prevSpecialNames = make([]string, n)
					prevDirty = make([]bool, n)
				}
				for i, d := range docs {
					prevPaths[i] = d.path
					prevSrcPaths[i] = d.source().path
					prevCommits[i] = d.commit
					if d.path == "" || d.cmp != nil || d.commit != nil || d.results != nil || d.md != nil {
						prevSpecialNames[i] = d.name()
					} else {
						prevSpecialNames[i] = ""
					}
					prevDirty[i] = d.st != nil && d.dirty()
				}
				prevLocale = loc
				if metaChanged {
					metaVer++
				}
				if dirtyChanged {
					dirtyVer++
				}
			}
			if dirsChanged {
				cachedDirs = g.tabDirs()
				dirsVer++
			}
			return [4]uint64{listVer, metaVer, dirsVer, dirtyVer}
		})
		listVerMemo := ui.NewMemo(func() uint64 { return barVersions.Get()[0] })
		metaVerMemo := ui.NewMemo(func() uint64 { return barVersions.Get()[1] })
		dirsVerMemo := ui.NewMemo(func() uint64 { return barVersions.Get()[2] })
		dirtyVerMemo := ui.NewMemo(func() uint64 { return barVersions.Get()[3] })
		dirsMemo := ui.NewMemoFunc(func() tabDirsSnap {
			return tabDirsSnap{ver: dirsVerMemo.Get(), dirs: cachedDirs}
		}, func(a, b tabDirsSnap) bool {
			return a.ver == b.ver
		})

		tr := &tabBarReactive{
			minWidth:     minWidth,
			showIcon:     showIcon,
			metaVer:      metaVerMemo,
			dirtyVer:     dirtyVerMemo,
			dirs:         dirsMemo,
			groupFocused: groupFocused,
			scrollPast:   scrollPast,
			activeSel:    ui.NewSelector(activeDoc),
			firstSel:     ui.NewSelector(firstDoc),
			afterActive:  ui.NewSelector(afterActiveDoc),
			draggedSel:   ui.NewSelector(draggedDoc),
		}

		bar.Children(func() {
			tabs := ui.Row().Style(
				style.Shrink(1), style.MinWidth(0), style.Align(style.End),
				style.Dynamic(func() style.Attr {
					ov := overflowMemo.Get()
					if ov.overflow || len(g.docs) == 1 && barSize.Get().Width < tabMinW+cardRadius {
						return style.Of(style.Overflow(style.ClipX), style.Padding(0))
					}
					padLeft := float32(cardRadius)
					if firstDoc.Get() != nil && activeDoc.Get() == firstDoc.Get() && !scrollPast.Get() {
						padLeft = 0
					}
					return style.Padding(0, cardRadius, 0, padLeft)
				}),
			).OnScroll(func(ev ui.ScrollEvent) bool {
				_, _, over, overflow := measureBarPeek()
				if !overflow || over <= 0 {
					return false
				}
				if g.wheel(ev, over) {
					g.setScroll(g.scroll)
					return true
				}
				return false
			})

			type tabMaskKey struct {
				active   bool
				canLeft  bool
				canRight bool
				room     float32
			}
			ui.Watch(func() tabMaskKey {
				ov := overflowMemo.Get()
				if !ov.overflow || ov.over <= 0 || ov.room <= 0 {
					return tabMaskKey{}
				}
				sc := g.scrollVal()
				return tabMaskKey{
					active:   true,
					canLeft:  sc > 0.5,
					canRight: sc < ov.over-0.5,
					room:     ov.room,
				}
			}, func(k, _ tabMaskKey) {
				if !k.active || (!k.canLeft && !k.canRight) {
					tabs.Mask()
					return
				}
				maskTabEdges(tabs, k.canLeft, k.canRight, k.room)
			})

			tabs.Children(func() {
				ui.Row().Style(
					style.Shrink(1), style.MinWidth(0), style.Align(style.End),
					style.X(func() float32 { return -g.scrollVal() }),
				).Children(func() {
					ui.For(func() []*doc {
						listVerMemo.Get()
						return prevDocs
					}, func(d *doc) any {
						return key(d)
					}, func(d *doc) {
						a.tab(g, gi, d, tr)
					})
				})
			})

			ui.Show(func() bool {
				listVerMemo.Get()
				return showNewTab(barSize.Get().Width, len(g.docs))
			}, func() { a.newTabButton(gi) })

			ui.Box().Style(style.Grow(1)).Label(locales.TabBar()).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
					a.focusGroup(gi)
					a.newFile()
				}
			})

			ui.Show(func() bool {
				ov := overflowMemo.Get()
				return ov.overflow && ov.over > 0
			}, func() {
				a.tabOverflowControls(g, overflowMemo, measureBar)
			})
		})
	})
}

func maskTabEdges(tabs ui.Element, canLeft, canRight bool, room float32) {
	if room <= 0 || (!canLeft && !canRight) {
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

func (a *app) tabOverflowControls(g *group, overflowMemo *ui.Memo[tabOverflowState], measureBar func() (avail, room, over float32, overflow bool)) {
	c := ui.Current()
	scrollBtn := func(icon *ui.SVG, label string, disabled func() bool, onClick func()) {
		btn := ui.ButtonBase().Style(
			style.Width(tabNavBtnW), style.Height(tabBtnSize), style.NoShrink(true),
			style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
			colorFadeAnim,
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Hover(style.Background(a.shell().hover))
			}),
		).Label(label).Tooltip(label).Disabled(disabled).OnClick(onClick)
		btn.Children(func() {
			ui.Icon(icon).Style(style.Width(13), style.Height(13), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				ch := a.shell()
				if disabled() {
					return ch.muted.Alpha(0.35)
				}
				return ch.sub
			}))
		})
	}
	ui.Row().Style(style.NoShrink(true), style.AlignSelf(style.Center), style.Align(style.Center), style.Margin(0, 0, 0, tabNavMargin), style.Gap(tabNavGap)).Children(func() {
		ui.Show(func() bool {
			return overflowMemo.Get().avail >= tabNavWidth+tabMinW
		}, func() {
			scrollBtn(tabLeftIcon, locales.TabScrollLeft(), func() bool {
				return g.scrollVal() <= 0.5
			}, func() {
				_, room, _, _ := measureBar()
				step := max(room-tabMinW, tabMinW)
				g.setScroll(max(g.scroll-step, 0))
			})
			scrollBtn(tabRightIcon, locales.TabScrollRight(), func() bool {
				over := overflowMemo.Get().over
				return g.scrollVal() >= over-0.5
			}, func() {
				_, room, over, _ := measureBar()
				step := max(room-tabMinW, tabMinW)
				g.setScroll(min(g.scroll+step, over))
			})
		})
		listBtn := ui.ButtonBase().Style(
			style.Width(tabNavBtnW), style.Height(tabBtnSize), style.NoShrink(true),
			style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
			colorFadeAnim,
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Hover(style.Background(a.shell().hover))
			}),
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
			ui.Icon(tabListIcon).Style(style.Width(13), style.Height(13), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().sub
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
		var cachedCycle []*doc
		cycleItems := ui.NewMemoFunc(func() []*doc {
			a.panelRev.Get()
			if !slices.Equal(cachedCycle, a.cycle) {
				cachedCycle = slices.Clone(a.cycle)
			}
			return cachedCycle
		}, slices.Equal)
		selectedDoc := ui.NewMemo(func() *doc {
			a.panelRev.Get()
			if a.cycleAt >= 0 && a.cycleAt < len(a.cycle) {
				return a.cycle[a.cycleAt]
			}
			return nil
		})
		isSelectedSel := ui.NewSelector(selectedDoc)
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
				var list *ui.ListElement[*doc, any]
				list = ui.List(cycleItems, func(d *doc) any {
					return key(d)
				}, func(d *doc, _ ui.ListRow) {
					isSelected := func() bool { return isSelectedSel.Is(d) }
					dirMemo := ui.NewMemo(func() string {
						a.tabsRev.Get()
						return a.tabDirLabel(d)
					})
					row := ui.Row().Style(
						style.Width(style.Fill), style.Height(style.Fill), style.Padding(0, 10), style.Gap(8), style.Radius(4), style.Align(style.Center),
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
					).Label(func() string {
						a.tabsRev.Get()
						return d.name()
					}).OnClick(func() {
						if idx := slices.Index(a.cycle, d); idx >= 0 {
							a.cycleAt = idx
							a.commitCycle()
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
							return dirMemo.Get() != ""
						}, func() {
							ui.Text(dirMemo).Style(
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
				}).RowStyle(style.Padding(0)).RowHeight(max(float32(30), a.set.uiFontSize()+16))
				rowH := ui.NewMemo(func() float32 {
					a.l.rev.Get()
					return max(float32(30), a.set.uiFontSize()+16)
				})
				list.Style(
					style.Width(style.Fill),
					style.Gap(2),
					style.Height(func() style.Length {
						n := len(cycleItems.Get())
						rh := rowH.Get()
						contentH := float32(n)*rh + float32(max(n-1, 0))*2
						maxH := min(float32(360), max(c.Size().Get().Height-120, 120))
						return style.Px(min(contentH, maxH))
					}),
				)
				ui.Watch(rowH.Get, func(h, _ float32) {
					list.RowHeight(h)
				})
				ui.Effect(func() {
					a.panelRev.Get()
					if a.cycleReveal && a.cycleAt >= 0 && a.cycleAt < len(a.cycle) {
						list.ScrollTo(a.cycleAt, 0)
						a.cycleReveal = false
					}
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
	w := min(room, tabMinW)
	over := float32(len(g.docs))*w - room
	// The first frame has not laid the bar out yet.
	if d := g.current(); (d != g.shown || g.active != g.at) && (room > 0 || d == nil) {
		g.shown, g.at = d, g.active
		x := float32(g.active) * w
		g.scroll = min(max(g.scroll, x+w-room), x)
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
		style.Width(tabBtnSize), style.Height(tabBtnSize), style.NoShrink(true),
		style.AlignSelf(style.Center), style.Margin(0, 0, 0, 4), style.Radius(5),
		style.Align(style.Center), style.Justify(style.Center),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut}, Position: true, Colors: true}),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Hover(style.Background(a.shell().hover))
		}),
	).Label(locales.MenuNewFile()).Tooltip(locales.MenuNewFile()).OnClick(func() {
		a.focusGroup(gi)
		a.newFile()
	})
	btn.Children(func() {
		ui.Icon(sidePlusIcon).Style(
			style.Width(16), style.Height(16),
			style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().sub
			}),
		)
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

func (a *app) tab(g *group, gi int, d *doc, tr *tabBarReactive) {
	c := ui.Current()
	hovered := ui.NewSignal(false)
	closeHovered := ui.NewSignal(false)
	isActive := func() bool { return tr.activeSel.Is(d) }
	isDragged := func() bool { return tr.draggedSel.Is(d) }
	dir := func() string { return tr.dirs.Get().dirs[d] }
	fgColor := func() style.Color {
		a.l.rev.Get()
		c.Theme()
		ch := a.shell()
		if isActive() && tr.groupFocused.Get() {
			return ch.text
		}
		return ch.sub
	}

	var row ui.Element
	row = ui.Row().Ref(&d.tabEl).Style(
		style.Align(style.Center), style.Gap(7), style.Padding(0, 8, 0, 13),
		style.Shrink(1), style.MinWidth(tr.minWidth.Get), style.MaxWidth(tabMaxW),
		style.Radius(cardRadius, cardRadius, 0, 0),
		tabMotionAnim,
		style.Height(func() style.Length {
			a.l.rev.Get()
			return style.Px(max(float32(tabHeight), a.uiTabBarHeight()-2))
		}),
		style.Opacity(func() float32 {
			if isDragged() {
				return 0
			}
			return 1
		}),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.shell()
			if isActive() {
				return style.Of(style.Background(a.scheme.bg), style.ZIndex(1))
			}
			if hovered.Get() {
				return style.Of(style.Background(ch.hover), style.ZIndex(0))
			}
			return style.Of(style.Background(style.Transparent), style.ZIndex(0))
		}),
	).Label(func() string {
		tr.metaVer.Get()
		return d.name()
	}).Tooltip(func() string {
		tr.metaVer.Get()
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

	row.DrawOver(func(p *ui.Painter, box ui.Rect) {
		if g.current() != d {
			return
		}
		if t := a.drag; t != nil && t.d == d && t.on && !a.alone() {
			return
		}
		col := a.scheme.bg
		r := float32(cardRadius)
		k := float32(0.55228475) * r // Cubic approximation of a quarter circle.
		y := box.Y + box.H
		if len(g.docs) > 0 && (g.docs[0] != d || g.scroll > 0.5) {
			x := box.X
			var lp ui.Path
			lp.MoveTo(x, y-r)
			lp.CubeTo(x, y-r+k, x-r+k, y, x-r, y)
			lp.LineTo(x, y)
			lp.Close()
			p.FillPath(&lp, col)
		}
		x := box.X + box.W
		var rp ui.Path
		rp.MoveTo(x, y-r)
		rp.LineTo(x, y)
		rp.LineTo(x+r, y)
		rp.CubeTo(x+r-k, y, x, y-r+k, x, y-r)
		rp.Close()
		p.FillPath(&rp, col)
	})

	type tabCurveKey struct {
		draw      bool
		leftCurve bool
		bg        style.Color
	}
	ui.Watch(func() tabCurveKey {
		if !isActive() || isDragged() {
			return tabCurveKey{}
		}
		a.l.rev.Get()
		c.Theme()
		left := !tr.firstSel.Is(d) || tr.scrollPast.Get()
		return tabCurveKey{draw: true, leftCurve: left, bg: a.scheme.bg}
	}, func(_, _ tabCurveKey) {
		row.Repaint()
	})

	row.Children(func() {
		ui.Show(func() bool {
			return !tr.firstSel.Is(d) && !tr.activeSel.Is(d) && !tr.afterActive.Is(d) && !hovered.Get()
		}, func() {
			ui.Box().Style(
				style.Position(style.Absolute), style.Left(0), style.Top(10),
				style.Width(1), style.Height(14),
				style.Background(func() style.Color {
					a.l.rev.Get()
					c.Theme()
					return a.shell().line
				}),
			).PassThrough(true)
		})
		ui.Show(tr.showIcon, func() {
			a.tabIconWith(d, tr.metaVer.Get, fgColor)
		})
		a.tabTitleStyledWith(d, tr.metaVer.Get, dir, fgColor, isActive)
		btn := ui.Box().Style(
			style.Width(18), style.Height(18), style.Radius(4), style.NoShrink(true),
			style.MarginLeft(style.AutoMargin),
			style.Align(style.Center), style.Justify(style.Center),
			colorFadeAnim,
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Hover(style.Background(a.shell().hover))
			}),
		).Label(func() string {
			tr.metaVer.Get()
			return locales.TabClose(d.name())
		}).OnHover(func(in bool) {
			closeHovered.Set(in)
		}).OnClick(func() {
			a.closeDoc(d)
		})
		btn.Children(func() {
			showDot := func() bool {
				tr.dirtyVer.Get()
				d.rev.Get()
				if d.st != nil {
					d.st.Version()
				}
				return d.dirty() && !hovered.Get() && !closeHovered.Get()
			}
			ui.Show(showDot, func() {
				ui.Box().Style(
					style.Width(7), style.Height(7), style.Radius(4),
					style.Background(func() style.Color {
						a.l.rev.Get()
						c.Theme()
						return a.shell().active
					}),
				)
			}, func() {
				ui.Icon(tabCloseIcon).Style(
					style.Width(12), style.Height(12),
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						ch := a.shell()
						col := ch.muted
						if closeHovered.Get() {
							col = ch.text
						}
						op := float32(0)
						if isActive() || hovered.Get() || closeHovered.Get() {
							op = 1
						}
						return style.Of(style.TextColor(col), style.Opacity(op))
					}),
				)
			})
		})
	})
}

func (a *app) tabTitle(d *doc, dir func() string, fg func() style.Color) {
	a.tabTitleStyledWith(d, a.tabsRev.Get, dir, fg, func() bool { return false })
}

func (a *app) tabTitleStyledWith(d *doc, rev func() uint64, dir func() string, fg func() style.Color, bold func() bool) {
	c := ui.Current()
	ui.Text(func() string {
		rev()
		return d.name()
	}).Style(
		style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			w := style.Regular
			if bold() {
				w = style.Semibold
			}
			return style.Of(style.FontSize(a.uiFontSize(-0.5)), style.FontWeight(w), style.TextColor(fg()))
		}),
	)
	ui.Show(func() bool { return dir() != "" }, func() {
		ui.Text(dir).Style(
			style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fg().Alpha(0.6)))
			}),
		)
	})
}

func (a *app) tabIcon(d *doc, fg func() style.Color) {
	a.tabIconWith(d, a.tabsRev.Get, fg)
}

func (a *app) tabIconWith(d *doc, rev func() uint64, fg func() style.Color) {
	c := ui.Current()
	ui.DynamicOn(func() rowIcon {
		a.l.rev.Get()
		rev()
		c.Theme()
		if d.commit != nil {
			return rowIcon{svg: commitIcon}
		}
		return a.fileIcon(d.source().path)
	}, func(ic rowIcon) {
		if ic.dual != nil && ic.color.A > 0 {
			ui.Image(ic.dual).Style(style.Width(tabIcon), style.Height(tabIcon), style.NoShrink(true), style.TextColor(ic.color))
			return
		}
		var colorAttr style.Attr
		if ic.color != (style.Color{}) {
			colorAttr = style.TextColor(ic.color)
		} else {
			colorAttr = style.TextColor(fg)
		}
		if ic.svg != nil {
			ui.Icon(ic.svg).Style(style.Width(tabIcon), style.Height(tabIcon), style.NoShrink(true), colorAttr)
			return
		}
		ui.Box().Style(style.Width(tabIcon), style.Height(tabIcon), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Text(ic.char).Style(style.Font(ic.font), style.FontSize(tabIcon*ic.scale), colorAttr, style.SingleLine(true))
		})
	})
}

func (a *app) statusBar() {
	c := ui.Current()
	type posState struct {
		single string
		line   string
		col    string
	}
	posMemo := ui.NewMemo(func() posState {
		a.tabsRev.Get()
		a.statusRev.Get()
		a.l.rev.Get()
		d := a.current()
		if d == nil {
			return posState{}
		}
		d.rev.Get()
		if d.img != nil {
			w, h := d.img.Size()
			return posState{single: fmt.Sprintf("%d × %d", w, h)}
		}
		if d.kind != textDoc {
			return posState{}
		}
		st := d.st
		sels := st.Selections()
		if n := len(sels); n > 1 {
			return posState{single: locales.StatusSelections(n)}
		}
		pos := st.CursorPos()
		ver := st.Version()
		loc := i18n.Locale()
		if a.posLineText == "" || a.posDoc != d || a.posVer != ver || a.posLine != pos.Line+1 || a.posByteCol != pos.Col {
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
			a.posLineText = locales.StatusLine(a.posLine)
			a.posColText = locales.StatusColumn(a.posCol)
		} else if a.posLocale != loc {
			a.posLocale = loc
			a.posLineText = locales.StatusLine(a.posLine)
			a.posColText = locales.StatusColumn(a.posCol)
		}
		return posState{line: a.posLineText, col: a.posColText}
	})
	selMemo := ui.NewMemo(func() string {
		a.tabsRev.Get()
		a.statusRev.Get()
		a.l.rev.Get()
		d := a.current()
		if d == nil || d.kind != textDoc || d.img != nil {
			return ""
		}
		st := d.st
		sels := st.Selections()
		st.Version()
		return d.selectionStatus(st, sels)
	})
	subTextStyle := style.Dynamic(func() style.Attr {
		a.l.rev.Get()
		c.Theme()
		return style.Of(style.FontSize(a.uiFontSize(-1)), style.FontFeatures("tnum"), style.TextColor(a.shell().sub))
	})

	ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 10, 0, 0), style.Gap(2), style.Align(style.Center),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			small := a.uiFontSize(-1)
			return style.Of(style.Height(max(float32(30), small+18)), style.Background(a.shell().bg))
		}),
	).Children(func() {
		ui.Row().Style(
			style.NoShrink(true), style.Align(style.Center), style.Padding(0, 0, 0, 10),
			style.Dynamic(func() style.Attr {
				a.layoutRev.Get()
				w := c.Size().Get().Width
				a.l.rev.Get()
				if a.side != noPanel && w >= 700 && w-a.sideBarW.Get() >= 38*a.uiFontSize(-1) {
					return style.Width(max(a.sideBarW.Get(), 96))
				}
				return style.Margin(0, 8, 0, 0)
			}),
		).Children(func() {
			a.panelButtons()
		})

		ui.Row().Style(style.Align(style.Center), style.Padding(0, 0, 0, 8), style.Gap(6), style.Shrink(1), style.MinWidth(0), style.Overflow(style.ClipX)).Children(func() {
			ui.Show(func() bool { return posMemo.Get().line != "" }, func() {
				ui.Text(func() string { return posMemo.Get().line }).Style(subTextStyle, style.SingleLine(true), style.NoShrink(true))
				ui.Box().Style(
					style.Width(1), style.Height(10), style.Margin(0, 2), style.NoShrink(true),
					style.Background(func() style.Color {
						a.l.rev.Get()
						c.Theme()
						return a.shell().line
					}),
				)
				ui.Text(func() string { return posMemo.Get().col }).Style(subTextStyle, style.SingleLine(true), style.NoShrink(true))
			}, func() {
				ui.Show(func() bool { return posMemo.Get().single != "" }, func() {
					ui.Text(func() string { return posMemo.Get().single }).Style(subTextStyle, style.SingleLine(true), style.NoShrink(true))
				})
			})
			ui.Show(func() bool { return selMemo.Get() != "" }, func() {
				ui.Text(selMemo).Tooltip(selMemo).Style(subTextStyle, style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"), style.Margin(0, 0, 0, 4))
			})
			ui.Show(a.chordSig, func() {
				ui.Text(shortcutText(ui.Cmd, ui.KeyK)+"…").Style(
					style.SingleLine(true), style.NoShrink(true), style.Margin(0, 0, 0, 4),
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
				}).Style(subTextStyle, style.SingleLine(true), style.NoShrink(true), style.Margin(0, 0, 0, 4))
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
					return a.shell().sub
				}
				ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.Gap(5), style.Align(style.Center), style.Margin(0, 0, 0, 4)).Children(func() {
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
		})

		ui.Box().Style(style.Grow(1), style.MinWidth(4))

		type statusRightMode int
		const (
			statusRightNone statusRightMode = iota
			statusRightDiff
			statusRightText
		)
		ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(2)).Children(func() {
			ui.DynamicOn(func() statusRightMode {
				a.tabsRev.Get()
				d := a.current()
				switch {
				case d == nil:
					return statusRightNone
				case d.cmp != nil:
					return statusRightDiff
				case d.kind == textDoc:
					return statusRightText
				default:
					return statusRightNone
				}
			}, func(mode statusRightMode) {
				switch mode {
				case statusRightDiff:
					diffName := func(l editor.DiffLayout) string {
						if l == editor.DiffUnified {
							return locales.CompareUnified()
						}
						return locales.CompareSideBySide()
					}
					diffText := ui.NewMemo(func() string {
						a.tabsRev.Get()
						a.statusRev.Get()
						a.l.rev.Get()
						if d := a.current(); d != nil && d.cmp != nil {
							return diffName(d.cmp.diff.Layout)
						}
						return ""
					})
					a.statusMenuReactive(diffText.Get, func() string {
						return locales.StatusDiffLayout(diffText.Get())
					}, func(m *ui.Menu) {
						d := a.current()
						if d == nil || d.cmp == nil {
							return
						}
						df := &d.cmp.diff
						for _, l := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
							layoutOpt := l
							m.Item(diffName(layoutOpt)).Checked(layoutOpt == df.Layout).OnClick(func() {
								df.Layout = layoutOpt
								df.Refresh()
								a.touchStatus()
							})
						}
					})
				case statusRightText:
					type textStatusInfo struct {
						enc, encLabel    string
						eol, eolLabel    string
						indent           string
						syntax, synLabel string
					}
					info := ui.NewMemo(func() textStatusInfo {
						a.tabsRev.Get()
						a.statusRev.Get()
						a.l.rev.Get()
						d := a.current()
						if d == nil || d.cmp != nil || d.kind != textDoc {
							return textStatusInfo{}
						}
						d.rev.Get()
						tx := locales.In(i18n.Locale())
						enc := d.encoding().title(tx)
						eol := endingName(d.lineEnding())
						size, spaces := a.indentOf(d)
						indent := locales.StatusTabSize(size)
						if spaces {
							indent = locales.StatusSpaces(size)
						}
						syn := syntaxName(d.st.Buffer.Language())
						return textStatusInfo{
							enc:      enc,
							encLabel: locales.StatusEncoding(enc),
							eol:      eol,
							eolLabel: locales.CmdLineEndings(eol),
							indent:   indent,
							syntax:   syn,
							synLabel: locales.StatusSyntax(syn),
						}
					})
					ui.Show(func() bool {
						a.l.rev.Get()
						return c.Size().Get().Width >= max(560, 44*a.uiFontSize(-1))
					}, func() {
						a.statusMenuReactive(
							func() string { return info.Get().enc },
							func() string { return info.Get().encLabel },
							func(m *ui.Menu) {
								d := a.current()
								if d == nil {
									return
								}
								tx := locales.In(i18n.Locale())
								m.Submenu(locales.MenuReopenWithEncoding(), func(m *ui.Menu) {
									for _, e := range encodings {
										m.Item(e.title(tx)).OnClick(func() { a.run(e.reopenID()) })
									}
								}).Disabled(!reopenable(d))
								m.Submenu(locales.MenuSaveWithEncoding(), func(m *ui.Menu) {
									for _, e := range encodings {
										m.Item(e.title(tx)).OnClick(func() { a.run(e.saveID()) })
									}
								})
							},
						).Style(style.Shrink(1), style.MinWidth(0))
						a.statusMenuReactive(
							func() string { return info.Get().eol },
							func() string { return info.Get().eolLabel },
							func(m *ui.Menu) {
								d := a.current()
								if d == nil {
									return
								}
								cur := d.lineEnding()
								for _, e := range lineEndings {
									m.Item(e.label(locales.In(i18n.Locale()))).Checked(e.text == cur).OnClick(func() {
										a.run(e.id())
									})
								}
							},
						)
						ui.Box().Style(
							style.Width(1), style.Height(12), style.Margin(0, 4), style.NoShrink(true),
							style.Background(func() style.Color {
								a.l.rev.Get()
								c.Theme()
								return a.shell().line
							}),
						)
					})
					a.statusMenuReactive(
						func() string { return info.Get().indent },
						func() string { return info.Get().indent },
						func(m *ui.Menu) {
							d := a.current()
							if d == nil {
								return
							}
							size, spaces := a.indentOf(d)
							m.Item(locales.MenuIndentUsingSpaces()).Checked(spaces).OnClick(func() {
								a.run("toggle_setting translate_tabs_to_spaces")
							})
							m.Separator()
							for n := 1; n <= 8; n++ {
								m.Item(locales.MenuTabWidth(n)).Checked(n == size).OnClick(func() {
									a.run(tabWidth(n))
								})
							}
							m.Separator()
							m.Item(locales.MenuGuessIndentation()).OnClick(func() {
								a.run("detect_indentation")
							})
							m.Separator()
							m.Item(locales.MenuConvertToSpaces()).OnClick(func() {
								a.run("expand_tabs")
							})
							m.Item(locales.MenuConvertToTabs()).OnClick(func() {
								a.run("unexpand_tabs")
							})
						},
					)
					a.statusMenuReactive(
						func() string { return info.Get().syntax },
						func() string { return info.Get().synLabel },
						func(m *ui.Menu) {
							d := a.current()
							if d == nil {
								return
							}
							lang := d.st.Buffer.Language()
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
						},
					)
				}
			})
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
	return a.statusMenuReactive(func() string { return text }, func() string { return label }, menu)
}

func (a *app) statusMenuReactive(text, label func() string, menu func(m *ui.Menu)) ui.Element {
	c := ui.Current()
	btn := ui.ButtonBase().Style(
		style.Radius(5), style.NoShrink(true),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			padX := float32(8)
			if c.Size().Get().Width < 700 {
				padX = 5
			}
			return style.Of(
				style.Padding(0, padX),
				style.Height(max(float32(22), a.uiFontSize(-1)+10)),
				style.Hover(style.Background(a.shell().hover)),
			)
		}),
	).Label(label).Menu(menu)
	btn.Children(func() {
		ui.Text(text).Style(
			style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.FontFeatures("tnum"),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.shell().sub))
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

func selectionRunes(snap editor.Snapshot, start, end int) (chars int) {
	snap.Chunks(start, end, func(chunk string) bool {
		chars += utf8.RuneCountInString(chunk)
		return true
	})
	return chars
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
		chars += selectionRunes(snap, a, z)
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

func (d *doc) adjustSelectionCounts(st *editor.State, sels []editor.Selection) bool {
	if len(d.selStatSels) != 1 || len(sels) != 1 {
		return false
	}
	prev, sel := d.selStatSels[0], sels[0]
	start, end := sel.Start(), sel.End()
	var a, z, split int
	switch {
	case prev.Start() == start:
		a, z = min(prev.End(), end), max(prev.End(), end)
		split = a
	case prev.End() == end:
		a, z = min(prev.Start(), start), max(prev.Start(), start)
		split = z
	default:
		return false
	}
	if z-a >= end-start {
		return false
	}

	snap := st.Buffer.Snapshot()
	// Counts only add up if the shared text and the changed span meet at a rune boundary.
	aligned := true
	snap.Chunks(split, split+1, func(chunk string) bool {
		aligned = utf8.RuneStart(chunk[0])
		return false
	})
	if !aligned {
		return false
	}
	delta := selectionRunes(snap, a, z)
	if end-start < prev.End()-prev.Start() {
		delta = -delta
	}
	d.selStatChars += delta
	d.selStatLines = snap.LineOf(end-1) - snap.LineOf(start) + 1
	return true
}

func (d *doc) selectionStatus(st *editor.State, sels []editor.Selection) string {
	if len(sels) == 0 || (len(sels) == 1 && sels[0].Anchor == sels[0].Head) {
		d.selStatValid = false
		return ""
	}
	ver := st.Buffer.Version()
	loc := i18n.Locale()
	sameVersion := d.selStatValid && d.selStatVer == ver
	if !sameVersion || !slices.Equal(d.selStatSels, sels) {
		if !sameVersion || !d.adjustSelectionCounts(st, sels) {
			d.selStatChars, d.selStatLines = selectionCounts(st, sels)
		}
		d.selStatVer = ver
		d.selStatSels = append(d.selStatSels[:0], sels...)
		d.selStatValid = true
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
