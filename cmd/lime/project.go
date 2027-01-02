package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// Default patterns of what folders leave out: VCS and OS/IDE metadata from the
// side bar (aligned with Zed's file_scan_exclusions, plus .Trash*, .directory,
// desktop.ini, and *.sublime-workspace), and compiled/binary files from default
// project indexing and Find in Files.
var (
	folderExclude = []string{".git", ".svn", ".hg", ".jj", ".sl", ".repo", "CVS", ".Trash", ".Trash-*", ".settings"}
	fileExclude   = []string{".git", ".DS_Store", "Thumbs.db", ".directory", "desktop.ini", ".classpath", "*.sublime-workspace"}
	// indexFileExclude omits build artifacts and compiled binaries during
	// default project indexing and file search while keeping them visible in
	// the side bar. Overriding file_exclude_patterns replaces this list too.
	indexFileExclude = append(slices.Clone(fileExclude),
		"*.pyc", "*.pyo", "*.exe", "*.dll", "*.obj", "*.o", "*.a", "*.lib", "*.so", "*.dylib",
		"*.ncb", "*.sdf", "*.suo", "*.pdb", "*.idb", "*.class", "*.psd", "*.db")
	binaryFiles = []string{"*.jpg", "*.jpeg", "*.png", "*.gif", "*.ttf", "*.tga", "*.dds", "*.ico", "*.eot", "*.pdf",
		"*.swf", "*.jar", "*.zip"}
)

// maxIndexed bounds the files Goto Anything lists, for a folder as large
// as a home directory.
const maxIndexed = 50000

func matchExcludePattern(p, name string) bool {
	if strings.HasPrefix(p, "*.") && !strings.ContainsAny(p[2:], "*?[\\") {
		return strings.HasSuffix(name, p[1:])
	}
	if !strings.ContainsAny(p, "*?[\\") {
		return name == p
	}
	ok, _ := filepath.Match(p, name)
	return ok
}

func excluded(name string, patterns []string) bool {
	for _, p := range patterns {
		if matchExcludePattern(p, name) {
			return true
		}
	}
	return false
}

// compiledExcludes precompiles one or more exclude pattern slices into O(1)
// exact/extension lookup tables so directory walks do not re-parse globs per file.
type compiledExcludes struct {
	exact    map[string]struct{}
	exts     map[string]struct{}
	suffixes []string
	globs    []string
}

func compileExcludes(lists ...[]string) compiledExcludes {
	var ce compiledExcludes
	for _, patterns := range lists {
		for _, p := range patterns {
			if strings.HasPrefix(p, "*.") && !strings.ContainsAny(p[2:], "*?[\\") {
				suf := p[1:]
				if strings.IndexByte(suf[1:], '.') < 0 {
					if ce.exts == nil {
						ce.exts = make(map[string]struct{}, 32)
					}
					ce.exts[suf] = struct{}{}
				} else {
					ce.suffixes = append(ce.suffixes, suf)
				}
				continue
			}
			if !strings.ContainsAny(p, "*?[\\") {
				if ce.exact == nil {
					ce.exact = make(map[string]struct{}, 16)
				}
				ce.exact[p] = struct{}{}
				continue
			}
			ce.globs = append(ce.globs, p)
		}
	}
	return ce
}

func (ce *compiledExcludes) match(name string) bool {
	if len(ce.exact) > 0 {
		if _, ok := ce.exact[name]; ok {
			return true
		}
	}
	if len(ce.exts) > 0 {
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			if _, ok := ce.exts[name[dot:]]; ok {
				return true
			}
		}
	}
	for _, suf := range ce.suffixes {
		if strings.HasSuffix(name, suf) {
			return true
		}
	}
	for _, g := range ce.globs {
		if ok, _ := filepath.Match(g, name); ok {
			return true
		}
	}
	return false
}

func (ce *compiledExcludes) matchDir(dir string) bool {
	for len(dir) > 0 {
		seg, rest, _ := strings.Cut(dir, "/")
		if seg != "" && ce.match(seg) {
			return true
		}
		dir = rest
	}
	return false
}

func leftOut(name string, dir bool) bool {
	return projLeftOut(name, dir, folderExclude, fileExclude)
}

func projLeftOut(name string, dir bool, folderExcl, fileExcl []string) bool {
	if dir {
		return excluded(name, folderExcl)
	}
	return excluded(name, fileExcl)
}

const watchDebounce = 150 * time.Millisecond

// projWatchBatch coalesces bursts of file system watch events across a
// window's watched folders before refreshing git marks, re-indexing, or
// reloading externally modified tabs.
type projWatchBatch struct {
	mu      sync.Mutex
	timer   *time.Timer
	dirs    map[string]bool
	paths   map[string]bool
	reindex bool
	stopped bool
}

type dirItem struct {
	name  string
	path  string
	isDir bool
}

type treeRowKey struct {
	root int
	path string
}

type treeRowItem struct {
	root   int
	path   string
	name   string
	parent string // folder that receives drops on this row (path itself for dirs)
	depth  int
	isDir  bool
	open   *bool
	create *creation
	rename *renaming
}

type treeOpenSnap struct {
	ptr *bool
	val bool
}

type project struct {
	path           string
	folders        []string
	meta           map[string]json.RawMessage
	folderMeta     map[string]map[string]json.RawMessage
	extraFolders   []projectFolder
	open           map[string]*bool
	dirs           map[string][]os.DirEntry
	dirItems       map[string][]dirItem
	watches        map[string]context.CancelFunc
	watchBatch     *projWatchBatch
	shown          map[string]bool
	files          []string
	filesGen       int
	gen            int
	indexCancel    context.CancelFunc
	indexing       bool
	indexAgain     bool
	indexPost      func(func()) // test hook; defaults to a.win.Update when a.win != nil
	create         *creation
	rename         *renaming
	treeRows       []treeRowItem
	treeGen        int
	treeBuiltGen   int
	treeValid      bool
	treeFolders    []string
	treeCreate     *creation
	treeCreateDir  string
	treeRename     *renaming
	treeOpen       []treeOpenSnap
	treeFolderExcl []string
	treeFileExcl   []string
	gotoGen        int
	gotoFilesLen   int
	gotoFilesPtr   *string
	gotoFolders    []string
	gotoEntries    []gotoFile
	// jump has the side bar show the next frame without motion: another
	// project or a rename replaced the rows' paths, not their places.
	jump bool
}

func (p *project) clearDirs() {
	p.dirs = nil
	p.dirItems = nil
	p.treeGen++
}

func (p *project) deleteDir(dir string) {
	delete(p.dirs, dir)
	delete(p.dirItems, dir)
	p.treeGen++
}

type projectFolder struct {
	Path  string
	extra map[string]json.RawMessage
}

// projectFile is a .sublime-project file, of which Lime reads the folders
// while preserving any other fields for round-trip saves.
type projectFile struct {
	Folders []projectFolder
	extra   map[string]json.RawMessage
}

func (p *project) rel(path string) string {
	for _, f := range p.folders {
		if len(path) > len(f) && path[len(f)] == filepath.Separator && strings.HasPrefix(path, f) {
			parent := filepath.Dir(f)
			if len(parent) < len(f) {
				if parent[len(parent)-1] == filepath.Separator {
					return path[len(parent):]
				}
				if f[len(parent)] == filepath.Separator {
					return path[len(parent)+1:]
				}
			}
		} else if path == f {
			if base := filepath.Base(f); base != "." && base != string(filepath.Separator) {
				return base
			}
		}
		if r, err := filepath.Rel(filepath.Dir(f), path); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return tildePath(path)
}

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func (p *project) isOpen(dir string, open bool) *bool {
	if p.open == nil {
		p.open = make(map[string]*bool)
	}
	o := p.open[dir]
	if o == nil {
		o = &open
		p.open[dir] = o
	}
	return o
}

func compareFoldASCII(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		ca, cb := a[i], b[i]
		if ca >= 0x80 || cb >= 0x80 {
			return strings.Compare(strings.ToLower(a), strings.ToLower(b))
		}
		la, lb := lower(ca), lower(cb)
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func (p *project) list(dir string, folderExcl, fileExcl []string) []os.DirEntry {
	if es, ok := p.dirs[dir]; ok {
		return es
	}
	es, _ := os.ReadDir(dir)
	es = slices.DeleteFunc(es, func(e os.DirEntry) bool { return projLeftOut(e.Name(), e.IsDir(), folderExcl, fileExcl) })
	slices.SortStableFunc(es, func(x, y os.DirEntry) int {
		if x.IsDir() != y.IsDir() {
			if x.IsDir() {
				return -1
			}
			return 1
		}
		return compareFoldASCII(x.Name(), y.Name())
	})
	if p.dirs == nil {
		p.dirs = make(map[string][]os.DirEntry)
	}
	p.dirs[dir] = es
	delete(p.dirItems, dir)
	return es
}

func (p *project) listItems(dir string, folderExcl, fileExcl []string) []dirItem {
	if items, ok := p.dirItems[dir]; ok {
		if _, hasDir := p.dirs[dir]; hasDir {
			return items
		}
	}
	es := p.list(dir, folderExcl, fileExcl)
	if p.dirItems == nil {
		p.dirItems = make(map[string][]dirItem)
	}
	prefix := dir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	items := make([]dirItem, len(es))
	for i, e := range es {
		name := e.Name()
		items[i] = dirItem{name: name, path: prefix + name, isDir: e.IsDir()}
	}
	p.dirItems[dir] = items
	return items
}

// watchDirs says whether the side bar follows its open folders on disk.
// A watch on Windows holds a handle on each folder it covers, and Windows
// doesn't let a folder be renamed or moved while a handle is open beneath
// it. There the open folders are read again as the window takes the focus
// instead.
const watchDirs = runtime.GOOS != "windows"

func (a *app) shownDir(dir string) []os.DirEntry {
	if a.proj.shown == nil {
		a.proj.shown = make(map[string]bool)
	}
	a.proj.shown[dir] = true
	if watchDirs && a.win != nil && a.proj.watches[dir] == nil {
		a.watchDir(dir)
	}
	return a.proj.list(dir, a.set.folderExcludes(), a.set.fileExcludes())
}

func (a *app) shownDirItems(dir string) []dirItem {
	if a.proj.shown == nil {
		a.proj.shown = make(map[string]bool)
	}
	a.proj.shown[dir] = true
	if watchDirs && a.win != nil && a.proj.watches[dir] == nil {
		a.watchDir(dir)
	}
	return a.proj.listItems(dir, a.set.folderExcludes(), a.set.fileExcludes())
}

// watchDir follows dir, dropping what was read of it as entries appear,
// go away or are renamed. A watch that can't start stays, so that dir
// isn't tried again while it shows. One that ends, as when dir goes away,
// is dropped with what was read, for dir to be read and followed anew.
func (a *app) watchDir(dir string) {
	if a.proj.watches == nil {
		a.proj.watches = make(map[string]context.CancelFunc)
	}
	if a.proj.watchBatch == nil {
		a.proj.watchBatch = &projWatchBatch{}
	}
	batch := a.proj.watchBatch
	folderExcl := slices.Clone(a.set.folderExcludes())
	fileExcl := slices.Clone(a.set.fileExcludes())
	ctx, stop := context.WithCancel(context.Background())
	a.proj.watches[dir] = stop
	ended := func() {
		a.win.Update(func() {
			// Stopped: another watch, or none, follows dir now.
			if ctx.Err() != nil {
				return
			}
			a.proj.deleteDir(dir)
			stop()
			delete(a.proj.watches, dir)
			a.queueWatchEvents(batch, dir, true, nil)
		})
	}
	go func() {
		w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
			Ignore: func(name string, isDir bool) bool {
				base := filepath.Base(name)
				if !isDir && isLimeTempFile(base) {
					return true
				}
				return base != ".gitignore" && projLeftOut(base, isDir, folderExcl, fileExcl)
			},
		})
		if err != nil {
			return
		}
		defer w.Close()
		for {
			events, err := w.Next(ctx)
			if err != nil {
				ended()
				return
			}
			structural, paths := classifyWatchEvents(dir, events)
			if structural || len(paths) > 0 {
				a.queueWatchEvents(batch, dir, structural, paths)
			}
		}
	}()
}

// isLimeTempFile matches temporary files written by writeFileAtomic (".lime-*")
// so atomic saves of existing files do not trigger full project re-indexes.
func isLimeTempFile(base string) bool {
	return strings.HasPrefix(base, ".lime-")
}

func classifyWatchEvents(dir string, events []mygo.FileEvent) (structural bool, paths []string) {
	for _, e := range events {
		base := path.Base(e.Path)
		if !e.IsDir && isLimeTempFile(base) {
			continue
		}
		if e.Op != mygo.FileWrite || base == ".gitignore" {
			structural = true
		}
		if !e.IsDir && e.Path != "" && e.Path != "." {
			paths = append(paths, filepath.Join(dir, filepath.FromSlash(e.Path)))
		}
	}
	return structural, paths
}

func (a *app) queueWatchEvents(batch *projWatchBatch, dir string, structural bool, paths []string) {
	batch.mu.Lock()
	defer batch.mu.Unlock()
	if batch.stopped {
		return
	}
	if structural {
		batch.reindex = true
		if batch.dirs == nil {
			batch.dirs = make(map[string]bool)
		}
		batch.dirs[dir] = true
	}
	if len(paths) > 0 {
		if batch.paths == nil {
			batch.paths = make(map[string]bool, len(paths))
		}
		for _, p := range paths {
			batch.paths[p] = true
		}
	}
	if !batch.reindex && len(batch.paths) == 0 {
		return
	}
	if batch.timer == nil {
		batch.timer = time.AfterFunc(watchDebounce, func() { a.flushWatchBatch(batch) })
	}
}

func (a *app) flushWatchBatch(batch *projWatchBatch) {
	batch.mu.Lock()
	if batch.stopped {
		batch.mu.Unlock()
		return
	}
	batch.timer = nil
	dirs, paths, reindex := batch.dirs, batch.paths, batch.reindex
	batch.dirs, batch.paths, batch.reindex = nil, nil, false
	batch.mu.Unlock()
	if !reindex && len(paths) == 0 {
		return
	}
	if a.win == nil {
		return
	}
	a.win.Update(func() {
		a.applyWatchBatch(batch, dirs, paths, reindex)
	})
}

func (a *app) applyWatchBatch(batch *projWatchBatch, dirs, paths map[string]bool, reindex bool) {
	if a.proj.watchBatch != batch {
		return
	}
	if reindex {
		for dir := range dirs {
			a.proj.deleteDir(dir)
		}
		a.readMarks()
		a.indexFolders()
	}
	if len(paths) > 0 {
		for _, w := range a.l.wins {
			if docs := w.openDocsAtPaths(paths); len(docs) > 0 {
				w.reloadDocs(docs)
			}
		}
	}
}

func (a *app) openDocsAtPaths(paths map[string]bool) []*doc {
	var docs []*doc
	for _, d := range a.allDocs() {
		if d.path != "" && paths[d.path] {
			docs = append(docs, d)
		}
	}
	return docs
}

func (p *project) forgetHidden() {
	for dir, stop := range p.watches {
		if !p.shown[dir] {
			stop()
			delete(p.watches, dir)
		}
	}
	for dir := range p.dirs {
		if !p.shown[dir] {
			delete(p.dirs, dir)
			delete(p.dirItems, dir)
		}
	}
	clear(p.shown)
}

func (p *project) cancelIndex() {
	if p.indexCancel != nil {
		p.indexCancel()
		p.indexCancel = nil
	}
	p.indexing = false
	p.indexAgain = false
}

func (p *project) unwatch() {
	p.cancelIndex()
	for _, stop := range p.watches {
		stop()
	}
	if p.watchBatch != nil {
		p.watchBatch.mu.Lock()
		p.watchBatch.stopped = true
		if p.watchBatch.timer != nil {
			p.watchBatch.timer.Stop()
		}
		p.watchBatch.mu.Unlock()
		p.watchBatch = nil
	}
}

type projIgnoreRule struct {
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
}

type ignoreRuleRef struct {
	idx    int
	negate bool
}

type ignoreSuffixRule struct {
	idx     int
	negate  bool
	dirOnly bool
	suffix  string
}

type ignorePrefixRule struct {
	idx     int
	negate  bool
	dirOnly bool
	prefix  string
}

type ignoreGlobRule struct {
	idx           int
	negate        bool
	dirOnly       bool
	pattern       string
	hasDoubleStar bool
	pSegs         []string
	firstLit      string // required leading path segment (no metachars)
	lastLit       string // required exact basename (no metachars)
	lastExt       string // required basename suffix ".ext"
	mustSub       string // required literal substring in rel (e.g. "generated/" or "/dist/")
}

type compiledIgnoreLayer struct {
	hasNegate        bool
	hasAnchored      bool
	exactAny         map[string]ignoreRuleRef
	exactDir         map[string]ignoreRuleRef
	extAny           map[string]ignoreRuleRef
	extDir           map[string]ignoreRuleRef
	suffixByExt      map[string][]ignoreSuffixRule // descending idx per final ".ext"
	suffixPlain      []ignoreSuffixRule            // descending idx
	prefixPlain      []ignorePrefixRule            // descending idx
	simpleGlobs      []ignoreGlobRule              // descending idx (non-anchored complex globs)
	anchoredExactAny map[string]ignoreRuleRef
	anchoredExactDir map[string]ignoreRuleRef
	anchoredGlobs    []ignoreGlobRule // descending idx
}

func hasGlobMeta(s string) bool {
	return strings.ContainsAny(s, "*?[\\")
}

func splitSlashBuf(s string, buf *[32]string) []string {
	n := 0
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if n < len(buf) {
				buf[n] = s[start:i]
				n++
			} else {
				return strings.Split(s, "/")
			}
			start = i + 1
		}
	}
	if n < len(buf) {
		buf[n] = s[start:]
		return buf[:n+1]
	}
	return strings.Split(s, "/")
}

func hasPathSegmentPrefix(rel, seg string) bool {
	if !strings.HasPrefix(rel, seg) {
		return false
	}
	return len(rel) == len(seg) || rel[len(seg)] == '/'
}

func compileProjIgnoreLayer(rules []projIgnoreRule) *compiledIgnoreLayer {
	cl := &compiledIgnoreLayer{}
	for idx, r := range rules {
		if r.negated {
			cl.hasNegate = true
		}
		ref := ignoreRuleRef{idx: idx, negate: r.negated}
		pat := r.pattern
		if !r.anchored {
			if !hasGlobMeta(pat) {
				if r.dirOnly {
					if cl.exactDir == nil {
						cl.exactDir = make(map[string]ignoreRuleRef)
					}
					cl.exactDir[pat] = ref
				} else {
					if cl.exactAny == nil {
						cl.exactAny = make(map[string]ignoreRuleRef)
					}
					cl.exactAny[pat] = ref
				}
				continue
			}
			if strings.HasPrefix(pat, "*") && !hasGlobMeta(pat[1:]) {
				suf := pat[1:]
				if len(suf) >= 2 && suf[0] == '.' && strings.IndexByte(suf[1:], '.') < 0 {
					if r.dirOnly {
						if cl.extDir == nil {
							cl.extDir = make(map[string]ignoreRuleRef)
						}
						cl.extDir[suf] = ref
					} else {
						if cl.extAny == nil {
							cl.extAny = make(map[string]ignoreRuleRef)
						}
						cl.extAny[suf] = ref
					}
					continue
				}
				sr := ignoreSuffixRule{idx: idx, negate: r.negated, dirOnly: r.dirOnly, suffix: suf}
				if dot := strings.LastIndexByte(suf, '.'); dot >= 0 && dot+1 < len(suf) {
					ext := suf[dot:]
					if cl.suffixByExt == nil {
						cl.suffixByExt = make(map[string][]ignoreSuffixRule)
					}
					cl.suffixByExt[ext] = append(cl.suffixByExt[ext], sr)
				} else {
					cl.suffixPlain = append(cl.suffixPlain, sr)
				}
				continue
			}
			if strings.HasSuffix(pat, "*") && !hasGlobMeta(pat[:len(pat)-1]) {
				cl.prefixPlain = append(cl.prefixPlain, ignorePrefixRule{
					idx: idx, negate: r.negated, dirOnly: r.dirOnly, prefix: pat[:len(pat)-1],
				})
				continue
			}
			gr := ignoreGlobRule{
				idx: idx, negate: r.negated, dirOnly: r.dirOnly, pattern: pat,
				hasDoubleStar: strings.Contains(pat, "**"),
			}
			if gr.hasDoubleStar {
				gr.pSegs = strings.Split(pat, "/")
			}
			cl.simpleGlobs = append(cl.simpleGlobs, gr)
			continue
		}

		cl.hasAnchored = true
		if !hasGlobMeta(pat) {
			if r.dirOnly {
				if cl.anchoredExactDir == nil {
					cl.anchoredExactDir = make(map[string]ignoreRuleRef)
				}
				cl.anchoredExactDir[pat] = ref
			} else {
				if cl.anchoredExactAny == nil {
					cl.anchoredExactAny = make(map[string]ignoreRuleRef)
				}
				cl.anchoredExactAny[pat] = ref
			}
			continue
		}
		gr := ignoreGlobRule{
			idx: idx, negate: r.negated, dirOnly: r.dirOnly, pattern: pat,
			hasDoubleStar: strings.Contains(pat, "**"),
		}
		if gr.hasDoubleStar {
			gr.pSegs = strings.Split(pat, "/")
		}
		if !strings.ContainsAny(pat, "[\\") {
			segs := gr.pSegs
			if segs == nil {
				segs = strings.Split(pat, "/")
			}
			if len(segs) > 0 && segs[0] != "**" && !hasGlobMeta(segs[0]) {
				gr.firstLit = segs[0]
			}
			if last := segs[len(segs)-1]; last != "**" {
				if !hasGlobMeta(last) {
					gr.lastLit = last
				} else if strings.HasPrefix(last, "*.") && !hasGlobMeta(last[2:]) {
					gr.lastExt = last[1:]
				}
			}
			// Extract a required middle literal segment (e.g. "generated/" or "/dist/") to reject early.
			for k := 1; k < len(segs)-1; k++ {
				s := segs[k]
				if s == "" || s == "**" || hasGlobMeta(s) {
					continue
				}
				hasBefore := false
				for j := range k {
					if segs[j] != "**" {
						hasBefore = true
						break
					}
				}
				hasAfter := false
				for j := k + 1; j < len(segs); j++ {
					if segs[j] != "**" || (j == len(segs)-1 && len(segs) > 1) {
						hasAfter = true
						break
					}
				}
				sub := s
				if hasBefore {
					sub = "/" + sub
				}
				if hasAfter {
					sub = sub + "/"
				}
				if len(sub) > len(gr.mustSub) {
					gr.mustSub = sub
				}
			}
		}
		cl.anchoredGlobs = append(cl.anchoredGlobs, gr)
	}
	// Store slice-backed rules in descending index order so evaluation can break
	// as soon as r.idx <= bestIdx.
	for k, list := range cl.suffixByExt {
		slices.Reverse(list)
		cl.suffixByExt[k] = list
	}
	slices.Reverse(cl.suffixPlain)
	slices.Reverse(cl.prefixPlain)
	slices.Reverse(cl.simpleGlobs)
	slices.Reverse(cl.anchoredGlobs)
	return cl
}

func (gr *ignoreGlobRule) matchAnchoredProj(rel, name string) bool {
	if gr.firstLit != "" && !hasPathSegmentPrefix(rel, gr.firstLit) {
		return false
	}
	if gr.lastLit != "" && name != gr.lastLit {
		return false
	}
	if gr.lastExt != "" && !strings.HasSuffix(name, gr.lastExt) {
		return false
	}
	if gr.mustSub != "" && !strings.Contains(rel, gr.mustSub) {
		return false
	}
	if gr.hasDoubleStar {
		return projMatchSegsBuf(gr.pSegs, rel)
	}
	ok, _ := path.Match(gr.pattern, rel)
	return ok
}

func (cl *compiledIgnoreLayer) eval(rel, name string, isDir bool) (matched bool, ignored bool) {
	if !cl.hasNegate {
		if _, ok := cl.exactAny[name]; ok {
			return true, true
		}
		if isDir {
			if _, ok := cl.exactDir[name]; ok {
				return true, true
			}
		}
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			ext := name[dot:]
			if _, ok := cl.extAny[ext]; ok {
				return true, true
			}
			if isDir {
				if _, ok := cl.extDir[ext]; ok {
					return true, true
				}
			}
			for _, sr := range cl.suffixByExt[ext] {
				if (!sr.dirOnly || isDir) && strings.HasSuffix(name, sr.suffix) {
					return true, true
				}
			}
		}
		for _, sr := range cl.suffixPlain {
			if (!sr.dirOnly || isDir) && strings.HasSuffix(name, sr.suffix) {
				return true, true
			}
		}
		for _, pr := range cl.prefixPlain {
			if (!pr.dirOnly || isDir) && strings.HasPrefix(name, pr.prefix) {
				return true, true
			}
		}
		for i := range cl.simpleGlobs {
			gr := &cl.simpleGlobs[i]
			if gr.dirOnly && !isDir {
				continue
			}
			if gr.hasDoubleStar {
				if projMatchSegsBuf(gr.pSegs, name) {
					return true, true
				}
			} else if ok, _ := path.Match(gr.pattern, name); ok {
				return true, true
			}
		}
		if cl.hasAnchored {
			if _, ok := cl.anchoredExactAny[rel]; ok {
				return true, true
			}
			if isDir {
				if _, ok := cl.anchoredExactDir[rel]; ok {
					return true, true
				}
			}
			for i := range cl.anchoredGlobs {
				gr := &cl.anchoredGlobs[i]
				if (!gr.dirOnly || isDir) && gr.matchAnchoredProj(rel, name) {
					return true, true
				}
			}
		}
		return false, false
	}

	bestIdx := -1
	bestNegate := false
	consider := func(ref ignoreRuleRef) {
		if ref.idx > bestIdx {
			bestIdx = ref.idx
			bestNegate = ref.negate
		}
	}
	if ref, ok := cl.exactAny[name]; ok {
		consider(ref)
	}
	if isDir {
		if ref, ok := cl.exactDir[name]; ok {
			consider(ref)
		}
	}
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		ext := name[dot:]
		if ref, ok := cl.extAny[ext]; ok {
			consider(ref)
		}
		if isDir {
			if ref, ok := cl.extDir[ext]; ok {
				consider(ref)
			}
		}
		for _, sr := range cl.suffixByExt[ext] {
			if sr.idx <= bestIdx {
				break
			}
			if (!sr.dirOnly || isDir) && strings.HasSuffix(name, sr.suffix) {
				bestIdx, bestNegate = sr.idx, sr.negate
				break
			}
		}
	}
	for _, sr := range cl.suffixPlain {
		if sr.idx <= bestIdx {
			break
		}
		if (!sr.dirOnly || isDir) && strings.HasSuffix(name, sr.suffix) {
			bestIdx, bestNegate = sr.idx, sr.negate
			break
		}
	}
	for _, pr := range cl.prefixPlain {
		if pr.idx <= bestIdx {
			break
		}
		if (!pr.dirOnly || isDir) && strings.HasPrefix(name, pr.prefix) {
			bestIdx, bestNegate = pr.idx, pr.negate
			break
		}
	}
	for i := range cl.simpleGlobs {
		gr := &cl.simpleGlobs[i]
		if gr.idx <= bestIdx {
			break
		}
		if gr.dirOnly && !isDir {
			continue
		}
		var ok bool
		if gr.hasDoubleStar {
			ok = projMatchSegsBuf(gr.pSegs, name)
		} else {
			ok, _ = path.Match(gr.pattern, name)
		}
		if ok {
			bestIdx, bestNegate = gr.idx, gr.negate
			break
		}
	}
	if cl.hasAnchored {
		if ref, ok := cl.anchoredExactAny[rel]; ok {
			consider(ref)
		}
		if isDir {
			if ref, ok := cl.anchoredExactDir[rel]; ok {
				consider(ref)
			}
		}
		for i := range cl.anchoredGlobs {
			gr := &cl.anchoredGlobs[i]
			if gr.idx <= bestIdx {
				break
			}
			if (!gr.dirOnly || isDir) && gr.matchAnchoredProj(rel, name) {
				bestIdx, bestNegate = gr.idx, gr.negate
				break
			}
		}
	}
	if bestIdx < 0 {
		return false, false
	}
	return true, !bestNegate
}

type projIgnoreLayer struct {
	dir      string
	rules    []projIgnoreRule
	compiled *compiledIgnoreLayer
}

func newProjIgnoreLayer(dir string, rules []projIgnoreRule) projIgnoreLayer {
	return projIgnoreLayer{
		dir:      dir,
		rules:    rules,
		compiled: compileProjIgnoreLayer(rules),
	}
}

type projIgnore struct {
	layers []projIgnoreLayer
}

func projNewIgnore(folder string) *projIgnore {
	ig := &projIgnore{}
	// Load ancestor .gitignore files up to the enclosing git repository root,
	// if any, so opening a subdirectory still respects repo-level ignores.
	var ancestors []string
	var repoRoot string
	for cur := filepath.Dir(folder); ; {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			repoRoot = cur
			ancestors = append(ancestors, cur)
			break
		}
		ancestors = append(ancestors, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if repoRoot != "" {
		if b, err := os.ReadFile(filepath.Join(repoRoot, ".git", "info", "exclude")); err == nil {
			if rules := projParseIgnore(b); len(rules) > 0 {
				ig.layers = append(ig.layers, newProjIgnoreLayer(repoRoot, rules))
			}
		}
		for i := len(ancestors) - 1; i >= 0; i-- {
			ig.pushDir(ancestors[i])
		}
	}
	return ig
}

func (ig *projIgnore) pushDir(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return
	}
	if rules := projParseIgnore(b); len(rules) > 0 {
		ig.layers = append(ig.layers, newProjIgnoreLayer(dir, rules))
	}
}

func fastRelUnder(dir, p string) (string, bool) {
	dlen := len(dir)
	if dlen > 0 && strings.HasPrefix(p, dir) {
		if len(p) == dlen {
			return "", false
		}
		if dir[dlen-1] == filepath.Separator {
			return p[dlen:], true
		}
		if p[dlen] == filepath.Separator {
			return p[dlen+1:], true
		}
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return rel, true
}

func (ig *projIgnore) ignored(p, name string, isDir bool) bool {
	ignored := false
	for i := range ig.layers {
		layer := &ig.layers[i]
		if layer.compiled == nil {
			layer.compiled = compileProjIgnoreLayer(layer.rules)
		}
		cl := layer.compiled
		if ignored && !cl.hasNegate {
			continue
		}
		rel, ok := fastRelUnder(layer.dir, p)
		if !ok {
			continue
		}
		if cl.hasAnchored && filepath.Separator != '/' {
			rel = filepath.ToSlash(rel)
		}
		if matched, ign := cl.eval(rel, name, isDir); matched {
			ignored = ign
			if ignored {
				canUnignore := false
				for j := i + 1; j < len(ig.layers); j++ {
					lj := &ig.layers[j]
					if lj.compiled == nil {
						lj.compiled = compileProjIgnoreLayer(lj.rules)
					}
					if lj.compiled.hasNegate {
						canUnignore = true
						break
					}
				}
				if !canUnignore {
					return true
				}
			}
		}
	}
	return ignored
}

func projParseIgnore(data []byte) []projIgnoreRule {
	var rules []projIgnoreRule
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = projTrimTrailingSpaces(line)
		if line == "" {
			continue
		}
		negated := false
		if strings.HasPrefix(line, "!") {
			negated = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		dirOnly := false
		if strings.HasSuffix(line, "/") {
			dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		if line == "" {
			continue
		}
		anchored := false
		if strings.HasPrefix(line, "/") {
			anchored = true
			line = strings.TrimLeft(line, "/")
		}
		if strings.Contains(line, "/") {
			anchored = true
		}
		if line == "" {
			continue
		}
		rules = append(rules, projIgnoreRule{
			pattern:  line,
			negated:  negated,
			dirOnly:  dirOnly,
			anchored: anchored,
		})
	}
	return rules
}

func projTrimTrailingSpaces(s string) string {
	end := len(s)
	for end > 0 && s[end-1] == ' ' {
		bs := 0
		for i := end - 2; i >= 0 && s[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			// Escaped trailing space; keep it and drop the escape backslash.
			return s[:end-2] + " "
		}
		end--
	}
	return s[:end]
}

func projMatchGlob(pattern, text string) bool {
	if !strings.Contains(pattern, "**") {
		ok, _ := path.Match(pattern, text)
		return ok
	}
	return projMatchSegsBuf(strings.Split(pattern, "/"), text)
}

func projMatchSegsBuf(pSegs []string, text string) bool {
	var segBuf [32]string
	return projMatchSegs(pSegs, splitSlashBuf(text, &segBuf))
}

func projMatchSegs(pSegs, tSegs []string) bool {
	m, n := len(pSegs), len(tSegs)
	var dpBuf, nextBuf [33]bool
	var dp, next []bool
	if n < len(dpBuf) {
		dp, next = dpBuf[:n+1], nextBuf[:n+1]
	} else {
		dp, next = make([]bool, n+1), make([]bool, n+1)
	}
	dp[0] = true
	for i := 1; i <= m; i++ {
		clear(next)
		p := pSegs[i-1]
		if p == "**" {
			// Trailing "/**" matches inside the prefix, not the prefix itself.
			trailing := i == m && m > 1
			if !trailing {
				next[0] = dp[0]
			}
			for j := 1; j <= n; j++ {
				if trailing {
					next[j] = dp[j-1] || next[j-1]
				} else {
					next[j] = dp[j] || next[j-1]
				}
			}
		} else {
			for j := 1; j <= n; j++ {
				if dp[j-1] {
					if ok, _ := path.Match(p, tSegs[j-1]); ok {
						next[j] = true
					}
				}
			}
		}
		dp, next = next, dp
	}
	return dp[n]
}

func walkFolders(folders []string) []string {
	return walkFoldersWith(folders, folderExclude, indexFileExclude)
}

func dirExcluded(dir string, folderExcl []string) bool {
	for len(dir) > 0 {
		seg, rest, _ := strings.Cut(dir, "/")
		if seg != "" && excluded(seg, folderExcl) {
			return true
		}
		dir = rest
	}
	return false
}

const gitStatBatch = 256

type gitBatchEntry struct {
	file string
	name string
	fast bool
	kind uint8
}

const (
	gitStatSkip uint8 = iota
	gitStatFile
	gitStatPending
)

func gitJoinPrefix(f string) string {
	clean := filepath.Clean(f)
	if filepath.Separator != '/' {
		return clean
	}
	if clean == "." {
		return ""
	}
	if strings.HasSuffix(clean, "/") {
		return clean
	}
	return clean + "/"
}

func joinGitRel(prefix, rel string) string {
	if filepath.Separator != '/' {
		return filepath.Join(prefix, filepath.FromSlash(rel))
	}
	return prefix + rel
}

func classifyGitEntry(file, name string, folderExcl, fileExcl *compiledExcludes) uint8 {
	fi, err := os.Lstat(file)
	if err != nil {
		return gitStatSkip
	}
	if fi.IsDir() {
		// Git lists a checked-out submodule or embedded repository as one entry.
		if _, err := os.Stat(filepath.Join(file, ".git")); err == nil && !folderExcl.match(name) {
			return gitStatPending
		}
		return gitStatSkip
	}
	if !fileExcl.match(name) && regular(file, fi.Mode().Type()) {
		return gitStatFile
	}
	return gitStatSkip
}

func flushGitBatch(batch []gitBatchEntry, needStat int, folderExcl, fileExcl *compiledExcludes, files, pending []string, limit int) ([]string, []string, bool) {
	if needStat < 32 {
		for i := range batch {
			if !batch[i].fast {
				batch[i].kind = classifyGitEntry(batch[i].file, batch[i].name, folderExcl, fileExcl)
			}
		}
	} else {
		workers := min(runtime.NumCPU(), 8, needStat)
		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				for i := w; i < len(batch); i += workers {
					if !batch[i].fast {
						batch[i].kind = classifyGitEntry(batch[i].file, batch[i].name, folderExcl, fileExcl)
					}
				}
			})
		}
		wg.Wait()
	}
	for i := range batch {
		if batch[i].fast || batch[i].kind == gitStatFile {
			files = append(files, batch[i].file)
			if len(files) >= limit {
				return files, pending, true
			}
		} else if batch[i].kind == gitStatPending {
			pending = append(pending, batch[i].file)
		}
	}
	return files, pending, false
}

func walkGitFolder(f string, folderExcl, fileExcl, files, pending []string, limit int) ([]string, []string, bool) {
	fe := compileExcludes(folderExcl)
	fie := compileExcludes(fileExcl, binaryFiles)
	return walkGitFolderCompiled(context.Background(), f, &fe, &fie, files, pending, limit)
}

func walkGitFolderCompiled(ctx context.Context, f string, folderExcl, fileExcl *compiledExcludes, files, pending []string, limit int) ([]string, []string, bool) {
	if runtime.GOOS == "js" || ctx.Err() != nil {
		return files, pending, false
	}
	if len(files) >= limit {
		return files, pending, true
	}
	var cachedOut, othersOut, diffOut string
	var cachedErr, othersErr, diffErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		cachedOut, cachedErr = gitWithContext(ctx, f, "", "ls-files", "-z", "-v", "-s", "--", ".")
	})
	wg.Go(func() {
		othersOut, othersErr = gitWithContext(ctx, f, "", "ls-files", "-z", "--others", "--exclude-standard", "--", ".")
	})
	wg.Go(func() {
		// Core.ignorestat=false ensures diff-files stats the work tree even when
		// the user configured ignorestat; --ignore-submodules=all avoids recursing
		// into submodule status since 160000 entries are handled explicitly below.
		diffOut, diffErr = gitWithContext(ctx, f, "", "-c", "core.ignorestat=false", "diff-files", "-z", "--name-only", "--relative", "--no-renames", "--ignore-submodules=all", "--", ".")
	})
	wg.Wait()
	if ctx.Err() != nil || cachedErr != nil || othersErr != nil || diffErr != nil {
		return files, pending, false
	}

	var dirty map[string]struct{}
	if diffOut != "" {
		dirty = make(map[string]struct{})
		for rel := range strings.SplitSeq(diffOut, "\x00") {
			if rel != "" {
				dirty[rel] = struct{}{}
			}
		}
	}

	if est := strings.Count(cachedOut, "\x00") + strings.Count(othersOut, "\x00"); est > 0 {
		files = slices.Grow(files, min(limit-len(files), est))
	}

	prefix := gitJoinPrefix(f)
	var batch []gitBatchEntry
	needStat := 0
	flush := func() bool {
		if len(batch) == 0 {
			return false
		}
		var full bool
		files, pending, full = flushGitBatch(batch, needStat, folderExcl, fileExcl, files, pending, limit)
		batch = batch[:0]
		needStat = 0
		return full
	}

	// Process untracked entries first to match git ls-files --cached --others order.
	var seenOthers map[string]struct{}
	if cachedOut != "" && othersOut != "" {
		seenOthers = make(map[string]struct{})
	}
	var lastDir string
	var lastDirExcl bool
	for raw := range strings.SplitSeq(othersOut, "\x00") {
		if ctx.Err() != nil {
			return files, pending, false
		}
		if raw == "" {
			continue
		}
		isDirHint := strings.HasSuffix(raw, "/")
		rel := raw
		if isDirHint {
			rel = raw[:len(raw)-1]
			if rel == "" {
				continue
			}
		}
		if seenOthers != nil {
			seenOthers[rel] = struct{}{}
		}

		var dir, name string
		if i := strings.LastIndexByte(rel, '/'); i >= 0 {
			dir, name = rel[:i], rel[i+1:]
			if dir != lastDir {
				lastDir = dir
				lastDirExcl = folderExcl.matchDir(dir)
			}
			if lastDirExcl {
				continue
			}
		} else {
			name = rel
		}

		if isDirHint {
			if folderExcl.match(name) {
				continue
			}
		} else if fileExcl.match(name) {
			continue
		}
		batch = append(batch, gitBatchEntry{file: joinGitRel(prefix, rel), name: name})
		needStat++
		if len(batch) >= gitStatBatch && flush() {
			return files, pending, true
		}
	}
	if flush() {
		return files, pending, true
	}

	var prevRel string
	lastDir, lastDirExcl = "", false
	for rec := range strings.SplitSeq(cachedOut, "\x00") {
		if ctx.Err() != nil {
			return files, pending, false
		}
		meta, rel, ok := strings.Cut(rec, "\t")
		if !ok || rel == "" || len(meta) < 8 || meta[1] != ' ' {
			continue
		}
		// Index entries are sorted by path, so multi-stage conflict entries are adjacent.
		if rel == prevRel {
			continue
		}
		prevRel = rel
		if seenOthers != nil {
			if _, dup := seenOthers[rel]; dup {
				continue
			}
		}

		var dir, name string
		if i := strings.LastIndexByte(rel, '/'); i >= 0 {
			dir, name = rel[:i], rel[i+1:]
			if dir != lastDir {
				lastDir = dir
				lastDirExcl = folderExcl.matchDir(dir)
			}
			if lastDirExcl {
				continue
			}
		} else {
			name = rel
		}

		tag, mode := meta[0], meta[2:8]
		_, isDirty := dirty[rel]
		if tag == 'H' && (mode == "100644" || mode == "100755") && !isDirty {
			if fileExcl.match(name) {
				continue
			}
			file := joinGitRel(prefix, rel)
			if len(batch) == 0 {
				files = append(files, file)
				if len(files) >= limit {
					return files, pending, true
				}
				continue
			}
			batch = append(batch, gitBatchEntry{file: file, fast: true})
			if len(batch) >= gitStatBatch && flush() {
				return files, pending, true
			}
			continue
		}
		if tag == 'H' && !isDirty && mode == "120000" && fileExcl.match(name) {
			continue
		}
		batch = append(batch, gitBatchEntry{file: joinGitRel(prefix, rel), name: name})
		needStat++
		if len(batch) >= gitStatBatch && flush() {
			return files, pending, true
		}
	}
	flush()
	return files, pending, true
}

func walkFoldersWith(folders, folderExcl, fileExcl []string) []string {
	return walkFoldersWithContext(context.Background(), folders, folderExcl, fileExcl)
}

func walkFoldersWithContext(ctx context.Context, folders, folderExcl, fileExcl []string) []string {
	var files []string
	pending := slices.Clone(folders)
	fe := compileExcludes(folderExcl)
	fie := compileExcludes(fileExcl, binaryFiles)
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return files
		}
		f := pending[0]
		pending = pending[1:]
		if len(files) >= maxIndexed {
			break
		}
		if nextFiles, nextPending, ok := walkGitFolderCompiled(ctx, f, &fe, &fie, files, pending, maxIndexed); ok {
			files, pending = nextFiles, nextPending
			continue
		}
		if ctx.Err() != nil {
			return files
		}
		ig := projNewIgnore(f)
		baseLayers := len(ig.layers)
		filepath.WalkDir(f, func(p string, e fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil {
				return nil
			}
			if len(files) >= maxIndexed {
				return filepath.SkipAll
			}
			for len(ig.layers) > baseLayers && !within(p, ig.layers[len(ig.layers)-1].dir) {
				ig.layers = ig.layers[:len(ig.layers)-1]
			}
			if e.IsDir() {
				if p != f && (fe.match(e.Name()) || ig.ignored(p, e.Name(), true)) {
					return filepath.SkipDir
				}
				ig.pushDir(p)
				return nil
			}
			if !fie.match(e.Name()) && !ig.ignored(p, e.Name(), false) {
				files = append(files, p)
			}
			return nil
		})
	}
	return files
}

var indexWalkFn = walkFoldersWithContext

func (a *app) indexFolders() {
	folders := slices.Clone(a.proj.folders)
	folderExcl, fileExcl := slices.Clone(a.set.folderExcludes()), slices.Clone(a.set.indexFileExcludes())
	post := a.proj.indexPost
	if post == nil && a.win != nil {
		post = a.win.Update
	}
	if post == nil {
		a.proj.cancelIndex()
		a.proj.gen++
		files := indexWalkFn(context.Background(), folders, folderExcl, fileExcl)
		if !slices.Equal(a.proj.files, files) {
			a.proj.files = files
			a.proj.filesGen++
		}
		return
	}
	if a.proj.indexing {
		a.proj.indexAgain = true
		return
	}
	a.proj.gen++
	gen := a.proj.gen
	ctx, cancel := context.WithCancel(context.Background())
	a.proj.indexing = true
	a.proj.indexAgain = false
	a.proj.indexCancel = cancel
	go func() {
		files := indexWalkFn(ctx, folders, folderExcl, fileExcl)
		post(func() {
			if gen != a.proj.gen {
				return
			}
			a.proj.indexing = false
			a.proj.indexCancel = nil
			if ctx.Err() == nil && !slices.Equal(a.proj.files, files) {
				a.proj.files = files
				a.proj.filesGen++
				if a.panel != nil {
					a.panel.stale = true
					a.touchPanel()
				}
			}
			if a.proj.indexAgain {
				a.proj.indexAgain = false
				a.indexFolders()
			}
		})
	}()
}

func projectLabel(p string) string {
	return strings.TrimSuffix(filepath.Base(p), ".sublime-project")
}

func (a *app) projectKey() string {
	if a.proj.path != "" {
		return a.proj.path
	}
	if len(a.proj.folders) > 0 {
		return a.proj.folders[0]
	}
	return ""
}

func (a *app) projectName() string {
	if key := a.projectKey(); key != "" {
		return projectLabel(key)
	}
	return ""
}

func (a *app) setFolderNoIndex(dir string) bool {
	dir = filepath.Clean(dir)
	if len(a.proj.folders) == 1 && a.proj.folders[0] == dir && a.proj.path == "" {
		return false
	}
	a.proj.unwatch()
	a.proj = project{folders: []string{dir}, gen: a.proj.gen + 1, jump: true}
	if a.side == noPanel {
		a.side = filesPanel
	}
	return true
}

func (a *app) addFolder(dir string) {
	if !a.setFolderNoIndex(dir) {
		return
	}
	a.indexFolders()
	a.touchLayout()
	a.touchSide()
}

func (a *app) promptOpenFolder() {
	go func() {
		dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Directory: true})
		if err != nil || len(dirs) == 0 {
			return
		}
		a.win.Update(func() {
			a.switchProject(dirs[0])
		})
	}()
}

func (a *app) refreshFolders() {
	a.proj.clearDirs()
	a.indexFolders()
	a.readMarks()
}

func (a *app) clearProject() {
	a.proj.unwatch()
	a.proj = project{gen: a.proj.gen + 1, jump: true}
}

func (a *app) resetDocs() {
	a.layout = layouts[0]
	a.groups = []*group{{active: -1}}
	a.cols, a.rows = nil, nil
	a.focus = 0
	a.setFocused(place{})
	a.mru = nil
	a.closed = nil
	a.jumps = jumps{}
	a.cycle, a.cycleFrom = nil, nil
	a.posDoc = nil
	a.others = nil
	a.drag = nil
	a.panel = nil
	a.scroll = nil
	a.fif.finding.stop()
	a.fif.tab = nil
	a.fif.open = false
}

func (a *app) closeProject() {
	hadProject := a.projectKey() != ""
	if hadProject {
		a.l.saveWorkspace(a)
	}
	a.clearProject()
	a.marks = gitMarks{}
	a.git = gitRepo{gen: a.git.gen + 1}
	a.hist = history{gen: a.hist.gen + 1}
	a.changes = changes{gen: a.changes.gen + 1}
	a.remote = ""
	if hadProject {
		a.resetDocs()
		a.newFile()
		a.l.syncDocWatches()
	}
	a.touchAll()
}

// projStripJSONC strips UTF-8 BOM, // line comments, /* */ block comments, and
// trailing commas from Sublime Text's JSONC project files while leaving string
// literals untouched.
func projStripJSONC(src []byte) []byte {
	src = bytes.TrimPrefix(src, []byte{0xef, 0xbb, 0xbf})
	noComments := make([]byte, 0, len(src))
	inString := false
	for i := 0; i < len(src); {
		b := src[i]
		if inString {
			if b == '\\' && i+1 < len(src) {
				noComments = append(noComments, b, src[i+1])
				i += 2
				continue
			}
			if b == '"' {
				inString = false
			}
			noComments = append(noComments, b)
			i++
			continue
		}
		if b == '"' {
			inString = true
			noComments = append(noComments, b)
			i++
			continue
		}
		if b == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i < len(src) {
					if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
						i += 2
						break
					}
					i++
				}
				noComments = append(noComments, ' ')
				continue
			}
		}
		noComments = append(noComments, b)
		i++
	}

	out := make([]byte, 0, len(noComments))
	inString = false
	for i := 0; i < len(noComments); {
		b := noComments[i]
		if inString {
			if b == '\\' && i+1 < len(noComments) {
				out = append(out, b, noComments[i+1])
				i += 2
				continue
			}
			if b == '"' {
				inString = false
			}
			out = append(out, b)
			i++
			continue
		}
		if b == '"' {
			inString = true
			out = append(out, b)
			i++
			continue
		}
		if b == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				i++
				continue
			}
		}
		out = append(out, b)
		i++
	}
	return out
}

func readProject(path string) (projectFile, error) {
	var pf projectFile
	b, err := os.ReadFile(path)
	if err != nil {
		return pf, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(projStripJSONC(b), &raw); err != nil {
		return pf, err
	}
	pf.extra = raw
	if fb, ok := raw["folders"]; ok {
		var rawFolders []map[string]json.RawMessage
		if err := json.Unmarshal(fb, &rawFolders); err != nil {
			return pf, err
		}
		for _, fm := range rawFolders {
			var p string
			if pb, ok := fm["path"]; ok {
				if err := json.Unmarshal(pb, &p); err != nil {
					return pf, err
				}
			}
			pf.Folders = append(pf.Folders, projectFolder{Path: p, extra: fm})
		}
	}
	return pf, nil
}

func (a *app) openProject(path string) error {
	pf, err := readProject(path)
	if err != nil {
		return err
	}
	a.switchProjectFile(filepath.Clean(path), pf)
	return nil
}

func (a *app) applyProjectFileNoIndex(path string, pf projectFile) {
	a.clearProject()
	a.proj.path, a.proj.jump = path, true
	a.proj.loadProjectFields(path, pf)
	if a.side == noPanel {
		a.side = filesPanel
	}
}

func (p *project) loadProjectFields(path string, pf projectFile) {
	p.meta = pf.extra
	p.folders = nil
	p.folderMeta = make(map[string]map[string]json.RawMessage)
	p.extraFolders = nil
	// Single-project sidebar: expose only the first folder while retaining any
	// remaining entries so Save Project preserves legacy multi-folder files.
	if len(pf.Folders) == 0 {
		return
	}
	f := pf.Folders[0]
	dir := filepath.FromSlash(f.Path)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(filepath.Dir(path), dir)
	}
	dir = filepath.Clean(dir)
	p.folders = []string{dir}
	p.folderMeta[dir] = f.extra
	for _, extra := range pf.Folders[1:] {
		dir := filepath.FromSlash(extra.Path)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(filepath.Dir(path), dir)
		}
		dir = filepath.Clean(dir)
		p.extraFolders = append(p.extraFolders, projectFolder{Path: dir, extra: extra.extra})
	}
}

// saveProject writes the folders to path, relative to it as Sublime Text
// writes them, preserving any unknown top-level and per-folder fields.
func (a *app) saveProject(path string) error {
	path = filepath.Clean(path)
	if w := a.l.windowWithProject(path); w != nil && w != a {
		return errors.New(locales.DialogProjectAlreadyInUse(filepath.Base(path)))
	}
	if path != a.projectKey() {
		if sw, ok := a.l.workspaces[path]; ok && workspaceHasUnsaved(sw) {
			return errors.New(locales.DialogProjectAlreadyInUse(filepath.Base(path)))
		}
	}
	out := make(map[string]any, len(a.proj.meta)+1)
	for k, v := range a.proj.meta {
		out[k] = v
	}
	folders := make([]map[string]any, 0, len(a.proj.folders)+len(a.proj.extraFolders))
	for _, f := range a.proj.folders {
		p := f
		if r, err := filepath.Rel(filepath.Dir(path), f); err == nil {
			p = r
		}
		entry := make(map[string]any, len(a.proj.folderMeta[f])+1)
		for k, v := range a.proj.folderMeta[f] {
			entry[k] = v
		}
		entry["path"] = filepath.ToSlash(p)
		folders = append(folders, entry)
	}
	for _, extra := range a.proj.extraFolders {
		p := extra.Path
		if r, err := filepath.Rel(filepath.Dir(path), extra.Path); err == nil {
			p = r
		}
		entry := make(map[string]any, len(extra.extra)+1)
		for k, v := range extra.extra {
			entry[k] = v
		}
		entry["path"] = filepath.ToSlash(p)
		folders = append(folders, entry)
	}
	out["folders"] = folders
	b, err := json.MarshalIndent(out, "", "\t")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if oldKey := a.projectKey(); oldKey != "" && oldKey != path {
		if _, had := a.l.workspaces[oldKey]; had {
			delete(a.l.workspaces, oldKey)
			a.l.workspacesRev++
		}
	}
	a.proj.path = path
	a.l.addRecent(nil, []string{path})
	a.touchSide()
	return nil
}

func projectFilter() []mygo.FileFilter {
	return []mygo.FileFilter{{Name: locales.FilterProject(), Extensions: []string{"sublime-project"}}}
}

func (a *app) promptOpenProject() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Filters: projectFilter()})
		if err != nil || len(paths) == 0 {
			return
		}
		a.win.Update(func() {
			if err := a.openProject(paths[0]); err != nil {
				go mygo.Dialog.Error(locales.DialogUnableToOpenProject(), err.Error())
			}
		})
	}()
}

func (a *app) promptSaveProject() {
	name := "untitled.sublime-project"
	if len(a.proj.folders) > 0 {
		name = filepath.Join(a.proj.folders[0], filepath.Base(a.proj.folders[0])+".sublime-project")
	}
	if a.proj.path != "" {
		name = a.proj.path
	}
	go func() {
		p, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.win, DefaultPath: name, Filters: projectFilter()})
		if err != nil || p == "" {
			return
		}
		a.win.Update(func() {
			if err := a.saveProject(p); err != nil {
				go mygo.Dialog.Error(locales.DialogUnableToSaveProject(), err.Error())
			}
		})
	}()
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func moved(p, from, to string) string {
	if within(p, from) {
		return to + p[len(from):]
	}
	return p
}

type renaming struct {
	root     int
	path     string
	dir      bool
	nameSig  *ui.Signal[string]
	errSig   *ui.Signal[string]
	selected bool
}

func (a *app) startRename(root int, path string, dir bool) {
	a.proj.create = nil
	a.proj.rename = &renaming{
		root:    root,
		path:    path,
		dir:     dir,
		nameSig: ui.NewSignal(filepath.Base(path)),
		errSig:  ui.NewSignal(""),
	}
	a.touchSide()
}

func (a *app) cancelRename() {
	if a.proj.rename == nil {
		return
	}
	a.proj.rename = nil
	a.touchSide()
}

func renameStemEnd(name string, dir bool) int {
	if dir {
		return utf8.RuneCountInString(name)
	}
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return utf8.RuneCountInString(name[:dot])
	}
	return utf8.RuneCountInString(name)
}

func validateRename(path, name string) (ok bool, errMsg string) {
	if name == filepath.Base(path) {
		return false, ""
	}
	if name == "" || name == "." || name == ".." {
		return false, locales.RenameInvalidName()
	}
	if strings.ContainsAny(name, "/\\") {
		return false, locales.RenameInvalidSeparator()
	}
	return true, ""
}

func (a *app) finishRename() {
	rn := a.proj.rename
	if rn == nil {
		return
	}
	name := rn.nameSig.Peek()
	ok, errMsg := validateRename(rn.path, name)
	if errMsg != "" {
		rn.errSig.Set(errMsg)
		return
	}
	if !ok {
		a.cancelRename()
		return
	}
	to := filepath.Join(filepath.Dir(rn.path), name)
	if err := renameNew(rn.path, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			rn.errSig.Set(locales.RenameNameExists(name))
		} else {
			rn.errSig.Set(err.Error())
		}
		return
	}
	a.proj.rename = nil
	a.renamed(rn.path, to)
}

// renameNew renames from to to, but not over another file as os.Rename
// does. A to that is from differs from it by case only, on a file system
// that ignores case.
func renameNew(from, to string) error {
	if ti, err := os.Lstat(to); err == nil {
		if fi, err := os.Lstat(from); err != nil || !os.SameFile(ti, fi) {
			return &os.PathError{Op: "rename", Path: to, Err: fs.ErrExist}
		}
	}
	return os.Rename(from, to)
}

func (a *app) renamed(from, to string) {
	a.l.renameRecent(from, to)
	docsMoved := false
	for _, w := range a.l.wins {
		for _, d := range w.allDocs() {
			if p := moved(d.path, from, to); p != d.path {
				d.path = p
				d.st.Buffer.SetLanguage(editor.LanguageFor(p))
				docsMoved = true
				if w.reloading {
					w.reloadAll = true
				}
			}
		}
		open := make(map[string]*bool, len(w.proj.open))
		for dir, o := range w.proj.open {
			open[moved(dir, from, to)] = o
		}
		w.proj.open = open
		if len(w.proj.folderMeta) > 0 {
			meta := make(map[string]map[string]json.RawMessage, len(w.proj.folderMeta))
			for dir, m := range w.proj.folderMeta {
				meta[moved(dir, from, to)] = m
			}
			w.proj.folderMeta = meta
		}
		w.proj.path = moved(w.proj.path, from, to)
		rootsMoved := false
		for i, f := range w.proj.folders {
			w.proj.folders[i] = moved(f, from, to)
			rootsMoved = rootsMoved || w.proj.folders[i] != f
		}
		for i, ef := range w.proj.extraFolders {
			w.proj.extraFolders[i].Path = moved(ef.Path, from, to)
		}
		if rootsMoved || w == a || w.proj.holds(from) || w.proj.holds(to) {
			w.proj.jump = true
			w.refreshFolders()
		}
	}
	if docsMoved {
		a.l.syncDocWatches()
	}
	a.l.redraw()
}

func canDrop(path, dir string) bool {
	return filepath.Dir(path) != dir && !within(dir, path)
}

// dropInto moves path into dir, or copies it. What dir holds by its name
// it asks first to replace, or to keep both, as Finder does.
func (a *app) dropInto(path, dir string, copy bool) {
	*a.proj.isOpen(dir, true) = true
	name := filepath.Base(path)
	to := filepath.Join(dir, name)
	if _, err := os.Lstat(to); err != nil {
		a.transfer(path, to, copy)
		return
	}
	detail := []string{locales.DialogReplaceDetail()}
	if slices.ContainsFunc(a.l.docsIn(to), (*doc).dirty) {
		detail = append(detail, locales.DialogUnsavedLost())
	}
	labels := []string{locales.ButtonReplace(), locales.ButtonKeepBoth()}
	choices := []func(){
		func() { a.replace(path, to, copy) },
		func() { a.transfer(path, keepBoth(to), copy) },
	}
	destructive := []int{0}
	// Replacing the folder path is in would trash path too.
	if within(path, to) {
		labels, choices, detail, destructive = labels[1:], choices[1:], nil, nil
	}
	labels = append(labels, locales.ButtonCancel())
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageWarning,
			Message:            locales.DialogItemExists(name, filepath.Base(dir)),
			Detail:             strings.Join(detail, " "),
			Buttons:            labels,
			CancelButton:       len(labels) - 1,
			DestructiveButtons: destructive,
		})
		if err != nil {
			return
		}
		if res.Button >= 0 && res.Button < len(choices) {
			a.win.Update(choices[res.Button])
		}
	}()
}

func (a *app) replace(path, to string, copy bool) {
	if err := a.discard(to); err != nil {
		a.transferError(path, copy, err)
		a.refreshFolders()
		return
	}
	a.transfer(path, to, copy)
}

func (a *app) transfer(path, to string, copy bool) {
	if !copy {
		if err := renameNew(path, to); err != nil {
			a.transferError(path, copy, err)
			return
		}
		a.renamed(path, to)
		return
	}
	done := func(err error) {
		if err != nil {
			a.transferError(path, copy, err)
		}
		a.refreshFolders()
	}
	if a.win == nil {
		done(copyNew(path, to))
		return
	}
	go func() {
		err := copyNew(path, to)
		a.win.Update(func() { done(err) })
	}()
}

func (a *app) transferError(path string, copy bool, err error) {
	title := locales.DialogUnableToMove(filepath.Base(path))
	if copy {
		title = locales.DialogUnableToCopy(filepath.Base(path))
	}
	go mygo.Dialog.Error(title, err.Error())
}

func (a *app) duplicate(path string) {
	path = filepath.Clean(path)
	run := func() (string, error) {
		fi, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		to, err := duplicatePath(path, fi.IsDir())
		if err != nil {
			return "", err
		}
		if err := copyNew(path, to); err != nil {
			return "", err
		}
		return to, nil
	}
	done := func(to string, err error) {
		if err != nil {
			a.transferError(path, true, err)
		} else {
			a.revealInSideBar(to)
		}
		parent := filepath.Dir(path)
		for _, w := range a.l.wins {
			if w == a || w.proj.holds(parent) {
				w.refreshFolders()
				w.touchSide()
				if w != a && w.win != nil {
					w.win.Update(func() {})
				}
			}
		}
	}
	if a.win == nil {
		done(run())
		return
	}
	go func() {
		to, err := run()
		a.win.Update(func() { done(to, err) })
	}()
}

// duplicatePath returns path with "_1" appended to its base name (before a
// file's extension) until no item exists at that path.
func duplicatePath(path string, isDir bool) (string, error) {
	dir, name := filepath.Split(filepath.Clean(path))
	ext := ""
	if !isDir {
		ext = filepath.Ext(name)
		if ext == name {
			ext = ""
		}
	}
	stem := strings.TrimSuffix(name, ext)
	for {
		stem += "_1"
		p := filepath.Join(dir, stem+ext)
		_, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
	}
}

// keepBoth returns to with the first number from 2 after its name that
// nothing has, as Finder's Keep Both names a copy.
func keepBoth(to string) string {
	dir, name := filepath.Split(to)
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for n := 2; ; n++ {
		p := filepath.Join(dir, fmt.Sprintf("%s %d%s", stem, n, ext))
		if _, err := os.Lstat(p); err != nil {
			return p
		}
	}
}

func copyNew(from, to string) error {
	fi, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return &os.PathError{Op: "copy", Path: to, Err: fs.ErrExist}
	}
	if fi.IsDir() {
		return os.CopyFS(to, os.DirFS(from))
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

func (p *project) holds(path string) bool {
	return slices.ContainsFunc(p.folders, func(f string) bool { return within(path, f) })
}

type creation struct {
	dir     string
	folder  bool
	name    string
	nameSig *ui.Signal[string]
	focused bool // the input took the focus, which leaving cancels it
}

func (a *app) startCreate(dir string, folder bool) {
	*a.proj.isOpen(dir, true) = true
	a.proj.rename = nil
	a.proj.create = &creation{dir: dir, folder: folder, nameSig: ui.NewSignal("")}
	a.touchSide()
}

func projResolveCreate(dir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return "", &os.PathError{Op: "create", Path: name, Err: fs.ErrInvalid}
	}
	rel := filepath.FromSlash(name)
	if filepath.IsAbs(rel) {
		return "", &os.PathError{Op: "create", Path: name, Err: fs.ErrInvalid}
	}
	base := filepath.Clean(dir)
	p := filepath.Join(base, rel)
	r, err := filepath.Rel(base, p)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", &os.PathError{Op: "create", Path: name, Err: fs.ErrPermission}
	}
	return p, nil
}

func (a *app) finishCreate() {
	cr := a.proj.create
	a.proj.create = nil
	a.touchSide()
	if cr == nil {
		return
	}
	if cr.name == "" && cr.nameSig != nil {
		cr.name = cr.nameSig.Peek()
	}
	name := strings.TrimSpace(cr.name)
	if name == "" {
		return
	}
	if !cr.folder && (strings.HasSuffix(name, "/") || strings.HasSuffix(name, "\\")) {
		go mygo.Dialog.Error(locales.DialogUnableToCreate(name), fs.ErrInvalid.Error())
		return
	}
	p, err := projResolveCreate(cr.dir, name)
	if err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToCreate(name), err.Error())
		return
	}
	if err := createNew(cr.dir, p, cr.folder); err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToCreate(name), err.Error())
		return
	}
	base := filepath.Clean(cr.dir)
	for d := filepath.Dir(p); within(d, base) && d != base; {
		*a.proj.isOpen(d, true) = true
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	a.refreshFolders()
	if !cr.folder {
		a.open([]string{p})
	}
}

func createNew(dir, p string, folder bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
		return err
	}
	if folder {
		return root.Mkdir(rel, 0755)
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	return f.Close()
}

func (a *app) docsIn(path string) []*doc {
	var docs []*doc
	for _, d := range a.allDocs() {
		if d.path != "" && within(d.path, path) {
			docs = append(docs, d)
		}
	}
	return docs
}

func (l *lime) docsIn(path string) []*doc {
	var docs []*doc
	for _, w := range l.wins {
		docs = append(docs, w.docsIn(path)...)
	}
	return docs
}

var projTrashItem = func(p string) error { return mygo.Shell.TrashItem(p) }

func (a *app) discard(path string) error {
	if err := projTrashItem(path); err != nil {
		return err
	}
	var removed []*doc
	for _, w := range a.l.wins {
		docs := w.docsIn(path)
		for _, d := range docs {
			w.closeViews(d)
			w.take(d)
		}
		removed = append(removed, docs...)
		before := len(w.proj.folders)
		w.proj.folders = slices.DeleteFunc(w.proj.folders, func(f string) bool { return within(f, path) })
		for dir := range w.proj.folderMeta {
			if within(dir, path) {
				delete(w.proj.folderMeta, dir)
			}
		}
		if w != a && (len(w.proj.folders) != before || w.proj.holds(path)) {
			w.refreshFolders()
		}
	}
	release(removed...)
	a.l.redraw()
	return nil
}

func (a *app) trash(path string, folder bool) {
	docs := a.l.docsIn(path)
	del := func() {
		if err := a.discard(path); err != nil {
			go mygo.Dialog.Error(locales.DialogUnableToDelete(filepath.Base(path)), err.Error())
			return
		}
		a.refreshFolders()
	}
	var detail []string
	if folder {
		detail = append(detail, locales.DialogDeleteFolder())
	}
	if slices.ContainsFunc(docs, (*doc).dirty) {
		detail = append(detail, locales.DialogUnsavedLost())
	}
	if detail == nil {
		del()
		return
	}
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageWarning,
			Message:            locales.DialogDelete(filepath.Base(path)),
			Detail:             strings.Join(detail, " "),
			Buttons:            []string{locales.ButtonDelete(), locales.ButtonCancel()},
			CancelButton:       1,
			DestructiveButtons: []int{0},
		})
		if err != nil {
			return
		}
		if res.Button == 0 {
			a.win.Update(del)
		}
	}()
}
