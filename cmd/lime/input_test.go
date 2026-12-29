package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestZedDoubleClickWordSelection(t *testing.T) {
	const line = `uv run firmlens compare "上海最闻" "上海最闻科技有限公司"`
	a := newApp("")
	a.set.WordWrap = false
	a.add("", line+"\n第一段，第二段。中文abc123\n\n")
	tt := ui.NewTester(a.view, 900, 400)
	d := a.current()
	st := d.st
	box := d.editorEl.Bounds()
	point := func(off int) ui.Point {
		r, ok := st.Rect(off)
		if !ok {
			t.Fatalf("Rect(%d) not visible", off)
		}
		return ui.Point{X: box.X + r.X + 2, Y: box.Y + r.Y + r.H/2}
	}
	dblPress := func(p ui.Point) {
		tt.PressButton(p, 0, 1)
		tt.ReleaseButton(p, 0)
		tt.PressButton(p, 0, 2)
	}
	dblClick := func(off int) string {
		p := point(off)
		dblPress(p)
		tt.ReleaseButton(p, 0)
		return st.SelectedText()
	}

	firstCN := strings.Index(line, "上海最闻")
	secondCN := strings.Index(line, "上海最闻科技有限公司")
	if got := dblClick(firstCN); got != "上海最闻" {
		t.Fatalf("double-click start of 上海最闻: got %q, want %q", got, "上海最闻")
	}
	if got := dblClick(firstCN + len("上海")); got != "上海最闻" {
		t.Fatalf("double-click middle of 上海最闻: got %q, want %q", got, "上海最闻")
	}
	if got := dblClick(secondCN + len("上海最闻")); got != "上海最闻科技有限公司" {
		t.Fatalf("double-click inside 上海最闻科技有限公司: got %q, want %q", got, "上海最闻科技有限公司")
	}
	if got := dblClick(strings.Index(line, "firmlens") + 2); got != "firmlens" {
		t.Fatalf("double-click ASCII word: got %q, want %q", got, "firmlens")
	}

	line2Start := len(line) + 1
	text := st.Buffer.String()
	if got := dblClick(strings.Index(text, "第一段") + len("第")); got != "第一段" {
		t.Fatalf("double-click before Chinese comma: got %q, want %q", got, "第一段")
	}
	if got := dblClick(strings.Index(text, "第二段") + len("第")); got != "第二段" {
		t.Fatalf("double-click between Chinese punctuation: got %q, want %q", got, "第二段")
	}
	if got := dblClick(strings.Index(text, "中文abc123") + len("中")); got != "中文abc123" {
		t.Fatalf("double-click mixed CJK+ASCII: got %q, want %q", got, "中文abc123")
	}

	// Double-click and drag extends selection word by word in both directions.
	p1 := point(firstCN + len("上"))
	p2 := point(secondCN + len("上"))
	dblPress(p1)
	tt.MoveTo(p2)
	tt.ReleaseButton(p2, 0)
	if got, want := st.SelectedText(), `上海最闻" "上海最闻科技有限公司`; got != want {
		t.Fatalf("double-click drag right: got %q, want %q", got, want)
	}

	pLeft := point(strings.Index(line, "compare") + 2)
	dblPress(p1)
	tt.MoveTo(pLeft)
	tt.ReleaseButton(pLeft, 0)
	if got, want := st.SelectedText(), `compare "上海最闻`; got != want {
		t.Fatalf("double-click drag left: got %q, want %q", got, want)
	}

	// Shift+double-click extends from current selection to the clicked word.
	st.Select(firstCN, firstCN+len("上海最闻"))
	tt.HoldModifiers(ui.Shift)
	dblPress(p2)
	tt.ReleaseButton(p2, 0)
	tt.HoldModifiers(0)
	if got, want := st.SelectedText(), `上海最闻" "上海最闻科技有限公司`; got != want {
		t.Fatalf("Shift+double-click: got %q, want %q", got, want)
	}

	// Cmd+double-click adds a second word selection.
	st.Select(firstCN, firstCN+len("上海最闻"))
	tt.HoldModifiers(ui.Cmd)
	dblPress(p2)
	tt.ReleaseButton(p2, 0)
	tt.HoldModifiers(0)
	sels := st.Selections()
	if len(sels) != 2 {
		t.Fatalf("Cmd+double-click selections = %v, want 2", sels)
	}
	if got := st.Buffer.Slice(sels[1].Anchor, sels[1].Head); got != "上海最闻科技有限公司" {
		t.Fatalf("Cmd+double-click second selection = %q", got)
	}

	// Triple-click falls through to MyGo and selects the full line.
	dblPress(p1)
	tt.ReleaseButton(p1, 0)
	tt.PressButton(p1, 0, 3)
	tt.ReleaseButton(p1, 0)
	if got, want := st.SelectedText(), line+"\n"; got != want {
		t.Fatalf("triple-click: got %q, want %q", got, want)
	}

	// Empty line double-click keeps an empty caret without panicking.
	emptyOff := line2Start + len("第一段，第二段。中文abc123\n")
	if got := dblClick(emptyOff); got != "" {
		t.Fatalf("double-click empty line: got %q, want empty", got)
	}

	// Language WordChars (CSS hyphen) stay part of a double-clicked word.
	a.add("style.css", "background-color: red;\n")
	tt.Frame()
	cssDoc := a.current()
	cssBox := cssDoc.editorEl.Bounds()
	r, ok := cssDoc.st.Rect(len("background-co"))
	if !ok {
		t.Fatalf("CSS Rect not visible; box=%+v", cssBox)
	}
	cp := ui.Point{X: cssBox.X + r.X + 2, Y: cssBox.Y + r.Y + r.H/2}
	dblPress(cp)
	tt.ReleaseButton(cp, 0)
	if got := cssDoc.st.SelectedText(); got != "background-color" {
		t.Fatalf("CSS double-click: got %q, want %q", got, "background-color")
	}

	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "input.go") {
			t.Fatalf("untracked signal read in input.go: %s", loc)
		}
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Fatalf("static effects: %v", s)
	}
}

func TestSelectionOccurrenceHighlight(t *testing.T) {
	const line = `uv run firmlens compare "上海最闻" "上海最闻科技有限公司"`
	a := newApp("")
	a.set.WordWrap = false
	a.add("", line+"\nCOMPARE aaaaa\n")
	tt := ui.NewTester(a.view, 900, 400)
	d := a.current()
	st := d.st

	if st.Theme.Occurrence != style.Transparent {
		t.Fatalf("plain editor Theme.Occurrence = %v, want Transparent", st.Theme.Occurrence)
	}
	if a.scheme.editorTheme().Occurrence.A == 0 {
		t.Fatal("default editorTheme().Occurrence should remain visible for non-plain views")
	}

	highlights := func() []string {
		var out []string
		for _, bg := range st.TextBackgrounds {
			out = append(out, st.Buffer.Slice(bg.Start, bg.End))
		}
		return out
	}

	// Manual substring selection of "最闻" highlights "最闻" inside "上海最闻科技有限公司",
	// excluding the active selection itself.
	firstZW := strings.Index(line, "最闻")
	secondZW := strings.LastIndex(line, "最闻")
	st.Select(firstZW, firstZW+len("最闻"))
	tt.Frame()
	if len(st.TextBackgrounds) != 1 || st.TextBackgrounds[0].Start != secondZW || st.TextBackgrounds[0].End != secondZW+len("最闻") {
		t.Fatalf("highlights for 最闻 = %+v (%v), want single match at [%d,%d]", st.TextBackgrounds, highlights(), secondZW, secondZW+len("最闻"))
	}

	// Double-clicking "上海最闻" selects the full Chinese run and highlights "上海最闻"
	// inside "上海最闻科技有限公司".
	box := d.editorEl.Bounds()
	firstSH := strings.Index(line, "上海最闻")
	secondSH := strings.Index(line, "上海最闻科技有限公司")
	r, _ := st.Rect(firstSH + len("上"))
	p := ui.Point{X: box.X + r.X + 2, Y: box.Y + r.Y + r.H/2}
	tt.PressButton(p, 0, 1)
	tt.ReleaseButton(p, 0)
	tt.PressButton(p, 0, 2)
	tt.ReleaseButton(p, 0)
	tt.Frame()
	if got := st.SelectedText(); got != "上海最闻" {
		t.Fatalf("double-click selected %q, want %q", got, "上海最闻")
	}
	if len(st.TextBackgrounds) != 1 || st.TextBackgrounds[0].Start != secondSH || st.TextBackgrounds[0].End != secondSH+len("上海最闻") {
		t.Fatalf("highlights after double-click 上海最闻 = %+v (%v), want [%d,%d]", st.TextBackgrounds, highlights(), secondSH, secondSH+len("上海最闻"))
	}

	// Case-insensitive match like Zed: selecting "compare" highlights "COMPARE".
	cmpOff := strings.Index(line, "compare")
	st.Select(cmpOff, cmpOff+len("compare"))
	tt.Frame()
	if got := highlights(); len(got) != 1 || got[0] != "COMPARE" {
		t.Fatalf("case-insensitive highlights = %v, want [COMPARE]", got)
	}

	// Same-line adjacent matches after selection: "aaaaa" selecting [1,3] highlights [3,5].
	aaBase := len(line) + 1 + len("COMPARE ")
	st.Select(aaBase+1, aaBase+3)
	tt.Frame()
	if len(st.TextBackgrounds) != 1 || st.TextBackgrounds[0].Start != aaBase+3 || st.TextBackgrounds[0].End != aaBase+5 {
		t.Fatalf("same-line suffix highlights = %+v, want [%d,%d]", st.TextBackgrounds, aaBase+3, aaBase+5)
	}

	// Cleared on empty selection, whitespace-only selection, multi-line selection, and multi-cursor.
	st.Select(0, 0)
	tt.Frame()
	if len(st.TextBackgrounds) != 0 {
		t.Fatalf("empty selection kept highlights: %+v", st.TextBackgrounds)
	}
	st.Select(2, 3) // space
	tt.Frame()
	if len(st.TextBackgrounds) != 0 {
		t.Fatalf("whitespace selection kept highlights: %+v", st.TextBackgrounds)
	}
	st.Select(0, len(line)+5) // multi-line
	tt.Frame()
	if len(st.TextBackgrounds) != 0 {
		t.Fatalf("multi-line selection kept highlights: %+v", st.TextBackgrounds)
	}
	st.SetSelections(
		editor.Selection{Anchor: firstSH, Head: firstSH + len("上海最闻")},
		editor.Selection{Anchor: secondSH, Head: secondSH + len("上海最闻")},
	)
	tt.Frame()
	if len(st.TextBackgrounds) != 0 {
		t.Fatalf("multi-cursor kept highlights: %+v", st.TextBackgrounds)
	}

	// Scrolling updates highlights for newly visible lines in a long file.
	var sb strings.Builder
	sb.WriteString("上海最闻\n")
	for range 249 {
		sb.WriteString("filler line\n")
	}
	sb.WriteString("前缀上海最闻后缀\n")
	a.add("", sb.String())
	tt.Frame()
	longDoc := a.current()
	longDoc.st.Select(0, len("上海最闻"))
	tt.Frame()
	if len(longDoc.st.TextBackgrounds) != 0 {
		t.Fatalf("offscreen line 250 should not be scanned yet: %+v", longDoc.st.TextBackgrounds)
	}
	longDoc.st.ScrollTo(240)
	tt.Frame()
	tt.Frame()
	if len(longDoc.st.TextBackgrounds) != 1 {
		t.Fatalf("scrolled to line 240: got %d highlights (%+v), want 1 on line 250", len(longDoc.st.TextBackgrounds), longDoc.st.TextBackgrounds)
	}
	if got := longDoc.st.Buffer.Slice(longDoc.st.TextBackgrounds[0].Start, longDoc.st.TextBackgrounds[0].End); got != "上海最闻" {
		t.Fatalf("scrolled highlight text = %q, want %q", got, "上海最闻")
	}

	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "input.go") {
			t.Fatalf("untracked signal read in input.go: %s", loc)
		}
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Fatalf("static effects: %v", s)
	}
}
