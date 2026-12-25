package main

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func BenchmarkMatchFileIconNonASCII(b *testing.B) {
	paths := []string{
		"/Users/张伟/项目/src/main.go",
		"/Users/张伟/项目/src/组件.tsx",
		"/Users/张伟/项目/docs/设计文档.md",
		"/Users/张伟/项目/config/配置.yaml",
		"/Users/张伟/项目/data/报表.json",
		"/Users/张伟/项目/notes/会议纪要.unknown",
		"/Users/张伟/项目/scripts/部署.sh",
		"/Users/张伟/项目/Makefile",
		"/Users/张伟/项目/web/样式.css",
		"/Users/张伟/项目/pkg/模块_test.go",
	}
	matchFileIcon("/repo/warm.go")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		clear(fileIconRuleOf)
		for _, p := range paths {
			_ = matchFileIcon(p)
		}
	}
}

func BenchmarkStatusBarLongLineFrame(b *testing.B) {
	a := newApp("")
	longLine := strings.Repeat("abcdefghij", 10000) + "\n"
	d := a.add("minified.js", longLine)
	d.st.Select(50000, 50000)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

func BenchmarkSelectionStatusMultiCursor(b *testing.B) {
	a := newApp("")
	var sb strings.Builder
	for i := range 500 {
		fmt.Fprintf(&sb, "func item%04d() int { return %d }\n", i, i)
	}
	d := a.add("multi.go", sb.String())
	sels := make([]editor.Selection, 0, 500)
	off := 0
	for i := range 500 {
		line := d.st.Buffer.Line(i)
		sels = append(sels, editor.Selection{Anchor: off, Head: off + 13})
		off += len(line) + 1
	}
	d.st.SetSelections(sels...)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = d.selectionStatus(d.st, sels)
	}
}

func BenchmarkSelectionStatusAdjust(b *testing.B) {
	const row = "2026-10-06 00:11:05.210 INFO 文件索引已完成。目录中共找到 10320 个有效的文档。耗时七秒。 0123456789\n"
	const lines = 80000
	a := newApp("")
	a.set.InlineBlame = false
	text := strings.Repeat(row, lines)
	d := a.add("events.txt", text)
	end := len(text) - 6
	d.st.Select(0, end)
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	chars := utf8.RuneCountInString(text[:end])
	want := [...]string{formatSelectionStatus(chars, lines), formatSelectionStatus(chars+1, lines)}
	keys := [...]ui.Key{ui.KeyLeft, ui.KeyRight}
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Key(ui.Shift, ui.KeyLeft)
	b.ReportAllocs()
	for step := 1; b.Loop(); step = 1 - step {
		tt.Key(ui.Shift, keys[step])
		sel := d.st.Selection()
		if sel.Anchor != 0 || sel.Head != end+step || !tt.HasExactText(want[step]) {
			b.Fatalf("want 0..%d and %q, got %v and %q", end+step, want[step], sel, tt.Texts())
		}
	}
}

func BenchmarkCaretRectsMultiCursor(b *testing.B) {
	a := newApp("")
	var sb strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&sb, "line %04d: some sample code text here\n", i)
	}
	d := a.add("many.go", sb.String())
	sels := make([]editor.Selection, 0, 2000)
	snap := d.st.Buffer.Snapshot()
	for i := range 2000 {
		off := snap.LineStart(i)
		sels = append(sels, editor.Selection{Anchor: off + 5, Head: off + 5})
	}
	d.st.SetSelections(sels...)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	box := ui.Rect{X: 0, Y: 0, W: 1000, H: 600}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = caretRects(d.st, box)
	}
}

func BenchmarkTrimCleanLines(b *testing.B) {
	a := newApp("")
	d := a.add("", strings.Repeat("12345678\n", 2_000_000))
	b.SetBytes(int64(d.st.Buffer.Len()))
	b.ReportAllocs()
	for b.Loop() {
		a.run("trim_trailing_white_space")
	}
}

func BenchmarkDirtySameLengthLargeFile(b *testing.B) {
	a := newApp("")
	text := strings.Repeat("0123456789abcdef0123456789abcdef\n", 32000) // ~1.05 MB
	d := a.add("big.txt", text)
	pos := d.st.Buffer.Len() - 5
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		ch := "X"
		if i&1 == 1 {
			ch = "Y"
		}
		d.st.Buffer.Edit(editor.Edit{Start: pos, End: pos + 1, Text: ch})
		_ = d.dirty()
	}
}

func makeBenchChanges(nDirs, filesPerDir int) changes {
	var c changes
	c.root = "/repo"
	files := make([]change, 0, nDirs*filesPerDir)
	for d := range nDirs {
		for f := range filesPerDir {
			files = append(files, change{
				path:   fmt.Sprintf("pkg%02d/sub%02d/file_%03d.go", d, f%5, f),
				status: 'M',
			})
		}
	}
	c.files[unstaged] = files
	c.dataGen = 1
	return c
}

func BenchmarkChangesLayRows(b *testing.B) {
	c := makeBenchChanges(40, 50) // 2,000 files
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.layRows(true)
	}
}

func BenchmarkChangesSidebarFrame(b *testing.B) {
	a := newApp("")
	a.side = gitPanel
	a.gitTab = changesTab
	a.git.root = "/repo"
	a.set.GitTreeView = true
	a.changes = makeBenchChanges(40, 50) // 2,000 files
	a.changes.ensureRows(true)
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

func BenchmarkCompletionWordListKeystroke(b *testing.B) {
	var sb strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&sb, "func computeMetric%04d(alphaValue, betaCount int) int { return alphaValue + betaCount + %d }\n", i, i)
	}
	a := newApp("")
	d := a.add("metrics.go", sb.String()) // ~105 KB (<= syncScanLimit)
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	_ = a.wordList(d)
	pos := d.st.Buffer.Len() - 2
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i&1 == 0 {
			d.st.Buffer.Edit(editor.Edit{Start: pos, End: pos, Text: "x"})
		} else {
			d.st.Buffer.Edit(editor.Edit{Start: pos, End: pos + 1, Text: ""})
		}
		_ = a.wordList(d)
	}
}

func BenchmarkBackgroundWordList(b *testing.B) {
	for _, distinct := range []int{1, 160000} {
		var text strings.Builder
		for i := range 160000 {
			fmt.Fprintf(&text, "{\"field%06d\":%d},\n", i%distinct, i%1000)
		}
		for _, mode := range []string{"scan", "update"} {
			b.Run(fmt.Sprintf("%d-keys/%s", distinct, mode), func(b *testing.B) {
				buf := editor.NewBuffer(text.String())
				w := scanWords(buf.Snapshot(), "")
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					key := fmt.Sprintf("item%d", i)
					buf.Edit(editor.Edit{Start: text.Len(), End: buf.Len(), Text: key})
					if mode == "scan" {
						w = scanWords(buf.Snapshot(), "")
					} else {
						w = w.backgroundWords(buf.Snapshot(), "")
					}
					if w.version != buf.Version() || len(w.order) != distinct+1 || !w.has(key, "") {
						b.Fatal("stale word list")
					}
				}
			})
		}
	}
}

func BenchmarkLexCacheStateAtTopEdit(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("package main\n\nvar top = 1\n\n")
	for i := range 10000 {
		fmt.Fprintf(&sb, "func fn%05d(x int) int { return x + %d }\n", i, i)
	}
	buf := editor.NewBuffer(sb.String())
	lang := editor.LanguageNamed("Go")
	buf.SetLanguage(lang)
	var cache lexCache
	targetLine := buf.LineCount() - 2
	_ = cache.stateAt(buf.Snapshot(), lang, targetLine)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		ch := "2"
		if i&1 == 1 {
			ch = "3"
		}
		buf.Edit(editor.Edit{Start: 24, End: 25, Text: ch})
		_ = cache.stateAt(buf.Snapshot(), lang, targetLine)
	}
}

func BenchmarkGotoAnythingOpen(b *testing.B) {
	a := newApp("")
	root := "/repo/workspace/project"
	a.proj.folders = []string{root}
	files := make([]string, 0, 20000)
	for i := range 20000 {
		files = append(files, fmt.Sprintf("%s/pkg%02d/sub%02d/component_%05d.go", root, i/1000, (i/50)%20, i))
	}
	a.proj.files = files
	a.proj.filesGen = 1
	b.Run("ReuseProjectCache", func(b *testing.B) {
		var warm gotoCache
		_ = warm.list(a)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			var cache gotoCache
			_ = cache.list(a)
		}
	})
	b.Run("RebuildAfterReindex", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			a.proj.filesGen++
			var cache gotoCache
			_ = cache.list(a)
		}
	})
}

func BenchmarkGotoAnythingQuery(b *testing.B) {
	a := newApp("")
	root := "/repo/workspace/project"
	a.proj.folders = []string{root}
	files := make([]string, 0, 20000)
	for i := range 20000 {
		files = append(files, fmt.Sprintf("%s/pkg%02d/sub%02d/component_%05d.go", root, i/1000, (i/50)%20, i))
	}
	a.proj.files = files
	a.proj.gen = 1
	var cache gotoCache
	var syms symbolFile
	_ = cache.list(a)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = a.gotoList("comp", &syms, &cache)
	}
}

func BenchmarkGotoAnythingKeystroke(b *testing.B) {
	for _, tc := range []struct{ root, prefix, query, last string }{
		{"client", "component", "com", "p"},
		{"客户端", "component", "com", "p"},
		{"client", "组件", "组", "件"},
	} {
		b.Run(tc.root+"/"+tc.prefix, func(b *testing.B) {
			a := newApp("")
			a.newFile()
			// Opening with folders would synchronously reindex the test project.
			a.run("show_goto")
			root := "/workspace/" + tc.root
			a.proj.folders = []string{root}
			a.proj.files = make([]string, maxIndexed)
			for i := range a.proj.files {
				name := "handler"
				if i%10 == 0 {
					name = tc.prefix
				}
				a.proj.files[i] = fmt.Sprintf("%s/packages/pkg%03d/src/pages/vendors/ui/%s_%05d.tsx", root, i/100, name, i)
			}
			tt := ui.NewTester(a.view, 1200, 800)
			tt.Frame()
			tt.Type(tc.query)
			full := tc.query + tc.last
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				want := full
				if i%2 == 0 {
					tt.Type(tc.last)
				} else {
					tt.Key(0, ui.KeyBackspace)
					want = tc.query
				}
				if a.panel.listed != want || len(a.panel.shown) != maxShown {
					b.Fatalf("wrong query or results for %q", want)
				}
				for j, it := range a.panel.shown {
					if it.path != a.proj.files[j*10] {
						b.Fatalf("%q at %d: got %q, want %q", want, j, it.path, a.proj.files[j*10])
					}
				}
			}
		})
	}
}

func BenchmarkFindInFilesCaseInsensitive(b *testing.B) {
	text := strings.Repeat("func handleRequest(ctx Context, cfg Config) error { return processPayload(ctx, cfg) }\n", 12000) // ~1 MB
	mS, err := newMatcher("struct", false, false, false)
	if err != nil {
		b.Fatal(err)
	}
	mC, err := newMatcher("config", false, false, false)
	if err != nil {
		b.Fatal(err)
	}
	mX, err := newMatcher("xyz", false, false, false)
	if err != nil {
		b.Fatal(err)
	}
	allX := strings.Repeat("X", 256<<10)
	b.Run("StartsWithS", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = mS.find(text, 100)
		}
	})
	b.Run("AsciiLiteral", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = mC.find(text, 100)
		}
	})
	b.Run("WorstCaseAllUpperMiss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = mX.find(allX, 100)
		}
	})
	for _, query := range []string{"closequeueclient", `closequeueclient\(`, `close(queue)client`} {
		b.Run("Regex/"+query, func(b *testing.B) {
			m, err := newMatcher(query, true, false, false)
			if err != nil {
				b.Fatal(err)
			}
			input := text + "CloseQueueClient()\n"
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				if found := m.find(input, maxResults); len(found) != 1 || found[0][0] != len(text) {
					b.Fatalf("unexpected matches: %v", found)
				}
			}
		})
	}
}

func BenchmarkFindInFilesReplaceMany(b *testing.B) {
	root, files := setupBenchWorkspace(b, 4, 10) // 40 files
	m, err := newMatcher("Compute", true, false, false)
	if err != nil {
		b.Fatal(err)
	}
	res := found{
		files: make([]fileHits, len(files)),
	}
	for i, p := range files {
		res.files[i] = fileHits{src: source{path: p}}
	}
	_ = root
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a := newApp("")
		a.open(files[:20])
		a.replaceFound(m, "Calculate", res)
	}
}

func BenchmarkOpenBatchWithOpenTabs(b *testing.B) {
	_, files := setupBenchWorkspace(b, 4, 20) // 80 files
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a := newApp("")
		a.open(files[:40])
		a.open(files[40:])
	}
}

func BenchmarkOpenCLIFirstFrame(b *testing.B) {
	_, files := setupBenchWorkspace(b, 1, 160)
	for _, n := range []int{1, 16, len(files)} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				a := newApp("")
				a.l.openCLILaunch(files[:n], "", false)
				tt := ui.NewTester(a.view, 1100, 760)
				b.StopTimer()
				if len(a.group().docs) != n || a.current().path != files[n-1] || !a.current().editorEl.Focused() {
					b.Fatal("expected all files open with the last editor focused")
				}
				tt.Close()
				b.StartTimer()
			}
		})
	}
}

func BenchmarkGuessIndentLargeFile(b *testing.B) {
	var sb strings.Builder
	for i := range 10000 {
		fmt.Fprintf(&sb, "    func helper%05d() {\n        return %d\n    }\n", i, i)
	}
	buf := editor.NewBuffer(sb.String())
	snap := buf.Snapshot()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = guessIndent(snap)
	}
}

func BenchmarkParseBlameLarge(b *testing.B) {
	var sb strings.Builder
	hash := "0123456789abcdef0123456789abcdef01234567"
	for i := 1; i <= 5000; i++ {
		if i%50 == 1 {
			fmt.Fprintf(&sb, "%s %d %d 50\nauthor Alice\nauthor-mail <alice@example.com>\nauthor-time 1700000000\nsummary commit %d\nfilename cmd/lime/app.go\n\tline content %d\n", hash, i, i, i, i)
		} else {
			fmt.Fprintf(&sb, "%s %d %d\n\tline content %d\n", hash, i, i, i)
		}
	}
	out := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = parseBlame(out)
	}
}

func TestPerfRegressions(t *testing.T) {
	// S2: case-insensitive ASCII literal with 's' must match UTF-8 'ſ' (different byte width).
	m, err := newMatcher("absk!", false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	got := m.find("xx abſk! yy", 10)
	if len(got) != 1 || "xx abſk! yy"[got[0][0]:got[0][1]] != "abſk!" {
		t.Fatalf("findLiteralFold(\"absk!\", \"xx abſk! yy\") = %v", got)
	}

	// S4: ASCII query 'k' must match Kelvin sign 'K.go' in Goto Anything.
	a := newApp("")
	a.proj.folders = []string{"/repo"}
	a.proj.files = []string{"/repo/K.go"}
	a.proj.gen = 1
	var cache gotoCache
	var syms symbolFile
	items := a.gotoList("k", &syms, &cache)
	if len(items) != 1 || items[0].label != "K.go" {
		t.Fatalf("gotoList(\"k\") = %+v, want [K.go]", items)
	}

	// S7: foldBucketKey must match strings.EqualFold equivalence classes.
	if foldBucketKey("Σ.txt") != foldBucketKey("ς.txt") || foldBucketKey("k.txt") != foldBucketKey("K.txt") {
		t.Fatalf("foldBucketKey mismatch: Σ=%q ς=%q k=%q K=%q",
			foldBucketKey("Σ.txt"), foldBucketKey("ς.txt"), foldBucketKey("k.txt"), foldBucketKey("K.txt"))
	}

	// S16: scanWords must not split a word spanning 3+ rope chunks.
	longWord := strings.Repeat("a", 10000)
	buf := editor.NewBuffer("x " + longWord + " y")
	wl := scanWords(buf.Snapshot(), "")
	if !wl.has(longWord, "") || len(wl.words) != 1 {
		t.Fatalf("scanWords split long word: len=%d has=%v", len(wl.words), wl.has(longWord, ""))
	}

	// S20: duplicate-path tabs preserve first-tab preference on batch open.
	dir := t.TempDir()
	dupPath := dir + "/dup.go"
	otherPath := dir + "/other.go"
	d1 := a.add(dupPath, "first")
	d2 := a.add(dupPath, "second")
	d3 := a.add(otherPath, "other")
	a.open([]string{otherPath, dupPath})
	if a.current() != d1 || d1 == d2 || d3 == nil {
		t.Fatalf("batch open selected %v, want first duplicate tab %v", a.current(), d1)
	}

	// S22: space-only Goto Symbol query keeps source order.
	symDoc := a.add("order.go", "package p\n\nfunc LongName() {}\nfunc Z() {}\n")
	symDoc.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	a.show(symDoc)
	symItems := a.symbolList("", "   ", &symbolFile{}, &gotoCache{})
	if len(symItems) != 2 || symItems[0].label != "LongName" {
		t.Fatalf("symbolList(\"\", \"   \") = %+v, want LongName first", symItems)
	}
}

func BenchmarkGotoDefinitionLargeFile(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("package main\n\nfunc targetFunc() {}\n")
	for i := range 20000 {
		fmt.Fprintf(&sb, "func filler%05d() { targetFunc() }\n", i)
	}
	a := newApp("")
	d := a.add("large.go", sb.String())
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	_ = cachedSymbols(d)
	off := d.st.Buffer.Len() - 12
	d.st.Select(off, off)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.gotoDefinition(d, off)
	}
}
