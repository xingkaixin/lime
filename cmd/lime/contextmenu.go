package main

import (
	"errors"
	"io/fs"
	"os"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

func (a *app) tabMenu(m *ui.Menu, g *group, d *doc) {
	c := ui.Current()
	all := func(*doc) bool { return true }
	m.Item(locales.MenuCloseTab()).OnClick(func() { a.closeDoc(d) })
	m.Item(locales.MenuCloseOtherTabs()).Disabled(len(g.docs) <= 1).OnClick(func() { a.closeOtherTabs(g, d) })
	i := slices.Index(g.docs, d)
	m.Item(locales.MenuCloseTabsToLeft()).Disabled(i <= 0).OnClick(func() {
		if idx := slices.Index(g.docs, d); idx > 0 {
			a.closeTabs(g.docs[:idx], all)
		}
	})
	m.Item(locales.MenuCloseTabsToRight()).Disabled(i < 0 || i == len(g.docs)-1).OnClick(func() {
		if idx := slices.Index(g.docs, d); idx >= 0 && idx < len(g.docs)-1 {
			a.closeTabs(g.docs[idx+1:], all)
		}
	})
	m.Separator()
	m.Item(locales.MenuCloseUnmodifiedTabs()).OnClick(func() { a.closeTabs(g.docs, all) })
	m.Item(locales.MenuCloseDeletedTabs()).OnClick(func() { a.closeTabs(g.docs, (*doc).deleted) })
	m.Separator()
	m.Item(locales.MenuNewFile()).OnClick(func() {
		a.focusGroup(slices.Index(a.groups, g))
		a.newFile()
	})
	m.Item(locales.MenuOpenFile()).OnClick(func() {
		a.focusGroup(slices.Index(a.groups, g))
		a.promptOpen()
	})
	if d.markdown() {
		m.Separator()
		m.Item(locales.MenuOpenPreview()).OnClick(func() { a.openPreview(d, false) })
		m.Item(locales.MenuOpenPreviewToTheSide()).OnClick(func() { a.openPreview(d, true) })
	}
	m.Separator()
	m.Item(locales.MenuCopyPath()).Disabled(d.path == "").OnClick(func() { c.WriteClipboard(d.path) })
	m.Item(locales.MenuRevealInSideBar()).Disabled(d.path == "" || !a.proj.holds(d.path)).OnClick(func() { a.revealInSideBar(d.path) })
	m.Item(locales.MenuRevealInFinder()).Disabled(d.path == "").OnClick(func() { mygo.Shell.ShowItemInFolder(d.path) })
	m.Separator()
	m.Item(locales.MenuFileHistory()).Disabled(!a.tracked(d.path)).OnClick(func() { a.fileHistory(d.path) })
	a.permalinkMenu(m, d)
}

func (a *app) closeTabs(docs []*doc, match func(*doc) bool) {
	// Each revision change visits every tab even within one UI event.
	// Other windows may lose previews, so only defer this window's redraw.
	for _, d := range slices.Clone(docs) {
		if !d.dirty() && match(d) {
			a.l.closingTabs = a
			a.remove(d)
		}
	}
	if a.l.closingTabs != nil {
		a.l.closingTabs = nil
		a.touchTabs()
		a.touchStatus()
		a.l.syncDocWatches()
	}
}

func (d *doc) deleted() bool {
	if d.path == "" {
		return false
	}
	_, err := os.Stat(d.path)
	return errors.Is(err, fs.ErrNotExist)
}

func (a *app) fileMenu(m *ui.Menu, root int, path string) {
	c := ui.Current()
	m.Item(locales.MenuRename()).OnClick(func() { a.startRename(root, path, false) })
	m.Item(locales.MenuDuplicate()).OnClick(func() { a.duplicate(path) })
	m.Item(locales.MenuDeleteFile()).OnClick(func() { a.trash(path, false) })
	m.Item(locales.MenuRevealInFinder()).OnClick(func() { mygo.Shell.ShowItemInFolder(path) })
	m.Item(locales.MenuCopyPath()).OnClick(func() { c.WriteClipboard(path) })
	m.Separator()
	m.Item(locales.MenuFileHistory()).Disabled(!a.tracked(path)).OnClick(func() { a.fileHistory(path) })
}

func (a *app) folderMenu(m *ui.Menu, root int, dir string, isRoot bool) {
	c := ui.Current()
	m.Item(locales.MenuNewFile()).OnClick(func() { a.startCreate(dir, false) })
	m.Item(locales.MenuRename()).OnClick(func() { a.startRename(root, dir, true) })
	if !isRoot {
		m.Item(locales.MenuDuplicate()).OnClick(func() { a.duplicate(dir) })
	}
	m.Item(locales.MenuOpenFolder()).OnClick(func() { mygo.Shell.OpenPath(dir) })
	if terminalSupported {
		m.Item(locales.MenuOpenInTerminal()).OnClick(func() { a.openTerminalInDir(dir) })
	}
	m.Item(locales.MenuCopyPath()).OnClick(func() { c.WriteClipboard(dir) })
	m.Separator()
	m.Item(locales.MenuNewFolder()).OnClick(func() { a.startCreate(dir, true) })
	m.Item(locales.MenuDeleteFolder()).OnClick(func() { a.trash(dir, true) })
	m.Separator()
	m.Item(locales.MenuFindInFolder()).OnClick(func() { a.showFindInFiles(dir) })
	if !isRoot {
		return
	}
	m.Separator()
	m.Item(locales.MenuCloseProject()).OnClick(a.closeProject)
}

// projectMenu makes new files and folders in the first folder, as VS Code's
// explorer does in its blank space.
func (a *app) projectMenu(m *ui.Menu) {
	if len(a.proj.folders) > 0 {
		dir := a.proj.folders[0]
		m.Item(locales.MenuNewFile()).OnClick(func() { a.startCreate(dir, false) })
		m.Item(locales.MenuNewFolder()).OnClick(func() { a.startCreate(dir, true) })
		m.Separator()
	}
	m.Item(locales.MenuOpenFolder()).OnClick(a.promptOpenFolder)
	m.Item(locales.MenuRefreshFolders()).OnClick(func() { a.refreshFolders() })
}
