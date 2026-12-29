package main

import (
	"cmp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// gesture is what a press of the mouse does in Sublime Text, which the
// editor, after Zed, gives other modifiers.
type gesture int

const (
	pressAsIs gesture = iota
	pressSubtract
	pressColumns
)

func mouseGesture(button int, mods ui.Modifiers) gesture {
	if mac {
		switch {
		case button == 2:
			return pressColumns
		case button != 0:
		case mods == ui.Super|ui.Shift:
			return pressSubtract
		case mods == ui.Alt, mods == ui.Alt|ui.Super:
			return pressColumns
		}
		return pressAsIs
	}
	switch {
	case button == 2 && runtime.GOOS == "windows", button == 1 && mods&ui.Shift != 0:
		return pressColumns
	case button != 0:
	case mods == ui.Alt:
		return pressSubtract
	case mods == ui.Ctrl|ui.Alt|ui.Shift:
		return pressColumns
	}
	return pressAsIs
}

// bindInput wires Sublime Text's mousemap and chord cancellation onto d.st.
func (a *app) bindInput(d *doc) {
	st := d.st
	st.NoDefinitionClick = true
	st.OnInput = func(ev editor.InputEvent) bool {
		switch ev.Kind {
		case editor.InputText:
			if a.chord {
				return true
			}
			a.typing(d, ev)
			return false
		case editor.InputKeyDown:
			if len(a.cycle) > 1 && (ev.Mods == 0 || ev.Mods == ui.Ctrl) {
				switch ev.Key {
				case ui.KeyDown:
					a.cycleTabs(1)
					return true
				case ui.KeyUp:
					a.cycleTabs(-1)
					return true
				case ui.KeyEscape:
					a.cancelCycle()
					return true
				case ui.KeyEnter:
					a.commitCycle()
					return true
				}
			}
			if !a.chord {
				return false
			}
			if ev.Key == ui.KeyUnknown {
				return false
			}
			if ev.Mods == 0 && (ev.Key == ui.KeyEscape || ev.Key == ui.KeyK) {
				a.setChord(false)
				return true
			}
			if a.runChordKey(ev.Mods, ev.Key) {
				return true
			}
			a.setChord(false)
			return true
		case editor.InputPointerDown:
			a.setChord(false)
			d.columns = nil
			d.wordDrag = nil
			gesture := mouseGesture(ev.Button, ev.Mods)
			if gesture == pressAsIs {
				// Only a plain Cmd/Ctrl click adds a caret. Keep Shift variants
				// on MyGo's default mapping so Ctrl+Shift still extends a selection.
				mod := ui.Alt
				if ev.Mods == ui.Cmd {
					mod = ui.Cmd
				}
				if st.MultiCursorModifier != mod {
					st.MultiCursorModifier = mod
					st.Refresh()
				}
				if ev.Button == 0 && ev.Clicks == 2 && d.startWordDrag(ev) {
					return true
				}
				return false
			}
			if ev.X < st.TextX() || ev.X >= d.textRight() {
				return false
			}
			switch gesture {
			case pressSubtract:
				subtract(st, ui.Point{X: ev.X, Y: ev.Y})
				return true
			case pressColumns:
				d.startColumns(ui.Point{X: ev.X, Y: ev.Y})
				return true
			}
		case editor.InputPointerMove:
			if drag := d.columns; drag != nil {
				drag.to = ui.Point{X: ev.X, Y: ev.Y}
				drag.selectColumns(st)
				return true
			}
			if drag := d.wordDrag; drag != nil && ev.Button == 0 {
				drag.to = ui.Point{X: ev.X, Y: ev.Y}
				drag.update(st)
				return true
			}
		case editor.InputPointerUp:
			d.columns = nil
			d.wordDrag = nil
		}
		return false
	}
}

func subtract(st *editor.State, p ui.Point) {
	at, ok := st.OffsetAt(p)
	if !ok {
		// OffsetAt excludes the blank space after a line's last character.
		at = st.Buffer.Snapshot().LineEnd(lineAt(st, float64(p.Y)))
	}
	rest := slices.DeleteFunc(st.Selections(), func(s editor.Selection) bool {
		return min(s.Anchor, s.Head) <= at && at <= max(s.Anchor, s.Head)
	})
	if len(rest) == 0 {
		st.Select(at, at)
	} else {
		st.SetSelections(rest...)
	}
}

type columnDrag struct {
	halfCell float32
	line     int
	x        float32
	to       ui.Point
}

func (d *doc) textRight() float32 {
	x := d.editorEl.Bounds().W
	if !d.st.NoScrollbars {
		x -= d.st.Scrollbar.Resolve(ui.Current().Theme()).TrackWidth
	}
	return x
}

func (d *doc) trackDragScroll(active func() bool, stop func(), to func() ui.Point, update func()) {
	st := d.st
	el := d.editorEl
	sx, sy := st.ScrollX(), st.ScrollY()
	ui.OnFrame(func(f ui.Frame) bool {
		if !active() {
			return false
		}
		if !el.Valid() {
			stop()
			return false
		}
		// Match MyGo's drag speed of a quarter of the overshoot per 60 Hz frame.
		step := func(v, lo, hi float32) float32 {
			over := v - min(hi, max(lo, v))
			return min(300, max(-300, over)) * 15 * float32(f.Delta.Seconds())
		}
		p := to()
		if dx := step(p.X, st.TextX(), d.textRight()); dx != 0 && !st.SoftWrap {
			st.SetScrollX(st.ScrollX() + dx)
		}
		if dy := step(p.Y, 0, float32(st.ViewportHeight())); dy != 0 {
			st.SetScrollY(st.ScrollY() + float64(dy))
		}
		if sx != st.ScrollX() || sy != st.ScrollY() {
			sx, sy = st.ScrollX(), st.ScrollY()
			update()
		}
		return true
	})
}

func (d *doc) startColumns(p ui.Point) {
	st := d.st
	drag := &columnDrag{line: lineAt(st, float64(p.Y)), x: p.X + st.ScrollX(), to: p}
	// OffsetAt allows half a digit past the line end. Keep that tolerance offscreen.
	font := style.Of(style.Font(cmp.Or(st.Font.Family, "monospace")), style.FontSize(st.Font.Size))
	drag.halfCell = ui.ShapeText("0", font, 0).Width / 2
	d.columns = drag
	drag.selectColumns(st)
	d.trackDragScroll(
		func() bool { return d.columns == drag },
		func() { d.columns = nil },
		func() ui.Point { return drag.to },
		func() { drag.selectColumns(st) },
	)
}

func (drag *columnDrag) selectColumns(st *editor.State) {
	text := st.Buffer.Snapshot()
	last := lineAt(st, float64(drag.to.Y))
	x0, x1 := drag.x-st.ScrollX(), drag.to.X
	var sels []editor.Selection
	for line := min(drag.line, last); line <= max(drag.line, last); line++ {
		start := text.LineStart(line)
		r, ok := st.Rect(start)
		if !ok {
			continue
		}
		end := text.LineEnd(line)
		a, aok := drag.columnOffset(st, text, start, end, r, x0)
		b, bok := drag.columnOffset(st, text, start, end, r, x1)
		if line == drag.line || aok || bok {
			sels = append(sels, editor.Selection{Anchor: a, Head: b})
		}
	}
	if last < drag.line {
		slices.Reverse(sels)
	}
	st.SetSelections(sels...)
	// SetSelections would scroll the newest caret into view during the drag.
	st.SetScrollY(st.ScrollY())
}

// columnOffset returns the nearest caret and whether the column reaches
// this line. OffsetAt only hits visible text, so use the caret rectangles
// when the drag has scrolled either endpoint off screen.
func (drag *columnDrag) columnOffset(st *editor.State, text editor.Snapshot, start, end int, first ui.Rect, x float32) (int, bool) {
	if at, ok := st.OffsetAt(ui.Point{X: x, Y: first.Y + first.H/2}); ok {
		return at, true
	}
	if x <= first.X {
		return start, true
	}
	last, _ := st.Rect(end)
	if first.Y == last.Y && x >= last.X {
		return end, x <= last.X+drag.halfCell
	}
	i := start + sort.Search(end-start, func(i int) bool {
		off := start + i
		for off > start && !utf8.RuneStart(text.Slice(off, off+1)[0]) {
			off--
		}
		r, _ := st.Rect(off)
		return r.Y > first.Y || r.X >= x
	})
	_, n := utf8.DecodeLastRuneInString(text.Slice(max(start, i-utf8.UTFMax), i))
	left, _ := st.Rect(i - n)
	right, _ := st.Rect(i)
	if right.Y > first.Y || x-left.X < right.X-x {
		return i - n, true
	}
	return i, true
}

type wordDrag struct {
	origin editor.Selection // Anchor <= Head
	others []editor.Selection
	add    bool
	to     ui.Point
}

type charClass uint8

const (
	classSpace charClass = iota
	classPunct
	classWord
)

func zedCharClass(r rune, extra string) charClass {
	switch {
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || (extra != "" && strings.ContainsRune(extra, r)):
		return classWord
	case unicode.IsSpace(r):
		return classSpace
	default:
		return classPunct
	}
}

// zedWordRange returns the contiguous character-class run around off on its
// line, matching Zed's surrounding_word: Han ideographs and kana stay grouped
// with adjacent word characters instead of splitting one rune at a time.
func zedWordRange(text editor.Snapshot, off int, extra string) (int, int) {
	if text.Len() == 0 {
		return 0, 0
	}
	off = max(0, min(off, text.Len()))
	line := text.LineOf(off)
	a, z := text.LineStart(line), text.LineEnd(line)
	s := text.Slice(a, z)
	if len(s) == 0 {
		return a, a
	}
	i := max(0, min(off-a, len(s)))
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	var cls charClass
	hasCls := false
	if i > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:i])
		cls, hasCls = zedCharClass(r, extra), true
	}
	if i < len(s) {
		r, _ := utf8.DecodeRuneInString(s[i:])
		if c := zedCharClass(r, extra); !hasCls || c > cls {
			cls, hasCls = c, true
		}
	}
	start, end := i, i
	for start > 0 {
		r, n := utf8.DecodeLastRuneInString(s[:start])
		if zedCharClass(r, extra) != cls {
			break
		}
		start -= n
	}
	for end < len(s) {
		r, n := utf8.DecodeRuneInString(s[end:])
		if zedCharClass(r, extra) != cls {
			break
		}
		end += n
	}
	return a + start, a + end
}

func (d *doc) startWordDrag(ev editor.InputEvent) bool {
	if ev.Mods != 0 && ev.Mods != ui.Shift && ev.Mods != ui.Cmd {
		return false
	}
	st := d.st
	if ev.X < st.TextX() || ev.X >= d.textRight() || ev.Y < 0 || ev.Y >= float32(st.ViewportHeight()) {
		return false
	}
	p := ui.Point{X: ev.X, Y: ev.Y}
	off, ok := st.OffsetAt(p)
	if !ok {
		line := lineAt(st, float64(ev.Y))
		// Leave clicks after a folded line to MyGo so its fold placeholder unfolds.
		if slices.Contains(st.Folded(), line) {
			return false
		}
		off = pointOffset(st, p)
	}
	if !d.editorEl.Focused() {
		d.editorEl.Focus()
	}
	text := st.Buffer.Snapshot()
	a, z := zedWordRange(text, off, wordChars(st.Buffer))
	drag := &wordDrag{to: p}
	switch ev.Mods {
	case ui.Shift:
		cur := st.Selection()
		drag.origin = editor.Selection{Anchor: min(cur.Anchor, cur.Head), Head: max(cur.Anchor, cur.Head)}
	case ui.Cmd:
		drag.origin = editor.Selection{Anchor: a, Head: z}
		drag.others = st.Selections()
		drag.add = true
	default:
		drag.origin = editor.Selection{Anchor: a, Head: z}
	}
	d.wordDrag = drag
	drag.applyRange(st, a, z)
	d.trackDragScroll(
		func() bool { return d.wordDrag == drag },
		func() { d.wordDrag = nil },
		func() ui.Point { return drag.to },
		func() { drag.update(st) },
	)
	return true
}

func (drag *wordDrag) update(st *editor.State) {
	text := st.Buffer.Snapshot()
	off := pointOffset(st, drag.to)
	a, z := zedWordRange(text, off, wordChars(st.Buffer))
	drag.applyRange(st, a, z)
}

func (drag *wordDrag) applyRange(st *editor.State, a, z int) {
	lo, hi := min(a, drag.origin.Anchor), max(z, drag.origin.Head)
	cur := editor.Selection{Anchor: lo, Head: hi}
	if a < drag.origin.Anchor {
		cur = editor.Selection{Anchor: hi, Head: lo}
	}
	if drag.add {
		st.SetSelections(append(slices.Clone(drag.others), cur)...)
	} else {
		st.Select(cur.Anchor, cur.Head)
	}
	st.SetScrollY(st.ScrollY())
}

func pointOffset(st *editor.State, p ui.Point) int {
	if at, ok := st.OffsetAt(p); ok {
		return at
	}
	text := st.Buffer.Snapshot()
	if text.Len() == 0 {
		return 0
	}
	y := min(max(p.Y, 0), max(0, float32(st.ViewportHeight())-1))
	line := max(0, min(lineAt(st, float64(y)), text.LineCount()-1))
	start, end := text.LineStart(line), text.LineEnd(line)
	first, ok := st.Rect(start)
	if !ok {
		return start
	}
	if p.Y < first.Y || (p.Y < first.Y+first.H && p.X <= first.X) {
		return start
	}
	if last, lok := st.Rect(end); lok {
		if p.Y >= last.Y+last.H || (p.Y >= last.Y && p.X >= last.X) {
			return end
		}
	}
	i := start + sort.Search(end-start, func(i int) bool {
		off := start + i
		for off > start && !utf8.RuneStart(text.Slice(off, off+1)[0]) {
			off--
		}
		r, _ := st.Rect(off)
		return r.Y+r.H > p.Y && (r.Y > p.Y || r.X >= p.X)
	})
	if i <= start {
		return start
	}
	if i >= end {
		return end
	}
	_, n := utf8.DecodeLastRuneInString(text.Slice(max(start, i-utf8.UTFMax), i))
	left, _ := st.Rect(i - n)
	right, _ := st.Rect(i)
	if right.Y > left.Y || p.X-left.X < right.X-p.X {
		return i - n
	}
	return i
}

const (
	maxSelectionHighlightBytes = 200
	maxSelectionHighlightLine  = 256 << 10
	maxSelectionHighlights     = 512
	selectionHighlightPadLines = 16
)

// selectionHighlights returns non-overlapping case-insensitive substring
// occurrences of a single-line selection within the visible line window,
// excluding the selected range itself (matching Zed's selection_highlight).
func selectionHighlights(text editor.Snapshot, sel editor.Selection, nsel, first, last int, color style.Color) []editor.TextBackground {
	if nsel != 1 || color.A == 0 || text.Len() == 0 {
		return nil
	}
	a, z := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	if a >= z || z-a > maxSelectionHighlightBytes {
		return nil
	}
	selLine := text.LineOf(a)
	if text.LineOf(z) != selLine {
		return nil
	}
	query := text.Slice(a, z)
	if strings.TrimSpace(query) == "" {
		return nil
	}
	m, err := newMatcher(query, false, false, false)
	if err != nil {
		return nil
	}
	n := text.LineCount()
	lo := max(0, first-selectionHighlightPadLines)
	hi := min(n-1, last+selectionHighlightPadLines)
	var marks []editor.TextBackground
	appendMatches := func(base int, s string) {
		rem := maxSelectionHighlights - len(marks)
		if rem <= 0 || len(s) == 0 {
			return
		}
		for _, sub := range m.find(s, rem) {
			marks = append(marks, editor.TextBackground{Start: base + sub[0], End: base + sub[1], Color: color})
		}
	}
	for line := lo; line <= hi && len(marks) < maxSelectionHighlights; line++ {
		lineStart, lineEnd := text.LineStart(line), text.LineEnd(line)
		if lineEnd <= lineStart || lineEnd-lineStart > maxSelectionHighlightLine {
			continue
		}
		s := text.Slice(lineStart, lineEnd)
		if line == selLine {
			relA, relZ := a-lineStart, z-lineStart
			appendMatches(lineStart, s[:relA])
			appendMatches(z, s[relZ:])
		} else {
			appendMatches(lineStart, s)
		}
	}
	return marks
}

func (a *app) syncSelectionHighlights(d *doc, sel editor.Selection, nsel, first, last int, color style.Color) {
	if !d.plain() || d.results != nil || d.md != nil {
		return
	}
	marks := selectionHighlights(d.st.Buffer.Snapshot(), sel, nsel, first, last, color)
	if slices.Equal(d.st.TextBackgrounds, marks) {
		return
	}
	d.st.TextBackgrounds = marks
	d.st.Refresh()
}
