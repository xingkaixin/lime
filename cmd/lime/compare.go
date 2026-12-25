package main

import (
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

type comparison struct {
	diff    editor.DiffState
	src     *doc
	old     *doc
	oldName string
	oldPath string
	unsaved bool
}

func (cmp *comparison) title() string {
	if cmp.unsaved {
		return locales.TabUnsavedChanges(cmp.src.name())
	}
	return cmp.oldName + " ↔ " + cmp.src.name()
}

func (a *app) showCompare(src *doc) {
	a.indexFolders()
	browse := item{label: locales.PanelBrowseFiles(), detail: locales.PanelBrowseFilesDetail(), pick: func() { a.promptCompare(src) }}
	a.openPanel(&panel{placeholder: locales.PanelCompareWith(src.name()), list: func(q string) []item {
		base := a.proj.cachedGotoFiles()
		seen := make(map[string]bool, len(a.mru)+1)
		seen[src.path] = true
		tabs := make([]gotoFile, 0, len(a.mru)+min(len(base), maxShown))
		for _, d := range a.mru {
			if d == src || d.kind != textDoc {
				continue
			}
			detail := ""
			if d.path != "" {
				seen[d.path] = true
				detail = a.proj.rel(d.path)
			}
			lbl := d.name()
			lm, la := asciiMaskInfo(lbl)
			dm, da := asciiMaskInfo(detail)
			tabs = append(tabs, gotoFile{
				tab:         d,
				label:       lbl,
				detail:      detail,
				labelMask:   lm,
				detailMask:  dm,
				labelASCII:  la,
				detailASCII: da,
			})
		}
		var top []gotoFile
		if q == "" {
			top = tabs[:min(len(tabs), maxShown)]
			for _, f := range base {
				if len(top) == maxShown {
					break
				}
				if !seen[f.path] {
					top = append(top, f)
				}
			}
		} else {
			fq := prepareFuzzyQuery(q)
			score := func(f *gotoFile, minScore int) (int, bool) {
				s, ok := scoreGotoFile(&fq, f, minScore)
				return s, ok && (f.tab != nil || !seen[f.path])
			}
			// Adding tabs can only push files down. Tabs come first to win ties.
			top = rankTopPruned(base, maxShown, score)
			if len(tabs) > 0 {
				top = rankTopPruned(append(tabs, top...), maxShown, score)
			}
		}
		items := make([]item, len(top))
		for i, f := range top {
			if f.tab != nil {
				d := f.tab
				items[i] = item{label: f.label, detail: f.detail, hint: locales.PanelOpenTab(), pick: func() { a.compareDocs(src, d) }}
			} else {
				p := f.path
				items[i] = item{label: f.label, detail: f.detail, pick: func() { a.compareFile(src, p) }}
			}
		}
		// Enter takes the best match of a query, not the dialog.
		if q != "" {
			return append(items, browse)
		}
		return append([]item{browse}, items...)
	}})
}

func (a *app) promptCompare(src *doc) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win})
		if err != nil || len(paths) == 0 {
			return
		}
		a.win.Update(func() { a.compareFile(src, paths[0]) })
	}()
}

func (a *app) compareFile(src *doc, path string) {
	if d := a.docAt(path); d != nil {
		a.compareDocs(src, d)
		return
	}
	fallback := a.set.FallbackEncoding
	go func() {
		raw, err := readText(path)
		text, _ := openText(raw, fallback)
		a.win.Update(func() {
			if err != nil {
				go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(path)), err.Error())
				return
			}
			text, _ := splitLines(text)
			old := editor.NewBuffer(text)
			old.SetLanguage(editor.LanguageFor(path))
			a.compare(&comparison{src: src, oldName: filepath.Base(path), oldPath: path, diff: editor.DiffState{Old: old}})
		})
	}()
}

func (a *app) compareDocs(src, old *doc) {
	a.compare(&comparison{src: src, old: old, oldName: old.name(), oldPath: old.path, diff: editor.DiffState{Old: old.st.Buffer}})
}

func (a *app) compareClipboard(src *doc) {
	old := editor.NewBuffer(mygo.Clipboard.ReadText())
	old.SetLanguage(src.st.Buffer.Language())
	a.compare(&comparison{src: src, oldName: locales.CompareClipboard(), diff: editor.DiffState{Old: old}})
}

// showUnsavedChanges compares src with its text on disk, which saving
// makes the same. Only reverting acts on a change: keeping one would make
// it the text on disk's, which only saving does.
func (a *app) showUnsavedChanges(src *doc) {
	old := editor.NewBuffer(src.saved.String())
	old.SetLanguage(src.st.Buffer.Language())
	a.compare(&comparison{src: src, unsaved: true, oldName: src.name(), oldPath: src.path,
		diff: editor.DiffState{Old: old, Layout: editor.DiffUnified, HunkActions: true}})
}

func (l *lime) diskChanged(d *doc) {
	for _, a := range l.wins {
		for _, x := range a.allDocs() {
			if x.cmp != nil && x.cmp.unsaved && x.cmp.src == d {
				x.cmp.diff.Old.Reset(d.saved.String())
			}
		}
	}
}

func (a *app) compare(cmp *comparison) {
	if sameText(cmp.diff.Old.Snapshot(), cmp.src.st.Buffer.Snapshot()) {
		a.notify(locales.StatusNoDifferences())
		return
	}
	cmp.diff.New, cmp.diff.Editable = cmp.src.st.Buffer, true
	d := newDoc("", "")
	d.kind, d.cmp = diffDoc, cmp
	g := a.group()
	g.docs = append(g.docs, d)
	a.show(d)
}

func (a *app) diffView(gi int, d *doc) {
	c := ui.Current()
	cmp := d.cmp
	df := &cmp.diff
	syncDiff := func() {
		df.Theme, df.Bindings = a.scheme.editorTheme(), a.l.keys.editor
		df.Wrap, df.TabSize = a.set.WordWrap, a.set.TabSize
		df.Font, df.LineHeight = a.set.font(), a.set.lineHeight()
		df.RenderFindBar = func(bar ui.Element, f *editor.FindBar) { a.findBar(bar, f, d) }
		if cmp.unsaved {
			df.RenderHunkActions = a.revertAction
		}
		df.Refresh()
	}
	syncDiff()
	ui.Effect(func() {
		a.l.rev.Get()
		a.statusRev.Get()
		c.Theme()
		syncDiff()
	})
	col := ui.Column().Key(key(d)).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	ui.Watch(func() bool { return col.FocusWithin() }, func(in, _ bool) {
		if in && a.current() != d {
			a.show(d)
		}
	})
	col.Children(func() {
		a.diffHeader(cmp)
		editor.DiffView(df).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	})
}

func (a *app) diffHeader(cmp *comparison) {
	c := ui.Current()
	oldName, newName := cmp.oldName, cmp.src.name()
	oldPath, newPath := cmp.oldPath, cmp.src.path
	if cmp.unsaved {
		oldName, newName = locales.CompareOnDisk(oldName), locales.CompareEdited(newName)
		oldPath, newPath = "", ""
	}
	side := func(name, path string, editable bool) {
		ui.Text(name).Style(
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.scheme.chrome().text))
			}),
		)
		if path != "" {
			ui.Text(a.proj.rel(path)).Style(
				s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(a.scheme.chrome().muted))
				}),
			)
		}
		if editable {
			ui.Box().Style(
				s.Padding(1, 6), s.Radius(4), s.NoShrink(true),
				s.Background(func() s.Color {
					a.l.rev.Get()
					c.Theme()
					return a.scheme.accent.Alpha(0.15)
				}),
			).Children(func() {
				ui.Text(locales.CompareEditable()).Style(s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-3)), s.TextColor(a.scheme.accent))
				}))
			})
		}
	}
	pane := func(fill func(), extra ...s.Attr) ui.Element {
		attrs := append([]s.Attr{s.Padding(0, 12), s.Gap(8), s.Align(s.Center), s.MinWidth(0)}, extra...)
		return ui.Row().Style(attrs...).Children(fill)
	}
	ui.Row().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Align(s.Stretch), s.BorderWidth(0, 0, 1, 0),
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.scheme.chrome()
			return s.Of(s.Height(max(30, a.uiFontSize(-1)+18)), s.Background(ch.bg), s.BorderColor(ch.line))
		}),
	).Children(func() {
		ui.Show(func() bool {
			a.statusRev.Get()
			return cmp.diff.Layout == editor.DiffUnified
		}, func() {
			pane(func() {
				side(oldName, oldPath, false)
				ui.Text("→").Style(s.NoShrink(true), s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.scheme.chrome().muted))
				}))
				side(newName, newPath, true)
			}, s.Grow(1))
		}, func() {
			// The halves line up with the sides, which the diff splits evenly.
			pane(func() { side(oldName, oldPath, false) }, s.Grow(1), s.Basis(0))
			ui.Box().Style(s.Width(1), s.Background(func() s.Color {
				a.l.rev.Get()
				c.Theme()
				return a.scheme.chrome().line
			}))
			pane(func() { side(newName, newPath, true) }, s.Grow(1), s.Basis(0))
		})
	})
}

// revertAction is the one action on an unsaved change, built as the
// diff's own are.
func (a *app) revertAction(bar ui.Element, h *editor.DiffHunkActions) {
	c := ui.Current()
	bar.Children(func() {
		btn := ui.ButtonBase().Style(
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				t := c.Theme()
				btnH := a.set.fontSize()*a.set.lineHeight() - 4
				return s.Of(s.Padding(0, t.Space(2)), s.Height(btnH), s.Radius(t.Radius-2))
			}),
		).Label(locales.CompareRevert())
		btn.Children(func() {
			ui.Text(locales.CompareRevert()).Style(s.FontSize(func() float32 {
				a.l.rev.Get()
				c.Theme()
				btnH := a.set.fontSize()*a.set.lineHeight() - 4
				return min(a.uiFontSize(-2), max(8, btnH-4))
			}))
		})
		btn.OnClick(func() {
			h.Revert()
		})
	})
}

func (a *app) diffCounts(cmp *comparison) {
	c := ui.Current()
	ui.Text(func() string {
		n := len(cmp.diff.Hunks())
		if cmp.unsaved {
			return locales.StatusChanges(n)
		}
		return locales.StatusDifferences(n)
	}).Style(s.Dynamic(func() s.Attr {
		a.l.rev.Get()
		c.Theme()
		return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().muted))
	}))
	ui.Text(func() string {
		added, _ := cmp.diff.Stats()
		return "+" + strconv.Itoa(added)
	}).Style(s.Dynamic(func() s.Attr {
		a.l.rev.Get()
		c.Theme()
		return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.scheme.tokens[editor.TokenInserted].Color))
	}))
	ui.Text(func() string {
		_, deleted := cmp.diff.Stats()
		return "−" + strconv.Itoa(deleted)
	}).Style(s.Dynamic(func() s.Attr {
		a.l.rev.Get()
		c.Theme()
		return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.scheme.danger()))
	}))
}

func (a *app) diffLayoutButton(cmp *comparison) {
	name := func(l editor.DiffLayout) string {
		if l == editor.DiffUnified {
			return locales.CompareUnified()
		}
		return locales.CompareSideBySide()
	}
	df := &cmp.diff
	a.statusMenu(name(df.Layout), locales.StatusDiffLayout(name(df.Layout)), func(m *ui.Menu) {
		for _, l := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
			layoutOpt := l
			m.Item(name(layoutOpt)).Checked(layoutOpt == df.Layout).OnClick(func() {
				df.Layout = layoutOpt
				df.Refresh()
				a.touchStatus()
			})
		}
	})
}
