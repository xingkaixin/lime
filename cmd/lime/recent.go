package main

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/egoist/mygo"

	"lime/locales"
)

// recentList is what Open Recent lists, newest first, kept in the session
// as Sublime Text keeps it: the files opened, and the folders and
// .sublime-project files.
type recentList struct {
	Files   []string `json:"files,omitempty"`
	Folders []string `json:"folders,omitempty"`
}

// Open Recent lists 8 files and 8 folders, as Sublime Text's. The project
// switcher lists more of the folders.
const (
	recentShown = 8
	recentKept  = 30
)

// addRecent puts the files and the folders or projects first in Open
// Recent, the last first, and records the files with the system: the Dock
// menu on macOS, the jump list on Windows. The system gives back what it
// lists as a file to open, which would add a folder to the window last
// focused, not switch to it, and open a project's file as text.
func (l *lime) addRecent(files, folders []string) {
	changed := false
	for _, p := range files {
		changed = pushRecent(&l.recent.Files, p, recentShown) || changed
	}
	for _, p := range folders {
		changed = pushRecent(&l.recent.Folders, filepath.Clean(p), recentKept) || changed
	}
	if !changed {
		return
	}
	l.pruneWorkspaces()
	l.refreshMenu()
	for _, w := range l.wins {
		w.touchPicker()
	}
	if len(files) > 0 && mygo.App.IsReady() {
		go func() {
			for _, p := range files {
				mygo.App.AddRecentDocument(p)
			}
		}()
	}
}

func pushRecent(list *[]string, p string, n int) bool {
	if len(*list) > 0 && (*list)[0] == p {
		return false
	}
	*list = slices.Insert(slices.DeleteFunc(*list, func(x string) bool { return x == p }), 0, p)
	*list = (*list)[:min(len(*list), n)]
	return true
}

func (l *lime) removeRecentFolder(p string) {
	before := len(l.recent.Folders)
	l.recent.Folders = slices.DeleteFunc(l.recent.Folders, func(x string) bool { return x == p })
	if len(l.recent.Folders) == before {
		return
	}
	l.pruneWorkspaces()
	l.workspacesRev++
	l.refreshMenu()
	for _, w := range l.wins {
		w.touchPicker()
	}
}

func (l *lime) renameRecent(from, to string) {
	changed := false
	for _, list := range []*[]string{&l.recent.Files, &l.recent.Folders} {
		kept := (*list)[:0]
		for _, p := range *list {
			next := moved(p, from, to)
			changed = changed || next != p
			if !slices.Contains(kept, next) {
				kept = append(kept, next)
			}
		}
		*list = kept
	}
	l.renameWorkspace(from, to)
	if changed {
		l.refreshMenu()
		for _, w := range l.wins {
			w.touchPicker()
		}
	}
}

func (l *lime) clearRecent() {
	l.recent = recentList{}
	l.pruneWorkspaces()
	l.workspacesRev++
	l.refreshMenu()
	for _, w := range l.wins {
		w.touchPicker()
	}
	if mygo.App.IsReady() {
		go mygo.App.ClearRecentDocuments()
	}
}

func (l *lime) recentMenu() *mygo.MenuItem {
	items := []*mygo.MenuItem{l.menuItem(locales.MenuReopenClosedFile(), "reopen_last_file"), mygo.Separator()}
	for _, p := range l.recent.Files {
		items = append(items, l.recentItem(tildePath(p), func(a *app) { a.open([]string{p}) }))
	}
	if len(l.recent.Files) > 0 {
		items = append(items, mygo.Separator())
	}
	folders := l.recent.Folders[:min(len(l.recent.Folders), recentShown)]
	for _, p := range folders {
		items = append(items, l.recentItem(tildePath(p), func(a *app) { a.switchProject(p) }))
	}
	if len(folders) > 0 {
		items = append(items, mygo.Separator())
	}
	items = append(items, l.recentItem(locales.MenuClearItems(), func(a *app) { a.l.clearRecent() }))
	return &mygo.MenuItem{Label: locales.MenuOpenRecent(), Submenu: items}
}

func (l *lime) recentItem(label string, fn func(a *app)) *mygo.MenuItem {
	return &mygo.MenuItem{Label: label, Click: func(_ *mygo.MenuItem, w *mygo.Window) {
		if len(l.wins) == 0 {
			l.reopen()
		}
		if a := l.at(w); a != nil {
			a.win.Update(func() { fn(a) })
		}
	}}
}

func (a *app) showWorkspaces() {
	a.openProjectPicker()
}

// switchProject opens the folder or .sublime-project file at p: if another
// window already holds it, that window takes focus; otherwise this window
// snapshots its current project to session workspaces and replaces it in place.
func (l *lime) windowWithProject(p string) *app {
	for _, w := range l.wins {
		if w.projectKey() == p {
			return w
		}
	}
	return nil
}

func (a *app) focusOpenProject(p string) bool {
	w := a.l.windowWithProject(p)
	if w == nil {
		return false
	}
	a.l.addRecent(nil, []string{p})
	if w != a && w.win != nil {
		if w.win.IsMinimized() {
			w.win.Restore()
		}
		w.win.Focus()
	}
	return true
}

func (a *app) switchProject(p string) {
	p = filepath.Clean(p)
	a.closeProjectPicker()
	if a.focusOpenProject(p) {
		return
	}
	fi, err := os.Stat(p)
	if err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(p)), err.Error())
		return
	}
	if !fi.IsDir() {
		pf, err := readProject(p)
		if err != nil {
			go mygo.Dialog.Error(locales.DialogUnableToOpenProject(), err.Error())
			return
		}
		a.switchProjectFile(p, pf)
		return
	}
	a.switchProjectFolder(p)
}

func (a *app) switchProjectFolder(dir string) {
	dir = filepath.Clean(dir)
	a.switchProjectTarget(dir, func() {
		a.setFolderNoIndex(dir)
	}, func() {
		a.proj.folders = []string{dir}
		a.proj.path = ""
	})
}

func (a *app) switchProjectFile(path string, pf projectFile) {
	path = filepath.Clean(path)
	a.switchProjectTarget(path, func() {
		a.applyProjectFileNoIndex(path, pf)
	}, func() {
		a.proj.path = path
		a.proj.loadProjectFields(path, pf)
	})
}

func (a *app) switchProjectTarget(key string, loadFresh, refreshProj func()) {
	if a.focusOpenProject(key) {
		return
	}
	prevKey := a.projectKey()
	var carryDirty []*doc
	if prevKey != "" {
		a.l.addRecent(nil, []string{prevKey})
		a.l.saveWorkspace(a)
	} else {
		for _, d := range a.allDocs() {
			if d.dirty() {
				carryDirty = append(carryDirty, d)
			}
		}
	}

	if sw, ok := a.l.workspaces[key]; ok {
		a.restoreWorkspace(sw)
		refreshProj()
		var showCarried *doc
		for _, d := range carryDirty {
			if d.path != "" {
				if existing := a.docAt(d.path); existing != nil {
					if existing.dirty() {
						if existing.st.Buffer.String() == d.st.Buffer.String() && existing.lineEnding() == d.lineEnding() {
							showCarried = existing
							continue
						}
						// Preserve both conflicting unsaved edits: keep the workspace's
						// bound tab and detach the carried edit as an untitled buffer.
						d.path = ""
						d.disk = stamp{}
					} else if gi, di := a.locate(existing); gi >= 0 {
						a.groups[gi].docs[di] = d
						for mi, md := range a.mru {
							if md == existing {
								a.mru[mi] = d
							}
						}
						showCarried = d
						continue
					}
				}
			}
			a.groups[0].docs = append(a.groups[0].docs, d)
			showCarried = d
		}
		if showCarried != nil {
			a.show(showCarried)
		}
	} else {
		if prevKey != "" {
			a.resetDocs()
			a.newFile()
			a.marks = gitMarks{}
			a.git = gitRepo{gen: a.git.gen + 1}
			a.hist = history{gen: a.hist.gen + 1}
			a.changes = changes{gen: a.changes.gen + 1}
			a.remote = ""
		}
		loadFresh()
	}

	a.l.addRecent(nil, []string{key})
	a.indexFolders()
	a.readGit()
	a.l.syncDocWatches()
	a.touchAll()
}

// openProjectInNewWindow opens p in a new window, restoring its saved
// workspace snapshot if one exists.
func (a *app) openProjectInNewWindow(p string) {
	p = filepath.Clean(p)
	a.closeProjectPicker()
	if a.focusOpenProject(p) {
		return
	}
	fi, err := os.Stat(p)
	if err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(p)), err.Error())
		return
	}
	var pf projectFile
	if !fi.IsDir() {
		if pf, err = readProject(p); err != nil {
			go mygo.Dialog.Error(locales.DialogUnableToOpenProject(), err.Error())
			return
		}
	}
	b := a.l.newWindow()
	if sw, ok := a.l.workspaces[p]; ok {
		b.restoreWorkspace(sw)
		if fi.IsDir() {
			b.proj.folders = []string{p}
			b.proj.path = ""
		} else {
			b.proj.path = p
			b.proj.loadProjectFields(p, pf)
		}
	} else {
		b.newFile()
		if fi.IsDir() {
			b.setFolderNoIndex(p)
		} else {
			b.applyProjectFileNoIndex(p, pf)
		}
	}
	if a.win != nil {
		r := a.win.Bounds()
		b.makeWindow(mygo.Rectangle{X: r.X + 24, Y: r.Y + 24, Width: r.Width, Height: r.Height})
	}
	a.l.addRecent(nil, []string{p})
	b.indexFolders()
	b.readGit()
	a.l.syncDocWatches()
	b.touchAll()
}
