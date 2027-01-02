package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func makeMinifiedJS(targetBytes int) string {
	const unit = "function f(a,b){return a+b;}var alpha=123,beta=456,gamma=789;"
	n := max(1, (targetBytes+len(unit)-1)/len(unit))
	return strings.Repeat(unit, n)
}

func BenchmarkTyping10MBLine(b *testing.B) {
	a := newApp("")
	other := a.add("other.go", "alpha beta gamma delta epsilon\n")
	other.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	d := a.add("bundle.min.js", makeMinifiedJS(10<<20))
	d.st.Buffer.SetLanguage(editor.LanguageNamed("JavaScript"))
	_ = a.wordList(d)
	_ = a.otherWords(d)
	off := strings.Index(d.st.Buffer.Slice(0, 256), "alpha") + 3
	d.st.Select(off, off)
	ev := editor.InputEvent{Kind: editor.InputText, Text: "x"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.typing(d, ev)
	}
}

func BenchmarkSameWords500Cursors2MBLine(b *testing.B) {
	a := newApp("")
	line := strings.Repeat("alpha+beta+gamma+delta+", (2<<20)/len("alpha+beta+gamma+delta+"))
	d := a.add("big.js", line)
	d.st.Buffer.SetLanguage(editor.LanguageNamed("JavaScript"))
	sels := make([]editor.Selection, 0, 500)
	step := len("alpha+beta+gamma+delta+")
	for i := range 500 {
		off := i*step + len("alpha")
		sels = append(sels, editor.Selection{Anchor: off, Head: off})
	}
	d.st.SetSelections(sels...)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !sameWords(d.st, "alpha") {
			b.Fatal("expected sameWords to match")
		}
	}
}

func BenchmarkInCommentAt10MBLineCol10(b *testing.B) {
	buf := editor.NewBuffer("/* hi */ " + makeMinifiedJS(10<<20))
	buf.SetLanguage(editor.LanguageNamed("JavaScript"))
	var cache lexCache
	pos := editor.Pos{Line: 0, Col: 10}
	_ = inCommentAt(buf, pos, &cache)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if inCommentAt(buf, pos, &cache) {
			b.Fatal("expected col 10 outside comment")
		}
	}
}

func BenchmarkZedWordRange10MBLine(b *testing.B) {
	buf := editor.NewBuffer(makeMinifiedJS(10 << 20))
	snap := buf.Snapshot()
	off := snap.Len() / 2
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a, z := zedWordRange(snap, off, "")
		if a == z {
			b.Fatal("expected non-empty word range")
		}
	}
}

func BenchmarkCaseSpans500Cursors2MBLine(b *testing.B) {
	a := newApp("")
	unit := "alpha+beta+gamma+delta+"
	line := strings.Repeat(unit, (2<<20)/len(unit))
	d := a.add("big.js", line)
	sels := make([]editor.Selection, 0, 500)
	for i := range 500 {
		off := i*len(unit) + 2
		sels = append(sels, editor.Selection{Anchor: off, Head: off})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		d.st.SetSelections(sels...)
		b.StartTimer()
		caseSpans(d.st, false, func() {})
	}
}

func BenchmarkCachedSymbols10MBMinifiedJS(b *testing.B) {
	a := newApp("")
	d := a.add("bundle.min.js", makeMinifiedJS(10<<20))
	d.st.Buffer.SetLanguage(editor.LanguageNamed("JavaScript"))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		d.symbols = symCacheEntry{}
		_ = cachedSymbols(d)
	}
}

func BenchmarkGotoDefinitionWithMinifiedTabOpen(b *testing.B) {
	a := newApp("")
	minDoc := a.add("bundle.min.js", makeMinifiedJS(10<<20))
	minDoc.st.Buffer.SetLanguage(editor.LanguageNamed("JavaScript"))
	other := a.add("helper.go", "package p\n\nfunc remoteTarget() {}\n")
	other.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	d := a.add("main.go", "package p\n\nfunc main() {\n\tremoteTarget()\n}\n")
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	a.show(d)
	off := strings.Index(d.st.Buffer.String(), "remoteTarget")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		minDoc.symbols = symCacheEntry{}
		a.show(d)
		a.gotoDefinition(d, off)
	}
}

func BenchmarkTrimOneDirtyLine2MLines(b *testing.B) {
	a := newApp("")
	var sb strings.Builder
	sb.Grow(2_000_000 * 10)
	for range 1_000_000 {
		sb.WriteString("12345678\n")
	}
	dirtyOff := sb.Len() + 8
	sb.WriteString("12345678   \n")
	for range 999_999 {
		sb.WriteString("12345678\n")
	}
	d := a.add("two_million.txt", sb.String())
	d.st.Select(0, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		if d.st.Buffer.Slice(dirtyOff, dirtyOff+3) != "   " {
			d.st.Buffer.Edit(editor.Edit{Start: dirtyOff, End: dirtyOff, Text: "   "})
		}
		b.StartTimer()
		trimTrailingWhitespace(d.st)
	}
}

func BenchmarkDeleteBlankLines200k(b *testing.B) {
	text := strings.Repeat("code line\n\n", 100_000)
	a := newApp("")
	d := a.add("blanks.txt", text)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		d.st.Buffer.Reset(text)
		d.st.Select(0, 0)
		b.StartTimer()
		deleteBlankLines(d.st, false)
	}
}

func BenchmarkGuessIndent50MBMinified(b *testing.B) {
	buf := editor.NewBuffer(makeMinifiedJS(50 << 20))
	snap := buf.Snapshot()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = guessIndent(snap)
	}
}

func BenchmarkColumnDrag2000Lines(b *testing.B) {
	var sb strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&sb, "line_%04d := computeValue(alpha, beta, %d)\n", i, i)
	}
	a := newApp("")
	a.set.WordWrap = false
	d := a.add("cols.go", sb.String())
	tt := ui.NewTester(a.view, 900, 600)
	defer tt.Close()
	tt.Frame()
	st := d.st
	r0, ok := st.Rect(5)
	if !ok {
		b.Fatal("expected line 0 col 5 visible")
	}
	r1, ok := st.Rect(14)
	if !ok {
		b.Fatal("expected line 0 col 14 visible")
	}
	lastY := float32(st.LineTop(1999)-st.ScrollY()) + r0.H/2
	drag := &columnDrag{
		halfCell: (st.ColumnX(1) - st.ColumnX(0)) / 2,
		line:     0,
		x:        r0.X + st.ScrollX(),
		to:       ui.Point{X: r1.X, Y: lastY},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		drag.selectColumns(st)
	}
}

func BenchmarkComplete100kWords10Tabs(b *testing.B) {
	a := newApp("")
	docs := make([]*doc, 10)
	for t := range 10 {
		var sb strings.Builder
		for i := range 10_000 {
			fmt.Fprintf(&sb, "tab%dWord%05d ", t, i)
			if i%16 == 15 {
				sb.WriteByte('\n')
			}
		}
		fmt.Fprintf(&sb, "\ntab%dWor", t)
		d := a.add(fmt.Sprintf("tab%d.go", t), sb.String())
		d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
		docs[t] = d
		_ = a.wordList(d)
	}
	b.Run("SameTab", func(b *testing.B) {
		d := docs[0]
		off := d.st.Buffer.Len()
		d.st.Select(off, off)
		req := editor.CompletionRequest{Offset: off, Prefix: "tab0Wor", Version: d.st.Buffer.Version()}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			a.complete(d, req)
		}
	})
	b.Run("SwitchTab", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; b.Loop(); i++ {
			idx := i % len(docs)
			d := docs[idx]
			off := d.st.Buffer.Len()
			d.st.Select(off, off)
			req := editor.CompletionRequest{Offset: off, Prefix: fmt.Sprintf("tab%dWor", idx), Version: d.st.Buffer.Version()}
			a.complete(d, req)
		}
	})
	b.Run("ShortPrefix", func(b *testing.B) {
		d := docs[0]
		off := d.st.Buffer.Len()
		d.st.Select(off, off)
		req := editor.CompletionRequest{Offset: off, Prefix: "t", Version: d.st.Buffer.Version(), Explicit: true}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			a.complete(d, req)
		}
	})
	b.Run("EmptyPrefix", func(b *testing.B) {
		d := docs[0]
		off := d.st.Buffer.Len()
		d.st.Select(off, off)
		req := editor.CompletionRequest{Offset: off, Prefix: "", Version: d.st.Buffer.Version(), Explicit: true}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			a.complete(d, req)
		}
	})
}

func BenchmarkCloseOtherTabs300(b *testing.B) {
	dir := b.TempDir()
	paths := make([]string, 301)
	for i := range paths {
		p := filepath.Join(dir, fmt.Sprintf("f%03d.go", i))
		if err := os.WriteFile(p, []byte("package p\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		paths[i] = p
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		a := newApp("")
		for _, p := range paths {
			a.add(p, "package p\n")
		}
		keep := a.group().docs[0]
		b.StartTimer()
		a.closeOtherTabs(a.group(), keep)
	}
}

func BenchmarkFormatJSONSelectionOn10MBLine(b *testing.B) {
	a := newApp("")
	prefix := "    "
	obj := "{\"a\":1,\"b\":[2,3]}"
	text := prefix + obj + " " + strings.Repeat("x", 10<<20)
	d := a.add("big.json", text)
	d.st.Indent, d.st.TabSize = editor.IndentSpaces, 2
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		b.StopTimer()
		d.st.Select(len(prefix), len(prefix)+len(obj))
		b.StartTimer()
		a.formatJSON(d.st, false)
		b.StopTimer()
		d.st.Run(editor.Undo)
		b.StartTimer()
	}
}

func refZedWordRange(text editor.Snapshot, off int, extra string) (int, int) {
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

func TestPerfZedWordRangeParity(t *testing.T) {
	for _, extra := range []string{"", "-", "$!?"} {
		for c := byte(0); c < utf8.RuneSelf; c++ {
			if got, want := zedASCIIClass(c, extra), zedCharClass(rune(c), extra); got != want {
				t.Fatalf("zedASCIIClass(%q, %q) = %v, want %v", c, extra, got, want)
			}
		}
	}

	longCJK := strings.Repeat("最闻科技", 40) // 480 bytes > 256B window
	longASCII := strings.Repeat("alpha123_", 40)
	longSpaces := strings.Repeat(" \t\u00a0", 100)
	doc := strings.Join([]string{
		"",
		"uv run firmlens compare \"上海最闻\" \"上海最闻科技有限公司\"",
		"background-color: red; /* 注释，标点！ */",
		"pre " + longCJK + " post",
		"pre " + longASCII + " post",
		"a" + longSpaces + "b",
		"emoji🚀🔥🚀word🎉end",
		"日本語カタカナひらがなabc123---+++",
	}, "\n")
	snap := editor.NewBuffer(doc).Snapshot()
	for _, extra := range []string{"", "-"} {
		for off := 0; off <= snap.Len(); off++ {
			ga, gz := zedWordRange(snap, off, extra)
			wa, wz := refZedWordRange(snap, off, extra)
			if ga != wa || gz != wz {
				t.Fatalf("extra=%q off=%d: got (%d,%d), want (%d,%d)", extra, off, ga, gz, wa, wz)
			}
		}
	}
	if ga, gz := zedWordRange(editor.NewBuffer("").Snapshot(), 0, ""); ga != 0 || gz != 0 {
		t.Fatalf("empty buffer: got (%d,%d), want (0,0)", ga, gz)
	}
}

func refFuzzyScore(text, query string) (int, bool) {
	if query == "" {
		return 0, true
	}
	score := 0
	ti := 0
	prevMatch := -2
	tr := []rune(text)
	for _, q := range query {
		ql := unicode.ToLower(q)
		found := false
		for ti < len(tr) {
			c := tr[ti]
			if unicode.ToLower(c) == ql {
				pts := 1
				switch {
				case ti == 0:
					pts += 8
				case ti == prevMatch+1:
					pts += 5
				case !(tr[ti-1] == '_' || unicode.IsLetter(tr[ti-1]) || unicode.IsDigit(tr[ti-1])) || unicode.IsUpper(c) && unicode.IsLower(tr[ti-1]):
					pts += 4
				}
				if c == q {
					pts++
				}
				score += pts*16 - ti
				prevMatch = ti
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return 0, false
		}
	}
	score -= len(tr) - utf8.RuneCountInString(query)
	return score, true
}

func TestPerfCompletionScoreAndTruncation(t *testing.T) {
	words := []string{
		"alpha", "AlphaBeta", "alpha_beta", "font-size", "getHTTPResponse",
		"Über", "über_foo", "abc日本語", "日本語abc", "Kelvin", "caféLatte", "x",
	}
	queries := []string{"", "a", "ab", "AB", "fs", "ghr", "üb", "abc", "k", "K", "cl", "zz"}
	for _, w := range words {
		for _, q := range queries {
			gs, gok := completionScore(w, q)
			ws, wok := refFuzzyScore(w, q)
			if gok != wok || gs != ws {
				t.Fatalf("completionScore(%q, %q) = (%d,%v), want (%d,%v)", w, q, gs, gok, ws, wok)
			}
			// Verify wordCharMask / prefixCharMask never drops a real match.
			if wok {
				wm := wordCharMask(w)
				pm := prefixCharMask(q)
				if pm != 0 && wm&maskNonASCII == 0 && wm&pm != pm {
					t.Fatalf("mask false negative for word=%q query=%q (wm=%x pm=%x)", w, q, wm, pm)
				}
			}
		}
	}

	// Verify truncated completion list re-queries on next typed character so
	// a word outside the top-256 for "f" still completes on "fo" -> "foobar_target".
	a := newApp("")
	var sb strings.Builder
	for i := range 400 {
		fmt.Fprintf(&sb, "f%03d ", i)
	}
	sb.WriteString("foobar_target\n")
	a.add("other.go", sb.String()).st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	d := a.add("cur.go", "package p\n")
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	d.st.Select(d.st.Buffer.Len(), d.st.Buffer.Len())
	tt := ui.NewTester(a.view, 800, 500)
	defer tt.Close()
	for _, r := range "fooba" {
		tt.Type(string(r))
	}
	tt.Key(0, ui.KeyEnter)
	if got := d.st.Buffer.String(); !strings.HasSuffix(got, "foobar_target") {
		t.Fatalf("truncated narrowing failed: got %q, want suffix foobar_target", got)
	}

	// Verify sameWords with Unicode, CSS WordChars, multi-cursor, and mismatched prefix.
	cssDoc := a.add("s.css", "font-size font-size café café xfont-size")
	cssDoc.st.Buffer.SetLanguage(editor.LanguageNamed("CSS"))
	cssDoc.st.SetSelections(
		editor.Selection{Anchor: len("font-size"), Head: len("font-size")},
		editor.Selection{Anchor: len("font-size font-size"), Head: len("font-size font-size")},
	)
	if !sameWords(cssDoc.st, "font-size") {
		t.Fatal("sameWords failed on matching CSS hyphenated words")
	}
	cssDoc.st.SetSelections(
		editor.Selection{Anchor: len("font-size"), Head: len("font-size")},
		editor.Selection{Anchor: cssDoc.st.Buffer.Len(), Head: cssDoc.st.Buffer.Len()},
	)
	if sameWords(cssDoc.st, "font-size") {
		t.Fatal("sameWords matched partial suffix of xfont-size")
	}
	c1 := strings.Index(cssDoc.st.Buffer.String(), "café") + len("café")
	c2 := strings.LastIndex(cssDoc.st.Buffer.String(), "café") + len("café")
	cssDoc.st.SetSelections(editor.Selection{Anchor: c1, Head: c1}, editor.Selection{Anchor: c2, Head: c2})
	if !sameWords(cssDoc.st, "café") {
		t.Fatal("sameWords failed on multi-byte Unicode word")
	}
	if sameWords(cssDoc.st, "not a word") {
		t.Fatal("sameWords matched prefix containing spaces")
	}
}

func TestPerfInCommentAtLongLine(t *testing.T) {
	long := strings.Repeat("a", maxTokenizeLine+500)
	b := editor.NewBuffer("/* comment */\n/* open\n" + long + "\nstill */ code\n")
	b.SetLanguage(editor.LanguageNamed("Go"))
	var cache lexCache
	if !inCommentAt(b, editor.Pos{Line: 0, Col: 5}, &cache) {
		t.Fatal("expected col 5 on line 0 inside comment")
	}
	if inCommentAt(b, editor.Pos{Line: 2, Col: maxTokenizeLine + 10}, &cache) {
		t.Fatal("expected col > maxTokenizeLine to return false")
	}
	// Skipped long line must preserve block comment state for line 3.
	if !inCommentAt(b, editor.Pos{Line: 3, Col: 3}, &cache) {
		t.Fatal("expected line 3 before */ to stay inside comment after skipped long line")
	}
	if inCommentAt(b, editor.Pos{Line: 3, Col: 10}, &cache) {
		t.Fatal("expected line 3 after */ to be outside comment")
	}
}

func TestPerfSymbolsMinifiedAndGoGroups(t *testing.T) {
	// Long minified line skipped while preserving symbols before/after and comment state.
	longLine := "function hiddenByLength(){}" + strings.Repeat("x", maxTokenizeLine+100)
	jsSrc := "function before() {}\n/* start\n" + longLine + "\nfunction inComment() {} */\nfunction after() {}\n"
	jsLang := editor.LanguageNamed("JavaScript")
	a := newApp("")
	dJS := a.add("mix.js", jsSrc)
	dJS.st.Buffer.SetLanguage(jsLang)
	gotSnap := cachedSymbols(dJS)
	gotStr := symbols(jsLang, jsSrc)
	if !slices.Equal(gotSnap, gotStr) {
		t.Fatalf("JS symbolsSnapshot=%v != symbols=%v", gotSnap, gotStr)
	}
	wantJS := []string{"before", "after"}
	var namesJS []string
	for _, s := range gotSnap {
		namesJS = append(namesJS, s.name)
	}
	if !slices.Equal(namesJS, wantJS) {
		t.Fatalf("JS symbols = %v, want %v", namesJS, wantJS)
	}

	// Go group edge cases: single-line, multi-line with code after ')', comment
	// ending right before ')', comment opening after ')', and >4KB const block.
	var bigConst strings.Builder
	bigConst.WriteString("package p\n\ntype ( Single int ) /* open\nfunc FakeInComment() {}\n*/\nfunc AfterSingle() {}\n\n")
	bigConst.WriteString("type (\n\tA int /* block\n\tclose */ ) func SameLineAfterGroup() {}\n\n")
	bigConst.WriteString("const (\n")
	for i := range 300 {
		fmt.Fprintf(&bigConst, "\tBigConst%03d = %d // padding padding padding\n", i, i)
	}
	bigConst.WriteString(")\n\nfunc AfterBigConst() {}\n")
	goSrc := bigConst.String()
	goLang := editor.LanguageNamed("Go")
	dGo := a.add("groups.go", goSrc)
	dGo.st.Buffer.SetLanguage(goLang)
	goSnap := cachedSymbols(dGo)
	goStr := symbols(goLang, goSrc)
	if !slices.Equal(goSnap, goStr) {
		t.Fatalf("Go symbolsSnapshot (%d) != symbols (%d)", len(goSnap), len(goStr))
	}
	wantPresent := []string{"Single", "AfterSingle", "A", "SameLineAfterGroup", "BigConst000", "BigConst299", "AfterBigConst"}
	for _, name := range wantPresent {
		if !slices.ContainsFunc(goSnap, func(s symbol) bool { return s.name == name }) {
			t.Fatalf("missing expected Go symbol %q", name)
		}
	}
	if slices.ContainsFunc(goSnap, func(s symbol) bool { return s.name == "FakeInComment" }) {
		t.Fatal("unexpected symbol FakeInComment from inside block comment")
	}
}

func TestPerfTrimTrailingWhitespaceParity(t *testing.T) {
	chunkPrefix := strings.Repeat("x", 4094)
	cases := []struct {
		name string
		text string
		sels []editor.Selection
	}{
		{"empty", "", []editor.Selection{{Anchor: 0, Head: 0}}},
		{"clean", "alpha\nbeta\n", []editor.Selection{{Anchor: 3, Head: 3}}},
		{"spaces and tabs", "a  \nb\t\t\n   \nc \t", []editor.Selection{{Anchor: 0, Head: 0}}},
		{"caret at end of dirty line", "hello   \nworld\n", []editor.Selection{{Anchor: 8, Head: 8}}},
		{"caret inside trailing ws", "hello   \nworld\n", []editor.Selection{{Anchor: 6, Head: 6}}},
		{"caret before trailing ws", "hello   \nworld\n", []editor.Selection{{Anchor: 5, Head: 5}}},
		{"selection ending at dirty eof", "a\nb c\t", []editor.Selection{{Anchor: 6, Head: 0}}},
		{"selection before trailing ws", "hello   \nworld\n", []editor.Selection{{Anchor: 0, Head: 5}}},
		{"chunk boundary spaces", chunkPrefix + "  \t\nnext  \n", []editor.Selection{{Anchor: 10, Head: 10}}},
		{"crlf endings", "one  \r\ntwo\t\r\nthree ", []editor.Selection{{Anchor: 0, Head: 0}}},
		{"multi-cursor mixed", "a  \nb  \nc  \n", []editor.Selection{{Anchor: 3, Head: 3}, {Anchor: 7, Head: 7}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a1, a2 := newApp(""), newApp("")
			st1 := a1.add("a.txt", tc.text).st
			st2 := a2.add("b.txt", tc.text).st
			st1.SetSelections(tc.sels...)
			st2.SetSelections(tc.sels...)
			trimTrailingWhitespace(st1)
			st2.Run(editor.TrimTrailingWhitespace)
			if st1.Buffer.String() != st2.Buffer.String() {
				t.Fatalf("text mismatch: got %q, want %q", st1.Buffer.String(), st2.Buffer.String())
			}
			if !slices.Equal(st1.Selections(), st2.Selections()) {
				t.Fatalf("selections after trim: got %v, want %v", st1.Selections(), st2.Selections())
			}
			if st1.Buffer.LineEnding() != st2.Buffer.LineEnding() {
				t.Fatalf("line ending mismatch: got %q, want %q", st1.Buffer.LineEnding(), st2.Buffer.LineEnding())
			}
			st1.Run(editor.Undo)
			st2.Run(editor.Undo)
			if st1.Buffer.String() != st2.Buffer.String() {
				t.Fatalf("text after undo: got %q, want %q", st1.Buffer.String(), st2.Buffer.String())
			}
			if !slices.Equal(st1.Selections(), st2.Selections()) {
				t.Fatalf("selections after undo: got %v, want %v", st1.Selections(), st2.Selections())
			}
		})
	}
	// ReadOnly must not edit.
	a := newApp("")
	st := a.add("ro.txt", "abc   \n").st
	st.ReadOnly = true
	trimTrailingWhitespace(st)
	if got := st.Buffer.String(); got != "abc   \n" {
		t.Fatalf("ReadOnly buffer modified: %q", got)
	}
}

func refDeleteBlankLines(st *editor.State, surplus bool) {
	t := st.Buffer.Snapshot()
	type span struct{ from, to int }
	var spans []span
	sels := st.Selections()
	if len(sels) == 1 && sels[0].Anchor == sels[0].Head {
		spans = []span{{0, t.LineCount() - 1}}
	} else {
		for _, s := range sels {
			a, z := min(s.Anchor, s.Head), max(s.Anchor, s.Head)
			sp := span{t.LineOf(a), t.LineOf(z)}
			if sp.to > sp.from && z == t.LineStart(sp.to) {
				sp.to--
			}
			if n := len(spans); n > 0 && sp.from <= spans[n-1].to {
				spans[n-1].to = max(spans[n-1].to, sp.to)
				continue
			}
			spans = append(spans, sp)
		}
	}
	last := t.LineCount() - 1
	var edits []editor.Edit
	for _, sp := range spans {
		run := false
		for i := sp.from; i <= sp.to; i++ {
			blank := strings.TrimSpace(t.Line(i)) == ""
			keep := !blank || surplus && !run
			run = blank
			switch {
			case keep:
			case i < last:
				edits = append(edits, editor.Edit{Start: t.LineStart(i), End: t.LineStart(i + 1)})
			default:
				edits = append(edits, editor.Edit{Start: t.LineStart(i), End: t.LineEnd(i)})
			}
		}
	}
	st.Buffer.Edit(edits...)
}

func TestPerfDeleteBlankLinesParity(t *testing.T) {
	// Dense alternating blanks (>64 threshold), unicode whitespace across chunk
	// boundaries, mixed line endings, trailing spaces on last line, multi-sels.
	var dense strings.Builder
	for i := range 200 {
		fmt.Fprintf(&dense, "row_%03d\n\n  \t \n", i)
	}
	dense.WriteString("   ")
	denseText := dense.String()

	var mixed strings.Builder
	for i := range 120 {
		if i%2 == 0 {
			fmt.Fprintf(&mixed, "lf_%03d\n\n", i)
		} else {
			fmt.Fprintf(&mixed, "crlf_%03d\r\n\r\n", i)
		}
	}
	mixedText := mixed.String()

	// Place a 2-byte NBSP (\u00a0) right across a 4096-byte chunk boundary.
	var chunkNBSP strings.Builder
	chunkNBSP.WriteString(strings.Repeat("a\n\n", 1365)) // 4095 bytes
	chunkNBSP.WriteString("\u00a0\nkeep\n")
	chunkNBSPText := chunkNBSP.String()

	cases := []struct {
		name string
		text string
		sels []editor.Selection
	}{
		{"empty", "", []editor.Selection{{Anchor: 0, Head: 0}}},
		{"no blanks", "a\nb\nc\n", []editor.Selection{{Anchor: 2, Head: 2}}},
		{"all blanks", "\n  \n\t\n  ", []editor.Selection{{Anchor: 0, Head: 0}}},
		{"dense caret start", denseText, []editor.Selection{{Anchor: 0, Head: 0}}},
		{"dense caret mid kept", denseText, []editor.Selection{{Anchor: len(denseText) / 2, Head: len(denseText) / 2}}},
		{"dense caret on blank", denseText, []editor.Selection{{Anchor: strings.Index(denseText, "row_050") + len("row_050\n"), Head: strings.Index(denseText, "row_050") + len("row_050\n")}}},
		{"dense partial selection", denseText, []editor.Selection{{Anchor: 100, Head: len(denseText) - 100}}},
		{"dense multi-selection", denseText, []editor.Selection{{Anchor: 0, Head: 400}, {Anchor: 900, Head: 2200}}},
		{"mixed endings dense", mixedText, []editor.Selection{{Anchor: 0, Head: 0}}},
		{"unicode nbsp chunk boundary", chunkNBSPText, []editor.Selection{{Anchor: 0, Head: 0}}},
		{"unicode ideographic space", "a\n\u3000\u00a0\nb\n\u3000", []editor.Selection{{Anchor: 0, Head: 0}}},
	}
	for _, surplus := range []bool{false, true} {
		for _, tc := range cases {
			name := fmt.Sprintf("%s/surplus=%v", tc.name, surplus)
			t.Run(name, func(t *testing.T) {
				a1, a2 := newApp(""), newApp("")
				st1 := a1.add("a.txt", tc.text).st
				st2 := a2.add("b.txt", tc.text).st
				st1.SetSelections(tc.sels...)
				st2.SetSelections(tc.sels...)
				deleteBlankLines(st1, surplus)
				refDeleteBlankLines(st2, surplus)
				if st1.Buffer.String() != st2.Buffer.String() {
					t.Fatalf("text mismatch: len got=%d want=%d", st1.Buffer.Len(), st2.Buffer.Len())
				}
				if !slices.Equal(st1.Selections(), st2.Selections()) {
					t.Fatalf("selections mismatch: got %v, want %v", st1.Selections(), st2.Selections())
				}
				var w1, w2 strings.Builder
				_, _ = st1.Buffer.WriteTo(&w1)
				_, _ = st2.Buffer.WriteTo(&w2)
				if w1.String() != w2.String() {
					t.Fatalf("serialized line endings mismatch: len got=%d want=%d", w1.Len(), w2.Len())
				}
			})
		}
	}
}

func TestPerfGuessIndentMinifiedAndNormal(t *testing.T) {
	if size, style := guessIndent(editor.NewBuffer(makeMinifiedJS(1<<20)).Snapshot()); size != 0 || style != editor.IndentAuto {
		t.Fatalf("minified JS guessIndent = (%d, %v), want (0, IndentAuto)", size, style)
	}
	var sb strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&sb, "    func f%05d() {\n        return %d\n    }\n", i, i)
	}
	if size, style := guessIndent(editor.NewBuffer(sb.String()).Snapshot()); size != 4 || style != editor.IndentSpaces {
		t.Fatalf("large 4-space file guessIndent = (%d, %v), want (4, IndentSpaces)", size, style)
	}
}

func TestPerfCloseOtherTabsBatch(t *testing.T) {
	a := newApp("")
	for i := range 50 {
		a.add(fmt.Sprintf("/tmp/batch_%03d.go", i), "package p\n")
	}
	origLive := docWatchWindowLive
	t.Cleanup(func() { docWatchWindowLive = origLive })
	syncCalls := 0
	docWatchWindowLive = func(*app) bool {
		syncCalls++
		return false
	}
	keep := a.group().docs[10]
	a.closeOtherTabs(a.group(), keep)
	if a.l.closingTabs != nil {
		t.Fatal("closingTabs was not cleared after closeOtherTabs")
	}
	if len(a.group().docs) != 1 || a.group().docs[0] != keep {
		t.Fatalf("got %d docs, want only keep", len(a.group().docs))
	}
	if syncCalls != 1 {
		t.Fatalf("syncDocWatches invoked %d times for 49 closed tabs, want 1", syncCalls)
	}
}

func refSelectColumns(drag *columnDrag, st *editor.State) []editor.Selection {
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
	return sels
}

func TestPerfColumnDragParity(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("0123456789abcdefghij\n")
	sb.WriteString("short\n")
	sb.WriteString("\n")
	sb.WriteString("\tindented\twith\ttabs\n")
	sb.WriteString("中文混合abc123上海最闻\n")
	sb.WriteString("emoji 🚀🔥 test line\n")
	for i := range 120 {
		if i%15 == 0 {
			sb.WriteString("hi\n")
		} else {
			fmt.Fprintf(&sb, "line_%04d := computeValue(alpha, beta, %d)\n", i, i)
		}
	}
	content := sb.String()

	check := func(name string, wrap bool, foldLine int, scrollX float32, fromLine, toLine, col0, col1 int) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			a := newApp("")
			a.set.WordWrap = wrap
			d := a.add("cols.go", content)
			tt := ui.NewTester(a.view, 900, 500)
			defer tt.Close()
			tt.Frame()
			st := d.st
			if foldLine >= 0 {
				st.Fold(foldLine)
				tt.Frame()
			}
			if scrollX > 0 {
				st.SetScrollX(scrollX)
				tt.Frame()
			}
			cellW := st.ColumnX(1) - st.ColumnX(0)
			originX := st.ColumnX(0)
			x0 := originX + float32(col0)*cellW
			x1 := originX + float32(col1)*cellW
			toY := float32(st.LineTop(toLine)-st.ScrollY()) + 5
			drag := &columnDrag{
				halfCell: cellW / 2,
				line:     fromLine,
				x:        x0 + st.ScrollX(),
				to:       ui.Point{X: x1, Y: toY},
			}
			wantRaw := refSelectColumns(drag, st)
			st.SetSelections(wantRaw...)
			want := st.Selections()
			wantPrimary := st.Selection()

			st.Select(0, 0)
			drag.selectColumns(st)
			got := st.Selections()
			gotPrimary := st.Selection()
			if !slices.Equal(got, want) || gotPrimary != wantPrimary {
				t.Fatalf("column drag mismatch (%d vs %d sels, primary %v vs %v):\n got: %v\nwant: %v", len(got), len(want), gotPrimary, wantPrimary, got[:min(10, len(got))], want[:min(10, len(want))])
			}
		})
	}

	check("down_mixed_ascii_tabs_unicode_offscreen", false, -1, 0, 0, 120, 3, 12)
	check("up_reversed_columns", false, -1, 0, 100, 0, 14, 4)
	check("zero_width_caret_column", false, -1, 0, 0, 120, 8, 8)
	check("past_gutter_left", false, -1, 0, 0, 80, -3, 6)
	check("horizontal_scrolled", false, -1, 40, 0, 120, 10, 20)
	check("soft_wrap_fallback", true, -1, 0, 0, 40, 2, 10)
	check("folded_fallback", false, 3, 0, 0, 40, 2, 10)

	t.Run("subpixel_and_proportional_font", func(t *testing.T) {
		a := newApp("")
		a.set.WordWrap = false
		d := a.add("cols.go", content)
		tt := ui.NewTester(a.view, 900, 500)
		defer tt.Close()
		tt.Frame()
		st := d.st
		cellW := st.ColumnX(1) - st.ColumnX(0)
		originX := st.ColumnX(0)
		for _, frac := range []float32{0.1, 0.4, 0.6, 0.9} {
			x0 := originX + (3+frac)*cellW
			x1 := originX + (11+frac)*cellW
			toY := float32(st.LineTop(110)-st.ScrollY()) + 5
			drag := &columnDrag{halfCell: cellW / 2, line: 0, x: x0, to: ui.Point{X: x1, Y: toY}}
			wantRaw := refSelectColumns(drag, st)
			st.SetSelections(wantRaw...)
			want := st.Selections()
			st.Select(0, 0)
			drag.selectColumns(st)
			if !slices.Equal(st.Selections(), want) {
				t.Fatalf("frac=%v mismatch", frac)
			}
		}

		// Proportional font must detect non-monospace and fall back cleanly.
		aProp := newApp("")
		aProp.set.WordWrap = false
		aProp.set.ContentFont = "Helvetica"
		dProp := aProp.add("cols.go", content)
		ttProp := ui.NewTester(aProp.view, 900, 500)
		defer ttProp.Close()
		ttProp.Frame()
		stProp := dProp.st
		cellW = stProp.ColumnX(1) - stProp.ColumnX(0)
		originX = stProp.ColumnX(0)
		drag := &columnDrag{
			halfCell: cellW / 2,
			line:     0,
			x:        originX + 30,
			to:       ui.Point{X: originX + 90, Y: float32(stProp.LineTop(40)-stProp.ScrollY()) + 5},
		}
		wantRaw := refSelectColumns(drag, stProp)
		stProp.SetSelections(wantRaw...)
		want := stProp.Selections()
		stProp.Select(0, 0)
		drag.selectColumns(stProp)
		if drag.mono {
			t.Fatalf("Helvetica unexpectedly classified as monospace (font=%+v cellW=%v)", stProp.Font, cellW)
		}
		if !slices.Equal(stProp.Selections(), want) {
			t.Fatal("proportional font fallback mismatch")
		}
	})
}

func TestPerfCaseSpansAndFormatJSONLongLine(t *testing.T) {
	a := newApp("")
	// Case conversion on a long line with multi-cursors (ASCII + Unicode + punctuation).
	longTail := strings.Repeat("+filler", 50_000)
	d := a.add("long.css", "fooBar café-latte -> bazQux"+longTail)
	d.st.Buffer.SetLanguage(editor.LanguageNamed("CSS"))
	d.st.SetSelections(
		editor.Selection{Anchor: 2, Head: 2},
		editor.Selection{Anchor: len("fooBar c"), Head: len("fooBar c")},
		editor.Selection{Anchor: len("fooBar café-latte -"), Head: len("fooBar café-latte -")},
	)
	a.run("upper_case")
	if got := d.st.Buffer.Slice(0, len("FOOBAR CAFÉ-LATTE -> bazQux")); got != "FOOBAR CAFÉ-LATTE -> bazQux" {
		t.Fatalf("long-line upper_case got %q", got)
	}

	// formatJSON on an indented selection within a huge single line.
	prefix := "\t  "
	obj := "{\"k\":1}"
	jd := a.add("long.json", prefix+obj+" "+strings.Repeat("y", 200_000))
	jd.st.Indent, jd.st.TabSize = editor.IndentSpaces, 2
	jd.st.Select(len(prefix), len(prefix)+len(obj))
	a.formatJSON(jd.st, false)
	wantPrefix := prefix + "{\n" + prefix + "  \"k\": 1\n" + prefix + "} "
	if got := jd.st.Buffer.Slice(0, len(wantPrefix)); got != wantPrefix {
		t.Fatalf("formatJSON long line got %q, want %q", got, wantPrefix)
	}
}

