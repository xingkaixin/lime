package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// session is what the app keeps of its windows between runs, as Sublime
// Text's hot exit does: the tabs, with the text of those not saved, the
// layout and the folders; and what Open Recent lists.
type session struct {
	Windows    []sessionWindow          `json:"windows"`
	Recent     recentList               `json:"recent"`
	Workspaces map[string]sessionWindow `json:"workspaces,omitempty"`
}

type sessionWindow struct {
	Layout       string                                `json:"layout"`
	Cols         []float32                             `json:"cols,omitempty"`
	Rows         []float32                             `json:"rows,omitempty"`
	Focus        int                                   `json:"focus"`
	Groups       []sessionGroup                        `json:"groups"`
	Folders      []string                              `json:"folders,omitempty"`
	Project      string                                `json:"project,omitempty"`
	ProjectMeta  map[string]json.RawMessage            `json:"project_meta,omitempty"`
	FolderMeta   map[string]map[string]json.RawMessage `json:"folder_meta,omitempty"`
	ExtraFolders []sessionExtraFolder                  `json:"extra_folders,omitempty"`
	Bounds       mygo.Rectangle                        `json:"bounds"`
	// SideBar is one of panelNames; older sessions, without it, open
	// with settings' side bar.
	SideBar string `json:"side_bar,omitempty"`
}

type sessionExtraFolder struct {
	Path string                     `json:"path"`
	Meta map[string]json.RawMessage `json:"meta,omitempty"`
}

var panelNames = [...]string{noPanel: "none", filesPanel: "files", gitPanel: "git"}

type sessionGroup struct {
	Active int          `json:"active"`
	Docs   []sessionDoc `json:"docs"`
}

type sessionDoc struct {
	Path   string   `json:"path,omitempty"`
	Text   *string  `json:"text,omitempty"`
	Draft  string   `json:"draft,omitempty"`
	Syntax string   `json:"syntax"`
	Sels   [][2]int `json:"sels,omitempty"`
	// Raw is the unsaved text in place of Text when it isn't UTF-8, as of
	// a GBK file, which a JSON string would turn into U+FFFD.
	Raw []byte `json:"raw,omitempty"`
	// TabSize and TranslateTabsToSpaces are the file's own indentation,
	// unset where it follows the settings.
	TabSize               int    `json:"tab_size,omitempty"`
	TranslateTabsToSpaces *bool  `json:"translate_tabs_to_spaces,omitempty"`
	LineEnding            string `json:"line_ending,omitempty"`
	// Encoding is the name of the file's encoding, as Sublime Text names
	// it; sessions before encodings have none.
	Encoding string `json:"encoding,omitempty"`
	// DiskMod, DiskSize and DiskNew preserve the file's original disk state for
	// dirty buffers so Save detects external edits or creations while inactive.
	DiskMod  int64 `json:"disk_mod,omitempty"`
	DiskSize int64 `json:"disk_size,omitempty"`
	DiskNew  bool  `json:"disk_new,omitempty"`
	// unsaved is the text Text, Raw or Draft takes as the session is written,
	// off the main thread.
	unsaved *editor.Snapshot
}

// draftThreshold is the unsaved buffer size at or above which text is stored in
// a per-buffer draft file under <dir>/drafts/ instead of inline in session.json.
const draftThreshold = 4 << 10

func (l *lime) sessionPath() string {
	if l.dir == "" {
		return ""
	}
	return filepath.Join(l.dir, "session.json")
}

func (l *lime) draftsDir() string {
	if l.dir == "" {
		return ""
	}
	return filepath.Join(l.dir, "drafts")
}

func validDraftID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (l *lime) hasDraft(id string) bool {
	if id == "" {
		return false
	}
	l.draftMu.Lock()
	_, ok := l.writtenDrafts[id]
	l.draftMu.Unlock()
	return ok
}

func (l *lime) markDraftWritten(id string) {
	if id == "" {
		return
	}
	l.draftMu.Lock()
	if l.writtenDrafts == nil {
		l.writtenDrafts = make(map[string]struct{})
	}
	l.writtenDrafts[id] = struct{}{}
	l.draftMu.Unlock()
}

func (l *lime) forgetDrafts(ids []string) {
	if len(ids) == 0 {
		return
	}
	l.draftMu.Lock()
	for _, id := range ids {
		delete(l.writtenDrafts, id)
	}
	l.draftMu.Unlock()
}

func (l *lime) session() session { return l.sessionFor(false) }

func (l *lime) sessionFor(autosave bool) session {
	l.compactWorkspacesForDrafts()
	s := session{
		Recent:     recentList{slices.Clone(l.recent.Files), slices.Clone(l.recent.Folders)},
		Workspaces: maps.Clone(l.workspaces),
	}
	for _, a := range l.wins {
		s.Windows = append(s.Windows, a.sessionFor(autosave))
	}
	return s
}

// compactWorkspacesForDrafts releases in-memory snapshots/texts on workspaces
// whose draft files have already been written, and assigns draft IDs to large
// inline workspace payloads (e.g. from older session.json files) so subsequent
// autosave ticks do not re-serialize megabytes into session.json.
func (l *lime) compactWorkspacesForDrafts() {
	if l.dir == "" || len(l.workspaces) == 0 {
		return
	}
	for k, sw := range l.workspaces {
		needsUpdate := false
		for gi := range sw.Groups {
			for di := range sw.Groups[gi].Docs {
				sd := &sw.Groups[gi].Docs[di]
				if sd.Draft != "" {
					if (sd.unsaved != nil || sd.Text != nil || sd.Raw != nil) && l.hasDraft(sd.Draft) {
						needsUpdate = true
						break
					}
				} else if (sd.Text != nil && len(*sd.Text) >= draftThreshold) || len(sd.Raw) >= draftThreshold {
					needsUpdate = true
					break
				}
			}
			if needsUpdate {
				break
			}
		}
		if !needsUpdate {
			continue
		}
		next := cloneSessionWindowDocs(sw)
		for gi := range next.Groups {
			for di := range next.Groups[gi].Docs {
				sd := &next.Groups[gi].Docs[di]
				if sd.Draft != "" {
					if l.hasDraft(sd.Draft) {
						sd.unsaved, sd.Text, sd.Raw = nil, nil, nil
					}
				} else if (sd.Text != nil && len(*sd.Text) >= draftThreshold) || len(sd.Raw) >= draftThreshold {
					sd.Draft = rand.Text()
				}
			}
		}
		l.workspaces[k] = next
	}
}

func cloneSessionWindowDocs(sw sessionWindow) sessionWindow {
	groups := slices.Clone(sw.Groups)
	for gi := range groups {
		groups[gi].Docs = slices.Clone(groups[gi].Docs)
	}
	sw.Groups = groups
	return sw
}

func materializeSessionDoc(d *sessionDoc) {
	if u := d.unsaved; u != nil {
		text := u.String()
		d.unsaved = nil
		if utf8.ValidString(text) {
			d.Text = &text
		} else {
			d.Raw = []byte(text)
		}
	}
}

func materializeSessionWindow(w *sessionWindow) {
	for gi := range w.Groups {
		for di := range w.Groups[gi].Docs {
			materializeSessionDoc(&w.Groups[gi].Docs[di])
		}
	}
}

func (l *lime) saveWorkspace(a *app) {
	key := a.projectKey()
	if key == "" {
		return
	}
	sw := a.session()
	for gi := range sw.Groups {
		for di := range sw.Groups[gi].Docs {
			sd := &sw.Groups[gi].Docs[di]
			if sd.Draft == "" && sd.unsaved != nil {
				materializeSessionDoc(sd)
			}
		}
	}
	sw.Bounds = mygo.Rectangle{}
	if l.workspaces == nil {
		l.workspaces = make(map[string]sessionWindow)
	}
	l.workspaces[key] = sw
	l.pruneWorkspaces()
	l.workspacesRev++
}

func workspaceHasUnsaved(sw sessionWindow) bool {
	for _, g := range sw.Groups {
		for _, d := range g.Docs {
			if d.Text != nil || d.Raw != nil || d.Draft != "" || d.unsaved != nil {
				return true
			}
		}
	}
	return false
}

func (l *lime) pruneWorkspaces() {
	for k, sw := range l.workspaces {
		if workspaceHasUnsaved(sw) || slices.Contains(l.recent.Folders, k) {
			continue
		}
		open := false
		for _, w := range l.wins {
			if w.projectKey() == k {
				open = true
				break
			}
		}
		if !open {
			delete(l.workspaces, k)
		}
	}
}

func (l *lime) renameWorkspace(from, to string) {
	if len(l.workspaces) == 0 {
		return
	}
	changed := false
	next := make(map[string]sessionWindow, len(l.workspaces))
	for k, sw := range l.workspaces {
		nk := moved(k, from, to)
		wChanged := nk != k
		if np := moved(sw.Project, from, to); np != sw.Project {
			sw.Project = np
			wChanged = true
		}
		if slices.ContainsFunc(sw.Folders, func(f string) bool { return moved(f, from, to) != f }) {
			f := slices.Clone(sw.Folders)
			for i := range f {
				f[i] = moved(f[i], from, to)
			}
			sw.Folders = f
			wChanged = true
		}
		metaMoved := false
		for fk := range sw.FolderMeta {
			if moved(fk, from, to) != fk {
				metaMoved = true
				break
			}
		}
		if metaMoved {
			nm := make(map[string]map[string]json.RawMessage, len(sw.FolderMeta))
			for fk, v := range sw.FolderMeta {
				nm[moved(fk, from, to)] = v
			}
			sw.FolderMeta = nm
			wChanged = true
		}
		if slices.ContainsFunc(sw.ExtraFolders, func(ef sessionExtraFolder) bool { return moved(ef.Path, from, to) != ef.Path }) {
			ef := slices.Clone(sw.ExtraFolders)
			for i := range ef {
				ef[i].Path = moved(ef[i].Path, from, to)
			}
			sw.ExtraFolders = ef
			wChanged = true
		}
		docsMoved := false
		for _, g := range sw.Groups {
			for _, d := range g.Docs {
				if d.Path != "" && moved(d.Path, from, to) != d.Path {
					docsMoved = true
					break
				}
			}
			if docsMoved {
				break
			}
		}
		if docsMoved {
			groups := slices.Clone(sw.Groups)
			for gi := range groups {
				docs := slices.Clone(groups[gi].Docs)
				for di := range docs {
					if docs[di].Path != "" {
						docs[di].Path = moved(docs[di].Path, from, to)
					}
				}
				groups[gi].Docs = docs
			}
			sw.Groups = groups
			wChanged = true
		}
		changed = changed || wChanged
		next[nk] = sw
	}
	if changed {
		l.workspaces = next
		l.workspacesRev++
	}
}

func (a *app) session() sessionWindow { return a.sessionFor(false) }

func (a *app) sessionFor(autosave bool) sessionWindow {
	var extra []sessionExtraFolder
	for _, ef := range a.proj.extraFolders {
		extra = append(extra, sessionExtraFolder{Path: ef.Path, Meta: maps.Clone(ef.extra)})
	}
	s := sessionWindow{Layout: a.layout.name, Cols: slices.Clone(a.cols), Rows: slices.Clone(a.rows), Focus: a.focus,
		Folders: slices.Clone(a.proj.folders), Project: a.proj.path, ProjectMeta: a.proj.meta, FolderMeta: maps.Clone(a.proj.folderMeta), ExtraFolders: extra, SideBar: panelNames[a.side]}
	if a.win != nil {
		s.Bounds = a.win.Bounds()
	}
	for _, g := range a.groups {
		sg := sessionGroup{Active: g.active, Docs: []sessionDoc{}}
		for i, d := range g.docs {
			// A diff tab's texts and a preview's are kept in their own
			// tabs, git keeps a commit's, and a search is run again.
			if d.kind == diffDoc || d.kind == commitDoc || d.kind == findDoc || d.kind == mdDoc {
				if i < g.active {
					sg.Active--
				}
				continue
			}
			sd := sessionDoc{Path: d.path, Syntax: syntaxName(d.st.Buffer.Language()), TabSize: d.tabSize, TranslateTabsToSpaces: translateTabs(d.indent)}
			if d.enc != nil {
				sd.Encoding = d.enc.name
			}
			if d.dirty() {
				snap := d.st.Buffer.Snapshot()
				// Periodic autosave skips oversized unsaved buffers to avoid
				// flattening and writing hundreds of MB every few seconds;
				// explicit saveSession on quit still preserves them.
				if !autosave || snap.Len() <= largeFile {
					sd.LineEnding = endingType(d.lineEnding())
					if a.l.dir != "" && snap.Len() >= draftThreshold {
						if d.draftID == "" || d.draftVer != snap.Version() {
							d.draftID = rand.Text()
							d.draftVer = snap.Version()
						}
						sd.Draft = d.draftID
						if !a.l.hasDraft(d.draftID) {
							sd.unsaved = &snap
						}
					} else {
						sd.unsaved = &snap
					}
					if d.path != "" {
						if !d.disk.mod.IsZero() {
							sd.DiskMod, sd.DiskSize = d.disk.mod.UnixNano(), d.disk.size
						} else {
							sd.DiskNew = true
						}
					}
				}
			}
			if d.lazyInit {
				sd.Sels = slices.Clone(d.pendingSels)
			} else {
				for _, sel := range d.st.Selections() {
					sd.Sels = append(sd.Sels, [2]int{sel.Anchor, sel.Head})
				}
			}
			sg.Docs = append(sg.Docs, sd)
		}
		s.Groups = append(s.Groups, sg)
	}
	return s
}

func writeDraftFile(draftsDir, id string, snap *editor.Snapshot, text *string, raw []byte) error {
	dst := filepath.Join(draftsDir, id)
	tmp := filepath.Join(draftsDir, "."+id+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 64<<10)
	switch {
	case snap != nil:
		// Stream chunks matching snap.String() directly without flattening into a single string.
		snap.Chunks(0, snap.Len(), func(chunk string) bool {
			if _, err = bw.WriteString(chunk); err != nil {
				return false
			}
			return true
		})
	case text != nil:
		_, err = bw.WriteString(*text)
	case raw != nil:
		_, err = bw.Write(raw)
	}
	if err == nil {
		err = bw.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func windowNeedsPrepare(w sessionWindow) bool {
	for _, g := range w.Groups {
		for _, sd := range g.Docs {
			if sd.unsaved != nil || (sd.Draft != "" && (sd.Text != nil || sd.Raw != nil)) {
				return true
			}
		}
	}
	return false
}

func collectLiveDrafts(w sessionWindow, live *map[string]struct{}) {
	for _, g := range w.Groups {
		for _, sd := range g.Docs {
			if sd.Draft != "" {
				if *live == nil {
					*live = make(map[string]struct{})
				}
				(*live)[sd.Draft] = struct{}{}
			}
		}
	}
}

func (l *lime) gcDrafts(draftsDir string, live map[string]struct{}) {
	entries, err := os.ReadDir(draftsDir)
	if err != nil {
		return
	}
	var removed []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if _, keep := live[name]; keep {
			continue
		}
		if os.Remove(filepath.Join(draftsDir, name)) == nil {
			removed = append(removed, name)
		}
	}
	l.forgetDrafts(removed)
}

func (l *lime) saveSession() error {
	l.sessionGen++
	return l.writeSession(l.session(), l.sessionGen)
}

// writeSession writes s, the session numbered gen, unless a later one is
// written already, by way of a temporary file so that a write cut short
// leaves the last one whole. It copies the unsaved texts out of their
// snapshots, which it can do on any goroutine.
func (l *lime) writeSession(s session, gen uint64) error {
	p := l.sessionPath()
	if p == "" {
		return nil
	}
	l.writing.Lock()
	defer l.writing.Unlock()
	if gen < l.written {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	var live map[string]struct{}
	var writtenNow []string
	draftsDir := l.draftsDir()
	draftsDirReady := false
	prepareWindow := func(w *sessionWindow) error {
		for gi := range w.Groups {
			for di := range w.Groups[gi].Docs {
				sd := &w.Groups[gi].Docs[di]
				if sd.Draft != "" {
					if live == nil {
						live = make(map[string]struct{})
					}
					live[sd.Draft] = struct{}{}
					if sd.unsaved != nil || sd.Text != nil || sd.Raw != nil {
						if !l.hasDraft(sd.Draft) {
							if !draftsDirReady {
								if err := os.MkdirAll(draftsDir, 0o755); err != nil {
									return err
								}
								draftsDirReady = true
							}
							if err := writeDraftFile(draftsDir, sd.Draft, sd.unsaved, sd.Text, sd.Raw); err != nil {
								return err
							}
							writtenNow = append(writtenNow, sd.Draft)
						}
						sd.unsaved, sd.Text, sd.Raw = nil, nil, nil
					}
				} else if sd.unsaved != nil {
					materializeSessionDoc(sd)
				}
			}
		}
		return nil
	}
	for i := range s.Windows {
		if err := prepareWindow(&s.Windows[i]); err != nil {
			return err
		}
	}
	for k, sw := range s.Workspaces {
		if windowNeedsPrepare(sw) {
			cloned := cloneSessionWindowDocs(sw)
			if err := prepareWindow(&cloned); err != nil {
				return err
			}
			s.Workspaces[k] = cloned
		} else {
			collectLiveDrafts(sw, &live)
		}
	}
	for _, id := range writtenNow {
		l.markDraftWritten(id)
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(f)
	err = json.NewEncoder(bw).Encode(s)
	if err == nil {
		err = bw.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	l.written = gen
	if !l.draftsSynced || !maps.Equal(live, l.lastLiveDrafts) {
		l.gcDrafts(draftsDir, live)
		l.lastLiveDrafts = live
		l.draftsSynced = true
	}
	return nil
}

// sessionChanged tells the sessions apart cheaply, by what an edit, a
// tab or the layout changes.
func (l *lime) sessionChanged() bool {
	b := l.sessionKeyBuf[:0]
	writeBool := func(v bool) {
		if v {
			b = append(b, '1')
		} else {
			b = append(b, '0')
		}
	}
	for _, f := range l.recent.Files {
		b = append(b, 'F')
		b = append(b, f...)
		b = append(b, 0)
	}
	for _, f := range l.recent.Folders {
		b = append(b, 'D')
		b = append(b, f...)
		b = append(b, 0)
	}
	b = append(b, 'W')
	b = strconv.AppendUint(b, l.workspacesRev, 10)
	for _, a := range l.wins {
		b = append(b, '#')
		b = append(b, a.layout.name...)
		for _, v := range a.cols {
			b = append(b, ':')
			b = strconv.AppendUint(b, uint64(math.Float32bits(v)), 10)
		}
		b = append(b, ';')
		for _, v := range a.rows {
			b = append(b, ':')
			b = strconv.AppendUint(b, uint64(math.Float32bits(v)), 10)
		}
		b = append(b, ':')
		b = strconv.AppendInt(b, int64(a.focus), 10)
		b = append(b, 0)
		b = append(b, a.proj.path...)
		for _, f := range a.proj.folders {
			b = append(b, 0)
			b = append(b, f...)
		}
		b = append(b, ':')
		b = strconv.AppendInt(b, int64(a.side), 10)
		for _, g := range a.groups {
			b = append(b, '|')
			b = strconv.AppendInt(b, int64(g.active), 10)
			for _, d := range g.docs {
				b = append(b, ',')
				b = append(b, d.path...)
				b = append(b, 0)
				b = strconv.AppendUint(b, d.st.Buffer.Version(), 10)
				writeBool(d.dirty())
				b = append(b, syntaxName(d.st.Buffer.Language())...)
				b = append(b, ':')
				b = strconv.AppendInt(b, int64(d.tabSize), 10)
				b = append(b, ':')
				b = strconv.AppendInt(b, int64(d.indent), 10)
				b = append(b, d.lineEnding()...)
				b = append(b, 0)
				b = append(b, d.encoding().name...)
			}
		}
	}
	l.sessionKeyBuf = b
	l.sessionMu.Lock()
	changed := string(b) != l.sessionKey
	if changed {
		l.sessionKey = string(b)
	}
	l.sessionMu.Unlock()
	return changed
}

// autosave keeps the session as it changes, for a run that ends without
// closing the windows, as the system restarting or the app crashing.
func (l *lime) autosave() bool {
	if l.quitting || len(l.wins) == 0 || !l.sessionChanged() {
		return false
	}
	l.sessionGen++
	gen, s := l.sessionGen, l.sessionFor(true)
	l.sessionMu.Lock()
	l.sessionKeyGen = gen
	l.pendingSession = &s
	l.pendingGen = gen
	start := !l.autosaving
	if start {
		l.autosaving = true
	}
	l.sessionMu.Unlock()
	if !start {
		return true
	}
	go func() {
		for {
			l.sessionMu.Lock()
			next, nextGen := l.pendingSession, l.pendingGen
			l.pendingSession = nil
			if next == nil {
				l.autosaving = false
				l.sessionMu.Unlock()
				return
			}
			l.sessionMu.Unlock()
			if err := l.writeSession(*next, nextGen); err != nil {
				l.sessionMu.Lock()
				if l.sessionKeyGen == nextGen && l.pendingSession == nil {
					l.sessionKey = ""
				}
				l.sessionMu.Unlock()
			}
		}
	}()
	return true
}

func (l *lime) restoreSession() {
	p := l.sessionPath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var s struct {
		session
		sessionWindow // of a run before Lime had several windows
	}
	if json.Unmarshal(b, &s) != nil {
		return
	}
	if len(s.Windows) == 0 && len(s.Groups) > 0 {
		s.Windows = append(s.Windows, s.sessionWindow)
	}
	if entries, err := os.ReadDir(l.draftsDir()); err == nil {
		for _, e := range entries {
			if !e.IsDir() && validDraftID(e.Name()) {
				l.markDraftWritten(e.Name())
			}
		}
	}
	l.recent = s.Recent
	if s.Workspaces != nil {
		l.workspaces = s.Workspaces
	}
	for _, sw := range s.Windows {
		l.newWindow().restore(sw)
	}
	l.sessionChanged()
}

var syntaxByName = sync.OnceValue(func() map[string]*editor.Language {
	list := syntaxes()
	m := make(map[string]*editor.Language, len(list))
	for _, l := range list {
		m[syntaxName(l)] = l
	}
	return m
})

type restoredFile struct {
	sd          sessionDoc
	kind        docKind
	buf         *editor.Buffer
	saved       editor.Snapshot
	savedEnding string
	cr          bool
	enc         *fileEncoding
	st          stamp
	tabSize     int
	indent      editor.IndentStyle
	draftID     string
	draftVer    uint64
	ok          bool
}

func prepareRestoreDoc(sd sessionDoc, fallback, draftsDir string, detectIndent bool) restoredFile {
	rawUnsaved := false
	draftID := ""
	switch {
	case sd.unsaved != nil:
		text := sd.unsaved.String()
		sd.unsaved = nil
		sd.Text = &text
		if sd.Draft != "" {
			draftID = sd.Draft
		}
		if sd.Encoding == "" && sd.Path != "" && !utf8.ValidString(text) {
			rawUnsaved = true
		}
	case sd.Draft != "" && draftsDir != "" && validDraftID(sd.Draft):
		if text, err := readText(filepath.Join(draftsDir, sd.Draft)); err == nil {
			sd.Text = &text
			draftID = sd.Draft
			if sd.Encoding == "" && sd.Path != "" && !utf8.ValidString(text) {
				rawUnsaved = true
			}
		}
	case sd.Raw != nil:
		text := string(sd.Raw)
		sd.Text = &text
		rawUnsaved = true
	}

	res := restoredFile{sd: sd, kind: textDoc, enc: encodingNamed(sd.Encoding), ok: true}
	var disk string
	if sd.Path != "" {
		if sd.Text == nil && slices.Contains(imageExts, strings.ToLower(filepath.Ext(sd.Path))) {
			res.kind = imageDoc
			res.st = stampOf(sd.Path)
			res.buf = editor.NewBuffer("")
			res.saved = res.buf.Snapshot()
			res.savedEnding = "\n"
			return res
		}
		kind, raw, st, err := readOpenedFile(sd.Path, stamp{}, sd.Text == nil)
		if err != nil && sd.Text == nil {
			res.ok = false
			return res
		}
		if kind != textDoc && sd.Text == nil {
			res.kind = kind
			res.st = st
			res.buf = editor.NewBuffer("")
			res.saved = res.buf.Snapshot()
			res.savedEnding = "\n"
			return res
		}
		res.st = st
		switch {
		case res.enc != nil:
			disk, res.enc = reopenText(raw, res.enc, fallback)
		// The bytes kept of a file that isn't UTF-8 are the file's own,
		// which the buffer held as they were.
		case rawUnsaved:
			disk, res.enc = reopenText(raw, utf8Encoding, fallback)
		default:
			disk, res.enc = openText(raw, fallback)
		}
	}

	text, ending := splitLines(disk)
	buf := editor.NewBuffer(text)
	saved := buf.Snapshot()
	cr := ending == "\r"
	buf.SetLineEnding(ending)
	if sd.Text != nil {
		buf.Set(*sd.Text)
	}
	for _, e := range lineEndings {
		if e.typ == sd.LineEnding {
			cr = e.text == "\r"
			buf.SetLineEnding(e.text)
		}
	}
	if l, ok := syntaxByName()[sd.Syntax]; ok {
		buf.SetLanguage(l)
	} else if sd.Path != "" {
		buf.SetLanguage(editor.LanguageFor(sd.Path))
	}

	tabSize, indent := sd.TabSize, indentStyle(sd.TranslateTabsToSpaces)
	// A file following the settings, as all did in sessions before
	// files had their own indentation, detects its own.
	if tabSize == 0 && indent == editor.IndentAuto && detectIndent {
		size, style := guessIndent(buf.Snapshot())
		if style != editor.IndentAuto {
			indent = style
			if size > 0 {
				tabSize = size
			}
		}
	}

	res.buf = buf
	res.saved = saved
	res.savedEnding = ending
	res.cr = cr
	res.tabSize = tabSize
	res.indent = indent
	if draftID != "" {
		res.draftID = draftID
		res.draftVer = buf.Version()
	}
	return res
}

func buildRestoredDoc(r restoredFile) *doc {
	if !r.ok {
		return nil
	}
	sd := r.sd
	if r.kind != textDoc {
		d := &doc{
			keyAny:      docElemKey(nextElemID.Add(1)),
			rev:         ui.NewSignal[uint64](0),
			path:        sd.Path,
			st:          &editor.State{Buffer: r.buf, Bindings: editorKeys, NoActiveLine: true},
			peak:        r.buf.Len(),
			saved:       r.saved,
			savedEnding: r.savedEnding,
			disk:        r.st,
			kind:        r.kind,
		}
		return d
	}
	diskStamp := r.st
	if sd.Text != nil {
		if sd.DiskNew {
			diskStamp = stamp{}
		} else if sd.DiskMod != 0 || sd.DiskSize != 0 {
			diskStamp = stamp{mod: time.Unix(0, sd.DiskMod), size: sd.DiskSize}
		}
	}
	var pendingSels [][2]int
	if len(sd.Sels) > 0 {
		n := r.buf.Len()
		pendingSels = make([][2]int, len(sd.Sels))
		for i, s := range sd.Sels {
			pendingSels[i] = [2]int{min(max(s[0], 0), n), min(max(s[1], 0), n)}
		}
	}
	d := &doc{
		keyAny:      docElemKey(nextElemID.Add(1)),
		rev:         ui.NewSignal[uint64](0),
		path:        sd.Path,
		st:          &editor.State{Buffer: r.buf, Bindings: editorKeys, NoActiveLine: true},
		peak:        r.buf.Len(),
		saved:       r.saved,
		savedEnding: r.savedEnding,
		cr:          r.cr,
		enc:         r.enc,
		disk:        diskStamp,
		tabSize:     r.tabSize,
		indent:      r.indent,
		draftID:     r.draftID,
		draftVer:    r.draftVer,
		lazyInit:    true,
		pendingSels: pendingSels,
	}
	return d
}

func (a *app) restore(s sessionWindow) {
	for _, l := range layouts {
		if l.name == s.Layout {
			a.setLayout(l)
		}
	}
	a.cols, a.rows, a.bounds = slices.Clone(s.Cols), slices.Clone(s.Rows), s.Bounds
	totalDocs := 0
	for gi, sg := range s.Groups {
		if gi >= len(a.groups) {
			break
		}
		totalDocs += len(sg.Docs)
	}
	prepared := make([][]restoredFile, min(len(s.Groups), len(a.groups)))
	fallback := a.set.FallbackEncoding
	draftsDir := a.l.draftsDir()
	detectIndent := a.set.DetectIndentation
	workers := min(totalDocs, runtime.GOMAXPROCS(0))
	if workers > 1 {
		type restoreJob struct {
			gi, di int
			sd     sessionDoc
		}
		jobs := make([]restoreJob, 0, totalDocs)
		for gi := range prepared {
			sg := s.Groups[gi]
			prepared[gi] = make([]restoredFile, len(sg.Docs))
			for di, sd := range sg.Docs {
				jobs = append(jobs, restoreJob{gi: gi, di: di, sd: sd})
			}
		}
		var next atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					idx := int(next.Add(1) - 1)
					if idx >= len(jobs) {
						return
					}
					j := jobs[idx]
					prepared[j.gi][j.di] = prepareRestoreDoc(j.sd, fallback, draftsDir, detectIndent)
				}
			})
		}
		wg.Wait()
	} else {
		for gi := range prepared {
			sg := s.Groups[gi]
			prepared[gi] = make([]restoredFile, len(sg.Docs))
			for di, sd := range sg.Docs {
				prepared[gi][di] = prepareRestoreDoc(sd, fallback, draftsDir, detectIndent)
			}
		}
	}
	for gi, files := range prepared {
		g := a.groups[gi]
		for _, rf := range files {
			if d := buildRestoredDoc(rf); d != nil {
				g.docs = append(g.docs, d)
			}
		}
		g.active = min(max(s.Groups[gi].Active, 0), len(g.docs)-1)
		g.current().ensureReady()
	}
	a.proj.meta, a.proj.folderMeta = s.ProjectMeta, maps.Clone(s.FolderMeta)
	a.proj.extraFolders = nil
	for _, ef := range s.ExtraFolders {
		a.proj.extraFolders = append(a.proj.extraFolders, projectFolder{Path: ef.Path, extra: maps.Clone(ef.Meta)})
	}
	if s.Project != "" && s.ProjectMeta == nil && s.FolderMeta == nil {
		if pf, err := readProject(s.Project); err == nil {
			a.proj.loadProjectFields(s.Project, pf)
		}
	}
	folders := slices.Clone(s.Folders)
	if len(folders) > 1 {
		// Preserve legacy multi-folder session entries for future Save Project.
		if len(a.proj.extraFolders) == 0 {
			for _, f := range folders[1:] {
				a.proj.extraFolders = append(a.proj.extraFolders, projectFolder{Path: f, extra: maps.Clone(s.FolderMeta[f])})
			}
		}
		folders = folders[:1]
	}
	a.proj.folders, a.proj.path = folders, s.Project
	if i := slices.Index(panelNames[:], s.SideBar); i >= 0 {
		a.side = sidePanel(i)
	}
	a.focusGroup(min(max(s.Focus, 0), len(a.groups)-1))
}

func (a *app) restoreWorkspace(sw sessionWindow) {
	bounds := a.bounds
	a.clearProject()
	a.resetDocs()
	a.restore(sw)
	a.bounds = bounds
	if a.side == noPanel {
		a.side = filesPanel
	}
	if a.docCount() == 0 {
		a.newFile()
	}
	a.marks = gitMarks{}
	a.git = gitRepo{gen: a.git.gen + 1}
	a.hist = history{gen: a.hist.gen + 1}
	a.changes = changes{gen: a.changes.gen + 1}
	a.remote = ""
}

// restoreDoc makes the tab sd kept: the file as it is on disk, with the
// unsaved text over it as an edit that Undo takes back. A file gone with
// nothing unsaved is left out. A file of a session before encodings opens
// in the one it has, or fallback names.
func restoreDoc(sd sessionDoc, fallback string) *doc {
	d := buildRestoredDoc(prepareRestoreDoc(sd, fallback, "", false))
	d.ensureReady()
	return d
}
