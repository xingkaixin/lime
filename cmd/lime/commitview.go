package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// commitView is what a commit's tab shows, as Zed's commit view: who made
// it, when and its message over the diffs of all the files it changes,
// one under another; or the changes staged in the index, or those not,
// without the commit. Each
// line of the diffs is a row of one list, as godiff's are, so that only
// the lines in view are laid out, however long the diffs.
type commitView struct {
	commit
	root    string
	body    string
	more    bool
	files   []*commitFile
	loaded  bool
	unified bool
	rows    []diffRow
	dirty   bool
	gen     int
	at      string
	github  string
}

// The tabs of the work tree's changes stand for commits of these hashes,
// which no commit has.
const (
	stagedChanges   = "staged"
	unstagedChanges = "unstaged"
)

func (cv *commitView) worktree() bool {
	return cv.hash == stagedChanges || cv.hash == unstagedChanges
}

type commitFile struct {
	change
	added, deleted int
	binary         bool // shown folded, without its text, as Zed does
	folded         bool
	hunks          []editor.PatchHunk
	old, new       fileText
	shown          map[int]bool
}

type fileText struct {
	lines   []string
	lang    *editor.Language
	states  []uint64
	tokens  map[int][]editor.Token
	scratch []editor.Token
	rev     *ui.Signal[uint64]
	pending bool
	want    int
}

type rowKind uint8

const (
	rowMessage rowKind = iota
	rowHeader
	rowNote
	rowGap
	rowSame
	rowChange
	rowHunk
)

type diffRow struct {
	kind       rowKind
	file       int
	old, new   int
	count, gap int
}

func (cv *commitView) title() string {
	switch cv.hash {
	case stagedChanges:
		return locales.ChangesStagedTitle()
	case unstagedChanges:
		return locales.ChangesUnstagedTitle()
	}
	return cv.short + " — " + cv.subject
}

func (a *app) showCommit(cm commit) *commitView { return a.showCommitIn(a.git.root, cm) }

func (a *app) showCommitIn(root string, cm commit) *commitView {
	for _, d := range a.allDocs() {
		if cv := d.commit; cv != nil && cv.hash == cm.hash && cv.root == root {
			a.show(d)
			return cv
		}
	}
	cv := &commitView{commit: cm, root: root, unified: a.set.DiffUnified}
	d := newDoc("", "")
	d.kind, d.commit = commitDoc, cv
	g := a.group()
	g.docs = append(g.docs, d)
	a.show(d)
	a.loadCommit(cv)
	return cv
}

func (a *app) loadCommit(cv *commitView) {
	root, hash, fallback := cv.root, cv.hash, a.set.FallbackEncoding
	cv.gen++
	gen := cv.gen
	a.background(func() func() {
		var github string
		var wg sync.WaitGroup
		if hash != stagedChanges && hash != unstagedChanges && runtime.GOOS != "js" {
			wg.Go(func() { github, _ = githubRepo(root) })
		}
		body, files := readCommit(root, hash, fallback)
		wg.Wait()
		return func() {
			if cv.gen != gen {
				return
			}
			folded := map[string]bool{}
			for _, f := range cv.files {
				folded[f.path] = f.folded
			}
			for _, f := range files {
				if v, ok := folded[f.path]; ok {
					f.folded = v
				}
			}
			cv.body, cv.files, cv.loaded, cv.dirty, cv.github = body, files, true, true, github
		}
	})
}

// readCommit reads the message of hash and the files it changes, with
// their hunks and texts. It blocks, so call it off the main thread.
func readCommit(root, hash, fallback string) (string, []*commitFile) {
	var body string
	var changes, conflicts []change
	// Porcelain, unlike diff-tree, reads the user's diff settings, but
	// not textconv: the hunks apply back to the bytes, to stage or discard.
	diff := []string{"diff", "-M", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/"}
	// An empty rev names the index.
	var args []string
	var oldRev, newRev string
	var wg sync.WaitGroup
	switch hash {
	case stagedChanges:
		args, oldRev, newRev = append(diff, "--cached"), "HEAD", ""
		wg.Go(func() { changes = readStatus(root)[staged] })
	case unstagedChanges:
		args, oldRev, newRev = diff, "", ""
		status := readStatus(root)
		changes, conflicts = status[unstaged], status[conflicted]
	default:
		args = []string{"diff-tree", "-r", "-p", "-M", "--root", "--no-commit-id", "--diff-merges=first-parent", hash}
		oldRev, newRev = hash+"^", hash
		wg.Go(func() { body, _ = runGit(root, "show", "-s", "--format=%B", hash) })
		wg.Go(func() { changes = commitChanges(root, hash) })
	}
	wg.Wait()
	var oversized map[string]bool
	if hash == unstagedChanges {
		oversized = largeWorktreeChanges(root, changes)
		for _, ch := range conflicts {
			oversized[ch.path] = true
		}
		if len(oversized) > 0 {
			args = append(args, "--")
			for path := range oversized {
				args = append(args, ":(top,exclude,literal)"+path)
			}
		}
	}
	out, _ := runGit(root, args...)
	patches, _ := editor.ParsePatch(out)
	byPath := map[string]editor.FilePatch{}
	for _, p := range patches {
		name := p.NewName
		if name == "" {
			name = p.OldName
		}
		byPath[name] = p
	}
	var files []*commitFile
	var specs []string
	for _, ch := range changes {
		p, ok := byPath[ch.path]
		f := &commitFile{change: ch, hunks: p.Hunks, binary: p.Binary, folded: p.Binary}
		files = append(files, f)
		if oversized[ch.path] {
			f.folded = true
			f.hunks = nil
			continue
		}
		// The work tree's untracked files are in no diff.
		if !ok && ch.status == '?' {
			raw, oversized := readBoundedText(filepath.Join(root, filepath.FromSlash(ch.path)), largeFile)
			if oversized {
				f.folded = true
			} else if !hasUTF16BOM(raw) && binary(raw) {
				f.binary, f.folded = true, true
			} else {
				text, _ := openText(raw, fallback)
				f.binary, f.folded = binary(text), binary(text)
				if !f.binary {
					f.new = splitText(text, ch.path)
					f.hunks = addedHunk(f.new.lines)
				}
			}
		}
		if f.binary || !ok {
			continue
		}
		old := ch.path
		if ch.oldPath != "" {
			old = ch.oldPath
		}
		if hash == unstagedChanges {
			specs = append(specs, oldRev+":"+old)
		} else {
			specs = append(specs, oldRev+":"+old, newRev+":"+ch.path)
		}
	}
	texts := catFiles(root, specs)
	for _, f := range files {
		if _, ok := byPath[f.path]; !ok || f.binary || oversized[f.path] {
			continue
		}
		var oldText, newText string
		// The work tree's text is on disk, not in git.
		if hash == unstagedChanges {
			oldText = texts[0]
			texts = texts[1:]
			if f.status != 'D' {
				raw, oversized := readBoundedText(filepath.Join(root, filepath.FromSlash(f.path)), largeFile)
				if oversized {
					f.folded, f.hunks = true, nil
					continue
				}
				newText, _ = openText(raw, fallback)
			}
		} else {
			oldText, newText = texts[0], texts[1]
			texts = texts[2:]
			newText, _ = openText(newText, fallback)
		}
		oldText, _ = openText(oldText, fallback)
		f.old, f.new = splitText(oldText, f.path), splitText(newText, f.path)
	}
	for _, f := range files {
		for _, h := range f.hunks {
			for _, l := range h.Lines {
				switch {
				case strings.HasPrefix(l, "+"):
					f.added++
				case strings.HasPrefix(l, "-"):
					f.deleted++
				}
			}
		}
	}
	return strings.TrimSpace(body), files
}

// A patch can contain the entire old or new file, so check both before asking Git for it.
func largeWorktreeChanges(root string, changes []change) map[string]bool {
	large := map[string]bool{}
	var specs strings.Builder
	var tracked []change
	for _, ch := range changes {
		if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(ch.path))); err == nil && fi.Size() > largeFile {
			large[ch.path] = true
		}
		if ch.status == '?' {
			continue
		}
		old := ch.oldPath
		if old == "" {
			old = ch.path
		}
		specs.WriteString(":" + old)
		specs.WriteByte(0)
		tracked = append(tracked, ch)
	}
	if len(tracked) > 0 {
		const check = "--batch-check=%(objectsize)"
		input, sep := specs.String(), "\n"
		var out string
		var err error
		if runtime.GOOS != "js" && !strings.ContainsAny(input, "\r\n") {
			out, err = gitWith(root, strings.ReplaceAll(input, "\x00", "\n"), "cat-file", check)
		} else {
			// The demo and paths with line breaks need NUL-delimited input.
			out, err = gitWith(root, input, "cat-file", "-Z", check)
			if err == nil {
				sep = "\x00"
			} else {
				out, err = gitWith(root, input, "cat-file", "-z", check)
			}
		}
		sizes := strings.Split(out, sep)
		for i, ch := range tracked {
			var size string
			// A missing path echoed by -z can add lines to the output.
			if err != nil || len(sizes) != len(tracked)+1 {
				old := ch.oldPath
				if old == "" {
					old = ch.path
				}
				out, _ := runGit(root, "cat-file", "-s", ":"+old)
				size = strings.TrimSpace(out)
			} else {
				size = sizes[i]
			}
			if n, _ := strconv.ParseInt(size, 10, 64); n > largeFile {
				large[ch.path] = true
			}
		}
	}
	for _, ch := range changes {
		if large[ch.path] && ch.oldPath != "" {
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(ch.oldPath))); os.IsNotExist(err) {
				large[ch.oldPath] = true
			}
		}
	}
	return large
}

func readBoundedText(path string, limit int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	var b strings.Builder
	if fi, err := f.Stat(); err == nil {
		if fi.Size() > limit {
			return "", true
		}
		if fi.Size() > 0 {
			b.Grow(int(fi.Size()))
		}
	}
	n, err := io.Copy(&b, io.LimitReader(f, limit+1))
	if err != nil {
		return "", false
	}
	if n > limit {
		return "", true
	}
	return b.String(), false
}

func hasUTF16BOM(s string) bool {
	return strings.HasPrefix(s, "\xff\xfe") || strings.HasPrefix(s, "\xfe\xff")
}

func addedHunk(lines []string) []editor.PatchHunk {
	if len(lines) == 0 {
		return nil
	}
	h := editor.PatchHunk{NewStart: 1, NewLines: len(lines), Lines: make([]string, len(lines))}
	for i, l := range lines {
		h.Lines[i] = "+" + l
	}
	return []editor.PatchHunk{h}
}

func splitText(text, name string) fileText {
	if text == "" {
		return fileText{}
	}
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if strings.IndexByte(text, '\r') >= 0 {
		for i, l := range lines {
			lines[i] = strings.TrimSuffix(l, "\r")
		}
	}
	return fileText{lines: lines, lang: editor.LanguageFor(name)}
}

const (
	commitHighlightLines = 512
	commitHighlightBytes = 64 << 10
)

type commitHighlighter struct {
	c        *ui.Context
	loop     *ui.FrameLoop
	queue    []*fileText
	budgetAt time.Time
	remLines int
	remBytes int
}

func newCommitHighlighter(c *ui.Context) *commitHighlighter {
	h := &commitHighlighter{c: c}
	h.loop = ui.OnFrame(func(ui.Frame) bool {
		return h.step()
	})
	h.loop.Stop()
	ui.OnCleanup(func() {
		for _, t := range h.queue {
			t.pending = false
		}
		h.queue = nil
	})
	return h
}

func (h *commitHighlighter) ensureBudget() {
	now := h.c.Now()
	if h.budgetAt.IsZero() || now != h.budgetAt {
		h.budgetAt = now
		h.remLines = commitHighlightLines
		h.remBytes = commitHighlightBytes
	}
}

func (h *commitHighlighter) enqueue(t *fileText, i int) {
	if !t.pending {
		t.want = i
		t.pending = true
		h.queue = append(h.queue, t)
	} else {
		t.want = min(t.want, i)
	}
	h.loop.Start()
}

func (h *commitHighlighter) step() bool {
	h.budgetAt = h.c.Now()
	h.remLines = commitHighlightLines
	h.remBytes = commitHighlightBytes
	next := h.queue[:0]
	for _, t := range h.queue {
		if h.remLines <= 0 || h.remBytes <= 0 {
			next = append(next, t)
			continue
		}
		if len(t.states) <= t.want {
			lines, bytes := t.advance(t.want, h.remLines, h.remBytes)
			h.remLines -= lines
			h.remBytes -= bytes
		}
		if len(t.states) > t.want && h.remLines > 0 && h.remBytes > 0 && h.remBytes >= len(t.lines[t.want]) {
			t.pending = false
			bump(t.rev)
		} else {
			next = append(next, t)
		}
	}
	clear(h.queue[len(next):])
	h.queue = next
	return len(h.queue) > 0
}

func (t *fileText) advance(target, maxLines, maxBytes int) (int, int) {
	tok := t.lang.Tokenizer
	if len(t.states) == 0 {
		t.states = make([]uint64, 1, min(len(t.lines), target+64))
	}
	if len(t.states) > target {
		return 0, 0
	}
	limit := min(target, len(t.lines)-1)
	if maxLines > 0 {
		limit = min(limit, len(t.states)-1+maxLines)
	}
	if need := limit + 1 - len(t.states); need > 0 {
		t.states = slices.Grow(t.states, need)
	}
	state := t.states[len(t.states)-1]
	lines, bytes := 0, 0
	for k := len(t.states) - 1; k < limit; k++ {
		if l := t.lines[k]; len(l) <= maxTokenizeLine {
			if maxBytes > 0 && bytes+len(l) > maxBytes {
				break
			}
			t.scratch, state = tok.Tokenize(l, state, t.scratch[:0])
			bytes += len(l)
		}
		t.states = append(t.states, state)
		lines++
	}
	return lines, bytes
}

func (t *fileText) tokensFor(i int) []editor.Token {
	toks, _ := t.tokensForBudget(i, nil)
	return toks
}

func (t *fileText) tokensForBudget(i int, hl *commitHighlighter) ([]editor.Token, bool) {
	if t.lang == nil || t.lang.Tokenizer == nil || len(t.lines[i]) > maxTokenizeLine {
		return nil, true
	}
	if toks, ok := t.tokens[i]; ok {
		return toks, true
	}
	if len(t.states) <= i {
		if hl == nil {
			t.advance(i, 0, 0)
		} else {
			hl.ensureBudget()
			if t.pending || hl.remLines <= 0 || hl.remBytes <= 0 {
				hl.enqueue(t, i)
				return nil, false
			}
			lines, bytes := t.advance(i, hl.remLines, hl.remBytes)
			hl.remLines -= lines
			hl.remBytes -= bytes
			if len(t.states) <= i {
				hl.enqueue(t, i)
				return nil, false
			}
		}
	}
	if hl != nil {
		hl.ensureBudget()
		if hl.remLines <= 0 || hl.remBytes <= 0 || hl.remBytes < len(t.lines[i]) {
			hl.enqueue(t, i)
			return nil, false
		}
		hl.remLines--
		hl.remBytes -= len(t.lines[i])
	}
	var next uint64
	t.scratch, next = t.lang.Tokenizer.Tokenize(t.lines[i], t.states[i], t.scratch[:0])
	if i+1 == len(t.states) && i+1 < len(t.lines) {
		t.states = append(t.states, next)
	}
	var toks []editor.Token
	if len(t.scratch) > 0 {
		toks = make([]editor.Token, len(t.scratch))
		copy(toks, t.scratch)
	}
	if t.tokens == nil {
		t.tokens = map[int][]editor.Token{}
	}
	t.tokens[i] = toks
	return toks, true
}

// binary tells binary text by a NUL in its first 8000 bytes, as fileKind
// does.
func binary(s string) bool { return strings.IndexByte(s[:min(len(s), 8000)], 0) >= 0 }

// hunkStart is where a hunk starts on a side, from 1: git numbers the
// line before a hunk of no lines.
func hunkStart(start, lines int) int {
	if lines == 0 {
		return start + 1
	}
	return start
}

func (cv *commitView) buildRows() {
	rows := append(cv.rows[:0], diffRow{kind: rowMessage})
	for fi, f := range cv.files {
		rows = append(rows, diffRow{kind: rowHeader, file: fi})
		switch {
		case f.folded:
		case f.binary:
			rows = append(rows, diffRow{kind: rowNote, file: fi})
		default:
			rows = f.appendRows(rows, fi, cv.unified, cv.worktree() && f.status == 'M')
		}
	}
	cv.rows, cv.dirty = rows, false
}

func (f *commitFile) appendRows(rows []diffRow, fi int, unified, heads bool) []diffRow {
	old, new := 1, 1
	gap := func(i, count int) {
		if count <= 0 {
			return
		}
		if !f.shown[i] {
			rows = append(rows, diffRow{kind: rowGap, file: fi, old: old, new: new, count: count, gap: i})
			return
		}
		for k := range count {
			rows = append(rows, diffRow{kind: rowSame, file: fi, old: old + k, new: new + k})
		}
	}
	var dels, adds []int
	flush := func() {
		if unified {
			for _, n := range dels {
				rows = append(rows, diffRow{kind: rowChange, file: fi, old: n})
			}
			for _, n := range adds {
				rows = append(rows, diffRow{kind: rowChange, file: fi, new: n})
			}
		} else {
			for k := range max(len(dels), len(adds)) {
				r := diffRow{kind: rowChange, file: fi}
				if k < len(dels) {
					r.old = dels[k]
				}
				if k < len(adds) {
					r.new = adds[k]
				}
				rows = append(rows, r)
			}
		}
		dels, adds = dels[:0], adds[:0]
	}
	for i, h := range f.hunks {
		gap(i, hunkStart(h.OldStart, h.OldLines)-old)
		if heads {
			rows = append(rows, diffRow{kind: rowHunk, file: fi, gap: i})
		}
		old, new = hunkStart(h.OldStart, h.OldLines), hunkStart(h.NewStart, h.NewLines)
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "-"):
				dels = append(dels, old)
				old++
			case strings.HasPrefix(l, "+"):
				adds = append(adds, new)
				new++
			case strings.HasPrefix(l, "\\"):
			default:
				flush()
				rows = append(rows, diffRow{kind: rowSame, file: fi, old: old, new: new})
				old, new = old+1, new+1
			}
		}
		flush()
	}
	gap(len(f.hunks), len(f.old.lines)-old+1)
	return rows
}

func catFiles(root string, specs []string) []string {
	texts := make([]string, len(specs))
	for i, o := range catObjects(root, specs) {
		texts[i] = o.text
	}
	return texts
}

type object struct{ id, text string }

func catObjects(dir string, specs []string) []object {
	objs := make([]object, len(specs))
	if len(specs) == 0 {
		return objs
	}
	var in strings.Builder
	for _, s := range specs {
		// --batch splits paths at LF and strips a trailing CR. Resolve
		// such names as arguments so each still occupies exactly one line.
		if strings.ContainsAny(s, "\r\n") {
			id, _ := runGit(dir, "rev-parse", "--verify", s)
			s = strings.TrimSpace(id)
		}
		in.WriteString(s)
		in.WriteByte('\n')
	}
	out, err := gitWith(dir, in.String(), "cat-file", "--batch")
	if err != nil {
		return objs
	}
	for i := range specs {
		nl := strings.IndexByte(out, '\n')
		if nl < 0 {
			break
		}
		line := out[:nl]
		out = out[nl+1:]
		// The name of a missing object may hold spaces, as a path does.
		if strings.HasSuffix(line, " missing") {
			continue
		}
		sp1 := strings.IndexByte(line, ' ')
		if sp1 < 0 {
			continue
		}
		id := line[:sp1]
		rest := line[sp1+1:]
		sp2 := strings.IndexByte(rest, ' ')
		if sp2 < 0 || strings.IndexByte(rest[sp2+1:], ' ') >= 0 {
			continue
		}
		size, err := strconv.Atoi(rest[sp2+1:])
		if err != nil || size < 0 || size > len(out) {
			break
		}
		objs[i] = object{strings.Clone(id), strings.Clone(out[:size])}
		out = out[min(size+1, len(out)):]
	}
	return objs
}

func (a *app) commitTab(gi int, d *doc) {
	c := ui.Current()
	cv := d.commit
	hl := newCommitHighlighter(c)
	col := ui.Column().Key(key(d)).Style(
		style.Grow(1), style.Width(style.Fill), style.MinHeight(0),
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			return a.scheme.bg
		}),
	)
	ui.Watch(func() bool { return col.FocusWithin() }, func(in, _ bool) {
		if in && a.current() != d {
			a.show(d)
		}
	})
	col.Children(func() {
		if cv.worktree() {
			a.commitBar(cv, d)
		}
		ui.Dynamic(func() {
			d.rev.Get()
			a.l.rev.Get()
			a.sideRev.Get()
			c.Theme()
			if !cv.loaded {
				return
			}
			if cv.dirty {
				cv.buildRows()
			}
			st := a.codeStyle()
			st.hl = hl
			list := ui.List(func() []diffRow {
				d.rev.Get()
				a.l.rev.Get()
				a.sideRev.Get()
				if cv.dirty {
					cv.buildRows()
				}
				return slices.Clone(cv.rows)
			}, func(r diffRow) diffRow {
				return r
			}, func(r diffRow, _ ui.ListRow) {
				a.diffRow(cv, d, r, st)
			}).Header(func(r diffRow) bool {
				return r.kind == rowHeader
			})
			list.Style(style.Grow(1), style.Width(style.Fill)).Selectable().Label(cv.title())
			if cv.at != "" {
				for i, r := range cv.rows {
					if r.kind == rowHeader && cv.files[r.file].path == cv.at {
						list.ScrollTo(i, style.Start)
					}
				}
				cv.at = ""
			}
		})
	})
}

type codeStyle struct {
	font, features     string
	size, line, digit  float32
	tab                string
	theme              *editor.Theme
	addLine, addGutter style.Color
	delLine, delGutter style.Color
	empty              style.Color
	hl                 *commitHighlighter
}

func (a *app) codeStyle() *codeStyle {
	th := a.scheme.editorTheme()
	st := &codeStyle{font: a.codeFont(), features: a.set.font().Features, size: a.set.fontSize(), theme: th, tab: strings.Repeat(" ", max(a.set.TabSize, 1))}
	st.line = float32(math.Round(float64(st.size * a.set.lineHeight())))
	l := ui.ShapeText("0000000000", style.Of(style.Font(st.font), style.FontSize(st.size-1)), 0)
	st.digit = l.Width / 10
	// The tints of MyGo's diffs.
	line, gutter := float32(0.12), float32(0.09)
	if a.scheme.dark {
		line, gutter = 0.2, 0.15
	}
	bg := a.scheme.bg
	st.addLine, st.addGutter = bg.Mix(th.Added, line), bg.Mix(th.Added, gutter)
	st.delLine, st.delGutter = bg.Mix(th.Deleted, line), bg.Mix(th.Deleted, gutter)
	st.empty = bg.Mix(a.scheme.fg, 0.04)
	return st
}

func (a *app) codeFont() string {
	if a.set.ContentFont == "" {
		return "monospace"
	}
	return a.set.ContentFont
}

func (st *codeStyle) gutter(f *commitFile) float32 {
	digits := len(strconv.Itoa(max(len(f.old.lines), len(f.new.lines), 99)))
	return float32(digits)*st.digit + 16
}

func (st *codeStyle) spans(t *fileText, n int) []ui.Span {
	return st.spansWithBudget(t, n, nil)
}

func (st *codeStyle) spansWithBudget(t *fileText, n int, hl *commitHighlighter) []ui.Span {
	if n < 1 || n > len(t.lines) {
		return nil
	}
	line := t.lines[n-1]
	tokens, _ := t.tokensForBudget(n-1, hl)
	spans := make([]ui.Span, 0, len(tokens)+1)
	at := 0
	for _, tk := range tokens {
		end := min(tk.End, len(line))
		if end <= at {
			continue
		}
		ts := st.theme.Tokens[tk.Kind]
		attrs := []style.Attr{style.TextColor(ts.Color), style.Italic(ts.Italic)}
		if ts.Bold {
			attrs = append(attrs, style.FontWeight(style.Bold))
		}
		sp := ui.Span{Text: strings.ReplaceAll(line[at:end], "\t", st.tab), Style: style.Of(attrs...)}
		spans = append(spans, sp)
		at = end
	}
	if at < len(line) {
		spans = append(spans, ui.Span{Text: strings.ReplaceAll(line[at:], "\t", st.tab)})
	}
	return spans
}

func (a *app) diffRow(cv *commitView, d *doc, r diffRow, st *codeStyle) {
	if r.kind == rowMessage {
		a.commitMessage(cv, d)
		return
	}
	f := cv.files[r.file]
	switch r.kind {
	case rowHeader:
		a.fileHeader(cv, d, f)
	case rowNote:
		ui.Text(locales.PreviewBinary()).Style(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted), style.Padding(10, 16)).Unselectable()
	case rowGap:
		a.gapRow(cv, d, f, r)
	case rowHunk:
		a.hunkRow(cv, f, r.gap)
	case rowSame, rowChange:
		a.lineRow(cv, f, r, st)
	}
}

func (a *app) lineRow(cv *commitView, f *commitFile, r diffRow, st *codeStyle) {
	gutter := st.gutter(f)
	changed := r.kind == rowChange
	if !cv.unified {
		row := ui.Row().Style(style.Width(style.Fill), style.MinHeight(st.line), style.Align(style.Stretch), style.Background(st.theme.Background))
		row.Children(func() {
			a.lineHalf(&f.old, r.old, gutter, changed, st.delLine, st.delGutter, st)
			ui.Box().Style(style.Width(1), style.NoShrink(true), style.Background(a.scheme.chrome().line))
			a.lineHalf(&f.new, r.new, gutter, changed, st.addLine, st.addGutter, st)
		})
		return
	}
	text, n := &f.new, r.new
	bg, gutterBg := st.theme.Background, st.theme.Background
	switch {
	case !changed:
	case r.new == 0:
		text, n = &f.old, r.old
		bg, gutterBg = st.delLine, st.delGutter
	default:
		bg, gutterBg = st.addLine, st.addGutter
	}
	row := ui.Row().Style(style.Width(style.Fill), style.MinHeight(st.line), style.Align(style.Stretch), style.Background(bg))
	row.Children(func() {
		a.lineNumber(r.old, gutter, gutterBg, st)
		a.lineNumber(r.new, gutter, gutterBg, st)
		a.code(text, n, st)
	})
}

func (a *app) lineHalf(t *fileText, n int, gutter float32, changed bool, bg, gutterBg style.Color, st *codeStyle) {
	if n == 0 {
		ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Align(style.Stretch), style.Background(st.empty))
		return
	}
	if !changed {
		bg, gutterBg = st.theme.Background, st.theme.Background
	}
	ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Align(style.Stretch), style.Background(bg)).Children(func() {
		a.lineNumber(n, gutter, gutterBg, st)
		a.code(t, n, st)
	})
}

func (a *app) lineNumber(n int, width float32, bg style.Color, st *codeStyle) {
	text := ""
	if n > 0 {
		text = strconv.Itoa(n)
	}
	ui.Text(text).Style(
		style.Font(st.font), style.FontSize(st.size-1), style.FixedLineHeight(st.line),
		style.TextColor(st.theme.LineNumber), style.Width(width), style.NoShrink(true),
		style.TextAlign(style.End), style.Padding(0, 8, 0, 0), style.Background(bg),
	).Unselectable()
}

func (a *app) code(t *fileText, n int, st *codeStyle) {
	attrs := []style.Attr{
		style.Font(st.font), style.FontSize(st.size), style.FixedLineHeight(st.line),
		style.TextColor(st.theme.Text), style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(0, 10),
	}
	if st.features != "" {
		attrs = append(attrs, style.FontFeatures(st.features))
	}
	if t.lang == nil || t.lang.Tokenizer == nil || n < 1 || n > len(t.lines) {
		ui.Spans(st.spans(t, n)).Style(attrs...)
		return
	}
	if t.rev == nil {
		t.rev = ui.NewSignal(uint64(0))
	}
	ui.Spans(func() []ui.Span {
		t.rev.Get()
		return st.spansWithBudget(t, n, st.hl)
	}).Style(attrs...)
}

func (a *app) gapRow(cv *commitView, d *doc, f *commitFile, r diffRow) {
	ch := a.scheme.chrome()
	small := a.uiFontSize(-1)
	label := locales.CommitUnchangedLines(r.count)
	row := ui.Row().Style(
		style.Width(style.Fill), style.Height(max(28, small+16)),
		style.Padding(0, 12), style.Gap(8), style.Align(style.Center),
		style.Background(a.scheme.bg.Mix(a.scheme.fg, 0.04)),
		style.Hover(style.Background(ch.hover)),
	).Role(ui.RoleButton).Label(label).Unselectable().OnClick(func() {
		if f.shown == nil {
			f.shown = map[int]bool{}
		}
		f.shown[r.gap], cv.dirty = true, true
		bump(d.rev)
	})
	row.Children(func() {
		ui.Icon(unfoldAllIcon).Style(style.Width(14), style.Height(14), style.NoShrink(true), style.TextColor(ch.muted))
		ui.Text(label).Style(style.FontSize(small), style.TextColor(ch.muted), style.NoShrink(true))
		if r.gap < len(f.hunks) && f.hunks[r.gap].Section != "" {
			ui.Text(f.hunks[r.gap].Section).Style(style.Font(a.codeFont()), style.FontSize(small), style.TextColor(ch.muted), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
		}
	})
}

func (a *app) hunkRow(cv *commitView, f *commitFile, i int) {
	ch := a.scheme.chrome()
	small := a.uiFontSize(-1)
	unstage := cv.hash == stagedChanges
	label := locales.ChangesStage()
	if unstage {
		label = locales.ChangesUnstage()
	}
	stageBtn := func(label string, onClick func()) {
		btn := ui.ButtonBase().Style(
			style.Height(max(20, small+8)), style.Padding(0, 9), style.Radius(4),
			style.NoShrink(true),
			style.Background(a.scheme.accent.Alpha(0.14)),
			style.Hover(style.Background(a.scheme.accent.Alpha(0.22))),
			colorFadeAnim,
		).Label(label).OnClick(onClick)
		btn.Children(func() {
			ui.Text(label).Style(style.FontSize(small), style.FontWeight(style.Medium), style.TextColor(a.scheme.accent))
		})
	}
	discardBtn := func(label string, onClick func()) {
		btn := ui.ButtonBase().Style(
			style.Height(max(20, small+8)), style.Padding(0, 7), style.Radius(4),
			style.NoShrink(true),
			style.Hover(style.Background(a.scheme.danger().Alpha(0.10))),
			colorFadeAnim,
		).Label(label).OnClick(onClick)
		btn.Children(func() {
			ui.Text(label).Style(style.FontSize(small), style.TextColor(ch.muted))
		})
	}
	ui.Row().Style(
		style.Width(style.Fill), style.Height(max(28, small+16)), style.Padding(0, 12), style.Gap(6),
		style.Align(style.Center), style.Background(a.scheme.bg.Mix(a.scheme.fg, 0.025)),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(ch.hair),
	).Unselectable().Children(func() {
		ui.Box().Style(style.Grow(1))
		if !unstage {
			discardBtn(locales.ButtonDiscard(), func() {
				h := f.hunks[i]
				a.confirm(locales.DialogDiscardHunk(filepath.Base(f.path)), locales.DialogDiscardLost(), locales.ButtonDiscard(),
					func() { a.discardHunkIn(cv.root, f.path, h) })
			})
		}
		stageBtn(label, func() { a.stageHunkIn(cv.root, f.path, f.hunks[i], unstage) })
	})
}

// stageHunk applies h, of the file at p, to the index, or takes it out.
// Its start on the index's side is where it is there, as its tab diffs
// the index with HEAD or with the work tree, so it applies alone.
func (a *app) stageHunk(p string, h editor.PatchHunk, unstage bool) {
	a.stageHunkIn(a.git.root, p, h, unstage)
}

func (a *app) stageHunkIn(root, p string, h editor.PatchHunk, unstage bool) {
	args := []string{"apply", "--cached", "--recount"}
	if unstage {
		args = append(args, "--reverse")
	}
	a.gitRunIn(root, hunkPatch(p, h), nil, append(args, "-")...)
}

func (a *app) discardHunk(p string, h editor.PatchHunk) {
	a.discardHunkIn(a.git.root, p, h)
}

func (a *app) discardHunkIn(root, p string, h editor.PatchHunk) {
	a.gitRunIn(root, hunkPatch(p, h), nil, "apply", "--recount", "--reverse", "-")
}

func hunkPatch(p string, h editor.PatchHunk) string {
	var patch strings.Builder
	fmt.Fprintf(&patch, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", p, p, p, p)
	fmt.Fprintf(&patch, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
	for _, l := range h.Lines {
		patch.WriteString(l + "\n")
	}
	return patch.String()
}

var (
	chevronIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="m4.5 6 3.5 3.5L11.5 6" />
</svg>`))
	foldAllIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="m5 2.5 3 3 3-3M5 13.5l3-3 3 3M2.5 8h11" />
</svg>`))
	unfoldAllIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="m5 5.5 3-3 3 3M5 10.5l3 3 3-3M2.5 8h11" />
</svg>`))
	splitIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
		<path d="M8 2.5v11" />
	</g>
</svg>`))
	unifiedIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
		<path d="M4.5 6h7M4.5 10h7" />
	</g>
</svg>`))
	copyIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="5" width="8.5" height="8.5" rx="1.5"/><path d="M3 11V3.5A1.5 1.5 0 0 1 4.5 2H11"/></svg>`))
	externalLinkIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M6.5 3.5h-3a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1v-3M9.5 2.5h4v4M13.5 2.5 7 9"/></svg>`))
)

func (a *app) commitViewControls(cv *commitView, d *doc) {
	ui.Show(func() bool {
		d.rev.Get()
		a.sideRev.Get()
		for _, f := range cv.files {
			if !f.folded {
				return true
			}
		}
		return false
	}, func() {
		a.barButton(foldAllIcon, locales.CommitCollapseAll(), func() bool { return false }, func() {
			cv.foldAll(true)
			bump(d.rev)
		})
	}, func() {
		a.barButton(unfoldAllIcon, locales.CommitExpandAll(), func() bool { return false }, func() {
			cv.foldAll(false)
			bump(d.rev)
		})
	})
	a.barButton(splitIcon, locales.CompareSideBySide(), func() bool {
		d.rev.Get()
		a.l.rev.Get()
		return !cv.unified
	}, func() {
		a.layDiffs(cv, false)
		bump(d.rev)
	})
	a.barButton(unifiedIcon, locales.CompareUnified(), func() bool {
		d.rev.Get()
		a.l.rev.Get()
		return cv.unified
	}, func() {
		a.layDiffs(cv, true)
		bump(d.rev)
	})
}

func (a *app) commitTotalCounts(cv *commitView, d *doc) {
	c := ui.Current()
	ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(func() string {
			d.rev.Get()
			a.sideRev.Get()
			return locales.CommitFilesCount(len(cv.files))
		}).Style(style.NoShrink(true), style.FontFeatures("tnum"), style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
		}))
		a.counts(func() (int, int) {
			d.rev.Get()
			a.sideRev.Get()
			added, deleted := 0, 0
			for _, f := range cv.files {
				added, deleted = added+max(f.added, 0), deleted+max(f.deleted, 0)
			}
			return added, deleted
		})
	})
}

func (a *app) commitBar(cv *commitView, d *doc) {
	c := ui.Current()
	ui.Row().Style(
		style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 12), style.Gap(2),
		style.Align(style.Center), style.BorderWidth(0, 0, 1, 0),
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.scheme.chrome()
			return style.Of(
				style.Height(max(32, a.uiFontSize(-1)+20)),
				style.Background(ch.bg),
				style.BorderColor(ch.hair),
			)
		}),
	).Children(func() {
		a.commitViewControls(cv, d)
		ui.Box().Style(style.Grow(1))
		ui.Show(func() bool {
			d.rev.Get()
			a.sideRev.Get()
			return cv.loaded
		}, func() {
			a.commitTotalCounts(cv, d)
		})
	})
}

func (a *app) layDiffs(cv *commitView, unified bool) {
	cv.unified, cv.dirty = unified, true
	a.set.DiffUnified = unified
	a.l.saveSettings()
}

func (cv *commitView) foldAll(fold bool) {
	for _, f := range cv.files {
		f.folded = fold
	}
	cv.dirty = true
}

func (a *app) barButton(icon *ui.SVG, label string, on func() bool, onClick func()) {
	c := ui.Current()
	btn := ui.ButtonBase().Key(label).Style(
		style.Width(24), style.Height(22), style.Radius(4),
		style.Align(style.Center), style.Justify(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		colorFadeAnim,
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			if on() {
				return a.scheme.accent.Alpha(0.15)
			}
			return style.Transparent
		}),
	).Label(label).Tooltip(label).OnClick(onClick)
	btn.Children(func() {
		ui.Icon(icon).Style(style.Width(14), style.Height(14), style.TextColor(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			if on() {
				return a.scheme.accent
			}
			return a.scheme.chrome().muted
		}))
	})
}

func (a *app) counts(get func() (added, deleted int)) {
	c := ui.Current()
	ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(func() string {
			added, _ := get()
			return "+" + strconv.Itoa(added)
		}).Style(style.NoShrink(true), style.FontFeatures("tnum"), style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.tokens[editor.TokenInserted].Color))
		}))
		ui.Text(func() string {
			_, deleted := get()
			return "−" + strconv.Itoa(deleted)
		}).Style(style.NoShrink(true), style.FontFeatures("tnum"), style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			c.Theme()
			return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.danger()))
		}))
	})
}

func (a *app) moreButton(cv *commitView, d *doc) {
	c := ui.Current()
	label := func() string {
		d.rev.Get()
		if cv.more {
			return locales.CommitHideMessage()
		}
		return locales.CommitShowMessage()
	}
	btn := ui.ButtonBase().Style(
		style.Width(20), style.Height(20), style.Radius(4),
		style.Align(style.Center), style.Justify(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		colorFadeAnim,
	).Label(label).Tooltip(label).OnClick(func() {
		cv.more = !cv.more
		bump(d.rev)
	})
	btn.Children(func() {
		ui.Icon(chevronIcon).Style(
			style.Width(14), style.Height(14),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				d.rev.Get()
				c.Theme()
				deg := float32(0)
				if cv.more {
					deg = 180
				}
				return style.Of(style.TextColor(a.scheme.chrome().muted), style.Rotate(deg))
			}),
		)
	})
}

func (a *app) commitMessage(cv *commitView, d *doc) {
	c := ui.Current()
	if cv.worktree() {
		ui.Box().Style(style.Width(style.Fill), style.Height(0))
		return
	}
	ch := a.scheme.chrome()
	small := a.uiFontSize(-1)
	body := strings.TrimSpace(cv.body)
	_, rest, hasBody := strings.Cut(body, "\n")
	rest = strings.TrimSpace(rest)

	ui.Column().Style(
		style.Width(style.Fill), style.Padding(14, 16, 12, 16), style.Gap(10),
		style.Background(a.scheme.bg),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(cv.subject).Style(
					style.FontWeight(style.Semibold), style.FontSize(a.uiFontSize(2)),
					style.TextColor(ch.text), style.SingleLine(true), style.Ellipsis("…"),
					style.Shrink(1), style.MinWidth(0),
				)
				if hasBody && rest != "" {
					a.moreButton(cv, d)
				}
			})
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				hash := cv.hash
				shaBtn := ui.ButtonBase().Style(
					style.Height(max(22, small+10)), style.Padding(0, 8), style.Gap(5),
					style.Radius(5), style.Align(style.Center), style.NoShrink(true),
					style.Background(ch.bg), style.Hover(style.Background(ch.hover)),
					colorFadeAnim,
				).Label(locales.CommitCopySHA()).Tooltip(hash).OnClick(func() {
					c.WriteClipboard(hash)
					a.notify(locales.CommitCopied(cv.short))
				})
				shaBtn.Children(func() {
					ui.Text(cv.short).Style(style.Font(a.codeFont()), style.FontSize(a.uiFontSize(-1.5)), style.TextColor(ch.sub), style.SingleLine(true))
					ui.Icon(copyIcon).Style(style.Width(11), style.Height(11), style.TextColor(ch.muted))
				})
				if cv.github != "" {
					link := cv.github + "/commit/" + cv.hash
					a.barButton(externalLinkIcon, locales.MenuOpenOnGitHub(), func() bool { return false }, func() { mygo.Shell.OpenExternal(link) })
				}
				ui.Box().Style(style.Width(1), style.Height(14), style.Margin(0, 2), style.NoShrink(true), style.Background(ch.hair))
				a.commitViewControls(cv, d)
			})
		})
		if hasBody && rest != "" {
			ui.Show(func() bool {
				d.rev.Get()
				return cv.more
			}, func() {
				ui.Text(rest).Style(style.TextColor(ch.sub))
			})
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
				a.avatar(cv.email, 20)
				ui.Text(cv.author).Tooltip(cv.email).Style(
					style.FontSize(small), style.FontWeight(style.Medium), style.TextColor(ch.text),
					style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0),
				)
				ui.Text(cv.when.Format("2006-01-02 15:04")).Style(
					style.FontSize(small), style.FontFeatures("tnum"), style.TextColor(ch.muted),
					style.SingleLine(true), style.NoShrink(true),
				)
			})
			a.commitTotalCounts(cv, d)
		})
	})
}

func (a *app) fileHeader(cv *commitView, d *doc, f *commitFile) {
	ch := a.scheme.chrome()
	colors := a.scheme.editorTheme()
	statusTint := colors.Modified
	switch f.status {
	case 'A', '?':
		statusTint = colors.Added
	case 'D', 'U':
		statusTint = colors.Deleted
	}
	row := ui.Row().Style(
		style.Width(style.Fill), style.Height(max(32, a.set.uiFontSize()+19)),
		style.Padding(0, 14), style.Gap(8), style.Align(style.Center),
		style.Background(ch.bg), style.BorderColor(ch.hair), style.BorderWidth(1, 0, 1, 0),
	).Role(ui.RoleButton).Label(f.path).Expanded(func() bool {
		d.rev.Get()
		return !f.folded
	}).Unselectable().OnClick(func() {
		f.folded, cv.dirty = !f.folded, true
		bump(d.rev)
	})
	row.Children(func() {
		deg := float32(0)
		if f.folded {
			deg = -90
		}
		ui.Icon(chevronIcon).Style(style.Width(14), style.Height(14), style.NoShrink(true), style.TextColor(ch.muted), style.Rotate(deg))
		ic := a.fileIcon(f.path)
		ic.view(treeIcon, ic.tint(ch.muted))
		name, dir := filepath.Base(f.path), filepath.Dir(filepath.FromSlash(f.path))
		ui.Text(name).Style(style.FontWeight(style.Medium), style.TextColor(ch.text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(320), style.Ellipsis("…"))
		if dir != "." {
			ui.Text(dir).Style(style.FontSize(a.uiFontSize(-1)), style.TextColor(ch.muted), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
		}
		ui.Box().Style(style.Grow(1))
		if f.status != 0 {
			ui.Text(string(f.status)).Style(
				style.Font(a.codeFont()), style.FontSize(a.uiFontSize(-1.5)), style.FontWeight(style.Semibold),
				style.TextColor(statusTint), style.NoShrink(true), style.Margin(0, 4, 0, 0),
			)
		}
		if !f.binary {
			added, deleted := f.added, f.deleted
			a.counts(func() (int, int) { return added, deleted })
		}
	})
}
