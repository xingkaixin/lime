package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func editorInlays(st *editor.State) []editor.Inlay {
	v := reflect.ValueOf(st).Elem().FieldByName("ed").FieldByName("view").FieldByName("inlays")
	out := make([]editor.Inlay, v.Len())
	for i := range out {
		in := v.Index(i)
		out[i] = editor.Inlay{
			Offset:   int(in.FieldByName("at").Int()),
			Text:     in.FieldByName("text").String(),
			Trailing: in.FieldByName("kind").Int() == 3,
			Ellipsis: in.FieldByName("ellipsis").String(),
		}
	}
	return out
}

func TestBlame(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("one\ntwo\n")
	git("add", ".")
	git("commit", "-q", "-m", "first")
	write("one\ntwo\nthree\n")
	git("commit", "-q", "-am", "second")
	write("one\ntwo\nthree\nfour\n")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	d := a.current()
	subjects := func() string {
		t.Helper()
		tt.Frame()
		var s []string
		for i := range d.st.Buffer.LineCount() - 1 {
			switch bl := d.blame.lineOf(d, i); {
			case bl == nil:
				s = append(s, "")
			case bl.hash == uncommitted:
				s = append(s, "-")
			default:
				s = append(s, bl.subject)
			}
		}
		return strings.Join(s, ",")
	}
	if got := subjects(); got != "first,first,second,-" {
		t.Fatalf("blame: %q", got)
	}

	end := d.st.Buffer.Snapshot().LineEnd(2)
	d.st.Select(end, end)
	d.st.Refresh()
	tt.Frame()
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatal("the blame shows before the caret rests")
	}
	tt.Advance(blameDelay)
	tt.Frame()
	inlays := editorInlays(d.st)
	if !d.blame.inline || len(inlays) != 1 || inlays[0].Offset != end || !inlays[0].Trailing || inlays[0].Ellipsis != "…" || !strings.Contains(inlays[0].Text, "second") {
		t.Fatalf("inline blame inlay = %+v (inline=%v)", inlays, d.blame.inline)
	}
	tt.Key(0, ui.KeyLeft)
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("moving caret kept inline blame: %+v", editorInlays(d.st))
	}
	d.st.Select(end, end)
	d.st.Refresh()
	tt.Frame()
	tt.Advance(blameDelay)
	tt.Frame()
	if !d.blame.inline || len(editorInlays(d.st)) != 1 {
		t.Fatal("no blame shows after caret rests again")
	}
	beforeTab := d.st.Buffer.String()
	tt.Key(0, ui.KeyTab)
	if text := d.st.Buffer.String(); text == beforeTab || strings.Contains(text, "second") || d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("Tab: text=%q inline=%v inlays=%+v", text, d.blame.inline, editorInlays(d.st))
	}

	d.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "zero\n"})
	if got := subjects(); got != ",first,first,,-" {
		t.Fatalf("blame after edits: %q", got)
	}
	a.save(d)
	if got := subjects(); got != "-,first,first,-,-" {
		t.Fatalf("blame after saving: %q", got)
	}

	a.showPanel(noPanel)
	a.run("toggle_blame")
	tt.Frame()
	ed, _ := tt.Find("Code editor")
	tt.ClickAt(ui.Point{X: 10, Y: ed.Y + float32(d.st.LineTop(1)-d.st.ScrollY()) + 4})
	tt.Frame()
	if cur := a.current(); cur.commit == nil || cur.commit.subject != "first" || cur.commit.root != d.blame.root {
		t.Fatalf("the column opened %q", cur.name())
	}
}

func TestInlineBlameClearsOnEditBlurAndToggle(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "initial commit")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	d := a.current()

	showBlame := func() {
		t.Helper()
		tt.Frame()
		tt.Advance(blameDelay)
		tt.Frame()
		if !d.blame.inline || len(editorInlays(d.st)) != 1 {
			t.Fatalf("expected inline blame inlay, inline=%v inlays=%+v", d.blame.inline, editorInlays(d.st))
		}
	}

	showBlame()

	d.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "x"})
	tt.Frame()
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("edit kept inline blame: inline=%v inlays=%+v", d.blame.inline, editorInlays(d.st))
	}

	end1 := d.st.Buffer.Snapshot().LineEnd(1)
	d.st.Select(end1, end1)
	d.st.Refresh()
	showBlame()
	a.run("show_panel find")
	tt.Frame()
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("opening find bar kept inline blame: inline=%v inlays=%+v", d.blame.inline, editorInlays(d.st))
	}
	tt.Key(0, ui.KeyEscape)
	showBlame()

	a.run("show_command_palette")
	tt.Frame()
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("opening command palette kept inline blame: inline=%v inlays=%+v", d.blame.inline, editorInlays(d.st))
	}
	tt.Key(0, ui.KeyEscape)
	a.focusGroup(0)
	showBlame()

	a.run("toggle_inline_blame")
	tt.Frame()
	if d.blame.inline || len(editorInlays(d.st)) != 0 {
		t.Fatalf("toggle off kept inline blame: inline=%v inlays=%+v", d.blame.inline, editorInlays(d.st))
	}
	a.run("toggle_inline_blame")
	showBlame()
}

func TestBlameFolds(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	commit := func(text, subject string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-q", "-m", subject)
	}
	commit("a\n\tb\n\tc\nd\n", "one")
	commit("a\n\tB\n\tC\nd\n", "two")
	commit("a\n\tB\n\tC\nD\n", "three")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	d := a.current()
	d.st.Fold(0)
	tt.Frame()
	tt.Frame()
	st := d.st
	var got []string
	d.blame.eachBlock(d, func(top float64, bl *blamed) {
		got = append(got, bl.subject)
		if at := d.blame.lineOf(d, lineAt(st, top-st.ScrollY()+1)); at != bl {
			t.Errorf("%q shows where a click opens %v", bl.subject, at)
		}
	})
	if strings.Join(got, ",") != "one,three" {
		t.Fatalf("blocks: %q, folded %v", got, st.Folded())
	}
}

func TestInlineBlameDefersDiffWhileTyping(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("one\ntwo\n")
	git("add", ".")
	git("commit", "-q", "-m", "first")
	write("one\ntwo\nthree\n")
	git("commit", "-q", "-am", "second")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	d := a.current()
	tt.Frame()
	if !d.blame.read || d.blame.shown {
		t.Fatalf("initial blame state: read=%v shown=%v", d.blame.read, d.blame.shown)
	}
	if d.blame.mapped || d.blame.diff != nil {
		t.Fatalf("expected deferred mapping before rest, mapped=%v diff=%v", d.blame.mapped, d.blame.diff != nil)
	}

	// Active typing spaced shorter than blameDelay must not build diff or map lines.
	for _, ch := range []string{"x", "y"} {
		d.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: ch})
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
		if d.blame.diff != nil || d.blame.mapped {
			t.Fatalf("typing %q eagerly mapped blame: mapped=%v diff=%v", ch, d.blame.mapped, d.blame.diff != nil)
		}
		if d.blame.inline || len(editorInlays(d.st)) != 0 {
			t.Fatalf("typing %q showed inline blame early", ch)
		}
	}

	// Moving caret to an unmodified line before resting still defers mapping.
	end2 := d.st.Buffer.Snapshot().LineEnd(2)
	d.st.Select(end2, end2)
	d.st.Refresh()
	tt.Frame()
	if d.blame.diff != nil || d.blame.mapped {
		t.Fatalf("moving caret eagerly mapped blame: mapped=%v diff=%v", d.blame.mapped, d.blame.diff != nil)
	}

	// Resting for blameDelay maps lines once and displays the right inline blame.
	tt.Advance(blameDelay)
	tt.Frame()
	inlays := editorInlays(d.st)
	if !d.blame.mapped || d.blame.diff == nil || !d.blame.inline || len(inlays) != 1 || !strings.Contains(inlays[0].Text, "second") {
		t.Fatalf("after rest: mapped=%v diff=%v inline=%v inlays=%+v", d.blame.mapped, d.blame.diff != nil, d.blame.inline, inlays)
	}

	// Subsequent edits defer re-mapping until the next rest.
	d.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "zero\n"})
	tt.Frame()
	if d.blame.inline || d.blame.now == d.st.Buffer.Version() {
		t.Fatalf("edit eagerly remapped blame: inline=%v now=%d ver=%d", d.blame.inline, d.blame.now, d.st.Buffer.Version())
	}

	// After resting on the shifted line 3 ("three"), inline blame updates accurately.
	end3 := d.st.Buffer.Snapshot().LineEnd(3)
	d.st.Select(end3, end3)
	d.st.Refresh()
	tt.Frame()
	tt.Advance(blameDelay)
	tt.Frame()
	inlays = editorInlays(d.st)
	if d.blame.now != d.st.Buffer.Version() || !d.blame.inline || len(inlays) != 1 || inlays[0].Offset != end3 || !strings.Contains(inlays[0].Text, "second") {
		t.Fatalf("after second rest: now=%d ver=%d inline=%v inlays=%+v", d.blame.now, d.st.Buffer.Version(), d.blame.inline, inlays)
	}
}

func TestToggleBlameMapsImmediatelyAndSkipsFolds(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	commitFile := func(text, subject string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-q", "-m", subject)
	}
	commitFile("a\n\tb\n\tc\nd\n", "one")
	commitFile("a\n\tB\n\tC\nd\n", "two")
	commitFile("a\n\tB\n\tC\nD\n", "three")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	d := a.current()

	a.run("toggle_blame")
	tt.Frame()
	if !d.blame.shown || !d.blame.mapped || d.blame.now != d.st.Buffer.Version() {
		t.Fatalf("toggle_blame did not map immediately: shown=%v mapped=%v now=%d ver=%d", d.blame.shown, d.blame.mapped, d.blame.now, d.st.Buffer.Version())
	}

	// Editing with Toggle Blame visible must map immediately without waiting for blameDelay.
	d.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "header\n"})
	tt.Frame()
	if !d.blame.mapped || d.blame.diff == nil || d.blame.now != d.st.Buffer.Version() {
		t.Fatalf("edit while shown did not map immediately: mapped=%v diff=%v now=%d ver=%d", d.blame.mapped, d.blame.diff != nil, d.blame.now, d.st.Buffer.Version())
	}

	// Folding indented block at line 1 ("a") hides lines 2-3 ("two") in eachBlock.
	d.st.Fold(1)
	tt.Frame()
	tt.Frame()
	st := d.st
	var got []string
	d.blame.eachBlock(d, func(top float64, bl *blamed) {
		got = append(got, bl.subject)
		if at := d.blame.lineOf(d, lineAt(st, top-st.ScrollY()+1)); at != bl {
			t.Errorf("%q shows where a click opens %v", bl.subject, at)
		}
	})
	if strings.Join(got, ",") != "one,three" {
		t.Fatalf("blocks after edit+fold: %q, folded %v", got, st.Folded())
	}
}

func newBlamedBenchApp(lineCount int, shown bool) (*app, *doc, *ui.Tester, string) {
	var sb strings.Builder
	sb.Grow(lineCount * 36)
	for i := range lineCount {
		fmt.Fprintf(&sb, "func line%05d() int { return %d }\n", i, i)
	}
	text := sb.String()
	a := newApp("")
	a.set.InlineBlame = true
	d := a.add("big.go", text)
	d.path = "/repo/big.go"
	d.base = "0123456789abcdef0123456789abcdef01234567"
	lines := make([]*blamed, lineCount)
	when := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	for i := range lineCount {
		if i%5 == 0 {
			hash := fmt.Sprintf("%040x", i/5+1)
			lines[i] = &blamed{
				commit: commit{
					hash:    hash,
					short:   hash[:7],
					author:  "Alice",
					when:    when,
					subject: "commit message",
				},
				path: "big.go",
			}
		} else {
			lines[i] = lines[i-1]
		}
	}
	d.blame = &blaming{
		shown: shown,
		root:  "/repo",
		lines: lines,
		saved: d.saved.Version(),
		read:  true,
		at:    -1,
	}
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	tt.Frame()
	return a, d, tt, text
}

func BenchmarkInlineBlameTyping20k(b *testing.B) {
	a, d, _, text := newBlamedBenchApp(20000, false)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		d.st.Buffer = editor.NewBuffer(text)
		d.saved = d.st.Buffer.Snapshot()
		d.blame.saved = d.saved.Version()
		d.blame.diff = nil
		d.blame.diffOf = 0
		d.blame.mapped = false
		d.blame.hunks = nil
		d.blame.at = -1
		d.blame.ver = 0
		d.blame.inline = false
		d.st.Select(0, 0)
		d.st.Refresh()
		b.StartTimer()

		for k := range 16 {
			d.st.Buffer.Edit(editor.Edit{Start: k, End: k, Text: "x"})
			a.syncBlame(d)
		}
	}
}

func BenchmarkBlameEachBlock(b *testing.B) {
	_, d, _, _ := newBlamedBenchApp(20000, true)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		count := 0
		d.blame.eachBlock(d, func(float64, *blamed) {
			count++
		})
		if count == 0 {
			b.Fatal("expected visible blame blocks")
		}
	}
}

func BenchmarkBlameColumnFrame(b *testing.B) {
	_, d, tt, _ := newBlamedBenchApp(20000, true)
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		i++
		d.st.SetScrollY(float64(i & 1))
		tt.Frame()
	}
}
