package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

const (
	defaultTerminalSplit = 68
	termHeaderHeight     = 30
	termTabMinW          = 84
	termTabMaxW          = 180
)

type termSearchStatus struct {
	Text      string
	Selected  int
	Total     int
	Searching bool
}

type termSessionOpts struct {
	dir      string
	scheme   *scheme
	set      *settings
	onKey    func(ui.Modifiers, ui.Key) bool
	onTitle  func(title string)
	onExit   func(code int)
	onSearch func(s termSearchStatus)
	onZoom   func(steps int, reset bool) bool
	openLink func(link string) bool
}

type termSession interface {
	view() ui.Element
	syncAppearance(s *scheme, set *settings)
	dir() string
	clearScreen() bool
	search(query string)
	searchNext()
	searchPrev()
	endSearch()
	close() error
}

type termTab struct {
	keyAny   any
	el       ui.Element
	tabEl    ui.Element
	sess     termSession
	title    string
	titleSig *ui.Signal[string]
	initDir  string
	closed   bool

	closedFlag   atomic.Bool
	titleMu      sync.Mutex
	pendingTitle string
	titleHasSeen bool
	titleQueued  bool
}

func (t *termTab) currentTitle() string {
	t.titleMu.Lock()
	has := t.titleHasSeen
	p := t.pendingTitle
	t.titleMu.Unlock()
	if has {
		return p
	}
	return t.title
}

func (t *termTab) name() string {
	if s := strings.TrimSpace(t.currentTitle()); s != "" {
		return s
	}
	if t.initDir != "" {
		if base := filepath.Base(t.initDir); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return locales.TerminalDefaultTitle()
}

type terminalDock struct {
	open      bool
	openFlag  atomic.Bool
	zoomed    bool
	tabs      []*termTab
	active    int
	wantFocus bool
	panelEl   ui.Element

	findOpen      bool
	findQuery     string
	findQuerySig  *ui.Signal[string]
	findFocus     bool
	findStatus    termSearchStatus
	findStatusSig *ui.Signal[termSearchStatus]
	findEl        *ui.TextInputElement

	newSession func(termSessionOpts) (termSession, error)
	postUpdate func(func())
}

var (
	terminalIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">
		<rect x="1.75" y="2.75" width="12.5" height="10.5" rx="2" />
		<path d="M4.75 6.25 7.25 8.25 4.75 10.25M8.75 10.25h2.5" />
	</g>
</svg>`))
	termZoomIcon    = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 10 8 5.5 12.5 10"/></svg>`))
	termRestoreIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 6 8 10.5 12.5 6"/></svg>`))
)

func realTerminal(caption func(locales.Messages) string) func(locales.Messages) string {
	if !terminalSupported {
		return nil
	}
	return caption
}

func isTerminalCommand(id string) bool {
	switch id {
	case "toggle_terminal", "toggle_bottom_dock", "new_terminal", "close_terminal",
		"clear_terminal", "toggle_terminal_zoom", "next_terminal", "prev_terminal",
		"find_in_terminal":
		return true
	}
	return false
}

func (d *terminalDock) current() *termTab {
	if d.active < 0 || d.active >= len(d.tabs) {
		return nil
	}
	return d.tabs[d.active]
}

func (d *terminalDock) viewFocused() bool {
	if !d.open {
		return false
	}
	t := d.current()
	return t != nil && t.el.Focused()
}

func (d *terminalDock) panelFocused() bool {
	return d.open && d.panelEl.FocusWithin()
}

func (a *app) terminalDir() string {
	activePath := docFilePath(a.current())
	if len(a.proj.folders) > 0 {
		if activePath != "" {
			best := ""
			for _, f := range a.proj.folders {
				if within(activePath, f) && len(f) > len(best) && isExistingDir(f) {
					best = f
				}
			}
			if best != "" {
				return best
			}
		}
		for _, f := range a.proj.folders {
			if isExistingDir(f) {
				return f
			}
		}
	}
	if activePath != "" {
		if fi, err := os.Stat(activePath); err == nil && !fi.IsDir() {
			if dir := filepath.Dir(activePath); isExistingDir(dir) {
				return dir
			}
		}
	}
	return defaultTerminalDir()
}

func docFilePath(d *doc) string {
	if d == nil {
		return ""
	}
	if d.path != "" {
		return d.path
	}
	if d.cmp != nil && d.cmp.src != nil && d.cmp.src.path != "" {
		return d.cmp.src.path
	}
	if d.md != nil && d.md.src != nil && d.md.src.path != "" {
		return d.md.src.path
	}
	return ""
}

func defaultTerminalDir() string {
	if home, err := os.UserHomeDir(); err == nil && isExistingDir(home) {
		return home
	}
	return ""
}

func isExistingDir(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func (a *app) toggleTerminal() {
	if !terminalSupported && a.term.newSession == nil {
		return
	}
	if !a.term.open {
		a.showTerminal()
		return
	}
	if !a.termPanelFocused {
		a.focusTerminal()
		return
	}
	a.hideTerminal()
}

func (a *app) toggleBottomDock() {
	if !terminalSupported && a.term.newSession == nil {
		return
	}
	if a.term.open {
		a.hideTerminal()
		return
	}
	a.showTerminal()
}

func (a *app) setTerminalOpen(open bool) {
	a.term.open = open
	a.term.openFlag.Store(open)
}

func (a *app) flushTerminalTitle(tab *termTab) {
	tab.titleMu.Lock()
	has := tab.titleHasSeen
	next := tab.pendingTitle
	tab.titleQueued = false
	tab.titleMu.Unlock()
	if tab.closed || !has {
		return
	}
	if next != tab.title {
		tab.title = next
	}
	if a.term.open && tab.titleSig != nil {
		tab.titleSig.Set(tab.title)
	}
}

func (a *app) setTerminalFindStatus(s termSearchStatus) {
	a.term.findStatus = s
	if a.term.findStatusSig != nil {
		a.term.findStatusSig.Set(s)
	}
}

func (a *app) showTerminal() {
	if !terminalSupported && a.term.newSession == nil {
		return
	}
	if len(a.term.tabs) == 0 {
		if a.openTerminalInDir(a.terminalDir()) == nil {
			return
		}
		return
	}
	a.setTerminalOpen(true)
	for _, tab := range a.term.tabs {
		a.flushTerminalTitle(tab)
	}
	a.focusTerminal()
	a.touchLayout()
}

func (a *app) hideTerminal() {
	a.endTerminalFind(false)
	a.setTerminalOpen(false)
	a.term.wantFocus = false
	a.touchLayout()
	a.touchTerm()
	a.focusGroup(a.focus)
}

func (a *app) focusTerminal() {
	if !a.term.open || len(a.term.tabs) == 0 {
		return
	}
	a.setFocused(place{})
	a.term.wantFocus = true
	a.touchTerm()
}

func (a *app) newTerminal() {
	a.openTerminalInDir(a.terminalDir())
}

func (a *app) openTerminalInDir(dir string) *termTab {
	if !terminalSupported && a.term.newSession == nil {
		return nil
	}
	if dir == "" {
		dir = defaultTerminalDir()
	}
	makeSess := a.term.newSession
	if makeSess == nil {
		makeSess = newNativeTermSession
	}
	tab := &termTab{
		keyAny:   termTabElemKey(nextElemID.Add(1)),
		titleSig: ui.NewSignal(""),
		initDir:  dir,
	}
	win := a.win
	post := a.term.postUpdate
	if post == nil {
		if win != nil {
			post = win.Update
		} else if a.ctx != nil {
			post = a.ctx.Post
		}
	}
	sess, err := makeSess(termSessionOpts{
		dir:    dir,
		scheme: a.scheme,
		set:    a.set,
		onKey:  a.optionShortcut,
		onTitle: func(title string) {
			if tab.closedFlag.Load() {
				return
			}
			tab.titleMu.Lock()
			if tab.titleHasSeen && title == tab.pendingTitle {
				tab.titleMu.Unlock()
				return
			}
			tab.pendingTitle = title
			tab.titleHasSeen = true
			if !a.term.openFlag.Load() || post == nil || tab.titleQueued {
				tab.titleMu.Unlock()
				return
			}
			tab.titleQueued = true
			tab.titleMu.Unlock()
			post(func() {
				a.flushTerminalTitle(tab)
			})
		},
		onExit: func(int) {
			if win == nil {
				return
			}
			win.Update(func() {
				a.closeTerminalTab(tab)
			})
		},
		onSearch: func(s termSearchStatus) {
			if a.term.current() == tab {
				a.setTerminalFindStatus(s)
			}
		},
		onZoom: func(steps int, reset bool) bool {
			if reset {
				a.setTerminalFontSize(defaultTerminalFontSize)
				return true
			}
			if steps != 0 {
				a.setTerminalFontSize(a.set.terminalFontSize() + float32(steps))
				return true
			}
			return false
		},
		openLink: func(link string) bool {
			return a.openTerminalLink(tab, link)
		},
	})
	if err != nil {
		a.notifyError(locales.TerminalStartFailed(err.Error()))
		return nil
	}
	tab.sess = sess
	a.term.tabs = append(a.term.tabs, tab)
	a.term.active = len(a.term.tabs) - 1
	a.setTerminalOpen(true)
	a.flushTerminalTitle(tab)
	a.endTerminalFind(false)
	a.focusTerminal()
	a.touchLayout()
	a.touchTerm()
	return tab
}

func (a *app) selectTerminal(i int) {
	n := len(a.term.tabs)
	if n == 0 {
		return
	}
	i = ((i % n) + n) % n
	if i != a.term.active {
		a.endTerminalFind(false)
		a.term.active = i
	}
	a.focusTerminal()
	a.touchTerm()
}

func (a *app) stepTerminal(delta int) {
	if len(a.term.tabs) < 2 {
		return
	}
	a.selectTerminal(a.term.active + delta)
}

func (a *app) closeTerminal() {
	if t := a.term.current(); t != nil {
		a.closeTerminalTab(t)
	}
}

func (a *app) closeTerminalTab(tab *termTab) {
	i := slices.Index(a.term.tabs, tab)
	if i < 0 {
		return
	}
	if tab == a.term.current() {
		a.endTerminalFind(false)
	}
	tab.closed = true
	tab.closedFlag.Store(true)
	if tab.sess != nil {
		_ = tab.sess.close()
	}
	a.term.tabs = slices.Delete(a.term.tabs, i, i+1)
	if len(a.term.tabs) == 0 {
		a.term.active = -1
		a.setTerminalOpen(false)
		a.term.zoomed = false
		a.term.wantFocus = false
		a.touchLayout()
		a.touchTerm()
		a.focusGroup(a.focus)
		return
	}
	if i < a.term.active || a.term.active >= len(a.term.tabs) {
		a.term.active = max(a.term.active-1, 0)
	}
	if a.term.open {
		a.focusTerminal()
	}
	a.touchTerm()
}

func (a *app) clearTerminal() {
	if t := a.term.current(); t != nil && t.sess != nil {
		t.sess.clearScreen()
	}
}

func (a *app) toggleTerminalZoom() {
	if !a.term.open {
		if len(a.term.tabs) == 0 {
			return
		}
		a.showTerminal()
	}
	a.term.zoomed = !a.term.zoomed
	a.focusTerminal()
	a.touchLayout()
	a.touchTerm()
}

func (a *app) closeAllTerminals() {
	for _, tab := range a.term.tabs {
		tab.closed = true
		tab.closedFlag.Store(true)
		if tab.sess != nil {
			_ = tab.sess.close()
		}
	}
	a.term.tabs = nil
	a.term.active = -1
	a.setTerminalOpen(false)
	a.term.zoomed = false
	a.term.findOpen = false
	a.term.wantFocus = false
	a.touchLayout()
	a.touchTerm()
}

func (a *app) showTerminalFind() {
	if !a.term.open || a.term.current() == nil {
		return
	}
	a.term.findOpen = true
	a.term.findFocus = true
	if a.term.findQuerySig != nil {
		a.term.findQuerySig.Set(a.term.findQuery)
	}
	a.setFocused(place{})
	if a.term.findQuery != "" {
		a.term.current().sess.search(a.term.findQuery)
	}
	a.touchTerm()
}

func (a *app) endTerminalFind(refocus bool) {
	if !a.term.findOpen {
		return
	}
	a.term.findOpen = false
	a.term.findFocus = false
	a.setTerminalFindStatus(termSearchStatus{})
	if t := a.term.current(); t != nil && t.sess != nil {
		t.sess.endSearch()
	}
	if refocus {
		a.focusTerminal()
	}
	a.touchTerm()
}

func (a *app) terminalFindNext() {
	if t := a.term.current(); t != nil && t.sess != nil && a.term.findQuery != "" {
		t.sess.searchNext()
	}
}

func (a *app) terminalFindPrev() {
	if t := a.term.current(); t != nil && t.sess != nil && a.term.findQuery != "" {
		t.sess.searchPrev()
	}
}

func (a *app) openTerminalLink(tab *termTab, link string) bool {
	if link == "" {
		return false
	}
	lower := strings.ToLower(link)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return false
	}
	baseDir := ""
	if tab != nil {
		if tab.sess != nil {
			baseDir = tab.sess.dir()
		}
		if baseDir == "" {
			baseDir = tab.initDir
		}
	}
	if baseDir == "" && len(a.proj.folders) > 0 {
		baseDir = a.proj.folders[0]
	}
	resolved, line, col, ok := resolveTerminalLink(link, baseDir)
	if !ok {
		return false
	}
	a.open([]string{resolved})
	if line > 0 {
		if d := a.docAt(resolved); d != nil {
			goToPos(d, line, col)
		}
	}
	return true
}

func resolveTerminalLink(link, baseDir string) (path string, line, col int, ok bool) {
	raw := strings.TrimSpace(link)
	if raw == "" {
		return "", 0, 0, false
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
		}
	}
	arg := parseOpenArg(raw)
	p := arg.path
	if !filepath.IsAbs(p) && baseDir != "" {
		p = filepath.Join(baseDir, p)
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", 0, 0, false
	}
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return "", 0, 0, false
	}
	return p, arg.line, arg.col, true
}

func (a *app) workspaceView() {
	ui.Column().Style(
		style.Grow(1), style.Width(style.Fill), style.MinWidth(0), style.MinHeight(0),
		style.Dynamic(func() style.Attr {
			a.layoutRev.Get()
			a.l.rev.Get()
			if !a.comfortable() {
				return style.Padding(0)
			}
			left := float32(0)
			if a.side == noPanel {
				left = sideBarInset
			}
			return style.Padding(0, sideBarInset, 0, left)
		}),
	).Children(func() {
		type wsMode struct {
			open, zoomed, comfortable bool
		}
		swapOn(func() wsMode {
			a.layoutRev.Get()
			a.l.rev.Get()
			return wsMode{open: a.term.open, zoomed: a.term.zoomed, comfortable: a.comfortable()}
		}, func(m wsMode) {
			if !m.open {
				a.groupsView()
				return
			}
			if m.zoomed {
				a.terminalPanel()
				return
			}
			sp := ui.SplitVerticalPercent(a.termSplitSig, func() {
				a.groupsView()
			}, func() {
				a.terminalPanel()
			})
			if m.comfortable {
				sp.Gap(cardGap)
			}
			sp.Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		})
	})
}

func (a *app) terminalPanel() {
	c := ui.Current()
	panelAttrs := []style.Attr{style.Grow(1), style.Width(style.Fill), style.MinHeight(0)}
	if a.comfortable() {
		panelAttrs = append(panelAttrs, style.Padding(cardGap/2, 0, 0, 0))
	}
	panel := ui.Column().Key("terminal_panel").Ref(&a.term.panelEl).Style(panelAttrs...)
	panel.Children(func() {
		cardAttrs := []style.Attr{
			style.Grow(1), style.Width(style.Fill), style.MinHeight(0),
			style.Background(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.scheme.bg
			}),
		}
		if a.comfortable() {
			cardAttrs = append(cardAttrs, style.Radius(cardRadius), style.Overflow(style.Clip))
		}
		ui.Column().Style(cardAttrs...).Children(func() {
			a.terminalHeader()
			ui.Show(func() bool {
				a.termRev.Get()
				return a.term.findOpen
			}, func() {
				a.terminalFindBar()
			})
			a.terminalBody()
		})
	})
}

func (a *app) terminalHeader() {
	c := ui.Current()
	bar := ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 6), style.Gap(4), style.Align(style.Center),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(
				style.Height(max(float32(termHeaderHeight), a.uiFontSize(-1)+18)),
				style.Background(a.shell().bg),
			)
		}),
	).KeepFocus()
	bar.Children(func() {
		tabs := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Stretch), style.Gap(2))
		tabs.Children(func() {
			ui.For(func() []*termTab {
				a.termRev.Get()
				return slices.Clone(a.term.tabs)
			}, func(tab *termTab) any {
				return key(tab)
			}, func(tab *termTab) {
				a.terminalTabItem(tab)
			})
			add := ui.ButtonBase().Style(
				style.Width(22), style.Height(22), style.NoShrink(true),
				style.AlignSelf(style.Center), style.Radius(4),
				style.Align(style.Center), style.Justify(style.Center),
				style.Hover(style.Background(style.Palette.SurfaceHover)),
				colorFadeAnim,
			).Label(locales.TerminalNew()).Tooltip(func() string {
				a.l.rev.Get()
				tip := locales.TerminalNew()
				if k := a.l.keys.text("new_terminal"); k != "" {
					tip += "  " + k
				}
				return tip
			}).OnClick(a.newTerminal)
			add.Children(func() {
				ui.Text("+").Style(style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					return style.Of(style.FontSize(a.uiFontSize(2)), style.TextColor(a.shell().muted))
				}))
			})
		})
		a.terminalHeaderButtons()
	})
	ui.Show(func() bool {
		a.l.rev.Get()
		return !a.comfortable()
	}, func() {
		ui.Box().Style(
			style.Width(style.Fill), style.Height(1), style.NoShrink(true),
			style.Background(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().line
			}),
		)
	})
}

func (a *app) terminalTabItem(tab *termTab) {
	c := ui.Current()
	if tab.titleSig == nil {
		tab.titleSig = ui.NewSignal(tab.title)
	}
	tabName := func() string {
		a.l.rev.Get()
		tab.titleSig.Get()
		return tab.name()
	}
	isActive := func() bool {
		a.termRev.Get()
		return a.term.current() == tab
	}
	fgColor := func() style.Color {
		a.l.rev.Get()
		c.Theme()
		ch := a.shell()
		if isActive() {
			return ch.text
		}
		return ch.muted
	}
	row := ui.Row().Ref(&tab.tabEl).Style(
		style.Align(style.Center), style.Gap(6), style.Padding(0, 6, 0, 8),
		style.MinWidth(termTabMinW), style.MaxWidth(termTabMaxW), style.Shrink(1),
		style.AlignSelf(style.Center), style.Radius(5),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.shell()
			bg := ch.bg
			if isActive() {
				bg = ch.tab
			}
			return style.Of(style.Height(max(24, a.uiFontSize(-1)+12)), style.Background(bg))
		}),
	).Label(tabName).OnClick(func() {
		if idx := slices.Index(a.term.tabs, tab); idx >= 0 {
			a.selectTerminal(idx)
		}
	}).OnPointer(func(ev ui.PointerEvent) {
		if ev.Button == 2 && ev.Kind == ui.PointerRelease {
			bounds := tab.tabEl.Bounds()
			if ev.X >= 0 && ev.Y >= 0 && ev.X < bounds.W && ev.Y < bounds.H {
				a.closeTerminalTab(tab)
			}
		}
	})
	row.Children(func() {
		ui.Icon(terminalIcon).Style(style.Width(12), style.Height(12), style.NoShrink(true), style.TextColor(fgColor))
		ui.Text(tabName).Style(
			style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fgColor()))
			}),
		)
		btn := ui.Box().Style(
			style.Width(16), style.Height(16), style.Radius(4),
			style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(func() string {
			return locales.TabClose(tabName())
		}).OnClick(func() { a.closeTerminalTab(tab) })
		btn.Children(func() {
			ui.Text("×").Style(style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fgColor()))
			}))
		})
	})
}

func (a *app) terminalHeaderButtons() {
	c := ui.Current()
	btn := func(icon func() *ui.SVG, label, tip func() string, keyStr string, click func()) {
		b := ui.ButtonBase().Key(keyStr).Style(
			style.Width(22), style.Height(22), style.NoShrink(true), style.Radius(4),
			style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(label).Tooltip(tip).OnClick(click)
		b.Children(func() {
			ui.Icon(icon).Style(style.Width(12), style.Height(12), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.shell().muted
			}))
		})
	}
	ui.Row().Style(style.NoShrink(true), style.Gap(2), style.Align(style.Center)).Children(func() {
		btn(func() *ui.SVG {
			a.termRev.Get()
			if a.term.zoomed {
				return termRestoreIcon
			}
			return termZoomIcon
		}, func() string {
			a.termRev.Get()
			if a.term.zoomed {
				return locales.TerminalRestore()
			}
			return locales.TerminalMaximize()
		}, func() string {
			a.termRev.Get()
			a.l.rev.Get()
			lbl := locales.TerminalMaximize()
			if a.term.zoomed {
				lbl = locales.TerminalRestore()
			}
			if k := a.l.keys.text("toggle_terminal_zoom"); k != "" {
				lbl += "  " + k
			}
			return lbl
		}, "term_zoom", a.toggleTerminalZoom)

		btn(func() *ui.SVG { return closeIcon },
			func() string { return locales.TerminalHide() },
			func() string {
				a.l.rev.Get()
				tip := locales.TerminalHide()
				if k := a.l.keys.text("toggle_terminal"); k != "" {
					tip += "  " + k
				}
				return tip
			}, "term_hide", a.hideTerminal)
	})
}

func (a *app) terminalFindBar() {
	c := ui.Current()
	if a.term.findQuerySig == nil {
		a.term.findQuerySig = ui.NewSignal(a.term.findQuery)
	}
	if a.term.findStatusSig == nil {
		a.term.findStatusSig = ui.NewSignal(a.term.findStatus)
	}
	ui.Watch(func() string { return a.term.findQuerySig.Get() }, func(q, _ string) {
		a.term.findQuery = q
		if t := a.term.current(); t != nil && t.sess != nil {
			if q == "" {
				a.setTerminalFindStatus(termSearchStatus{})
				t.sess.endSearch()
			} else {
				t.sess.search(q)
			}
		}
	})
	ui.Row().Key("terminal_find").Style(
		style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 8), style.Gap(6), style.Align(style.Center),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(
				style.Height(max(32, a.uiFontSize(-1)+20)),
				style.Background(a.scheme.chrome().panel),
			)
		}),
	).Children(func() {
		in := ui.TextInputBase(a.term.findQuerySig).Placeholder(locales.Find()).OnSubmit(a.terminalFindNext)
		a.term.findEl = in
		in.Style(
			style.Width(220), style.Padding(0, 6), style.Radius(4), style.BorderWidth(1),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				ch := a.scheme.chrome()
				small := a.uiFontSize(-1)
				return style.Of(
					style.Height(max(22, small+10)),
					style.Background(a.scheme.bg),
					style.BorderColor(ch.line),
					style.TextColor(ch.text),
					style.FontSize(small),
				)
			}),
		).Label(locales.Find()).
			OnShortcut(ui.Shift, ui.KeyEnter, a.terminalFindPrev).
			OnShortcut(0, ui.KeyEscape, func() { a.endTerminalFind(true) })
		ui.Effect(func() {
			a.termRev.Get()
			if a.term.findFocus {
				a.term.findFocus = false
				in.Focus()
				in.SetTextSelection(0, math.MaxInt)
			}
		})
		ui.Show(func() bool { return a.term.findQuerySig.Get() != "" }, func() {
			ui.Text(func() string {
				st := a.term.findStatusSig.Get()
				if st.Total > 0 {
					return fmt.Sprintf("%d/%d", st.Selected, st.Total)
				}
				return "0/0"
			}).Style(
				style.SingleLine(true), style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					return style.Of(style.FontSize(a.uiFontSize(-2)), style.TextColor(a.scheme.chrome().muted))
				}),
			)
		})
		a.smallButton(locales.FindPrevious, false, a.terminalFindPrev)
		a.smallButton(locales.Find, false, a.terminalFindNext)
		ui.Box().Style(style.Grow(1))
		closeBtn := ui.ButtonBase().Style(
			style.Width(20), style.Height(20), style.Radius(4),
			style.Align(style.Center), style.Justify(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(locales.SettingsClose()).OnClick(func() { a.endTerminalFind(true) })
		closeBtn.Children(func() {
			ui.Icon(closeIcon).Style(style.Width(10), style.Height(10), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.scheme.chrome().muted
			}))
		})
	})
	ui.Box().Style(
		style.Width(style.Fill), style.Height(1), style.NoShrink(true),
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			return a.scheme.chrome().line
		}),
	)
}

func (a *app) terminalBody() {
	c := ui.Current()
	ui.DynamicOn(func() *termTab {
		a.termRev.Get()
		return a.term.current()
	}, func(tab *termTab) {
		if tab == nil || tab.sess == nil {
			return
		}
		tab.sess.syncAppearance(a.scheme, a.set)
		ui.Effect(func() {
			a.l.rev.Get()
			c.Theme()
			tab.sess.syncAppearance(a.scheme, a.set)
		})
		tab.sess.view().Key(key(tab)).Ref(&tab.el).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		ui.Watch(func() bool { return tab.el.Focused() }, func(in, _ bool) {
			if in != a.termFocused {
				a.termFocused = in
				a.touchTerm()
			}
		})
		ui.Effect(func() {
			a.termRev.Get()
			if a.term.wantFocus {
				a.term.wantFocus = false
				tab.el.Focus()
			}
		})
	})
}

func (a *app) terminalPanelButton() {
	if !terminalSupported && a.term.newSession == nil {
		return
	}
	c := ui.Current()
	onSig := ui.NewSignal(a.term.open)
	ui.Watch(func() bool {
		a.layoutRev.Get()
		a.termRev.Get()
		return a.term.open
	}, func(v, _ bool) {
		onSig.Set(v)
	})
	btn := ui.ToggleBase(onSig).Key("toggle_terminal").Style(
		style.Width(26), style.Height(22), style.Radius(5), style.NoShrink(true),
		style.Align(style.Center), style.Justify(style.Center),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.shell()
			if onSig.Get() {
				return style.Of(style.Background(ch.picked), style.Hover(style.Background(ch.pickedHover)))
			}
			return style.Of(style.Background(style.Transparent), style.Hover(style.Background(ch.hover)))
		}),
	).Label(locales.TerminalPanel()).Tooltip(func() string {
		a.l.rev.Get()
		tip := locales.TerminalPanel()
		if k := a.l.keys.text("toggle_terminal"); k != "" {
			tip += "  " + k
		}
		return tip
	}).OnClick(func() { a.run("toggle_terminal") })
	btn.Children(func() {
		ui.Icon(terminalIcon).Style(
			style.Width(15), style.Height(15),
			style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				ch := a.shell()
				if onSig.Get() {
					return ch.ink
				}
				return ch.sub
			}),
		)
	})
}
