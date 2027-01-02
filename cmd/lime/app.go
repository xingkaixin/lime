package main

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

type doc struct {
	keyAny   any
	tabEl    ui.Element
	editorEl ui.Element
	rev      *ui.Signal[uint64]
	path         string
	canonPath    string
	canonKey     string
	watchPath    string
	watchDir     string
	st           *editor.State
	columns      *columnDrag
	wordDrag     *wordDrag
	peak         int
	saved        editor.Snapshot
	disk         stamp
	base         string
	baseGen      int
	// checked is the version modified was found for: dirty compares the
	// text with saved once a version.
	checked  uint64
	modified bool
	diffAt   int
	tabSize  int
	indent   editor.IndentStyle
	// savedEnding is the line ending on disk, which the buffer changes
	// without a new version. cr has the lines end in \r alone, which the
	// buffer has as \n.
	savedEnding string
	cr          bool
	enc         *fileEncoding

	kind      docKind
	img       *ui.Bitmap
	loading   bool
	cmp       *comparison
	commit    *commitView
	results   *results
	md        *mdPreview
	symbols   symCacheEntry
	lex       lexCache
	words     *wordList
	scanning  bool
	asked     editor.CompletionRequest
	blame     *blaming
	caret     caretFx
	rampage   rampageFx
	prompting bool

	selStatVer    uint64
	selStatSels   []editor.Selection
	selStatChars  int
	selStatLines  int
	selStatLocale string
	selStatText   string
	selStatValid  bool

	draftID     string
	draftVer    uint64
	lazyInit    bool
	pendingSels [][2]int
}

func (d *doc) name() string {
	switch {
	case d.cmp != nil:
		return d.cmp.title()
	case d.commit != nil:
		return d.commit.title()
	case d.results != nil:
		return locales.FindResults()
	case d.md != nil:
		return d.md.title()
	case d.path == "":
		return locales.Untitled()
	}
	return filepath.Base(d.path)
}

// tabDirs returns the shortest parent folders that tell apart the files
// of docs with the same name, as Zed's and VS Code's tabs show them.
func tabDirs(docs []*doc) map[*doc]string {
	byName := make(map[string][]*doc)
	for _, d := range docs {
		if d.path != "" {
			name := d.name()
			byName[name] = append(byName[name], d)
		}
	}
	dirs := make(map[*doc]string)
	for _, same := range byName {
		if len(same) < 2 {
			continue
		}
		counts := make(map[string]int, len(same))
		for _, d := range same {
			dir := filepath.Dir(d.path)
			dirs[d] = dir
			// A whole relative directory like "src" also matches the tail of "a/src".
			counts[dir]++
			for i := range len(dir) {
				if dir[i] == filepath.Separator {
					counts[dir[i+1:]]++
				}
			}
		}
		for _, d := range same {
			dirs[d] = shortestDir(dirs[d], counts)
		}
	}
	return dirs
}

func shortestDir(dir string, counts map[string]int) string {
	for i := len(dir) - 1; i >= 0; i-- {
		if dir[i] == filepath.Separator && counts[dir[i+1:]] == 1 {
			return dir[i+1:]
		}
	}
	return dir
}

func (d *doc) source() *doc {
	if d.cmp != nil {
		return d.cmp.src
	}
	return d
}

func (d *doc) plain() bool { return d.kind == textDoc && d.cmp == nil && d.commit == nil }

func (d *doc) dirty() bool {
	if d.lineEnding() != d.savedEnding {
		return true
	}
	s := d.st.Buffer.Snapshot()
	if s.Version() == d.saved.Version() {
		return false
	}
	if s.Version() != d.checked {
		same, at := sameTextDiff(s, d.saved, d.diffAt)
		d.checked, d.modified, d.diffAt = s.Version(), !same, at
	}
	return d.modified
}

// sameText compares a and b a chunk at a time, without copying them.
func sameText(a, b editor.Snapshot) bool {
	same, _ := sameTextDiff(a, b, 0)
	return same
}

// sameTextDiff compares a and b a chunk at a time, probing hint first in O(log N)
// and returning the byte offset of the first detected mismatch.
func sameTextDiff(a, b editor.Snapshot, hint int) (bool, int) {
	n := a.Len()
	if n != b.Len() {
		return false, 0
	}
	if hint > 0 && hint < n {
		end := min(hint+64, n)
		if !sameRange(a, b, hint, end) {
			return false, hint
		}
	}
	same, off := true, 0
	a.Chunks(0, n, func(s string) bool {
		b.Chunks(off, off+len(s), func(t string) bool {
			if s[:len(t)] == t {
				off += len(t)
				s = s[len(t):]
				return true
			}
			for i := 0; i < len(t) && s[i] == t[i]; i++ {
				off++
			}
			same = false
			return false
		})
		return same
	})
	if same {
		return true, 0
	}
	return false, off
}

func sameRange(a, b editor.Snapshot, start, end int) bool {
	same, off := true, start
	a.Chunks(start, end, func(s string) bool {
		b.Chunks(off, off+len(s), func(t string) bool {
			if s[:len(t)] != t {
				same = false
				return false
			}
			off += len(t)
			s = s[len(t):]
			return true
		})
		return same
	})
	return same
}

type group struct {
	keyAny any
	docs   []*doc
	active int
	el             ui.Element
	bar            ui.Rect
	barEl          ui.Element
	scroll         float32
	scrollSig      *ui.Signal[float32]
	dragTickCancel func()
	shown          *doc
	at             int
	blank          *doc

	dirsCache map[*doc]string
	dirsDocs  []*doc
	dirsPaths []string
}

func (g *group) setScroll(v float32) {
	g.scroll = v
	if g.scrollSig != nil && g.scrollSig.Peek() != v {
		g.scrollSig.Set(v)
	}
}

func (g *group) scrollVal() float32 {
	if g.scrollSig == nil {
		g.scrollSig = ui.NewSignal(g.scroll)
	}
	return g.scrollSig.Get()
}

func (g *group) tabDirs() map[*doc]string {
	if len(g.docs) < 2 {
		clear(g.dirsDocs)
		g.dirsDocs = g.dirsDocs[:0]
		clear(g.dirsPaths)
		g.dirsPaths = g.dirsPaths[:0]
		g.dirsCache = nil
		return nil
	}
	same := len(g.dirsDocs) == len(g.docs)
	if same {
		for i, d := range g.docs {
			if g.dirsDocs[i] != d || g.dirsPaths[i] != d.path {
				same = false
				break
			}
		}
	}
	if same {
		return g.dirsCache
	}
	prevLen := len(g.dirsDocs)
	g.dirsDocs = append(g.dirsDocs[:0], g.docs...)
	if prevLen > len(g.dirsDocs) {
		clear(g.dirsDocs[len(g.dirsDocs):prevLen])
	}
	prevPaths := len(g.dirsPaths)
	g.dirsPaths = g.dirsPaths[:0]
	for _, d := range g.docs {
		g.dirsPaths = append(g.dirsPaths, d.path)
	}
	if prevPaths > len(g.dirsPaths) {
		clear(g.dirsPaths[len(g.dirsPaths):prevPaths])
	}
	g.dirsCache = tabDirs(g.docs)
	return g.dirsCache
}

func (g *group) current() *doc {
	if g.active < 0 || g.active >= len(g.docs) {
		return nil
	}
	return g.docs[g.active]
}

// placeholder is the editor an empty group shows, as Sublime Text's: what
// is typed in it opens a tab with the text (adopt).
func (g *group) placeholder() *doc {
	if g.blank == nil {
		g.blank = newDoc("", "")
		g.blank.st.NoFolding = true
	}
	return g.blank
}

func (a *app) adopt(g *group) {
	b := g.blank
	if b == nil || b.st.Buffer.Version() == 0 {
		return
	}
	g.blank = nil
	b.st.NoFolding = false
	a.set.display(b.st)
	b.st.Refresh()
	g.docs = append(g.docs, b)
	a.show(b)
}

// place is where the keyboard focus is: an editor of a group. A doc moved
// to another group is in another place, which asks for the focus anew.
type place struct {
	g *group
	d *doc
}

// layout is one of Sublime Text's layouts: cols×rows groups of the same
// size.
type layout struct {
	name       string
	label      func(locales.Messages) string
	cols, rows int
}

func (l layout) id() string { return "layout " + l.name }

var layouts = []layout{
	{"Single", locales.Messages.LayoutSingle, 1, 1}, {"Columns: 2", locales.Messages.LayoutColumns2, 2, 1},
	{"Columns: 3", locales.Messages.LayoutColumns3, 3, 1}, {"Columns: 4", locales.Messages.LayoutColumns4, 4, 1},
	{"Grid: 4", locales.Messages.LayoutGrid4, 2, 2}, {"Rows: 2", locales.Messages.LayoutRows2, 1, 2},
	{"Rows: 3", locales.Messages.LayoutRows3, 1, 3},
}

// layoutStyle is how the groups sit in the window: compact ones meet at
// a line, comfortable ones are cards with room between them.
type layoutStyle struct {
	name  string
	label func(locales.Messages) string
}

func (s layoutStyle) id() string { return "layout_style " + s.name }

const (
	compactLayout     = "compact"
	comfortableLayout = "comfortable"
)

var layoutStyles = []layoutStyle{
	{compactLayout, locales.Messages.LayoutCompact}, {comfortableLayout, locales.Messages.LayoutComfortable},
}

func layoutOf(cols, rows int) layout {
	for _, l := range layouts {
		if l.cols == cols && l.rows == rows {
			return l
		}
	}
	return layouts[0]
}

type lime struct {
	dir    string // keeps the settings and the session; "" keeps none, as in tests
	set    settings
	wins   []*app
	last   *app // the window last focused, which the menu goes to
	menu          *mygo.Menu
	keys          *keymap
	recent        recentList
	workspaces    map[string]sessionWindow
	workspacesRev uint64

	menuPaused bool

	// setErr is why settings.json does not parse: nothing writes over the
	// file until it does.
	setErr error

	themeSource    mygo.ThemeSource
	menuState      menuStateKey
	avatars        map[string]*ui.Signal[*ui.Bitmap]
	fonts          *fontLists
	sessionMu      sync.Mutex
	sessionKey     string
	sessionKeyBuf  []byte
	sessionKeyGen  uint64
	sessionGen     uint64
	autosaving     bool
	pendingSession *session
	pendingGen     uint64
	writing        sync.Mutex
	written        uint64
	draftMu        sync.Mutex
	writtenDrafts  map[string]struct{}
	lastLiveDrafts map[string]struct{}
	draftsSynced   bool
	lastReclaim    time.Time
	needReclaim    bool
	quitting       bool
	ready          bool
	closingTabs    *app
	docWatches     docWatchSet
	rev            *ui.Signal[uint64]
}

type app struct {
	l   *lime
	win *mygo.Window
	set *settings

	groups           []*group
	layout           layout
	cols             []float32
	rows             []float32
	focus            int
	focused          place
	mru              []*doc
	cycle            []*doc
	cycleAt          int
	cycleFrom        *doc
	cycleReveal      bool
	closed           []string
	chordKeyUp       ui.Key
	revealPath       string
	chord            bool
	title            string
	scheme           *scheme
	panel            *panel
	projPicker       *projectPicker
	scroll           *peek
	jumps            jumps
	find             finding
	fif              findInFiles
	proj             project
	marks            gitMarks
	git              gitRepo
	hist             history
	changes          changes
	gitTab           int
	remote           string
	side             sidePanel
	term             terminalDock
	termFocused      bool
	termPanelFocused bool
	bounds           mygo.Rectangle
	drag             *tabDrag
	prefs            prefs
	notice           notice
	others           *tabWords

	reloading     bool
	reloadAll     bool
	reloadPending map[*doc]bool
	closingPrompt bool
	messageDialog func(mygo.MessageOptions) (mygo.MessageResult, error)
	saveDialog    func(mygo.SaveDialogOptions) (string, error)

	uiThemeBase   *ui.Theme
	uiThemeCached *ui.Theme

	boundKM        *keymap
	boundKeys      []boundShortcut
	boundChordKeys []boundShortcut

	titleDoc   *doc
	titlePath  string
	titleName  string
	titleDirty bool

	posDoc      *doc
	posVer      uint64
	posLine     int
	posByteCol  int
	posCol      int
	posLocale   string
	posLineText string
	posColText  string

	layoutRev    *ui.Signal[uint64]
	tabsRev      *ui.Signal[uint64]
	sideRev      *ui.Signal[uint64]
	panelRev     *ui.Signal[uint64]
	pickerRev    *ui.Signal[uint64]
	fifRev       *ui.Signal[uint64]
	termRev      *ui.Signal[uint64]
	statusRev    *ui.Signal[uint64]
	dragRev      *ui.Signal[uint64]
	chordSig     *ui.Signal[bool]
	focusedSig   *ui.Signal[place]
	sideBarW     *ui.Signal[float32]
	gitTabSig    *ui.Signal[int]
	termSplitSig *ui.Signal[float32]
	ctx          *ui.Context
}

type boundShortcut struct {
	id   string
	mods ui.Modifiers
	key  ui.Key
	fn   func()
}

var nextElemID atomic.Uint64

type (
	docElemKey     uint64
	groupElemKey   uint64
	termTabElemKey uint64
)

func bump(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func (a *app) touchLayout() { bump(a.layoutRev) }
func (a *app) touchSide()   { bump(a.sideRev) }
func (a *app) touchPicker() { bump(a.pickerRev) }
func (a *app) touchPanel()  { bump(a.panelRev) }
func (a *app) touchFif()    { bump(a.fifRev) }
func (a *app) touchTerm()   { bump(a.termRev) }
func (a *app) touchDrag()   { bump(a.dragRev) }

func (a *app) touchTabs() {
	if a.l.closingTabs != a {
		bump(a.tabsRev)
	}
}

func (a *app) touchStatus() {
	if a.l.closingTabs != a {
		bump(a.statusRev)
	}
}

func (a *app) setChord(on bool) {
	a.chord = on
	if a.chordSig != nil {
		a.chordSig.Set(on)
	}
}

func (a *app) setFocused(p place) {
	a.focused = p
	if a.focusedSig != nil {
		a.focusedSig.Set(p)
	}
}

func (a *app) setGitTab(tab int) {
	a.gitTab = tab
	if a.gitTabSig != nil {
		a.gitTabSig.Set(tab)
	}
}

func (a *app) touchAll() {
	a.touchLayout()
	a.touchTabs()
	a.touchSide()
	a.touchPanel()
	a.touchPicker()
	a.touchFif()
	a.touchTerm()
	a.touchStatus()
	a.touchDrag()
	if a.chordSig != nil {
		a.chordSig.Set(a.chord)
	}
	if a.focusedSig != nil {
		a.focusedSig.Set(a.focused)
	}
	if a.gitTabSig != nil {
		a.gitTabSig.Set(a.gitTab)
	}
	if a.sideBarW != nil && a.set != nil && a.set.SideBarWidth > 0 && a.sideBarW.Peek() != a.set.SideBarWidth {
		a.sideBarW.Set(a.set.SideBarWidth)
	}
	if a.termSplitSig != nil && a.set != nil {
		pct := a.set.TerminalSplit
		if pct < 20 || pct > 85 {
			pct = defaultTerminalSplit
			a.set.TerminalSplit = pct
		}
		if a.termSplitSig.Peek() != pct {
			a.termSplitSig.Set(pct)
		}
	}
}

func newLime(dir string) *lime {
	set, err := loadSettings(dir)
	l := &lime{dir: dir, set: set, setErr: err, workspaces: make(map[string]sessionWindow), rev: ui.NewSignal[uint64](0)}
	l.keys = newKeymap(l.set.Keys)
	return l
}

func newApp(dir string) *app { return newLime(dir).newWindow() }

func (l *lime) newWindow() *app {
	sbW := l.set.SideBarWidth
	if sbW <= 0 {
		sbW = 220
	}
	termPct := l.set.TerminalSplit
	if termPct < 20 || termPct > 85 {
		termPct = defaultTerminalSplit
	}
	a := &app{
		l:            l,
		set:          &l.set,
		layout:       layouts[0],
		groups:       []*group{{active: -1}},
		find:         finding{rev: ui.NewSignal[uint64](0)},
		term:         terminalDock{active: -1, findQuerySig: ui.NewSignal("")},
		layoutRev:    ui.NewSignal[uint64](0),
		tabsRev:      ui.NewSignal[uint64](0),
		sideRev:      ui.NewSignal[uint64](0),
		panelRev:     ui.NewSignal[uint64](0),
		pickerRev:    ui.NewSignal[uint64](0),
		fifRev:       ui.NewSignal[uint64](0),
		termRev:      ui.NewSignal[uint64](0),
		statusRev:    ui.NewSignal[uint64](0),
		dragRev:      ui.NewSignal[uint64](0),
		chordSig:     ui.NewSignal(false),
		focusedSig:   ui.NewSignal(place{}),
		sideBarW:     ui.NewSignal(sbW),
		termSplitSig: ui.NewSignal(termPct),
	}
	a.scheme = l.set.scheme(true)
	if l.set.SideBar {
		a.side = filesPanel
	}
	l.wins = append(l.wins, a)
	if l.last == nil {
		l.last = a
	}
	return a
}

func (l *lime) at(w *mygo.Window) *app {
	for _, a := range l.wins {
		if w != nil && a.win == w {
			return a
		}
	}
	return l.last
}

func (l *lime) owner(d *doc) *app {
	for _, a := range l.wins {
		if gi, _ := a.locate(d); gi >= 0 {
			return a
		}
	}
	return nil
}

func (a *app) group() *group { return a.groups[a.focus] }
func (a *app) current() *doc { return a.group().current() }
func (a *app) docCount() int {
	n := 0
	for _, g := range a.groups {
		n += len(g.docs)
	}
	return n
}
func (a *app) allDocs() []*doc {
	var docs []*doc
	for _, g := range a.groups {
		docs = append(docs, g.docs...)
	}
	return docs
}

func (a *app) locate(d *doc) (gi, i int) {
	for gi, g := range a.groups {
		if i := slices.Index(g.docs, d); i >= 0 {
			return gi, i
		}
	}
	return -1, -1
}

func (a *app) show(d *doc) {
	gi, i := a.locate(d)
	if gi < 0 {
		return
	}
	d.ensureReady()
	g := a.groups[gi]
	g.active, a.focus = i, gi
	a.setFocused(place{g, d})
	if a.cycle == nil {
		a.touch(d)
	}
	a.touchTabs()
	a.touchStatus()
}

func (a *app) focusGroup(gi int) {
	if gi < 0 || gi >= len(a.groups) {
		return
	}
	g := a.groups[gi]
	if d := g.current(); d != nil {
		a.show(d)
		return
	}
	a.focus = gi
	a.setFocused(place{g, g.placeholder()})
	a.touchTabs()
	a.touchStatus()
}

func (a *app) touch(d *doc) {
	if len(a.mru) > 0 && a.mru[0] == d {
		return
	}
	if i := slices.Index(a.mru, d); i > 0 {
		copy(a.mru[1:i+1], a.mru[:i])
		a.mru[0] = d
		return
	}
	a.mru = append(a.mru, nil)
	copy(a.mru[1:], a.mru[:len(a.mru)-1])
	a.mru[0] = d
}

func (a *app) syncFocus(ctrlHeld bool) {
	if a.cycle != nil && !ctrlHeld {
		a.commitCycle()
	}
	p := a.focused
	if p.d == nil {
		return
	}
	if gi := slices.Index(a.groups, p.g); gi >= 0 && gi != a.focus {
		a.focus = gi
		a.touchTabs()
		a.touchStatus()
	}
	if a.cycle == nil && p.d != p.g.blank && (len(a.mru) == 0 || a.mru[0] != p.d) {
		a.touch(p.d)
	}
	// Only a text's editor binds the focus: a place that no element binds
	// would wait for one, and leave the focus the user moves unfollowed.
	if p.d.kind != textDoc && p.d.kind != findDoc {
		a.setFocused(place{})
	}
}

// cycleTabs is Sublime Text's next_view_in_stack: Ctrl+Tab walks the
// tabs in the order they were used for as long as Ctrl is held.
func (a *app) cycleTabs(step int) {
	if a.cycle == nil {
		if len(a.mru) < 2 {
			return
		}
		if a.panel != nil {
			a.cancelPanel()
		}
		a.cycle, a.cycleAt, a.cycleFrom = slices.Clone(a.mru), 0, a.current()
	}
	n := len(a.cycle)
	if n == 0 {
		return
	}
	a.cycleAt = ((a.cycleAt+step)%n + n) % n
	a.cycleReveal = true
	a.show(a.cycle[a.cycleAt])
	a.touchPanel()
}

func (a *app) commitCycle() {
	if a.cycle == nil {
		return
	}
	var d *doc
	if a.cycleAt >= 0 && a.cycleAt < len(a.cycle) {
		d = a.cycle[a.cycleAt]
	}
	a.cycle, a.cycleAt, a.cycleFrom, a.cycleReveal = nil, 0, nil, false
	if d != nil {
		a.show(d)
	}
	a.touchPanel()
}

func (a *app) cancelCycle() {
	if a.cycle == nil {
		return
	}
	from := a.cycleFrom
	a.cycle, a.cycleAt, a.cycleFrom, a.cycleReveal = nil, 0, nil, false
	if from != nil {
		a.show(from)
	}
	a.touchPanel()
}

func newDoc(path, text string) *doc {
	d := newDocWithStamp(path, text, stamp{})
	if path != "" {
		d.disk = stampOf(path)
	}
	return d
}

func newDocWithStamp(path, text string, disk stamp) *doc {
	text, ending := splitLines(text)
	buf := editor.NewBuffer(text)
	d := &doc{keyAny: docElemKey(nextElemID.Add(1)), rev: ui.NewSignal[uint64](0), path: path, st: &editor.State{Buffer: buf, Bindings: editorKeys, NoActiveLine: true}, peak: buf.Len(), saved: buf.Snapshot(), savedEnding: ending}
	d.setLineEnding(ending)
	if path != "" {
		buf.SetLanguage(editor.LanguageFor(path))
		d.disk = disk
	}
	return d
}

// ensureReady materializes deferred DiffBase and selections on first display so
// restoring many inactive tabs skips duplicate buffers and editor font-metric init.
func (d *doc) ensureReady() {
	if d == nil {
		return
	}
	if d.lazyInit {
		d.lazyInit = false
		if len(d.pendingSels) > 0 && d.st != nil {
			n := d.st.Buffer.Len()
			sels := make([]editor.Selection, len(d.pendingSels))
			for i, s := range d.pendingSels {
				sels[i] = editor.Selection{Anchor: min(max(s[0], 0), n), Head: min(max(s[1], 0), n)}
			}
			d.st.SetSelections(sels...)
		}
		d.pendingSels = nil
	}
	if d.path == "" || d.kind != textDoc || d.st == nil || d.st.DiffBase != nil || d.base != "" {
		return
	}
	if d.saved.Len() <= largeFile {
		d.diffDisk()
	}
}

// stamp tells a file's versions apart, as Sublime Text does to reload a
// file another app changed.
type stamp struct {
	mod  time.Time
	size int64
}

func stampOf(path string) stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}
	}
	return stamp{fi.ModTime(), fi.Size()}
}

func (d *doc) changedOnDisk() bool {
	if d.path == "" {
		return false
	}
	now := stampOf(d.path)
	return now != (stamp{}) && now != d.disk
}

func (a *app) reloadFromDisk(d *doc) {
	if d.path == "" {
		return
	}
	raw, err := readText(d.path)
	if err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(d.path)), err.Error())
		return
	}
	text, enc := reopenText(raw, d.encoding(), a.set.FallbackEncoding)
	text, ending := splitLines(text)
	d.canonPath = ""
	d.disk = stampOf(d.path)
	d.enc = enc
	d.st.Buffer.Set(text)
	d.setLineEnding(ending)
	d.savedEnding = ending
	d.st.Buffer.MarkSaved()
	d.saved = d.st.Buffer.Snapshot()
	if d.base == "" || d.saved.Len() > largeFile {
		d.diffDisk()
	}
	a.l.diskChanged(d)
	a.readBases(d)
}

type reload struct {
	d         *doc
	path      string
	was, disk stamp
	text      string
	enc       *fileEncoding
}

// changedOnDisk reads the files of the window's tabs that changed since
// they were opened or saved. It blocks, so call it off the main thread.
func changedOnDisk(docs []*doc, paths []string, stamps []stamp, encs []*fileEncoding, fallback string) []reload {
	var rs []reload
	for i, d := range docs {
		now := stampOf(paths[i])
		if now == stamps[i] || now == (stamp{}) {
			continue
		}
		if raw, err := readText(paths[i]); err == nil {
			text, enc := reopenText(raw, encs[i], fallback)
			rs = append(rs, reload{d, paths[i], stamps[i], now, text, enc})
		}
	}
	return rs
}

func (a *app) reloadChanged() {
	if a.reloading {
		a.reloadAll = true
		return
	}
	var docs []*doc
	for _, d := range a.allDocs() {
		if d.path != "" && d.kind == textDoc && d.cmp == nil {
			docs = append(docs, d)
		}
	}
	if len(docs) == 0 {
		return
	}
	a.readBases(docs...)
	a.startReload(docs, false)
}

func (a *app) reloadDocs(targets []*doc) {
	var docs []*doc
	for _, d := range targets {
		if d != nil && d.path != "" && d.kind == textDoc && d.cmp == nil && !d.dirty() {
			docs = append(docs, d)
		}
	}
	if len(docs) == 0 {
		return
	}
	if a.reloading {
		if !a.reloadAll {
			if a.reloadPending == nil {
				a.reloadPending = make(map[*doc]bool, len(docs))
			}
			for _, d := range docs {
				a.reloadPending[d] = true
			}
		}
		return
	}
	a.startReload(docs, true)
}

func (a *app) startReload(docs []*doc, refreshBases bool) {
	paths := make([]string, len(docs))
	stamps := make([]stamp, len(docs))
	encs := make([]*fileEncoding, len(docs))
	for i, d := range docs {
		paths[i], stamps[i], encs[i] = d.path, d.disk, d.encoding()
	}
	a.reloading = true
	fallback := a.set.FallbackEncoding
	a.background(func() func() {
		rs := changedOnDisk(docs, paths, stamps, encs, fallback)
		return func() { a.applyReloadsWith(rs, refreshBases) }
	})
}

func (a *app) applyReloads(rs []reload) { a.applyReloadsWith(rs, false) }

func (a *app) applyReloadsWith(rs []reload, refreshBases bool) {
	var reloaded []*doc
	for _, r := range rs {
		d := r.d
		if gi, _ := a.locate(d); gi < 0 || d.path != r.path || d.disk != r.was || d.dirty() {
			continue
		}
		d.disk = r.disk
		text, ending := splitLines(r.text)
		d.enc = r.enc
		d.st.Buffer.Set(text)
		d.setLineEnding(ending)
		d.savedEnding = ending
		d.st.Buffer.MarkSaved()
		d.saved = d.st.Buffer.Snapshot()
		if d.base == "" || d.saved.Len() > largeFile {
			d.diffDisk()
		}
		a.l.diskChanged(d)
		if refreshBases {
			reloaded = append(reloaded, d)
		}
	}
	if len(reloaded) > 0 {
		a.readBases(reloaded...)
	}
	a.reloading = false
	if a.reloadAll {
		a.reloadAll = false
		clear(a.reloadPending)
		a.reloadChanged()
		return
	}
	if len(a.reloadPending) > 0 {
		var pending []*doc
		for _, d := range a.allDocs() {
			if a.reloadPending[d] {
				pending = append(pending, d)
			}
		}
		clear(a.reloadPending)
		if len(pending) > 0 {
			a.reloadDocs(pending)
		}
	}
}

// largeFile is the size from which a file opens lighter. The gutter does
// not mark its changes: the DiffBase would hold a second copy of the
// text, which the editor compares line by line with the first as the
// file opens and is saved.
const largeFile = 16 << 20

func (a *app) add(path, text string) *doc {
	return a.addDoc(newDoc(path, text))
}

// foldBucketKey maps s to a canonical bucket key whose equality matches
// strings.EqualFold (including Unicode fold classes like Σ/σ/ς, k/K/K, s/S/ſ).
func foldBucketKey(s string) string {
	var buf [128]byte
	allASCII := true
	hasLower := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			allASCII = false
			break
		}
		if c >= 'a' && c <= 'z' {
			hasLower = true
		}
	}
	if allASCII {
		if !hasLower {
			return s
		}
		if len(s) <= len(buf) {
			for i := 0; i < len(s); i++ {
				c := s[i]
				if c >= 'a' && c <= 'z' {
					c -= 'a' - 'A'
				}
				buf[i] = c
			}
			return string(buf[:len(s)])
		}
		b := make([]byte, len(s))
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			b[i] = c
		}
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		minR := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < minR {
				minR = f
			}
		}
		sb.WriteRune(minR)
	}
	return sb.String()
}

func (a *app) addDoc(d *doc) *doc {
	a.addDocNoWatch(d)
	a.l.syncDocWatches()
	return d
}

func (a *app) addDocNoWatch(d *doc) *doc {
	g := a.group()
	// An empty untitled tab that was never touched gives way to the file.
	if cur := g.current(); d.path != "" && cur != nil && cur.kind == textDoc && cur.path == "" && cur.st.Buffer.Len() == 0 && !cur.dirty() {
		g.docs[g.active] = d
		a.mru = slices.DeleteFunc(a.mru, func(x *doc) bool { return x == cur })
		a.jumps.forget(cur)
		a.closeViews(cur)
	} else {
		g.docs = append(g.docs, d)
	}
	a.show(d)
	return d
}

func (a *app) newFile() { a.add("", "") }

func (a *app) open(paths []string) {
	type prepared struct {
		path      string
		canon     string
		isDir     bool
		isSymlink bool
		exist     *doc
		kind      docKind
		text      string
		enc       *fileEncoding
		disk      stamp
		err       error
	}
	type canonDoc struct {
		canon string
		d     *doc
	}
	items := make([]prepared, len(paths))
	var folders []string
	var dirTarget *app
	for i, p := range paths {
		p, _ = filepath.Abs(p)
		items[i].path = p
		fi, err := os.Lstat(p)
		if err == nil && fi.Mode()&os.ModeSymlink != 0 {
			items[i].isSymlink = true
			fi, err = os.Stat(p)
		}
		if err == nil && fi.IsDir() {
			items[i].isDir = true
			if w := a.l.windowWithProject(p); w != nil && w != a {
				a.focusOpenProject(p)
				dirTarget = w
			} else if a.projectKey() != p {
				a.switchProjectFolder(p)
			}
			folders = append(folders, p)
			continue
		}
		if err == nil {
			items[i].disk = stamp{fi.ModTime(), fi.Size()}
		}
	}
	if dirTarget != nil {
		var rest []string
		for _, it := range items {
			if !it.isDir {
				rest = append(rest, it.path)
			}
		}
		if len(rest) > 0 {
			dirTarget.open(rest)
		}
		return
	}
	var dirCache map[string]string
	canonOf := func(p string, isSymlink bool) string {
		if dirCache == nil {
			dirCache = make(map[string]string)
		}
		return openedPathKeyInDir(p, isSymlink, dirCache)
	}
	var openExact map[string]*doc
	var openFold map[string][]canonDoc
	if len(paths) > 1 {
		for _, g := range a.groups {
			for _, d := range g.docs {
				if d.path == "" {
					continue
				}
				if openExact == nil {
					openExact = make(map[string]*doc)
					openFold = make(map[string][]canonDoc)
				}
				if _, exists := openExact[d.path]; !exists {
					openExact[d.path] = d
				}
				ck := d.canonicalKey()
				fk := foldBucketKey(ck)
				openFold[fk] = append(openFold[fk], canonDoc{ck, d})
			}
		}
	}
	findOpen := func(p string, isSymlink bool) (*doc, string) {
		if openExact == nil {
			if len(paths) > 1 {
				return nil, ""
			}
			return a.docAtWithKey(p, isSymlink, dirCache)
		}
		if d := openExact[p]; d != nil {
			return d, ""
		}
		keyP := canonOf(p, isSymlink)
		for _, e := range openFold[foldBucketKey(keyP)] {
			if sameOpenedKeys(e.canon, keyP) {
				return e.d, keyP
			}
		}
		return nil, keyP
	}
	var toRead []int
	for i := range items {
		if items[i].isDir {
			continue
		}
		if d, ck := findOpen(items[i].path, items[i].isSymlink); d != nil {
			items[i].exist = d
			continue
		} else {
			items[i].canon = ck
		}
		toRead = append(toRead, i)
	}
	fallback := a.set.FallbackEncoding
	readOne := func(idx int) {
		p := items[idx].path
		k, raw, st, err := readOpenWithStamp(p, items[idx].disk)
		items[idx].kind, items[idx].disk, items[idx].err = k, st, err
		if err == nil && k == textDoc {
			items[idx].text, items[idx].enc = openText(raw, fallback)
		}
	}
	if len(toRead) >= 8 {
		var wg sync.WaitGroup
		slots := make(chan struct{}, min(len(toRead), 4))
		for _, idx := range toRead {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				readOne(idx)
			})
		}
		wg.Wait()
	} else {
		for _, idx := range toRead {
			readOne(idx)
		}
	}

	var files []string
	var added []*doc
	seen := make(map[string]*doc, len(items))
	var seenCanon map[string][]canonDoc
	if len(items) > 1 {
		seenCanon = make(map[string][]canonDoc, len(items))
	}
	watchesDirty := false
	for _, it := range items {
		if it.isDir {
			continue
		}
		if it.exist != nil {
			a.show(it.exist)
			continue
		}
		if d := seen[it.path]; d != nil {
			a.show(d)
			continue
		}
		keyP := it.canon
		var foldKey string
		if seenCanon != nil {
			if keyP == "" {
				keyP = canonOf(it.path, it.isSymlink)
			}
			foldKey = foldBucketKey(keyP)
			var match *doc
			for _, e := range seenCanon[foldKey] {
				if sameOpenedKeys(e.canon, keyP) {
					match = e.d
					break
				}
			}
			if match != nil {
				a.show(match)
				continue
			}
		}
		if it.err != nil {
			go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(it.path)), it.err.Error())
			continue
		}
		if it.kind != textDoc {
			d := newDocWithStamp(it.path, "", it.disk)
			if keyP != "" {
				d.canonPath, d.canonKey = d.path, keyP
			}
			d.kind = it.kind
			a.addDocNoWatch(d)
			watchesDirty = true
			seen[it.path] = d
			if seenCanon != nil {
				seenCanon[foldKey] = append(seenCanon[foldKey], canonDoc{keyP, d})
			}
			files = append(files, it.path)
			continue
		}
		d := newDocWithStamp(it.path, it.text, it.disk)
		if keyP != "" {
			d.canonPath, d.canonKey = d.path, keyP
		}
		a.addDocNoWatch(d)
		watchesDirty = true
		d.enc = it.enc
		if a.set.DetectIndentation {
			d.guessIndent()
		}
		seen[it.path] = d
		if seenCanon != nil {
			seenCanon[foldKey] = append(seenCanon[foldKey], canonDoc{keyP, d})
		}
		added = append(added, d)
		files = append(files, it.path)
	}
	if watchesDirty {
		a.l.syncDocWatches()
	}
	// A window not made yet reads them as it comes to the front, rather
	// than hold up the launch.
	if a.win != nil {
		a.readBases(added...)
	}
	a.l.addRecent(files, folders)
}

func readOpen(path string) (docKind, string, error) {
	k, s, _, err := readOpenWithStamp(path, stamp{})
	return k, s, err
}

var readBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64<<10)
		return &b
	},
}

func readOpenWithStamp(path string, st stamp) (docKind, string, stamp, error) {
	if slices.Contains(imageExts, strings.ToLower(filepath.Ext(path))) {
		if st == (stamp{}) {
			fi, err := os.Stat(path)
			if err != nil {
				return textDoc, "", stamp{}, err
			}
			st = stamp{fi.ModTime(), fi.Size()}
		}
		return imageDoc, "", st, nil
	}
	return readOpenedFile(path, st, true)
}

func readOpenedFile(path string, st stamp, checkBinary bool) (docKind, string, stamp, error) {
	f, err := os.Open(path)
	if err != nil {
		return textDoc, "", stamp{}, err
	}
	defer f.Close()
	bp := readBufPool.Get().(*[]byte)
	defer readBufPool.Put(bp)
	buf := *bp

	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return textDoc, "", st, readErr
	}
	if st == (stamp{}) {
		if fi, serr := f.Stat(); serr == nil {
			st = stamp{fi.ModTime(), fi.Size()}
		}
	}
	if checkBinary {
		prefix := buf[:min(n, 8000)]
		if !bytes.HasPrefix(prefix, []byte("\xff\xfe")) && !bytes.HasPrefix(prefix, []byte("\xfe\xff")) && bytes.IndexByte(prefix, 0) >= 0 {
			return binaryDoc, "", st, nil
		}
	}
	if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
		return textDoc, string(buf[:n]), st, nil
	}
	var b strings.Builder
	if st.size >= int64(n) {
		b.Grow(int(st.size))
	} else {
		b.Grow(n * 2)
	}
	b.Write(buf[:n])
	// Read directly with the pooled buffer instead of io.CopyBuffer, because
	// (*os.File).WriteTo bypasses the caller buffer and allocates 32 KiB per file.
	for {
		nr, rerr := f.Read(buf)
		if nr > 0 {
			b.Write(buf[:nr])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return textDoc, "", st, rerr
		}
	}
	return textDoc, b.String(), st, nil
}

// readText reads the file at path as a string, without the copy that
// converting os.ReadFile's bytes makes, which a big file feels.
func readText(path string) (string, error) {
	s, _, err := readTextWithStamp(path)
	return s, err
}

func readTextWithStamp(path string) (string, stamp, error) {
	_, s, st, err := readOpenedFile(path, stamp{}, false)
	return s, st, err
}

func (d *doc) canonicalKey() string {
	if d.path == "" {
		return ""
	}
	if d.canonPath != d.path {
		d.canonPath = d.path
		d.canonKey = openedPathKey(d.path)
	}
	return d.canonKey
}

func (a *app) docAt(path string) *doc {
	d, _ := a.docAtWithKey(path, true, nil)
	return d
}

func (a *app) docAtWithKey(path string, isSymlink bool, dirCache map[string]string) (*doc, string) {
	if path == "" {
		return nil, ""
	}
	hasNamed := false
	for _, g := range a.groups {
		for _, d := range g.docs {
			if d.path == path {
				return d, ""
			}
			if d.path != "" {
				hasNamed = true
			}
		}
	}
	if !hasNamed {
		return nil, ""
	}
	var keyP string
	if dirCache != nil {
		keyP = openedPathKeyInDir(path, isSymlink, dirCache)
	} else {
		keyP = openedPathKey(path)
	}
	for _, g := range a.groups {
		for _, d := range g.docs {
			if d.path != "" && sameOpenedKeys(d.canonicalKey(), keyP) {
				return d, keyP
			}
		}
	}
	return nil, keyP
}

func sameOpenedPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return sameOpenedKeys(openedPathKey(a), openedPathKey(b))
}

func sameOpenedKeys(a, b string) bool {
	if a == b {
		return true
	}
	if !strings.EqualFold(a, b) {
		return false
	}
	fa, ea := os.Stat(a)
	fb, eb := os.Stat(b)
	if ea == nil && eb == nil {
		return os.SameFile(fa, fb)
	}
	return os.IsNotExist(ea) && os.IsNotExist(eb) && caseInsensitiveDir(filepath.Dir(a))
}

var caseInsensitiveDir = func(string) bool { return runtime.GOOS == "windows" }

func openedPathKey(path string) string {
	p := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	} else if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		p = filepath.Join(dir, filepath.Base(p))
	}
	return p
}

func openedPathKeyInDir(path string, isSymlink bool, dirCache map[string]string) string {
	p := filepath.Clean(path)
	if isSymlink {
		return openedPathKey(p)
	}
	dir := filepath.Dir(p)
	resolvedDir, ok := dirCache[dir]
	if !ok {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			resolvedDir = r
		} else {
			resolvedDir = dir
		}
		dirCache[dir] = resolvedDir
	}
	return filepath.Join(resolvedDir, filepath.Base(p))
}

func (a *app) promptOpen() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Multiple: true})
		if err != nil || len(paths) == 0 {
			return
		}
		a.win.Update(func() { a.open(paths) })
	}()
}

func (a *app) reopenClosed() {
	if n := len(a.closed); n > 0 {
		p := a.closed[n-1]
		a.closed = a.closed[:n-1]
		a.open([]string{p})
	}
}

// write saves d to path, on the main thread.
func (a *app) write(d *doc, path string) error { return a.writeIn(d, path, d.encoding()) }

func (a *app) writeIn(d *doc, path string, want *fileEncoding) error {
	a.tidy(d)
	snap := d.st.Buffer.Snapshot()
	var b bytes.Buffer
	if _, err := snap.WriteTo(&b); err != nil {
		return err
	}
	fi, _ := os.Stat(path)
	out := b.Bytes()
	if d.cr {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r"))
	}
	// A character the encoding has none for saves the file as UTF-8, as
	// in Sublime Text.
	enc := want
	if data, err := enc.encode(out); err == nil {
		out = data
	} else {
		enc = utf8Encoding
	}
	if err := writeFileAtomic(path, out, fi); err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToSave(filepath.Base(path)), err.Error())
		return err
	}
	if a.l.dir != "" && path == settingsPath(a.l.dir) {
		a.l.reloadSettings()
	}
	d.canonPath = ""
	if path != d.path {
		d.path, d.base = path, ""
		d.st.Buffer.SetLanguage(editor.LanguageFor(path))
		a.l.syncDocWatches()
	}
	d.st.Buffer.MarkSaved()
	d.saved, d.savedEnding = snap, d.lineEnding()
	if enc != want {
		go mygo.Dialog.Error(locales.DialogSavedAsUTF8(filepath.Base(path)), locales.DialogNotRepresentable(want.title(locales.In(i18n.Locale()))))
	}
	d.enc = enc
	if d.base == "" || d.saved.Len() > largeFile {
		d.diffDisk()
	}
	a.l.diskChanged(d)
	d.disk = stampOf(path)
	a.readBases(d)
	if fi == nil && a.proj.holds(path) {
		a.refreshFolders()
	} else if a.proj.holds(path) {
		a.readMarks()
	}
	if a.git.root != "" {
		a.readWorktree()
	}
	bump(d.rev)
	return nil
}

// tidy makes the changes the settings make to a file as it is saved, as
// one step of undo.
func (a *app) tidy(d *doc) {
	trim, eol := a.set.TrimTrailingWhiteSpaceOnSave, a.set.EnsureNewlineAtEOFOnSave
	if !trim && !eol {
		return
	}
	b := d.st.Buffer
	b.Transact(func() {
		if trim {
			trimTrailingWhitespace(d.st)
		}
		if n := b.Len(); eol && n > 0 && b.Slice(n-1, n) != "\n" {
			b.Edit(editor.Edit{Start: n, End: n, Text: "\n"})
		}
	})
}

var copySaveACL = func(src, dst *os.File) error { return nil }

func writeFileAtomic(path string, data []byte, existing os.FileInfo) error {
	// Resolve symlink targets so os.Rename updates the target instead of replacing the link.
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if target, err := filepath.EvalSymlinks(path); err == nil {
			path = target
		} else if link, err := os.Readlink(path); err == nil {
			if !filepath.IsAbs(link) {
				link = filepath.Join(filepath.Dir(path), link)
			}
			path = filepath.Clean(link)
		}
	}
	mode := os.FileMode(0o644)
	if existing != nil {
		if !existing.Mode().IsRegular() {
			return &os.PathError{Op: "save", Path: path, Err: os.ErrInvalid}
		}
		mode = existing.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(path), ".lime-"+rand.Text())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil && existing != nil {
		var target *os.File
		target, err = os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			err = f.Chmod(mode)
			if err == nil {
				err = copySaveACL(target, f)
			}
			target.Close()
		}
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}

func (a *app) pickPath(name, path string) string {
	opts := mygo.SaveDialogOptions{Parent: a.win, DefaultPath: name}
	if path != "" {
		opts.DefaultPath = path
	}
	var p string
	var err error
	if a.saveDialog != nil {
		p, err = a.saveDialog(opts)
	} else {
		p, err = mygo.Dialog.Save(opts)
	}
	if err != nil {
		return ""
	}
	return p
}

func (a *app) askMessage(opts mygo.MessageOptions) (mygo.MessageResult, error) {
	if a.messageDialog != nil {
		return a.messageDialog(opts)
	}
	return mygo.Dialog.Message(opts)
}

var askSaveConflict = (*app).askMessage

func (a *app) save(d *doc) {
	a.saveThen(d, d.encoding(), nil)
}

func (a *app) saveThen(d *doc, want *fileEncoding, done func(bool)) {
	if d.prompting {
		if done != nil {
			done(false)
		}
		return
	}
	if d.path == "" {
		a.saveAsThen(d, want, done)
		return
	}
	if !d.changedOnDisk() {
		ok := a.writeIn(d, d.path, want) == nil
		if done != nil {
			done(ok)
		}
		return
	}
	d.prompting = true
	name := d.name()
	a.background(func() func() {
		res, err := askSaveConflict(a, mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageWarning,
			Message:            locales.DialogChangedOnDisk(name),
			Detail:             locales.DialogChangedOnDiskDetail(),
			Buttons:            []string{locales.ButtonOverwrite(), locales.ButtonReload(), locales.ButtonCancel()},
			CancelButton:       2,
			DefaultButton:      2,
			DestructiveButtons: []int{0},
		})
		return func() {
			d.prompting = false
			owner := a.l.owner(d)
			ok := false
			if err == nil && owner != nil {
				switch res.Button {
				case 0:
					ok = owner.writeIn(d, d.path, want) == nil
				case 1:
					owner.reloadFromDisk(d)
				}
			}
			if done != nil {
				done(ok)
			}
		}
	})
}

func (a *app) saveAs(d *doc) { a.saveAsThen(d, d.encoding(), nil) }

func (a *app) saveAsThen(d *doc, want *fileEncoding, done func(bool)) {
	if d.prompting || (a.win == nil && a.saveDialog == nil) {
		if done != nil {
			done(false)
		}
		return
	}
	d.prompting = true
	name, path := d.name(), d.path
	a.background(func() func() {
		p := a.pickPath(name, path)
		return func() {
			d.prompting = false
			owner := a.l.owner(d)
			ok := p != "" && owner != nil && owner.writeIn(d, p, want) == nil
			if done != nil {
				done(ok)
			}
		}
	})
}

func (a *app) saveAll() { a.saveAllThen(nil) }

func (a *app) saveAllThen(done func(bool)) {
	docs := a.allDocs()
	savedAll := true
	var next func(int)
	next = func(i int) {
		for i < len(docs) {
			d := docs[i]
			i++
			if gi, _ := a.locate(d); gi < 0 || !d.dirty() {
				continue
			}
			if d.path == "" {
				a.show(d)
			}
			a.saveThen(d, d.encoding(), func(ok bool) {
				if !ok {
					savedAll = false
				}
				next(i)
			})
			return
		}
		if done != nil {
			done(savedAll)
		}
	}
	next(0)
}

func (a *app) closeDoc(d *doc) {
	if !d.dirty() {
		a.remove(d)
		return
	}
	if d.prompting {
		return
	}
	d.prompting = true
	name := d.name()
	a.background(func() func() {
		res, err := a.askMessage(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageQuestion,
			Message:            locales.DialogSaveChanges(name),
			Buttons:            []string{locales.ButtonSave(), locales.ButtonDontSave(), locales.ButtonCancel()},
			CancelButton:       2,
			DestructiveButtons: []int{1},
		})
		return func() {
			d.prompting = false
			if gi, _ := a.locate(d); gi < 0 || err != nil {
				return
			}
			switch res.Button {
			case 0:
				a.saveThen(d, d.encoding(), func(ok bool) {
					if owner := a.l.owner(d); ok && owner != nil {
						owner.remove(d)
					}
				})
			case 1:
				a.remove(d)
			}
		}
	})
}

func (a *app) closeCurrent() {
	switch d := a.current(); {
	case d != nil:
		a.closeDoc(d)
	case a.docCount() == 0:
		a.win.Close()
	}
}

func (a *app) remove(d *doc) {
	if !a.take(d) {
		return
	}
	if d == a.fif.tab {
		a.fif.finding.stop()
		a.fif.tab = nil
	}
	if d.path != "" {
		a.closed = append(a.closed, d.path)
	}
	release(d)
	a.closeViews(d)
	if a.l.closingTabs == nil {
		a.l.syncDocWatches()
	}
}

const (
	removeWanted uint8 = 1
	removeFound  uint8 = 2
	removeLogged uint8 = 3
)

func isDependentView(x *doc, state map[*doc]uint8) bool {
	if x.cmp != nil && (state[x.cmp.src] >= removeFound || state[x.cmp.old] >= removeFound) {
		return true
	}
	return x.md != nil && state[x.md.src] >= removeFound
}

// removeDocs closes targets in a single O(N) pass across groups, MRU, jumps,
// dependent views, and directory watches.
func (a *app) removeDocs(targets []*doc) {
	if len(targets) == 0 {
		return
	}
	if len(targets) == 1 {
		a.remove(targets[0])
		return
	}
	state := make(map[*doc]uint8, len(targets))
	for _, d := range targets {
		if d != nil {
			state[d] = removeWanted
		}
	}
	found := 0
	focusedGi := -1
	for gi, g := range a.groups {
		for _, d := range g.docs {
			if state[d] == removeWanted {
				state[d] = removeFound
				found++
				if d == a.focused.d {
					focusedGi = gi
				}
			}
		}
	}
	if found == 0 {
		return
	}

	isRemoved := func(d *doc) bool { return state[d] >= removeFound }

	for _, d := range targets {
		if state[d] == removeFound {
			state[d] = removeLogged
			if d.path != "" {
				a.closed = append(a.closed, d.path)
			}
		}
	}

	for {
		added := false
		for gi, g := range a.groups {
			for _, x := range g.docs {
				if !isRemoved(x) && isDependentView(x, state) {
					state[x] = removeLogged
					if x == a.focused.d {
						focusedGi = gi
					}
					if x.path != "" {
						a.closed = append(a.closed, x.path)
					}
					added = true
				}
			}
		}
		if !added {
			break
		}
	}
	var otherViews map[*app][]*doc
	for _, w := range a.l.wins {
		if w == a {
			continue
		}
		for _, g := range w.groups {
			for _, x := range g.docs {
				if isDependentView(x, state) {
					if otherViews == nil {
						otherViews = make(map[*app][]*doc)
					}
					otherViews[w] = append(otherViews[w], x)
				}
			}
		}
	}

	prevClosing := a.l.closingTabs
	a.l.closingTabs = a

	a.mru = slices.DeleteFunc(a.mru, isRemoved)
	if isRemoved(a.cycleFrom) {
		a.cycleFrom = nil
	}
	if len(a.cycle) > 0 {
		keptBefore := 0
		n := 0
		for i, x := range a.cycle {
			if !isRemoved(x) {
				if i < a.cycleAt {
					keptBefore++
				}
				a.cycle[n] = x
				n++
			}
		}
		clear(a.cycle[n:])
		a.cycle = a.cycle[:n]
		if len(a.cycle) < 2 {
			a.cycle, a.cycleAt, a.cycleFrom, a.cycleReveal = nil, 0, nil, false
		} else {
			a.cycleAt = min(keptBefore, len(a.cycle)-1)
		}
	}
	a.jumps.back = slices.DeleteFunc(a.jumps.back, func(s spot) bool { return isRemoved(s.d) })
	a.jumps.forward = slices.DeleteFunc(a.jumps.forward, func(s spot) bool { return isRemoved(s.d) })
	if isRemoved(a.jumps.last.d) {
		a.jumps.last = spot{}
	}
	if isRemoved(a.posDoc) {
		a.posDoc = nil
	}
	if isRemoved(a.fif.tab) {
		a.fif.finding.stop()
		a.fif.tab = nil
	}

	needRelease := false
	removedTextDoc := false
	for d, st := range state {
		if st < removeFound {
			continue
		}
		if !needRelease && (d.peak > largeFile || d.st.Buffer.Len() > largeFile) {
			needRelease = true
		}
		if d.kind == textDoc {
			removedTextDoc = true
		}
	}
	if a.others != nil && removedTextDoc {
		if cur := a.current(); cur != nil && !isRemoved(cur) && cur.kind == textDoc {
			cur.st.ShowCompletions(-1, nil)
		}
		a.others = nil
	}

	for _, g := range a.groups {
		origActive := g.active
		keptBefore := 0
		n := 0
		groupChanged := false
		for i, d := range g.docs {
			if isRemoved(d) {
				groupChanged = true
				continue
			}
			if i < origActive {
				keptBefore++
			}
			g.docs[n] = d
			n++
		}
		if !groupChanged {
			continue
		}
		clear(g.docs[n:])
		g.docs = g.docs[:n]
		if n == 0 {
			g.active = -1
			// No tab label remains to refresh the cached directories.
			g.tabDirs()
		} else if origActive >= 0 {
			g.active = min(keptBefore, n-1)
			g.current().ensureReady()
		}
	}

	if focusedGi >= 0 {
		a.setFocused(place{})
		if focusedGi == a.focus {
			a.focusGroup(focusedGi)
		}
	}
	if needRelease {
		scheduleRelease()
	}

	for w, views := range otherViews {
		w.removeDocs(views)
	}

	a.l.closingTabs = prevClosing
	if prevClosing != a {
		a.touchTabs()
		a.touchStatus()
	}
	if prevClosing == nil {
		a.l.syncDocWatches()
	}
}

// closeViews closes the tabs of every window that show d, gone: a diff
// tab would go on editing a text no tab shows, and a preview showing it.
func (a *app) closeViews(d *doc) {
	for _, w := range a.l.wins {
		var views []*doc
		for _, g := range w.groups {
			for _, x := range g.docs {
				if x.cmp != nil && (x.cmp.src == d || x.cmp.old == d) || x.md != nil && x.md.src == d {
					views = append(views, x)
				}
			}
		}
		if len(views) > 0 {
			w.removeDocs(views)
		}
	}
}

const (
	idleFreeThreshold = 64 << 20
	reclaimCooldown   = 15 * time.Second
)

var (
	releaseMu      sync.Mutex
	releaseTimer   *time.Timer
	releaseDelay   = time.Second
	freeOSMemory   = debug.FreeOSMemory
	unreturnedHeap = unreturnedHeapBytes
)

func scheduleRelease() {
	releaseMu.Lock()
	if releaseTimer == nil {
		delay := releaseDelay
		releaseTimer = time.AfterFunc(delay, func() {
			releaseMu.Lock()
			releaseTimer = nil
			fn := freeOSMemory
			releaseMu.Unlock()
			fn()
		})
	}
	releaseMu.Unlock()
}

// release gives the memory of large docs just closed back to the system,
// once the frames that showed them are gone: the runtime would collect
// them only as the heap grows again, and give back the memory over
// minutes.
func release(docs ...*doc) {
	if slices.ContainsFunc(docs, func(d *doc) bool { return d.peak > largeFile || d.st.Buffer.Len() > largeFile }) {
		scheduleRelease()
	}
}

func (l *lime) tick() {
	changed := l.autosave()
	l.reclaimMemory(changed)
}

func (l *lime) reclaimMemory(changed bool) {
	for _, a := range l.wins {
		for _, d := range a.allDocs() {
			n := d.st.Buffer.Len()
			if n > d.peak {
				d.peak = n
			} else if d.peak > largeFile && d.peak-n >= largeFile/2 {
				d.peak = n
				l.needReclaim = true
			}
		}
	}
	if changed {
		return
	}
	if l.needReclaim {
		l.needReclaim = false
		l.lastReclaim = time.Now()
		scheduleRelease()
		return
	}
	if (l.lastReclaim.IsZero() || time.Since(l.lastReclaim) >= reclaimCooldown) && unreturnedHeap() >= idleFreeThreshold {
		l.lastReclaim = time.Now()
		scheduleRelease()
	}
}

func (a *app) take(d *doc) bool {
	a.mru = slices.DeleteFunc(a.mru, func(x *doc) bool { return x == d })
	if a.cycleFrom == d {
		a.cycleFrom = nil
	}
	if i := slices.Index(a.cycle, d); i >= 0 {
		a.cycle = slices.Delete(a.cycle, i, i+1)
		switch {
		case len(a.cycle) < 2:
			a.cycle, a.cycleAt, a.cycleFrom, a.cycleReveal = nil, 0, nil, false
		case i < a.cycleAt || a.cycleAt >= len(a.cycle):
			a.cycleAt = max(a.cycleAt-1, 0)
		}
	}
	a.jumps.forget(d)
	if a.posDoc == d {
		a.posDoc = nil
	}
	if a.others != nil && d.kind == textDoc {
		// The editor filters an open list without asking for new completions.
		if cur := a.current(); cur != nil && cur != d && cur.kind == textDoc {
			cur.st.ShowCompletions(-1, nil)
		}
		a.others = nil
	}
	return a.detach(d)
}

func (a *app) detach(d *doc) bool {
	gi, i := a.locate(d)
	if gi < 0 {
		return false
	}
	g := a.groups[gi]
	g.docs = slices.Delete(g.docs, i, i+1)
	if len(g.docs) == 0 {
		// No tab label remains to refresh the cached directories.
		g.tabDirs()
	}
	if i < g.active || g.active >= len(g.docs) {
		g.active--
	}
	g.current().ensureReady()
	if a.focused.d == d {
		a.setFocused(place{})
		if gi == a.focus {
			a.focusGroup(gi)
		}
	}
	a.touchTabs()
	a.touchStatus()
	return true
}

func (a *app) selectTab(i int) {
	g := a.group()
	if n := len(g.docs); n > 0 {
		a.show(g.docs[(i%n+n)%n])
	}
}

func (a *app) setLayout(l layout) {
	cur := a.current()
	n := l.cols * l.rows
	for len(a.groups) > n {
		i := len(a.groups) - 1
		last := a.groups[i]
		a.groups = slices.Delete(a.groups, i, i+1)
		into := a.groups[len(a.groups)-1]
		into.docs = append(into.docs, last.docs...)
		if into.active < 0 && len(into.docs) > 0 {
			into.active = 0
			into.current().ensureReady()
		}
	}
	for len(a.groups) < n {
		a.groups = append(a.groups, &group{active: -1})
	}
	a.layout = l
	a.touchLayout()
	if cur != nil {
		a.show(cur)
	} else {
		a.focusGroup(min(a.focus, n-1))
	}
}

func (a *app) moveToGroup(gi int) {
	d := a.current()
	if d == nil || gi < 0 || gi >= len(a.groups) || gi == a.focus {
		return
	}
	a.detach(d)
	g := a.groups[gi]
	g.docs = append(g.docs, d)
	a.show(d)
}

func (a *app) neighbor(step int) int {
	n := len(a.groups)
	return ((a.focus+step)%n + n) % n
}

func (a *app) newPane() {
	l := a.layout
	switch {
	case l.rows == 1 && l.cols < 4:
		l.cols++
	case l.cols == 1 && l.rows < 3:
		l.rows++
	default:
		return
	}
	a.setLayout(layoutOf(l.cols, l.rows))
	a.moveToGroup(len(a.groups) - 1)
}

func (a *app) closePane() {
	l := a.layout
	if len(a.groups) == 1 || l.cols > 1 && l.rows > 1 {
		return
	}
	gone := a.groups[a.focus]
	a.groups = slices.Delete(a.groups, a.focus, a.focus+1)
	into := a.groups[max(a.focus-1, 0)]
	into.docs = append(into.docs, gone.docs...)
	if into.active < 0 && len(into.docs) > 0 {
		into.active = 0
		into.current().ensureReady()
	}
	if l.rows == 1 {
		l.cols--
	} else {
		l.rows--
	}
	a.layout = layoutOf(l.cols, l.rows)
	a.touchLayout()
	a.focusGroup(max(a.focus-1, 0))
}

func (a *app) moveTab(d *doc, gi, i int) {
	from := a.l.owner(d)
	if from == nil || gi >= len(a.groups) {
		return
	}
	if from == a {
		a.detach(d)
	} else {
		from.take(d)
	}
	g := a.groups[gi]
	g.docs = slices.Insert(g.docs, min(max(i, 0), len(g.docs)), d)
	a.show(d)
	if from != a && from.docCount() == 0 && from.win != nil {
		from.win.Close()
	}
}

func (a *app) openWindow() {
	b := a.l.newWindow()
	b.newFile()
	r := a.win.Bounds()
	b.makeWindow(mygo.Rectangle{X: r.X + 24, Y: r.Y + 24, Width: r.Width, Height: r.Height})
}

// closing asks to save the changes of a window closing while others stay,
// which would be lost. The last one keeps the session instead, as Sublime
// Text's hot exit does, and quits but on macOS, where the app stays in the
// Dock.
func (a *app) closing(e *mygo.CloseEvent) {
	l := a.l
	if l.quitting {
		return
	}
	if len(l.wins) == 1 {
		if mac {
			l.keep(e)
		} else {
			l.quit(e)
		}
		return
	}
	n := 0
	for _, d := range a.allDocs() {
		if d.dirty() {
			n++
		}
	}
	if n == 0 {
		l.saveWorkspace(a)
		return
	}
	e.PreventDefault()
	if a.closingPrompt {
		return
	}
	a.closingPrompt = true
	a.background(func() func() {
		res, err := a.askMessage(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageQuestion,
			Message:            locales.DialogSaveWindowChanges(n),
			Buttons:            []string{locales.ButtonSave(), locales.ButtonDontSave(), locales.ButtonCancel()},
			CancelButton:       2,
			DestructiveButtons: []int{1},
		})
		return func() {
			a.closingPrompt = false
			if err != nil {
				return
			}
			switch res.Button {
			case 0:
				a.saveAllThen(func(savedAll bool) {
					if savedAll && !slices.ContainsFunc(a.allDocs(), (*doc).dirty) && a.win != nil {
						a.win.Close()
					}
				})
			case 1:
				a.removeDocs(a.allDocs())
				if a.win != nil {
					a.win.Close()
				}
			}
		}
	})
}

// quit keeps the settings and the session of all windows, the unsaved
// text with it, for the next run to bring back: nothing asks to save. The
// app stays when the session cannot be kept.
func (l *lime) quit(e interface{ PreventDefault() }) {
	if !l.quitting && l.keep(e) {
		l.quitting = true
	}
}

// keep keeps the settings and the session, or cancels e and tells why.
// With no window left the session is the one the last window kept as it
// closed.
func (l *lime) keep(e interface{ PreventDefault() }) bool {
	l.saveSettings()
	if len(l.wins) == 0 {
		return true
	}
	if err := l.saveSession(); err != nil {
		e.PreventDefault()
		go mygo.Dialog.Error(locales.DialogUnableToKeepFiles(), err.Error())
		return false
	}
	return true
}

func (l *lime) closed(a *app) {
	a.closeAllTerminals()
	release(a.allDocs()...)
	a.proj.unwatch()
	l.wins = slices.DeleteFunc(l.wins, func(w *app) bool { return w == a })
	l.syncDocWatches()
	if l.last == a {
		l.last = nil
		if len(l.wins) > 0 {
			l.last = l.wins[len(l.wins)-1]
			l.last.syncMenu()
		} else {
			l.pauseMenu(false)
		}
	}
}

// reopen brings back the windows the last one kept as it closed, on
// macOS, where the app stays without windows.
func (l *lime) reopen() {
	l.restoreSession()
	if len(l.wins) == 0 {
		l.newWindow()
	}
	for _, a := range l.wins {
		if a.docCount() == 0 {
			a.newFile()
		}
		a.makeWindow(a.bounds)
	}
}
