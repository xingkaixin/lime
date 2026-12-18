package main

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// finding is what Sublime Text's find panel keeps across the editors of
// a window: the query, the replacement and the options of the panel last
// used, which a panel opened in another editor starts with.
type finding struct {
	query, replace             string
	caseSens, wholeWord, regex bool
	replacing                  bool
	pending                    bool
	seen                       string
	rev                        *ui.Signal[uint64]
}

// showFind opens the find panel of the current editor, with the replace
// row when replace is set. The query is the selection on one line, as in
// Sublime Text, else the last one.
func (a *app) showFind(replace bool) {
	d := a.current()
	if d == nil {
		return
	}
	s := &a.find
	s.replacing, s.pending = replace, true
	if d.cmp != nil {
		d.cmp.diff.SetFindQuery(editor.FindQuery{})
		d.cmp.diff.Run(editor.UseSelectionForFind)
		if t := d.cmp.diff.FindQuery().Text; t != "" && !strings.Contains(t, "\n") {
			s.query = t
			d.cmp.diff.Run(editor.Find)
		} else {
			d.cmp.diff.Find(s.query)
		}
		bump(s.rev)
		return
	}
	d.st.Run(editor.Find)
	if t := selectionQuery(d.st); t != "" {
		s.query = t
	} else {
		d.st.Find(s.query)
	}
	bump(s.rev)
}

type findTarget interface {
	FindQuery() editor.FindQuery
	SetFindQuery(editor.FindQuery)
}

func (a *app) syncFind(t findTarget) {
	s := &a.find
	want := editor.FindQuery{
		Text:          s.query,
		CaseSensitive: s.caseSens,
		WholeWord:     s.wholeWord,
		Regexp:        s.regex,
	}
	if t.FindQuery() != want {
		t.SetFindQuery(want)
	}
}

func (a *app) findStep(cmd editor.Command) {
	switch d := a.current(); {
	case d == nil:
	case d.cmp != nil:
		a.syncFind(&d.cmp.diff)
		d.cmp.diff.Run(cmd)
	case d.kind == textDoc:
		a.syncFind(d.st)
		d.st.Run(cmd)
	}
}

// selectionQuery returns the text of the newest selection, when it is on
// one line, as Sublime Text takes a query from the selections.
func selectionQuery(st *editor.State) string {
	s := st.Selection()
	t := st.Buffer.Slice(min(s.Anchor, s.Head), max(s.Anchor, s.Head))
	if strings.Contains(t, "\n") {
		return ""
	}
	return t
}

// quickFind makes a command of run, one of Sublime Text's commands that
// find from the selections, as Quick Add Next: the newest selection it
// leaves becomes the query of the find panels to come.
func quickFind(run func(st *editor.State)) func(a *app) {
	return withDoc(func(a *app, d *doc) {
		run(d.st)
		if t := selectionQuery(d.st); t != "" {
			a.find.query = t
		}
	})
}

// skipNext is Sublime's find_under_expand_skip: the newest selection
// gives way to the next occurrence.
func skipNext(st *editor.State) {
	old := st.Selection()
	if old.Anchor == old.Head {
		st.Run(editor.SelectNext)
		return
	}
	if !st.Run(editor.SelectNext) {
		return
	}
	next := st.Selection()
	rest := slices.DeleteFunc(st.Selections(), func(s editor.Selection) bool { return s == old || s == next })
	st.SetSelections(append(rest, next)...)
	st.Refresh()
}

const (
	findToggleW = 24
	findSlotW   = 84
	findRailW   = 228
	findRailMin = 172
	findQueryW  = 120

	findMotionTime = 200 * time.Millisecond
)

var (
	findPrevIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 9.5 8 6l3.5 3.5"/></svg>`))
	findNextIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 6.5 8 10l3.5-3.5"/></svg>`))
)

var (
	findBarAnim = style.Of(
		style.Enter(style.Opacity(0), style.Y(8)),
		style.Exit(style.Opacity(0), style.Y(8)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: findMotionTime, Ease: ui.EaseOut}, Colors: true, Opacity: true, Pose: true}),
	)
	findRowAnim = style.Of(
		style.Enter(style.Opacity(0)),
		style.Exit(style.Opacity(0)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: findMotionTime, Ease: ui.EaseOut}, Colors: true, Opacity: true}),
	)
)

func (a *app) findBar(bar ui.Element, f *editor.FindBar, d *doc) {
	c := ui.Current()
	s := &a.find

	applyPending := func() {
		if !s.pending || d != a.current() {
			return
		}
		s.pending, s.seen = false, f.Query().Peek()
		f.Replacement().Set(s.replace)
		f.CaseSensitive().Set(s.caseSens)
		f.WholeWord().Set(s.wholeWord)
		f.Regexp().Set(s.regex)
		f.Replacing().Set(s.replacing)
	}
	applyPending()
	if s.rev != nil {
		ui.Watch(func() uint64 { return s.rev.Get() }, func(uint64, uint64) {
			applyPending()
		})
	}
	type findSnap struct {
		q, r       string
		cs, ww, rx bool
	}
	ui.Watch(func() findSnap {
		return findSnap{
			q:  f.Query().Get(),
			r:  f.Replacement().Get(),
			cs: f.CaseSensitive().Get(),
			ww: f.WholeWord().Get(),
			rx: f.Regexp().Get(),
		}
	}, func(v, _ findSnap) {
		if d != a.current() {
			return
		}
		if v.q != s.seen {
			s.query, s.seen = v.q, v.q
		}
		s.replace = v.r
		s.caseSens, s.wholeWord, s.regex = v.cs, v.ww, v.rx
	})

	rowH := func() float32 {
		a.l.rev.Get()
		return max(float32(28), c.Theme().FontSize+14)
	}
	small := func() float32 {
		a.l.rev.Get()
		c.Theme()
		return a.uiFontSize(-1)
	}
	// The editor places the bar over its top right corner: Attach moves it
	// to the bottom, and Top and Right take back the editor's offsets.
	bar.Style(
		style.Attach(style.AnchorBottomLeft, style.AnchorBottomLeft),
		style.Top(0), style.Right(0), style.Width(style.Percent(100)),
		style.Gap(6), style.Padding(7, 10),
		style.BorderWidth(1, 0, 0, 0),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.scheme.chrome()
			return style.Of(style.Background(ch.bg), style.BorderColor(ch.hair))
		}),
		findBarAnim,
	).OnKey(func(ev ui.KeyEvent) bool {
		if a.chord && ev.Mods == 0 && ev.Key == ui.KeyEscape {
			a.setChord(false)
			return true
		}
		return false
	})

	toggle := func(on *ui.Signal[bool], label, tip string) {
		ui.ToggleBase(on).Style(
			style.Width(findToggleW), style.Height(22), style.Align(style.Center), style.Justify(style.Center), style.Radius(4),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				sc := a.scheme
				bg := style.Transparent
				if on.Get() {
					bg = sc.accent.Alpha(0.18)
				}
				return style.Background(bg)
			}),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).TabStop(false).Label(tip).Tooltip(tip).KeepFocus().Children(func() {
			ui.Text(label).Style(style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				fg := a.scheme.chrome().muted
				if on.Get() {
					fg = a.scheme.accent
				}
				return style.Of(style.FontSize(small()), style.TextColor(fg))
			}))
		})
	}
	fieldBox := func(value *ui.Signal[string], label string, wire func(*ui.TextInputElement) *ui.TextInputElement, trail func()) {
		padRight := float32(8)
		if trail != nil {
			padRight = 3
		}
		ui.Row().Style(
			style.Grow(1), style.MinWidth(findQueryW), style.Padding(0, padRight, 0, 8), style.Gap(4),
			style.Align(style.Center), style.BorderWidth(1), style.Radius(6),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				sc, ch := a.scheme, a.scheme.chrome()
				return style.Of(style.Height(rowH()), style.Background(sc.bg), style.BorderColor(ch.line))
			}),
		).Children(func() {
			in := ui.TextInputBase(value).Placeholder(label)
			if wire != nil {
				in = wire(in)
			}
			in.Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Label(label)
			if trail != nil {
				trail()
			}
		})
	}
	iconBtn := func(ic *ui.SVG, label string, run func()) {
		ui.ButtonBase().Style(
			style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Radius(5),
			style.Dynamic(func() style.Attr {
				h := max(float32(26), rowH()-2)
				return style.Of(style.Width(h), style.Height(h))
			}),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			colorFadeAnim,
		).Label(label).Tooltip(label).KeepFocus().OnClick(run).Children(func() {
			ui.Icon(ic).Style(style.Width(14), style.Height(14), style.TextColor(func() style.Color {
				a.l.rev.Get()
				c.Theme()
				return a.scheme.chrome().sub
			}))
		})
	}
	actionBtn := func(label string, primary, quiet bool, run func()) {
		ui.ButtonBase().Style(
			style.NoShrink(true), style.Padding(0, 10), style.Align(style.Center), style.Justify(style.Center), style.Radius(5),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				ch := a.scheme.chrome()
				h := max(float32(26), rowH()-2)
				switch {
				case primary:
					return style.Of(
						style.Height(h), style.Background(a.scheme.accent),
						style.Hover(style.Background(a.scheme.accent.Mix(textOn(a.scheme.accent), 0.12))),
					)
				case quiet:
					return style.Of(
						style.Height(h), style.Background(ch.hover),
						style.Hover(style.Background(ch.text.Alpha(0.11))),
					)
				default:
					return style.Of(
						style.Height(h), style.BorderWidth(1), style.BorderColor(ch.line), style.Background(ch.panel),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
					)
				}
			}),
			colorFadeAnim,
		).Label(label).KeepFocus().OnClick(run).Children(func() {
			ui.Text(label).Style(style.SingleLine(true), style.Ellipsis("…"), style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				fg := a.scheme.chrome().text
				if primary {
					fg = textOn(a.scheme.accent)
				}
				return style.Of(style.FontSize(small()), style.TextColor(fg))
			}))
		})
	}
	railAttr := style.Of(style.Width(findRailW), style.Shrink(1), style.MinWidth(findRailMin), style.Gap(4), style.Align(style.Center))
	row := func(fill func()) ui.Element {
		return ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(fill)
	}

	bar.Children(func() {
		row(func() {
			fieldBox(f.Query(), locales.Find(), f.QueryInput, func() {
				ui.Row().Style(style.Gap(2), style.NoShrink(true), style.Align(style.Center)).Children(func() {
					toggle(f.Regexp(), ".*", locales.FindRegex())
					toggle(f.CaseSensitive(), "Aa", locales.FindCaseSensitive())
					toggle(f.WholeWord(), "ab", locales.FindWholeWord())
					toggle(f.InSelection(), "[ ]", locales.FindInSelection())
				})
			})
			ui.Row().Style(railAttr).Children(func() {
				ui.Text(f.Status()).Style(
					style.Grow(1), style.MinWidth(0), style.TextAlign(style.End),
					style.FontFeatures("tnum"), style.SingleLine(true), style.Ellipsis("…"),
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						return style.Of(style.FontSize(small()), style.TextColor(a.scheme.chrome().muted))
					}),
				).Role(ui.RoleStatus)
				iconBtn(findPrevIcon, locales.FindPrevious(), f.Previous)
				iconBtn(findNextIcon, locales.Find(), f.Next)
				actionBtn(locales.FindAll(), false, true, f.SelectAll)
				iconBtn(closeIcon, locales.SettingsClose(), f.Close)
			})
		})
		ui.Show(func() bool { return f.Replacing().Get() && f.CanReplace() }, func() {
			row(func() {
				fieldBox(f.Replacement(), locales.Replace(), f.ReplacementInput, nil)
				ui.Row().Style(railAttr, style.Gap(6)).Children(func() {
					actionBtn(locales.Replace(), true, false, f.Replace)
					actionBtn(locales.ReplaceAll(), false, false, f.ReplaceAll)
				})
			}).Style(findRowAnim)
		})
	})
}
