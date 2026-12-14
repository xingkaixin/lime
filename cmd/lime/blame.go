package main

import (
	"bytes"
	"cmp"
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

const uncommitted = "0000000000000000000000000000000000000000"

type blamed struct {
	commit
	path  string
	label string
}

type blaming struct {
	shown bool

	root    string
	lines   []*blamed
	saved   uint64
	read    bool
	stale   bool
	reading bool

	diff   *editor.DiffState
	diffOf uint64
	now    uint64
	mapped bool
	hunks  []editor.DiffHunk

	at          int
	ver         uint64
	since       time.Time
	inline      bool
	cancelTimer func()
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
		d.blame = &blaming{at: -1}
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
		b = &blaming{at: -1}
		d.blame = b
	}
	if !d.blameable() {
		b.shown = false
		b.hideInline(d.st)
		return
	}
	if inline || b.shown {
		a.readBlame(d)
	}
	if b.shown {
		b.mapLines(d)
	}
	a.restBlame(d, inline)
}

func (a *app) readBlame(d *doc) {
	b := d.blame
	v := d.saved.Version()
	if b.reading || b.read && b.saved == v && !b.stale {
		return
	}
	b.reading, b.stale = true, false
	path, saved, enc := d.path, d.saved, d.encoding()
	a.background(func() func() {
		root, lines := blameFile(path, saved, enc)
		return func() {
			b.reading = false
			defer bump(d.rev)
			// Saved again since: the next frame reads it again.
			if d.saved.Version() != v || d.path != path {
				return
			}
			b.root, b.lines, b.saved, b.read, b.mapped = root, lines, v, true, false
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
	var text bytes.Buffer
	if _, err := saved.WriteTo(&text); err != nil {
		return "", nil
	}
	raw, err := enc.encode(text.Bytes())
	if err != nil {
		return "", nil
	}
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	dir, name := filepath.Dir(real), filepath.Base(real)
	var top string
	var topErr error
	var wg sync.WaitGroup
	wg.Go(func() { top, topErr = runGit(dir, "rev-parse", "--show-toplevel") })
	out, err := gitWith(dir, string(raw), "-c", "core.quotePath=false", "blame", "--incremental", "--contents", "-", "--", name)
	wg.Wait()
	if topErr != nil || err != nil {
		return "", nil
	}
	lines := parseBlame(out)
	if len(lines) != gitLineCount(saved) {
		return "", nil
	}
	return filepath.Clean(strings.TrimSpace(top)), lines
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
				cur = &blamed{commit: commit{hash: key, short: key[:7]}}
				commits[key] = cur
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
		switch key {
		case "author":
			cur.author = val
		case "author-mail":
			cur.email = strings.TrimSuffix(strings.TrimPrefix(val, "<"), ">")
		case "author-time":
			t, _ := strconv.ParseInt(val, 10, 64)
			cur.when = time.Unix(t, 0)
		case "summary":
			cur.subject = val
		case "filename":
			if cur.path == "" {
				if p, err := strconv.Unquote(val); err == nil {
					val = p
				}
				cur.path = val
			}
		}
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
	sels := st.Selections()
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
	b.mapLines(d)
	t := st.Buffer.Snapshot()
	line := t.LineOf(sel.Head)
	bl := b.lineOf(d, line)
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
