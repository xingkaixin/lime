package main

import (
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo"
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
		entries := make([]gotoFile, 0, len(a.mru)+len(base))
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
			entries = append(entries, gotoFile{
				tab:         d,
				label:       lbl,
				detail:      detail,
				labelMask:   lm,
				detailMask:  dm,
				labelASCII:  la,
				detailASCII: da,
			})
		}
		for _, f := range base {
			if seen[f.path] {
				continue
			}
			entries = append(entries, f)
		}
		var top []gotoFile
		if q == "" {
			top = entries[:min(len(entries), maxShown)]
		} else {
			fq := prepareFuzzyQuery(q)
			top = rankTopPruned(entries, maxShown, func(f *gotoFile, minScore int) (int, bool) {
				return scoreGotoFile(&fq, f, minScore)
			})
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

func (a *app) diffView(c *ui.Context, gi int, d *doc) {
	cmp := d.cmp
	df := &cmp.diff
	df.Theme, df.Bindings = a.scheme.editorTheme(), a.l.keys.editor
	df.Wrap, df.TabSize = a.set.WordWrap, a.set.TabSize
	df.Font, df.LineHeight = a.set.font(), a.set.lineHeight()
	df.RenderFindBar = func(c *ui.Context, bar ui.Element, f *editor.FindBar) { a.findBar(c, bar, f, d) }
	if cmp.unsaved {
		df.RenderHunkActions = a.revertAction
	}
	col := ui.Column(c.Key(key(d))).Grow(1).FillWidth().MinHeight(0)
	// The diff's editors are its own, out of FocusBind's reach: a click in
	// one gives its group the focus here.
	if col.FocusWithin() && a.current() != d {
		a.show(d)
	}
	col.Children(func() {
		a.diffHeader(c, cmp)
		editor.DiffView(c, df).Grow(1).FillWidth().MinHeight(0)
	})
}

func (a *app) diffHeader(c *ui.Context, cmp *comparison) {
	ch := a.scheme.chrome()
	oldName, newName := cmp.oldName, cmp.src.name()
	oldPath, newPath := cmp.oldPath, cmp.src.path
	if cmp.unsaved {
		oldName, newName = locales.CompareOnDisk(oldName), locales.CompareEdited(newName)
		oldPath, newPath = "", ""
	}
	small := uiFontSize(c, -1)
	side := func(name, path string, editable bool) {
		ui.Text(c, name).FontSize(small).TextColor(ch.text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if path != "" {
			ui.Text(c, a.proj.rel(path)).FontSize(uiFontSize(c, -2)).TextColor(ch.muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
		if editable {
			ui.Box(c).Padding(1, 6).Radius(4).Shrink(0).Background(a.scheme.accent.Alpha(0.15)).Children(func() {
				ui.Text(c, locales.CompareEditable()).FontSize(uiFontSize(c, -3)).TextColor(a.scheme.accent)
			})
		}
	}
	pane := func(fill func()) ui.Element {
		return ui.Row(c).Padding(0, 12).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(fill)
	}
	ui.Row(c).FillWidth().Height(max(30, small+18)).Shrink(0).AlignItems(ui.Stretch).Background(ch.bg).
		BorderWidth(0, 0, 1, 0).BorderColor(ch.line).Children(func() {
		if cmp.diff.Layout == editor.DiffUnified {
			pane(func() {
				side(oldName, oldPath, false)
				ui.Text(c, "→").FontSize(small).TextColor(ch.muted).Shrink(0)
				side(newName, newPath, true)
			}).Grow(1)
			return
		}
		// The halves line up with the sides, which the diff splits evenly.
		pane(func() { side(oldName, oldPath, false) }).Grow(1).Basis(0)
		ui.Box(c).Width(1).Background(ch.line)
		pane(func() { side(newName, newPath, true) }).Grow(1).Basis(0)
	})
}

// revertAction is the one action on an unsaved change, built as the
// diff's own are.
func (a *app) revertAction(c *ui.Context, bar ui.Element, h *editor.DiffHunkActions) {
	t := c.Theme()
	bar.Children(func() {
		btnH := a.set.fontSize()*a.set.lineHeight() - 4
		btn := ui.ButtonBase(c).Padding(0, t.Space(2)).Height(btnH).Radius(t.Radius-2).
			Background(t.Surface).Border(1, t.Border).Label(locales.CompareRevert())
		btn.Children(func() { ui.Text(c, locales.CompareRevert()).FontSize(min(uiFontSize(c, -2), max(8, btnH-4))) })
		if btn.Clicked() {
			h.Revert()
		}
	})
}

func (a *app) diffCounts(c *ui.Context, cmp *comparison) {
	n := len(cmp.diff.Hunks())
	text := locales.StatusDifferences(n)
	if cmp.unsaved {
		text = locales.StatusChanges(n)
	}
	added, deleted := cmp.diff.Stats()
	small := uiFontSize(c, -1)
	ui.Text(c, text).FontSize(small).TextColor(a.shell(c).muted)
	ui.Text(c, "+"+strconv.Itoa(added)).FontSize(small).TextColor(a.scheme.tokens[editor.TokenInserted].Color)
	ui.Text(c, "−"+strconv.Itoa(deleted)).FontSize(small).TextColor(a.scheme.danger())
}

func (a *app) diffLayoutButton(c *ui.Context, cmp *comparison) {
	name := func(l editor.DiffLayout) string {
		if l == editor.DiffUnified {
			return locales.CompareUnified()
		}
		return locales.CompareSideBySide()
	}
	df := &cmp.diff
	a.statusMenu(c, name(df.Layout), locales.StatusDiffLayout(name(df.Layout)), func(m *ui.Menu) {
		for _, l := range []editor.DiffLayout{editor.DiffSplit, editor.DiffUnified} {
			if m.Item(name(l)).Checked(l == df.Layout).Chosen() {
				df.Layout = l
			}
		}
	})
}
