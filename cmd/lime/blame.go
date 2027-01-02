package main

import (
	"bytes"
	"cmp"
	"context"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// Blame tells who last changed the lines, as Zed's does: the caret's line
// at its end once the caret rests there (inline_blame), and each block of
// lines in a column beside the line numbers (Toggle Blame), a click on
// which opens its commit. git blames the file as saved, so the lines
// edited since show none.

// maxBlameLines is the most lines a file blames: git reads the history of
// each, and its output parses whole.
const maxBlameLines = 50000

const blameDelay = 500 * time.Millisecond

// singleLineBlameThreshold is the line count above which inline-only blame
// queries only the caret's single line (-L n,n), upgrading to full blame when
// Toggle Blame is shown.
const singleLineBlameThreshold = 1000

// blameReadDelay debounces initial inline-only blame in real windows so
// rapidly flipping through tabs does not launch git blame on intermediate tabs.
var blameReadDelay = 150 * time.Millisecond

const uncommitted = "0000000000000000000000000000000000000000"

type blamed struct {
	commit
	path  string
	label string
}

type blaming struct {
	shown bool

	root        string
	lines       []*blamed
	saved       uint64
	head        string
	headChecked bool
	read        bool
	stale       bool
	reading     bool
	readingFull bool
	readingVer  uint64
	gen         int
	cancel      context.CancelFunc

	lineCache   map[int]*blamed
	lineSaved   uint64
	linePending int

	diff   *editor.DiffState
	diffOf uint64
	now    uint64
	mapped bool
	hunks  []editor.DiffHunk

	at              int
	ver             uint64
	since           time.Time
	inline          bool
	cancelTimer     func()
	cancelReadTimer func()
}

func (b *blaming) cancelPending() {
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	if b.cancelReadTimer != nil {
		b.cancelReadTimer()
		b.cancelReadTimer = nil
	}
	b.reading = false
	b.readingFull = false
	b.linePending = -1
}

// blameable reports whether d's file shows its blame: a text git has,
// whose lines git splits as the tab does. The website's git has no blame.
func (d *doc) blameable() bool {
	return runtime.GOOS != "js" && d.plain() && d.path != "" && d.base != "" && !d.cr && d.saved.LineCount() <= maxBlameLines
}

func currentBlameable(a *app) bool {
	d := a.current()
	return d != nil && d.blameable()
}

func (a *app) toggleBlame() {
	d := a.current()
	if d == nil || !d.blameable() {
		return
	}
	if d.blame == nil {
		d.blame = &blaming{at: -1, linePending: -1}
	}
	d.blame.shown = !d.blame.shown
	bump(d.rev)
}

func (a *app) syncBlame(d *doc) {
	inline := a.set.InlineBlame && d == a.current() && d.editorEl.Focused()
	b := d.blame
	if b == nil {
		if !inline || !d.blameable() {
			return
		}
		b = &blaming{at: -1, linePending: -1}
		d.blame = b
	}
	if !d.blameable() {
		b.shown = false
		b.cancelPending()
		b.hideInline(d.st)
		return
	}
	if !inline && !b.shown {
		b.cancelPending()
		b.hideInline(d.st)
		b.at = -1
		return
	}
	if b.shown {
		if b.cancelReadTimer != nil {
			b.cancelReadTimer()
			b.cancelReadTimer = nil
		}
		a.readBlame(d)
		b.mapLines(d)
	} else if inline {
		v := d.saved.Version()
		freshFull := b.read && b.saved == v && !b.stale
		if !freshFull {
			if d.saved.LineCount() > singleLineBlameThreshold {
				if b.stale || b.lineSaved != v {
					b.read = false
					b.lines = nil
					b.lineCache = nil
					b.lineSaved = v
					b.stale = false
					b.hideInline(d.st)
					if b.reading && !b.readingFull {
						b.cancelPending()
					}
				}
			} else if a.win != nil && a.ctx != nil && blameReadDelay > 0 {
				if (!b.reading || b.readingVer != v || b.stale) && b.cancelReadTimer == nil {
					b.cancelReadTimer = a.ctx.After(blameReadDelay, func() {
						b.cancelReadTimer = nil
						a.readBlame(d)
					})
				}
			} else {
				a.readBlame(d)
			}
		}
	}
	a.restBlame(d, inline)
}

func (a *app) readBlame(d *doc) {
	b := d.blame
	v := d.saved.Version()
	if b.read && b.saved == v && !b.stale {
		return
	}
	if b.reading && b.readingFull && b.readingVer == v && !b.stale {
		return
	}
	b.cancelPending()
	b.gen++
	gen := b.gen
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.reading, b.readingFull, b.readingVer, b.stale = true, true, v, false
	path, saved, enc := d.path, d.saved, d.encoding()
	a.background(func() func() {
		defer cancel()
		root, head, lines := blameFileCtx(ctx, path, saved, enc)
		if ctx.Err() != nil {
			return func() {}
		}
		return func() {
			if b.gen != gen {
				return
			}
			b.cancel = nil
			b.reading, b.readingFull = false, false
			defer bump(d.rev)
			// Saved again since: the next frame reads it again.
			if d.saved.Version() != v || d.path != path {
				return
			}
			b.root, b.head, b.headChecked = root, head, true
			b.lines, b.saved, b.read, b.mapped = lines, v, true, false
			b.lineCache = nil
			b.hideInline(d.st)
		}
	})
}

func (a *app) readBlameLine(d *doc, savedLine int) {
	b := d.blame
	v := d.saved.Version()
	if b.reading && !b.readingFull && b.readingVer == v && b.linePending == savedLine {
		return
	}
	b.cancelPending()
	b.gen++
	gen := b.gen
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.reading, b.readingFull, b.readingVer, b.linePending = true, false, v, savedLine
	path, saved, enc := d.path, d.saved, d.encoding()
	a.background(func() func() {
		defer cancel()
		root, head, bl := blameLineCtx(ctx, path, saved, enc, savedLine)
		if ctx.Err() != nil {
			return func() {}
		}
		return func() {
			if b.gen != gen {
				return
			}
			b.cancel = nil
			b.reading, b.linePending = false, -1
			defer bump(d.rev)
			if d.saved.Version() != v || d.path != path {
				return
			}
			b.root, b.head, b.headChecked = root, head, true
			if b.lineSaved != v || b.lineCache == nil {
				b.lineCache = map[int]*blamed{}
				b.lineSaved = v
			}
			b.lineCache[savedLine] = bl
			b.hideInline(d.st)
		}
	})
}

// gitLineCount is how many lines git splits s into: none after a final
// newline.
func gitLineCount(s editor.Snapshot) int {
	n := s.LineCount()
	if s.Len() == 0 || s.Slice(s.Len()-1, s.Len()) == "\n" {
		n--
	}
	return n
}

// blameFile reads the commit of each line of saved, the text of the file at
// path as saved in enc, and the top of its repository. git blames the
// text given, not the file, which git may have changed on disk since. It
// reads none where git splits the text into other lines than the tab's,
// as it does UTF-16's. It blocks, so call it off the main thread.
func blameFile(path string, saved editor.Snapshot, enc *fileEncoding) (string, []*blamed) {
	root, _, lines := blameFileCtx(context.Background(), path, saved, enc)
	return root, lines
}

func blameFileCtx(ctx context.Context, path string, saved editor.Snapshot, enc *fileEncoding) (string, string, []*blamed) {
	var text bytes.Buffer
	if _, err := saved.WriteTo(&text); err != nil {
		return "", "", nil
	}
	raw, err := enc.encode(text.Bytes())
	if err != nil {
		return "", "", nil
	}
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	dir, name := filepath.Dir(real), filepath.Base(real)
	var top, head string
	var topErr error
	var wg sync.WaitGroup
	wg.Go(func() { top, topErr = gitWithContext(ctx, dir, "", "rev-parse", "--show-toplevel") })
	wg.Go(func() {
		if h, err := gitWithContext(ctx, dir, "", "rev-parse", "--verify", "-q", "HEAD"); err == nil {
			head = strings.TrimSpace(h)
		}
	})
	out, err := gitWithContext(ctx, dir, string(raw), "-c", "core.quotePath=false", "blame", "--incremental", "--contents", "-", "--", name)
	wg.Wait()
	if ctx.Err() != nil || topErr != nil || err != nil {
		return "", "", nil
	}
	lines := parseBlame(out)
	if len(lines) != gitLineCount(saved) {
		return "", "", nil
	}
	return filepath.Clean(strings.TrimSpace(top)), head, lines
}

func blameLineCtx(ctx context.Context, path string, saved editor.Snapshot, enc *fileEncoding, savedLine int) (string, string, *blamed) {
	if savedLine < 0 || savedLine >= gitLineCount(saved) {
		return "", "", nil
	}
	var text bytes.Buffer
	if _, err := saved.WriteTo(&text); err != nil {
		return "", "", nil
	}
	raw, err := enc.encode(text.Bytes())
	if err != nil {
		return "", "", nil
	}
	// Reject binary/UTF-16 encodings where git splits lines differently than the buffer.
	if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
		return "", "", nil
	}
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	dir, name := filepath.Dir(real), filepath.Base(real)
	lineSpec := strconv.Itoa(savedLine+1) + "," + strconv.Itoa(savedLine+1)
	var top, head string
	var topErr error
	var wg sync.WaitGroup
	wg.Go(func() { top, topErr = gitWithContext(ctx, dir, "", "rev-parse", "--show-toplevel") })
	wg.Go(func() {
		if h, err := gitWithContext(ctx, dir, "", "rev-parse", "--verify", "-q", "HEAD"); err == nil {
			head = strings.TrimSpace(h)
		}
	})
	out, err := gitWithContext(ctx, dir, string(raw), "-c", "core.quotePath=false", "blame", "-L", lineSpec, "--porcelain", "--contents", "-", "--", name)
	wg.Wait()
	if ctx.Err() != nil || topErr != nil || err != nil {
		return "", "", nil
	}
	return filepath.Clean(strings.TrimSpace(top)), head, parseSingleBlame(out)
}

func applyBlameField(cur *blamed, key, val string) {
	switch key {
	case "author":
		cur.author = strings.Clone(val)
	case "author-mail":
		cur.email = strings.Clone(strings.TrimSuffix(strings.TrimPrefix(val, "<"), ">"))
	case "author-time":
		t, _ := strconv.ParseInt(val, 10, 64)
		cur.when = time.Unix(t, 0)
	case "summary":
		cur.subject = strings.Clone(val)
	case "filename":
		if cur.path == "" {
			if p, err := strconv.Unquote(val); err == nil {
				val = p
			}
			cur.path = strings.Clone(val)
		}
	}
}

func parseSingleBlame(out string) *blamed {
	var cur *blamed
	for len(out) > 0 {
		var line string
		if nl := strings.IndexByte(out, '\n'); nl >= 0 {
			line, out = out[:nl], out[nl+1:]
		} else {
			line, out = out, ""
		}
		if len(line) == 0 || line[0] == '\t' {
			continue
		}
		sp := strings.IndexByte(line, ' ')
		if sp < 0 {
			continue
		}
		key, val := line[:sp], line[sp+1:]
		if cur == nil && (len(key) == 40 || len(key) == 64) && isHash(key) {
			hash := strings.Clone(key)
			cur = &blamed{commit: commit{hash: hash, short: hash[:7]}}
			continue
		}
		if cur != nil {
			applyBlameField(cur, key, val)
		}
	}
	return cur
}

// parseBlame reads the commit of each line from git blame --incremental or
// --porcelain, which tells a commit's author and summary at its first entry.
func parseBlame(out string) []*blamed {
	commits := map[string]*blamed{}
	var lines []*blamed
	var cur *blamed
	for len(out) > 0 {
		var line string
		if nl := strings.IndexByte(out, '\n'); nl >= 0 {
			line, out = out[:nl], out[nl+1:]
		} else {
			line, out = out, ""
		}
		if len(line) == 0 || line[0] == '\t' {
			continue
		}
		sp := strings.IndexByte(line, ' ')
		if sp < 0 {
			continue
		}
		key, val := line[:sp], line[sp+1:]
		if (len(key) == 40 || len(key) == 64) && isHash(key) {
			// Format: <hash> <orig-line> <final-line> [<num-lines>]
			sp1 := strings.IndexByte(val, ' ')
			if sp1 < 0 {
				continue
			}
			rest := val[sp1+1:]
			finalStr := rest
			count := 1
			if sp2 := strings.IndexByte(rest, ' '); sp2 >= 0 {
				finalStr = rest[:sp2]
				if n, err := strconv.Atoi(rest[sp2+1:]); err == nil && n > 1 {
					count = n
				}
			}
			final, err := strconv.Atoi(finalStr)
			if err != nil || final < 1 {
				continue
			}
			cur = commits[key]
			if cur == nil {
				// Clone hash and metadata fields so parsed results do not pin the full
				// multi-megabyte git blame stdout buffer on the heap.
				hash := strings.Clone(key)
				cur = &blamed{commit: commit{hash: hash, short: hash[:7]}}
				commits[hash] = cur
			}
			end := final - 1 + count
			if end > len(lines) {
				if end > cap(lines) {
					grown := make([]*blamed, end, max(end, cap(lines)*2))
					copy(grown, lines)
					lines = grown
				} else {
					lines = lines[:end]
				}
			}
			for i := final - 1; i < end; i++ {
				lines[i] = cur
			}
			continue
		}
		if cur == nil {
			continue
		}
		applyBlameField(cur, key, val)
	}
	return lines
}

func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}

func (b *blaming) mapLines(d *doc) {
	v := d.st.Buffer.Version()
	if !b.read || b.saved != d.saved.Version() || b.mapped && b.now == v {
		return
	}
	b.now, b.mapped, b.hunks = v, true, nil
	if v == b.saved {
		return
	}
	if b.diff == nil || b.diffOf != b.saved {
		b.diff, b.diffOf = &editor.DiffState{Old: editor.NewBuffer(d.saved.String()), New: d.st.Buffer}, b.saved
	}
	b.hunks = b.diff.Hunks()
}

func (b *blaming) lineOf(d *doc, line int) *blamed {
	if !b.read || b.saved != d.saved.Version() {
		return nil
	}
	if !b.mapped || b.now != d.st.Buffer.Version() {
		b.mapLines(d)
	}
	if !b.mapped {
		return nil
	}
	s := line
	if n := len(b.hunks); n > 0 {
		// Find first hunk with NewStart > line.
		idx := sort.Search(n, func(i int) bool { return b.hunks[i].NewStart > line })
		if idx > 0 {
			h := b.hunks[idx-1]
			if line < h.NewEnd {
				return nil
			}
			s = line - h.NewEnd + h.OldEnd
		}
	}
	if s < 0 || s >= len(b.lines) {
		return nil
	}
	return b.lines[s]
}

func (a *app) restBlame(d *doc, inline bool) {
	c := a.ctx
	if c == nil {
		return
	}
	b, st := d.blame, d.st
	if !inline {
		b.hideInline(st)
		b.at = -1
		return
	}
	sels := ui.Untrack(st.Selections)
	if len(sels) != 1 || sels[0].Anchor != sels[0].Head {
		b.hideInline(st)
		b.at = -1
		return
	}
	sel := sels[0]
	if v := st.Buffer.Version(); sel.Head != b.at || v != b.ver {
		b.hideInline(st)
		b.at, b.ver, b.since = sel.Head, v, c.Now()
	}
	if b.inline {
		return
	}
	if wait := blameDelay - c.Now().Sub(b.since); wait > 0 {
		if b.cancelTimer != nil {
			b.cancelTimer()
		}
		b.cancelTimer = c.After(wait, func() {
			b.cancelTimer = nil
			bump(d.rev)
		})
		return
	}
	t := st.Buffer.Snapshot()
	line := t.LineOf(sel.Head)
	var bl *blamed
	if b.read && b.saved == d.saved.Version() {
		b.mapLines(d)
		bl = b.lineOf(d, line)
	} else if !b.shown && d.saved.LineCount() > singleLineBlameThreshold {
		savedLine := b.savedLineOf(d, line)
		if savedLine < 0 {
			return
		}
		v := d.saved.Version()
		if b.lineSaved != v {
			b.lineCache = nil
			b.lineSaved = v
		}
		var ok bool
		bl, ok = b.lineCache[savedLine]
		if !ok {
			a.readBlameLine(d, savedLine)
			bl = b.lineCache[savedLine]
		}
	}
	if bl == nil {
		return
	}
	st.SetInlays([]editor.Inlay{{
		Offset:   t.LineEnd(line),
		Text:     inlineBlame(bl, time.Now()),
		Trailing: true,
		Ellipsis: "…",
	}})
	b.inline = true
}

func (b *blaming) savedLineOf(d *doc, line int) int {
	savedVer := d.saved.Version()
	v := d.st.Buffer.Version()
	if v == savedVer {
		return line
	}
	if b.diff == nil || b.diffOf != savedVer {
		b.diff, b.diffOf = &editor.DiffState{Old: editor.NewBuffer(d.saved.String()), New: d.st.Buffer}, savedVer
		b.now = 0
	}
	if b.now != v {
		b.hunks = b.diff.Hunks()
		b.now = v
	}
	s := line
	if n := len(b.hunks); n > 0 {
		idx := sort.Search(n, func(i int) bool { return b.hunks[i].NewStart > line })
		if idx > 0 {
			h := b.hunks[idx-1]
			if line < h.NewEnd {
				return -1
			}
			s = line - h.NewEnd + h.OldEnd
		}
	}
	return s
}

func (b *blaming) hideInline(st *editor.State) {
	if b.inline {
		st.SetInlays(nil)
		b.inline = false
	}
}

const blameSubject = 60

// inlineBlame is what shows at the end of a line: who changed it, when and
// why, as Zed shows it, with at most 60 runes of the subject.
func inlineBlame(bl *blamed, now time.Time) string {
	const gap, sep = "      ", " • "
	if bl.hash == uncommitted {
		return gap + locales.BlameNotCommitted()
	}
	who := gap + bl.author + ", " + ago(bl.when, now)
	subject := []rune(bl.subject)
	if len(subject) == 0 {
		return who
	}
	if len(subject) > blameSubject {
		subject = append(subject[:blameSubject-1], '…')
	}
	return who + sep + string(subject)
}

const blameAuthor = 12

func blameLabel(bl *blamed) string {
	if bl.hash == uncommitted {
		return locales.BlameNotCommitted()
	}
	if bl.label != "" {
		return bl.label
	}
	author := []rune(bl.author)
	if len(author) > blameAuthor {
		author = append(author[:blameAuthor-1], '…')
	}
	bl.label = bl.short + " " + string(author) + strings.Repeat(" ", blameAuthor-len(author)) + " " + bl.when.Format("2006-01-02")
	return bl.label
}

type blameMetricsKey struct {
	font       string
	size       float32
	lineHeight float32
}

// withBlame builds d's editor with view, after the column of its blame
// while Toggle Blame shows it. The column paints after the editor, which
// scrolls its lines as it paints.
func (a *app) withBlame(d *doc, view func()) {
	c := ui.Current()
	st := d.st
	ui.OnCleanup(func() {
		if b := d.blame; b != nil {
			b.cancelPending()
			if b.cancelTimer != nil {
				b.cancelTimer()
				b.cancelTimer = nil
			}
		}
	})
	ui.Show(func() bool {
		d.rev.Get()
		a.l.rev.Get()
		return d.blame != nil && d.blame.shown
	}, func() {
		b := d.blame
		var (
			cachedKey  blameMetricsKey
			cached     bool
			cachedW    float32
			cachedPad  float32
			cachedAttr mygostyle.Attr
		)
		measure := func() (w, pad float32, fontAttr mygostyle.Attr, color mygostyle.Color) {
			key := blameMetricsKey{font: a.codeFont(), size: st.Font.Size - 1, lineHeight: st.LineHeight}
			if !cached || key != cachedKey {
				cachedAttr = mygostyle.Of(mygostyle.Font(key.font), mygostyle.FontSize(key.size))
				l := ui.ShapeText(strings.Repeat("0", len("0000000  2006-01-02")+blameAuthor), cachedAttr, 0)
				cachedW = l.Width + 16
				// The editor's lines are LineHeight times as high as its font, 1.5 for 0.
				cachedPad = (st.Font.Size*cmp.Or(key.lineHeight, 1.5) - l.Height) / 2
				cachedKey = key
				cached = true
			}
			return cachedW, cachedPad, cachedAttr, st.Theme.LineNumber
		}
		row := ui.Row().Style(mygostyle.Grow(1), mygostyle.Width(mygostyle.Fill), mygostyle.MinHeight(0), mygostyle.Align(mygostyle.Stretch))
		row.DrawOver(func(p *ui.Painter, r ui.Rect) {
			w, pad, fontAttr, color := measure()
			col := ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
			p.Clip(col, 0, func() {
				b.paint(p, col, d, fontAttr, color, pad)
			})
		})
		row.Children(func() {
			ui.Box().Style(
				mygostyle.NoShrink(true),
				mygostyle.Cursor(mygostyle.CursorPointer),
				mygostyle.BorderWidth(0, 1, 0, 0),
				mygostyle.Dynamic(func() mygostyle.Attr {
					a.l.rev.Get()
					c.Theme()
					w, _, _, color := measure()
					return mygostyle.Of(
						mygostyle.Width(w),
						mygostyle.Background(st.Theme.Background),
						mygostyle.BorderColor(color.Alpha(0.2)),
					)
				}),
			).OnScroll(func(ev ui.ScrollEvent) bool {
				st.SetScrollY(st.ScrollY() + float64(ev.DY))
				return true
			}).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 {
					if bl := b.lineOf(d, lineAt(st, float64(ev.Y))); bl != nil && bl.hash != uncommitted {
						a.showCommitIn(b.root, bl.commit).at = bl.path
					}
				}
			})
			ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(view)
		})
	}, func() {
		view()
	})
}

func (b *blaming) paint(p *ui.Painter, r ui.Rect, d *doc, fontAttr mygostyle.Attr, color mygostyle.Color, pad float32) {
	scroll := d.st.ScrollY()
	b.eachBlock(d, func(top float64, bl *blamed) {
		l := p.ShapeText(blameLabel(bl), fontAttr, 0)
		p.Text(l, r.X+8, r.Y+float32(top-scroll)+pad, color)
	})
}

func (b *blaming) eachBlock(d *doc, fn func(top float64, bl *blamed)) {
	if !b.read || b.saved != d.saved.Version() {
		return
	}
	st := d.st
	first, last := st.VisibleLines()
	n := st.Buffer.LineCount()
	if last >= n {
		last = n - 1
	}
	if first > last {
		return
	}
	var prev *blamed
	top := st.LineTop(first)
	for line := first; line <= last; line++ {
		nextTop := top
		if line+1 < n {
			nextTop = st.LineTop(line + 1)
			// A line a fold hides takes no room, at the top of the line after it.
			if nextTop == top {
				continue
			}
		}
		bl := b.lineOf(d, line)
		if bl != nil && bl != prev {
			fn(top, bl)
		}
		prev = bl
		top = nextTop
	}
}

func lineAt(st *editor.State, y float64) int {
	// During autoscroll VisibleLines still describes the previous frame.
	y += st.ScrollY()
	return max(0, sort.Search(st.Buffer.LineCount(), func(i int) bool {
		return st.LineTop(i) > y
	})-1)
}
