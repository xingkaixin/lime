package main

import (
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

// section is a group of the Changes tab's files, as Zed's git panel
// groups them by staging.
type section uint8

const (
	conflicted section = iota
	staged
	unstaged
)

type changes struct {
	root       string
	files      [3][]change
	treeOrder  [3][]int // indices into files, valid until the next status read
	gen        int      // counts the readings, for the last to win
	sel        *ui.Set[changeKey]
	cur        int
	rows       []changeRow
	rowsGen    int // dataGen reflected in rows; 0 means unbuilt
	dataGen    int
	rowsTree   bool
	closed     map[changeKey]bool
	message    string
	messageSig *ui.Signal[string]
	amend      bool
	amendSig   *ui.Signal[bool]
	draft      string

	amendGen    int
	amendLoaded bool
	committing  bool
}

func (w *changes) ensureSignals() {
	if w.sel == nil {
		w.sel = ui.NewSet[changeKey]()
	}
	if w.messageSig == nil {
		w.messageSig = ui.NewSignal(w.message)
	}
	if w.amendSig == nil {
		w.amendSig = ui.NewSignal(w.amend)
	}
}

// changeKey names a row of the Changes tab: a section's header, of no
// path, a folder of it, by its path and a slash, or a file of it.
type changeKey struct {
	sec  section
	path string
}

type changeRow struct {
	key   changeKey
	file  *change
	dir   string
	depth int
}

func (r changeRow) header() bool { return r.file == nil && r.dir == "" }

// readStatus reads the work tree's changes by section, as git status
// tells them. It blocks, so call it off the main thread.
func readStatus(root string) [3][]change {
	out, _ := runGit(root, "status", "--porcelain=v2", "-z", "--untracked-files=all")
	var files [3][]change
	f := strings.Split(out, "\x00")
	for i := 0; i < len(f); i++ {
		line := f[i]
		if len(line) < 3 {
			continue
		}
		switch line[0] {
		case '?':
			files[unstaged] = append(files[unstaged], change{status: '?', path: line[2:]})
		case 'u':
			files[conflicted] = append(files[conflicted], change{status: 'U', path: statusField(line, 10)})
		case '1', '2':
			ch := change{path: statusField(line, 8)}
			if line[0] == '2' && i+1 < len(f) {
				i++
				ch.path, ch.oldPath = statusField(line, 9), f[i]
			}
			if x := line[2]; x != '.' {
				in := ch
				in.status = statusKind(x)
				files[staged] = append(files[staged], in)
			}
			if y := line[3]; y != '.' {
				work := change{status: statusKind(y), path: ch.path}
				if y == 'R' || y == 'C' {
					work.oldPath = ch.oldPath
				}
				files[unstaged] = append(files[unstaged], work)
			}
		}
	}
	return files
}

// statusField is field n of a line of git status, from 0: the last, a
// path, may hold spaces.
func statusField(line string, n int) string {
	for range n {
		i := strings.IndexByte(line, ' ')
		if i < 0 {
			return ""
		}
		line = line[i+1:]
	}
	return line
}

// statusKind is the letter the tab shows: a copy shows as a rename, and
// a file whose type changed as modified.
func statusKind(c byte) byte {
	switch c {
	case 'C':
		return 'R'
	case 'T':
		return 'M'
	}
	return c
}

// readChanges reads the Changes tab again, keeping what shows until it is
// read.
func (a *app) readChanges() {
	root := a.git.root
	w := &a.changes
	if root != w.root {
		*w = changes{root: root, gen: w.gen, amendGen: w.amendGen + 1, cur: -1}
	}
	if root == "" {
		return
	}
	w.gen++
	gen := w.gen
	a.background(func() func() {
		files := readStatus(root)
		return func() {
			if w.gen == gen {
				w.files = files
				w.treeOrder = [3][]int{}
				w.dataGen++
			}
		}
	})
}

func (a *app) readWorktree() {
	if a.side == gitPanel {
		a.readChanges()
	}
	for _, d := range a.allDocs() {
		if cv := d.commit; cv != nil && cv.worktree() && cv.root == a.git.root {
			a.loadCommit(cv)
		}
	}
}

func (w *changes) ensureRows(tree bool) {
	if w.rowsGen != 0 && w.rowsGen == w.dataGen && w.rowsTree == tree {
		return
	}
	w.layRows(tree)
}

func (w *changes) layRows(tree bool) {
	w.rows = w.rows[:0]
	for _, sec := range []section{conflicted, staged, unstaged} {
		files := w.files[sec]
		if len(files) == 0 {
			continue
		}
		w.rows = append(w.rows, changeRow{key: changeKey{sec: sec}})
		if !tree {
			for i := range files {
				w.rows = append(w.rows, changeRow{key: changeKey{sec, files[i].path}, file: &files[i]})
			}
			continue
		}
		order := w.treeOrder[sec]
		if len(order) != len(files) {
			order = make([]int, len(files))
			for i := range order {
				order[i] = i
			}
			slices.SortFunc(order, func(i, j int) int { return treeCompare(files[i].path, files[j].path) })
			w.treeOrder[sec] = order
		}
		lastDir := ""
		closedPrefix := ""
		for _, i := range order {
			p := files[i].path
			if closedPrefix != "" {
				if strings.HasPrefix(p, closedPrefix) {
					continue
				}
				closedPrefix = ""
			}
			lastSlash := strings.LastIndexByte(p, '/')
			dir := ""
			if lastSlash >= 0 {
				dir = p[:lastSlash]
			}
			// Find the end of the shared directory prefix between dir and lastDir.
			commonEnd := 0
			depth := 0
			if dir != "" && lastDir != "" {
				n := min(len(dir), len(lastDir))
				k := 0
				for k < n && dir[k] == lastDir[k] {
					if dir[k] == '/' {
						commonEnd = k + 1
						depth++
					}
					k++
				}
				if k == len(dir) && (k == len(lastDir) || lastDir[k] == '/') {
					commonEnd = len(dir)
					depth++
				} else if k == len(lastDir) && dir[k] == '/' {
					commonEnd = len(lastDir) + 1
					depth++
				}
			}
			// Emit directory rows for segments in dir after commonEnd.
			if dir != "" && commonEnd < len(dir) {
				pos := commonEnd
				for {
					next := strings.IndexByte(dir[pos:], '/')
					var end int
					if next < 0 {
						end = len(dir)
					} else {
						end = pos + next
					}
					sub := dir[:end]
					key := changeKey{sec, p[:end+1]}
					w.rows = append(w.rows, changeRow{key: key, dir: sub, depth: depth})
					depth++
					if w.closed[key] {
						closedPrefix = p[:end+1]
						lastDir = sub
						break
					}
					if next < 0 {
						break
					}
					pos = end + 1
				}
				if closedPrefix != "" {
					continue
				}
			}
			lastDir = dir
			w.rows = append(w.rows, changeRow{key: changeKey{sec, p}, file: &files[i], depth: depth})
		}
	}
	if w.dataGen == 0 {
		w.dataGen = 1
	}
	w.rowsGen, w.rowsTree = w.dataGen, tree
}

func treeCompare(a, b string) int {
	for {
		ia := strings.IndexByte(a, '/')
		ib := strings.IndexByte(b, '/')
		aDir, bDir := ia >= 0, ib >= 0
		sa, sb := a, b
		if aDir {
			sa = a[:ia]
		}
		if bDir {
			sb = b[:ib]
		}
		if sa == sb {
			if !aDir && !bDir {
				return 0
			}
			if !aDir {
				return -1
			}
			if !bDir {
				return 1
			}
			a, b = a[ia+1:], b[ib+1:]
			continue
		}
		if aDir != bDir {
			if aDir {
				return -1
			}
			return 1
		}
		return strings.Compare(sa, sb)
	}
}

func (w *changes) under(sec section, dir string) []change {
	prefix := dir + "/"
	var files []change
	for _, f := range w.files[sec] {
		if strings.HasPrefix(f.path, prefix) {
			files = append(files, f)
		}
	}
	return files
}

func (a *app) stageFiles(files []change, unstage bool) {
	if len(files) == 0 {
		return
	}
	var paths strings.Builder
	for _, f := range files {
		paths.WriteString(f.path + "\x00")
		if f.oldPath != "" {
			paths.WriteString(f.oldPath + "\x00")
		}
	}
	// reset, unlike restore --staged, unstages before the first commit.
	cmd := []string{"--literal-pathspecs", "add", "--pathspec-from-file=-", "--pathspec-file-nul"}
	if unstage {
		cmd = []string{"--literal-pathspecs", "reset", "-q", "--pathspec-from-file=-", "--pathspec-file-nul"}
	}
	a.gitRunWith(paths.String(), nil, cmd...)
}

// chosen returns the files of sec chosen, or in a folder chosen. A file
// in conflict is staged alone, as it is resolved.
func (w *changes) chosen(sec section) []change {
	if sec == conflicted {
		return nil
	}
	var files []change
	for _, f := range w.files[sec] {
		in := w.sel.Has(changeKey{sec, f.path})
		for d := path.Dir(f.path); !in && d != "."; d = path.Dir(d) {
			in = w.sel.Has(changeKey{sec, d + "/"})
		}
		if in {
			files = append(files, f)
		}
	}
	return files
}

func (w *changes) toggle(k changeKey, open bool) {
	if w.closed == nil {
		w.closed = map[changeKey]bool{}
	}
	if w.closed[k] == !open {
		return
	}
	w.closed[k] = !open
	w.dataGen++
}

// stageChosen stages the files chosen, or unstages them as the row
// chosen last is staged, as Space does in Zed's git panel.
func (a *app) stageChosen() {
	w := &a.changes
	if w.cur < 0 || w.cur >= len(w.rows) {
		return
	}
	if w.rows[w.cur].key.sec == staged {
		a.stageFiles(w.chosen(staged), true)
		return
	}
	a.stageFiles(w.chosen(unstaged), false)
}

func (a *app) changeMenu(m *ui.Menu) {
	w := &a.changes
	toStage, toUnstage := w.chosen(unstaged), w.chosen(staged)
	m.Item(locales.ChangesStage()).Disabled(len(toStage) == 0).OnClick(func() {
		a.stageFiles(toStage, false)
	})
	m.Item(locales.ChangesUnstage()).Disabled(len(toUnstage) == 0).OnClick(func() {
		a.stageFiles(toUnstage, true)
	})
	// The website's git restores nothing, and browsers have no Trash.
	if runtime.GOOS == "js" {
		return
	}
	m.Separator()
	m.Item(locales.ChangesDiscard()).Disabled(len(toStage) == 0).OnClick(func() {
		a.confirmDiscard(toStage)
	})
}

func (a *app) confirm(message, detail, button string, yes func()) {
	a.confirmOr(message, detail, button, yes, nil)
}

func (a *app) confirmOr(message, detail, button string, yes, no func()) {
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageWarning,
			Message:            message,
			Detail:             detail,
			Buttons:            []string{button, locales.ButtonCancel()},
			CancelButton:       1,
			DestructiveButtons: []int{0},
		})
		if err == nil && res.Button == 0 {
			a.win.Update(yes)
		} else if no != nil {
			a.win.Update(no)
		}
	}()
}

// trashed reports whether discarding f, not staged, moves its file to
// the Trash: an untracked file, or one added with intent to add, whose
// text git has none of.
func trashed(f change) bool { return f.status == '?' || f.status == 'A' }

func (a *app) confirmDiscard(files []change) {
	var detail []string
	if slices.ContainsFunc(files, func(f change) bool { return !trashed(f) }) {
		detail = append(detail, locales.DialogDiscardLost())
	}
	if slices.ContainsFunc(files, trashed) {
		detail = append(detail, locales.DialogDiscardUntracked())
	}
	root := a.changes.root
	a.confirm(locales.DialogDiscardFiles(len(files)), strings.Join(detail, " "), locales.ButtonDiscard(), func() { a.discardFiles(root, files) })
}

// discardFiles discards the changes of files not staged: a tracked file
// takes the index's text again, and a new one moves to the Trash, whence
// it can come back.
func (a *app) discardFiles(root string, files []change) {
	var tracked, added strings.Builder
	var trash []string
	for _, f := range files {
		switch {
		case !trashed(f):
			tracked.WriteString(f.path + "\x00")
			continue
		case f.status == 'A':
			added.WriteString(f.path + "\x00")
		}
		trash = append(trash, filepath.Join(root, filepath.FromSlash(f.path)))
	}
	paths, unadd := tracked.String(), added.String()
	a.background(func() func() {
		var failed string
		var err error
		// A file added with intent to add leaves the index first: restore
		// would empty it.
		if unadd != "" {
			mu := repoLock(root)
			mu.Lock()
			_, err = gitWith(root, unadd, "--literal-pathspecs", "rm", "--cached", "-q", "--pathspec-from-file=-", "--pathspec-file-nul")
			mu.Unlock()
		}
		for i := 0; err == nil && i < len(trash); i++ {
			if err = mygo.Shell.TrashItem(trash[i]); err != nil {
				failed = trash[i]
			}
		}
		return func() {
			switch {
			case failed != "":
				go mygo.Dialog.Error(locales.DialogUnableToDelete(filepath.Base(failed)), err.Error())
			case err != nil:
				msg, _, _ := strings.Cut(err.Error(), "\n")
				a.notifyError(msg)
			}
			if paths != "" {
				a.gitRunIn(root, paths, nil, "--literal-pathspecs", "restore", "--pathspec-from-file=-", "--pathspec-file-nul")
				return
			}
			a.refreshFolders()
			a.readGit()
		}
	})
}

func (a *app) showChange(r changeRow) {
	if r.file == nil {
		return
	}
	switch r.key.sec {
	case conflicted:
		a.open([]string{filepath.Join(a.changes.root, filepath.FromSlash(r.file.path))})
	case staged:
		a.showCommit(commit{hash: stagedChanges}).at = r.file.path
	case unstaged:
		a.showCommit(commit{hash: unstagedChanges}).at = r.file.path
	}
}

const (
	changesTab = iota
	historyTab
)

func (a *app) gitTabs() {
	c := ui.Current()
	labels := []string{locales.GitChanges(), locales.GitHistory()}
	ui.Watch(func() int { return a.gitTabSig.Get() }, func(v, _ int) {
		if a.gitTab != v {
			a.gitTab = v
			a.touchSide()
		}
	})
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(0, 8), s.Align(s.Center), s.NoShrink(true),
		s.Height(func() s.Length {
			a.l.rev.Get()
			return s.Px(a.uiTabBarHeight())
		}),
	).Children(func() {
		tabs := ui.TabsBase(a.gitTabSig)
		tabs.List.Key("gitTabs").Style(
			s.Gap(2), s.Padding(2), s.Radius(7),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Background(a.shell().text.Alpha(0.06))
			}),
		).Children(func() {
			for i, label := range labels {
				idx := i
				t := tabs.Tab().Style(
					s.Padding(0, 12), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					colorFadeAnim,
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						c.Theme()
						ch := a.shell()
						attrs := []s.Attr{s.Height(max(22, a.uiFontSize(-1)+10))}
						if idx == a.gitTabSig.Get() {
							bg := ch.panel
							if a.scheme.dark {
								bg = ch.panel.Mix(ch.text, 0.14)
							}
							attrs = append(attrs, s.Background(bg), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Color: black.Alpha(0.10)}))
						} else {
							attrs = append(attrs, s.Background(s.Transparent), s.Shadow(s.BoxShadow{}))
						}
						return s.Of(attrs...)
					}),
				).Label(label)
				t.Children(func() {
					ui.Text(label).Style(s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						c.Theme()
						ch := a.shell()
						fg := ch.muted
						weight := s.Regular
						if idx == a.gitTabSig.Get() {
							fg = ch.text
							weight = s.Medium
						}
						return s.Of(s.FontSize(a.uiFontSize(-1)), s.FontWeight(weight), s.TextColor(fg))
					}))
				})
			}
		})
		ui.Box().Style(s.Grow(1))
		ui.Show(func() bool { return a.gitTabSig.Get() == changesTab }, func() {
			a.barButton(treeViewIcon, locales.ChangesViewAsTree(), func() bool {
				a.l.rev.Get()
				return a.set.GitTreeView
			}, func() {
				a.set.GitTreeView = !a.set.GitTreeView
				if a.changes.sel != nil {
					a.changes.sel.Clear()
				}
				a.l.saveSettings()
			})
		})
	})
}

var treeViewIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="M2.5 3.5h11M7.5 8h6M7.5 12.5h6M4.5 4v8.5h1M4.5 8h1" />
</svg>`))

func (a *app) changesView() {
	a.changes.ensureSignals()
	a.changesList()
	a.commitBox()
}

func (a *app) changesList() {
	c := ui.Current()
	w := &a.changes
	w.ensureSignals()
	getRows := func() []changeRow {
		a.sideRev.Get()
		a.l.rev.Get()
		w.ensureRows(a.set.GitTreeView)
		return slices.Clone(w.rows)
	}
	ui.Show(func() bool { return len(getRows()) == 0 }, func() {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(locales.ChangesNone()).Style(s.TextAlign(s.Center), s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().muted))
			}))
		})
	}, func() {
		list := ui.List(getRows, func(r changeRow) changeKey {
			return r.key
		}, func(r changeRow, lr ui.ListRow) {
			a.changeRow(r, lr)
		}).Header(func(r changeRow) bool {
			return r.header()
		}).SelectMany(w.sel).OnActivate(func(r changeRow) {
			if idx := slices.IndexFunc(w.rows, func(x changeRow) bool { return x.key == r.key }); idx >= 0 {
				w.cur = idx
			}
			a.showChange(r)
		})
		list.Style(s.Grow(1), s.Width(s.Fill)).Label(locales.GitChanges())
		el := list.Element
		el.OnShortcut(0, ui.KeySpace, func() { a.stageChosen() })
		el.OnShortcut(0, ui.KeyLeft, func() {
			if w.cur >= 0 && w.cur < len(w.rows) && w.rows[w.cur].dir != "" {
				w.toggle(w.rows[w.cur].key, false)
				a.touchSide()
			}
		})
		el.OnShortcut(0, ui.KeyRight, func() {
			if w.cur >= 0 && w.cur < len(w.rows) && w.rows[w.cur].dir != "" {
				w.toggle(w.rows[w.cur].key, true)
				a.touchSide()
			}
		})
	})
}

// commitArgs are the arguments of the git that commits the changes
// staged, or with none, the tracked files' changes, as Zed's Commit
// Tracked does, with the label of its button; ready when there are
// changes to commit and a message.
func (w *changes) commitArgs() (args []string, label string, ready bool) {
	args, label = []string{"commit", "-F", "-"}, locales.ChangesCommit()
	ready = len(w.files[staged]) > 0
	switch {
	case w.amend:
		// Amending may change the message alone.
		args, ready = []string{"commit", "--amend", "-F", "-"}, w.amendLoaded
	case !ready:
		args, label = []string{"commit", "-a", "-F", "-"}, locales.ChangesCommitTracked()
		ready = slices.ContainsFunc(w.files[unstaged], func(f change) bool { return f.status != '?' })
	}
	return args, label, ready && !w.committing && strings.TrimSpace(w.message) != ""
}

// amendChanged loads HEAD's message to amend it, keeping the one typed,
// which comes back as amend is off again.
func (a *app) amendChanged() {
	w := &a.changes
	w.amendGen++
	w.amendLoaded = false
	if !w.amend {
		w.message, w.draft = w.draft, ""
		if w.messageSig != nil {
			w.messageSig.Set(w.message)
		}
		return
	}
	before := w.message
	w.draft = before
	root, gen := w.root, w.amendGen
	a.background(func() func() {
		body, err := runGit(root, "show", "-s", "--format=%B", "HEAD")
		return func() {
			if !w.amend || w.root != root || w.amendGen != gen {
				return
			}
			if err != nil {
				w.amend, w.draft = false, ""
				if w.amendSig != nil {
					w.amendSig.Set(false)
				}
				msg, _, _ := strings.Cut(err.Error(), "\n")
				a.notifyError(msg)
				return
			}
			w.amendLoaded = true
			if w.message == before {
				w.message = strings.TrimSpace(body)
				if w.messageSig != nil {
					w.messageSig.Set(w.message)
				}
			}
		}
	})
}

// uncommit takes HEAD back into the staged changes after asking, as
// Zed's Uncommit does, and its message into the box when that is empty:
// not the first commit, which has no parent to go back to.
func (a *app) uncommit() {
	root := a.git.root
	a.background(func() func() {
		out, err := runGit(root, "log", "-1", "--format=%P%x00%B", "HEAD")
		parents, body, _ := strings.Cut(out, "\x00")
		body = strings.TrimSpace(body)
		detail := locales.DialogUncommitDetail()
		if headPushed(root) {
			detail += " " + locales.DialogPushedDetail()
		}
		return func() {
			switch n := len(strings.Fields(parents)); {
			case err != nil || n == 0:
				a.notifyError(locales.StatusNoParentCommit())
				return
			// A soft reset to the first parent would lose the others.
			case n > 1:
				a.notifyError(locales.StatusUncommitMerge())
				return
			}
			subject, _, _ := strings.Cut(body, "\n")
			a.confirm(locales.DialogUncommit(subject), detail, locales.ButtonUncommit(), func() {
				w := &a.changes
				a.gitRunIn(root, "", func() {
					if w.root == root && w.message == "" {
						w.message = body
						if w.messageSig != nil {
							w.messageSig.Set(body)
						}
					}
				}, "reset", "--soft", "HEAD~1")
			})
		}
	})
}

// headPushed reports whether the upstream has HEAD already, from which
// amending or uncommitting HEAD makes the branch diverge.
func headPushed(root string) bool {
	_, err := runGit(root, "merge-base", "--is-ancestor", "HEAD", "@{upstream}")
	return err == nil
}

func (w *changes) finishCommit(msg, draft string, gen int) {
	if w.amendGen != gen {
		return
	}
	if w.message == msg {
		w.message = draft
		if w.messageSig != nil {
			w.messageSig.Set(draft)
		}
	}
	w.amend, w.amendLoaded, w.draft = false, false, ""
	if w.amendSig != nil {
		w.amendSig.Set(false)
	}
}

// commitBox is the message of the commit to make and its button. The
// message clears once the commit is made, unless edited meanwhile, or
// after amending, is the one typed before.
func (a *app) commitBox() {
	c := ui.Current()
	w := &a.changes
	w.ensureSignals()
	ui.Watch(func() string { return w.messageSig.Get() }, func(v, _ string) {
		if w.message != v {
			w.message = v
			a.touchSide()
		}
	})
	ui.Watch(func() bool { return w.amendSig.Get() }, func(v, _ bool) {
		if w.amend != v {
			w.amend = v
			a.amendChanged()
			a.touchSide()
		}
	})
	commit := func() {
		args, _, ready := w.commitArgs()
		if !ready {
			return
		}
		msg, draft, root, gen := w.message, w.draft, w.root, w.amendGen
		amend := w.amend
		current := func() bool { return w.amendGen == gen && w.amend == amend && a.git.root == root }
		clearCommitting := func() {
			if w.root == root {
				w.committing = false
				a.touchSide()
			}
		}
		w.committing = true
		a.touchSide()
		run := func() {
			if !current() {
				clearCommitting()
				return
			}
			a.gitRunFinish(root, msg, func(err error) {
				clearCommitting()
				if err == nil {
					w.finishCommit(msg, draft, gen)
				}
			}, args...)
		}
		if !amend {
			run()
			return
		}
		a.background(func() func() {
			pushed := headPushed(root)
			return func() {
				if !current() {
					clearCommitting()
					return
				}
				if pushed {
					a.confirmOr(locales.DialogAmendPushed(), locales.DialogPushedDetail(), locales.ChangesCommit(), run, clearCommitting)
					return
				}
				run()
			}
		})
	}
	commitLabel := func() string {
		a.sideRev.Get()
		w.messageSig.Get()
		w.amendSig.Get()
		_, label, _ := w.commitArgs()
		return label
	}
	commitReady := func() bool {
		a.sideRev.Get()
		w.messageSig.Get()
		w.amendSig.Get()
		_, _, ready := w.commitArgs()
		return ready
	}
	ui.Column().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(8), s.Gap(6), s.BorderWidth(1, 0, 0, 0),
		s.BorderColor(func() s.Color {
			a.l.rev.Get()
			c.Theme()
			return a.shell().hair
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Checkbox(w.amendSig, locales.ChangesAmend()).Key("amend").Style(s.NoShrink(true))
			ui.Text(shortcutText(ui.Cmd, ui.KeyEnter)).Style(
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(a.shell().muted))
				}),
			)
		})
		ui.TextArea(w.messageSig).Lines(2, 10).Placeholder(locales.ChangesMessage()).
			Key("commitMessage").Style(s.MinHeight(0), s.Width(s.Fill)).
			Label(locales.ChangesMessage()).OnShortcut(ui.Cmd, ui.KeyEnter, commit)
		btn := ui.ButtonBase().Key("commit").Style(
			s.Width(s.Fill), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Background(s.Palette.Accent),
			s.Hover(s.Background(s.Palette.AccentHover)),
			s.Disabled(s.Opacity(0.5)),
			colorFadeAnim,
			s.Height(func() s.Length {
				a.l.rev.Get()
				return s.Px(max(28, c.Theme().FontSize+14))
			}),
		).Label(commitLabel).Disabled(func() bool { return !commitReady() }).OnClick(commit)
		btn.Children(func() { ui.Text(commitLabel).Style(s.FontWeight(s.Medium), s.TextColor(s.Palette.AccentText)) })
	})
}

func (a *app) stageBox(sec section, files func() []change, all bool) {
	on := ui.NewSignal(sec == staged)
	var label string
	switch {
	case all && sec == staged:
		label = locales.ChangesUnstageAll()
	case all:
		label = locales.ChangesStageAll()
	case sec == staged:
		label = locales.ChangesUnstage()
	default:
		label = locales.ChangesStage()
	}
	ui.Checkbox(on, "").Style(s.NoShrink(true)).Label(label).Tooltip(label).OnClick(func() {
		on.Set(sec == staged)
		a.stageFiles(files(), sec == staged)
	})
}

func (a *app) changeRow(r changeRow, lr ui.ListRow) {
	c := ui.Current()
	rowH := func() float32 {
		a.l.rev.Get()
		th := c.Theme()
		return max(float32(treeRowHeight), th.FontSize+13)
	}
	if r.header() {
		label := [...]string{locales.ChangesConflicts(), locales.ChangesStaged(), locales.ChangesUnstaged()}[r.key.sec]
		sec := r.key.sec
		ui.Row().Style(
			s.Width(s.Fill), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				th := c.Theme()
				topPad := float32(0)
				if lr.Index() > 0 {
					topPad = 6
				}
				return s.Of(s.Height(rowH()+topPad), s.Padding(topPad, th.Space(3), 0, th.Space(3)), s.Background(a.shell().bg))
			}),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Baseline), s.NoShrink(true)).Children(func() {
				ui.Text(label).Style(
					s.FontWeight(s.Semibold), s.SingleLine(true),
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						c.Theme()
						return s.Of(s.FontSize(a.uiFontSize(-1.5)), s.TextColor(a.shell().sub))
					}),
				)
				ui.Text(func() string {
					a.sideRev.Get()
					return strconv.Itoa(len(a.changes.files[sec]))
				}).Style(
					s.FontFeatures("tnum"), s.SingleLine(true),
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						c.Theme()
						return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(a.shell().muted))
					}),
				)
			})
			ui.Box().Style(s.Grow(1))
			if sec != conflicted {
				a.stageBox(sec, func() []change { return a.changes.files[sec] }, true)
			}
		})
		return
	}
	emphasized := func() bool { return lr.Selected() }
	textColor := func() s.Color {
		a.l.rev.Get()
		c.Theme()
		if emphasized() {
			return s.Palette.AccentText
		}
		return a.shell().text
	}
	mutedColor := func() s.Color {
		a.l.rev.Get()
		c.Theme()
		if emphasized() {
			return s.Palette.AccentText.Alpha(0.8)
		}
		return a.shell().muted
	}
	rowPadStyle := s.Dynamic(func() s.Attr {
		a.l.rev.Get()
		th := c.Theme()
		indent := th.Space(3) + (treeIcon+treeGap)*float32(r.depth)
		return s.Of(s.Height(rowH()), s.Padding(0, th.Space(3), 0, indent))
	})
	if r.dir != "" {
		sec, dir := r.key.sec, r.dir
		isOpen := func() bool {
			a.sideRev.Get()
			return !a.changes.closed[r.key]
		}
		lr.Element().Expanded(isOpen).ContextMenu(a.changeMenu).OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerRelease && ev.Button == 0 && ev.Mods&(ui.Cmd|ui.Shift) == 0 {
				a.changes.cur = lr.Index()
				a.changes.toggle(r.key, !isOpen())
				a.touchSide()
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(treeGap), s.Align(s.Center), rowPadStyle).Children(func() {
			ui.Dynamic(func() {
				a.l.rev.Get()
				c.Theme()
				ic := a.folderIcon(isOpen())
				if emphasized() {
					ic.color = textColor()
				}
				ic.view(treeIcon, ic.tint(mutedColor()))
			})
			ui.Text(path.Base(dir)).Style(s.TextColor(textColor), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			ui.Box().Style(s.Grow(1))
			a.stageBox(sec, func() []change { return a.changes.under(sec, dir) }, false)
		})
		return
	}
	p := r.file.path
	file := *r.file
	lr.Element().ContextMenu(a.changeMenu).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerRelease && ev.Button == 0 && ev.Mods&(ui.Cmd|ui.Shift) == 0 {
			a.changes.cur = lr.Index()
			a.showChange(r)
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(treeGap), s.Align(s.Center), rowPadStyle).Children(func() {
		ui.Dynamic(func() {
			a.l.rev.Get()
			c.Theme()
			ic := a.fileIcon(p)
			if emphasized() {
				ic.view(treeIcon, textColor())
			} else {
				ic.view(treeIcon, ic.tint(mutedColor()))
			}
		})
		ui.Text(path.Base(p)).Style(s.TextColor(textColor), s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true), s.MaxWidth(180))
		ui.Show(func() bool {
			a.l.rev.Get()
			return path.Dir(p) != "." && !a.set.GitTreeView
		}, func() {
			ui.Text(path.Dir(p)).Style(
				s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(mutedColor()))
				}),
			)
		})
		ui.Box().Style(s.Grow(1))
		ui.Text(string(file.status)).Style(
			s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				colors := a.scheme.editorTheme()
				tint := colors.Modified
				switch file.status {
				case 'A', '?':
					tint = colors.Added
				case 'D', 'U':
					tint = colors.Deleted
				}
				if emphasized() {
					tint = s.Palette.AccentText
				}
				return s.Of(s.Font(a.codeFont()), s.FontSize(a.uiFontSize(-1)), s.TextColor(tint))
			}),
		)
		a.stageBox(r.key.sec, func() []change { return []change{file} }, false)
	})
}
