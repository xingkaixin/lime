package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type countingTokenizer struct {
	inner   editor.Tokenizer
	calls   int
	bytes   int
	maxSeen int
}

func (c *countingTokenizer) Tokenize(line string, state uint64, dst []editor.Token) ([]editor.Token, uint64) {
	c.calls++
	c.bytes += len(line)
	if len(line) > c.maxSeen {
		c.maxSeen = len(line)
	}
	return c.inner.Tokenize(line, state, dst)
}

func eagerTokenize(lines []string, lang *editor.Language) [][]editor.Token {
	want := make([][]editor.Token, len(lines))
	var state uint64
	for i, l := range lines {
		want[i], state = lang.Tokenizer.Tokenize(l, state, nil)
	}
	return want
}

func TestFileTextLazyTokenizeMatchesEager(t *testing.T) {
	src := strings.Join([]string{
		"package demo",
		"",
		"/* block comment start",
		"   still inside comment across gap",
		"   func notACodeToken() {}",
		"*/",
		"const raw = `multiline",
		"raw string line across gap",
		"return 42",
		"`",
		"func realCode(x int) int {",
		"\t/* open comment spanning to line 14",
		"\t   gap line inside comment",
		"\t   another comment line",
		"\t   close comment */ return x + 1",
		"}",
		"",
	}, "\r\n")

	ft := splitText(src, "demo.go")
	if ft.states != nil || ft.tokens != nil {
		t.Fatalf("splitText eagerly tokenized: states=%d tokens=%d", len(ft.states), len(ft.tokens))
	}
	if len(ft.lines) != 16 {
		t.Fatalf("line count = %d, want 16", len(ft.lines))
	}

	want := eagerTokenize(ft.lines, editor.LanguageFor("demo.go"))

	order := []int{14, 15, 8, 4, 1, 14, 8, 0}
	for _, idx := range order {
		got := ft.tokensFor(idx)
		if !slices.Equal(got, want[idx]) {
			t.Fatalf("line %d (%q):\n got %+v\nwant %+v", idx, ft.lines[idx], got, want[idx])
		}
	}
	if len(ft.tokens) != 6 {
		t.Fatalf("cached token lines = %d, want 6 (only requested lines)", len(ft.tokens))
	}

	for i := range ft.lines {
		got := ft.tokensFor(i)
		if !slices.Equal(got, want[i]) {
			t.Fatalf("full check line %d (%q):\n got %+v\nwant %+v", i, ft.lines[i], got, want[i])
		}
	}
}

func TestFileTextLongLineSkipped(t *testing.T) {
	goLang := editor.LanguageFor("demo.go")
	counter := &countingTokenizer{inner: goLang.Tokenizer}
	longLine := strings.Repeat("var x = 1; ", maxTokenizeLine/10+10)
	if len(longLine) <= maxTokenizeLine {
		t.Fatalf("test setup error: len(longLine)=%d <= %d", len(longLine), maxTokenizeLine)
	}

	ft := fileText{
		lines: []string{
			"package demo",
			"/* start comment",
			longLine,
			"still inside comment */",
			"func after() {}",
		},
		lang: &editor.Language{Name: "Go", Tokenizer: counter},
	}

	if got := ft.tokensFor(2); got != nil {
		t.Fatalf("long line tokens = %+v, want nil", got)
	}
	if counter.calls != 0 {
		t.Fatalf("long line invoked tokenizer %d times, want 0", counter.calls)
	}

	got3 := ft.tokensFor(3)
	if len(got3) == 0 || got3[0].Kind != editor.TokenComment {
		t.Fatalf("line after long line inside block comment: got %+v, want TokenComment", got3)
	}
	if counter.maxSeen > maxTokenizeLine {
		t.Fatalf("tokenizer saw line of %d bytes (> %d)", counter.maxSeen, maxTokenizeLine)
	}

	got4 := ft.tokensFor(4)
	if len(got4) == 0 || got4[0].Kind != editor.TokenKeyword {
		t.Fatalf("line 4 tokens = %+v, want leading TokenKeyword", got4)
	}

	st := benchCodeStyle()
	spans := st.spans(&ft, 3)
	if len(spans) != 1 || spans[0].Text != longLine {
		t.Fatalf("spans for long line: count=%d, text matches=%v", len(spans), len(spans) == 1 && spans[0].Text == longLine)
	}
}

func TestCommitViewBudgetedHighlight(t *testing.T) {
	const totalLines = 3000
	src := benchGoSource(totalLines)
	newSrc := strings.Replace(src, "fn02500", "fn02500Updated", 1)
	oldFT := splitText(src, "large.go")
	newFT := splitText(newSrc, "large.go")

	var hunks []editor.PatchHunk
	for _, ln := range []int{500, 1000, 1500, 2000, 2500} {
		hunks = append(hunks, editor.PatchHunk{
			OldStart: ln + 1, OldLines: 1,
			NewStart: ln + 1, NewLines: 1,
			Lines: []string{"-" + oldFT.lines[ln], "+" + newFT.lines[ln]},
		})
	}

	a := newApp("")
	cv := &commitView{
		commit: commit{hash: "abc1234", short: "abc1234", subject: "late hunks"},
		loaded: true,
		dirty:  true,
		files: []*commitFile{{
			change: change{status: 'M', path: "large.go"},
			old:    oldFT,
			new:    newFT,
			hunks:  hunks,
		}},
	}
	d := newDoc("", "")
	d.kind, d.commit = commitDoc, cv
	a.group().docs = append(a.group().docs, d)
	a.show(d)

	tt := ui.NewTester(a.view, 1000, 600)

	f := cv.files[0]
	// Budget is shared across both old/new and all hunks on screen in a single frame.
	if got := len(f.old.states) + len(f.new.states); got > commitHighlightLines+2 {
		t.Fatalf("initial frame advanced %d lines across old+new, want <= %d", got, commitHighlightLines+2)
	}
	if !f.new.pending && !f.old.pending {
		t.Fatal("expected deferred highlighting to be scheduled after initial frame")
	}

	// Unmounting the commit view clears pending state so another window can resume.
	other := a.add("other.go", "package other\n")
	a.show(other)
	tt.Frame()
	if f.old.pending || f.new.pending {
		t.Fatalf("pending not cleared on unmount: old=%v new=%v", f.old.pending, f.new.pending)
	}

	// Remount and verify highlighting completes across subsequent frames.
	a.show(d)
	tt.Frame()
	for range 24 {
		tt.Frame()
		if !f.old.pending && !f.new.pending && len(f.old.states) > 2500 && len(f.new.states) > 2500 {
			break
		}
	}
	if len(f.new.states) <= 2500 || len(f.old.states) <= 2500 {
		t.Fatalf("deferred highlighting did not reach line 2500: old=%d new=%d pending=(%v,%v)",
			len(f.old.states), len(f.new.states), f.old.pending, f.new.pending)
	}
	want := eagerTokenize(f.new.lines[:2501], editor.LanguageFor("large.go"))[2500]
	if got := f.new.tokens[2500]; !slices.Equal(got, want) {
		t.Fatalf("deferred tokens at line 2500:\n got %+v\nwant %+v", got, want)
	}
}

func TestCommitViewTargetLineByteBudget(t *testing.T) {
	const numLines = 20
	line := "var s = `" + strings.Repeat("a", 9000) + "`"
	lines := make([]string, numLines)
	hunkLines := make([]string, numLines)
	for i := range numLines {
		lines[i] = line
		hunkLines[i] = "+" + line
	}

	counter := &countingTokenizer{inner: editor.LanguageFor("wide.go").Tokenizer}
	lang := &editor.Language{Name: "Go", Tokenizer: counter}
	// Pre-populate states so every target line already has its start state.
	newFT := fileText{lines: lines, lang: lang, states: make([]uint64, numLines)}

	a := newApp("")
	cv := &commitView{
		commit:  commit{hash: "def5678", short: "def5678", subject: "wide lines"},
		loaded:  true,
		dirty:   true,
		unified: true,
		files: []*commitFile{{
			change: change{status: 'A', path: "wide.go"},
			new:    newFT,
			hunks: []editor.PatchHunk{{
				NewStart: 1, NewLines: numLines,
				Lines: hunkLines,
			}},
		}},
	}
	d := newDoc("", "")
	d.kind, d.commit = commitDoc, cv
	a.group().docs = append(a.group().docs, d)
	a.show(d)

	tt := ui.NewTester(a.view, 100000, 1000)

	f := cv.files[0]
	if counter.bytes > commitHighlightBytes {
		t.Fatalf("initial frame tokenized %d bytes across pre-stated target lines, want <= %d", counter.bytes, commitHighlightBytes)
	}
	if len(f.new.tokens) == 0 || len(f.new.tokens) >= numLines {
		t.Fatalf("initial frame cached %d/%d lines, want partial highlighting within budget", len(f.new.tokens), numLines)
	}
	if !f.new.pending {
		t.Fatal("expected remaining wide lines to be queued for subsequent frames")
	}

	for range 10 {
		tt.Frame()
		if !f.new.pending && len(f.new.tokens) == numLines {
			break
		}
	}
	if len(f.new.tokens) != numLines || f.new.pending {
		t.Fatalf("after subsequent frames: cached=%d/%d pending=%v", len(f.new.tokens), numLines, f.new.pending)
	}
}

func benchGoSource(lines int) string {
	var sb strings.Builder
	sb.Grow(lines * 64)
	sb.WriteString("package demo\n\nimport \"fmt\"\n\n")
	for i := 4; i < lines; i++ {
		fmt.Fprintf(&sb, "func fn%05d(x int, name string) string { return fmt.Sprintf(\"%%s=%%d\", name, x+%d) }\n", i, i)
	}
	return sb.String()
}

func benchCodeStyle() *codeStyle {
	a := newApp("")
	return &codeStyle{theme: a.scheme.editorTheme(), tab: "    "}
}

func BenchmarkCommitViewLoadAndRenderMultiFile(b *testing.B) {
	const numFiles = 20
	const linesPerFile = 2000
	oldSrc := benchGoSource(linesPerFile)
	newSrc := strings.Replace(oldSrc, "fn00020", "fn00020Updated", 1)
	st := benchCodeStyle()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		files := make([]commitFile, numFiles)
		for i := range numFiles {
			name := fmt.Sprintf("pkg/file_%02d.go", i)
			files[i].old = splitText(oldSrc, name)
			files[i].new = splitText(newSrc, name)
		}
		for line := 10; line < 40; line++ {
			_ = st.spans(&files[0].old, line)
			_ = st.spans(&files[0].new, line)
		}
	}
}

func BenchmarkCommitViewLoadAndRenderLargeFileSingleHunk(b *testing.B) {
	const totalLines = 10000
	oldSrc := benchGoSource(totalLines)
	newSrc := strings.Replace(oldSrc, "fn00055", "fn00055Updated", 1)
	st := benchCodeStyle()

	b.Run("TopHunk", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			oldFT := splitText(oldSrc, "large.go")
			newFT := splitText(newSrc, "large.go")
			for line := 50; line < 70; line++ {
				_ = st.spans(&oldFT, line)
				_ = st.spans(&newFT, line)
			}
		}
	})

	b.Run("MidHunk", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			oldFT := splitText(oldSrc, "large.go")
			newFT := splitText(newSrc, "large.go")
			for line := 5000; line < 5020; line++ {
				_ = st.spans(&oldFT, line)
				_ = st.spans(&newFT, line)
			}
		}
	})
}

func BenchmarkCommitViewMinifiedLine(b *testing.B) {
	minified := strings.Repeat("var a=1;function f(x){return x+1;}", 3000) + "\n"
	st := benchCodeStyle()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ft := splitText(minified, "bundle.min.js")
		_ = st.spans(&ft, 1)
	}
}
