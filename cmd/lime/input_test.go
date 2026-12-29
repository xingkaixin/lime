package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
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
