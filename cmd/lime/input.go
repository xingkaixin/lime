package main

import (
	"cmp"
	"runtime"
	"slices"
	"sort"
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
		case editor.InputPointerUp:
			d.columns = nil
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

func (d *doc) startColumns(p ui.Point) {
	st := d.st
	drag := &columnDrag{line: lineAt(st, float64(p.Y)), x: p.X + st.ScrollX(), to: p}
	// OffsetAt allows half a digit past the line end. Keep that tolerance offscreen.
	font := style.Of(style.Font(cmp.Or(st.Font.Family, "monospace")), style.FontSize(st.Font.Size))
	drag.halfCell = ui.ShapeText("0", font, 0).Width / 2
	d.columns = drag
	drag.selectColumns(st)
	el := d.editorEl
	sx, sy := st.ScrollX(), st.ScrollY()
	ui.OnFrame(func(f ui.Frame) bool {
		if d.columns != drag {
			return false
		}
		if !el.Valid() {
			d.columns = nil
			return false
		}
		// Match MyGo's drag speed of a quarter of the overshoot per 60 Hz frame.
		step := func(v, lo, hi float32) float32 {
			over := v - min(hi, max(lo, v))
			return min(300, max(-300, over)) * 15 * float32(f.Delta.Seconds())
		}
		if dx := step(drag.to.X, st.TextX(), d.textRight()); dx != 0 && !st.SoftWrap {
			st.SetScrollX(st.ScrollX() + dx)
		}
		if dy := step(drag.to.Y, 0, float32(st.ViewportHeight())); dy != 0 {
			st.SetScrollY(st.ScrollY() + float64(dy))
		}
		if sx != st.ScrollX() || sy != st.ScrollY() {
			sx, sy = st.ScrollX(), st.ScrollY()
			drag.selectColumns(st)
		}
		return true
	})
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
