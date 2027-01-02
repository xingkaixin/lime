package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func buildBenchGitignore120() []byte {
	var sb strings.Builder
	sb.WriteString("# Build & deps\n")
	dirs := []string{
		"node_modules/", "dist/", "build/", "out/", "target/", "coverage/", ".next/", ".nuxt/",
		".turbo/", ".cache/", ".parcel-cache/", ".svelte-kit/", ".vercel/", ".output/", "tmp/",
		"temp/", "vendor/", "bower_components/", "jspm_packages/", "__pycache__/", ".pytest_cache/",
		".mypy_cache/", ".ruff_cache/", ".venv/", "venv/", "env/", ".tox/", ".gradle/", ".idea/",
		".vscode/", ".vs/", "Pods/", "DerivedData/", "zig-out/", "zig-cache/", ".zig-cache/",
	}
	for _, d := range dirs {
		sb.WriteString(d + "\n")
	}
	exts := []string{
		"*.log", "*.tmp", "*.temp", "*.swp", "*.swo", "*.bak", "*.orig", "*.rej", "*.pid", "*.seed",
		"*.pid.lock", "*.tsbuildinfo", "*.map", "*.min.js", "*.min.css", "*.bundle.js", "*.chunk.js",
		"*.pyc", "*.pyo", "*.pyd", "*.class", "*.jar", "*.war", "*.ear", "*.o", "*.obj", "*.so",
		"*.dylib", "*.dll", "*.exe", "*.pdb", "*.a", "*.lib", "*.out", "*.app", "*.dSYM", "*.iml",
		"*.ipr", "*.iws", "*.suo", "*.user", "*.cache", "*.lcov", "*.prof", "*.coverprofile",
		"*.sqlite", "*.sqlite3", "*.db", "*.db-journal", "*.lockb", "*.tgz", "*.tar.gz", "*.zip",
	}
	for _, e := range exts {
		sb.WriteString(e + "\n")
	}
	exacts := []string{
		".DS_Store", "Thumbs.db", "Desktop.ini", ".env", ".env.local", ".env.development.local",
		".env.test.local", ".env.production.local", "npm-debug.log", "yarn-debug.log",
		"yarn-error.log", "pnpm-debug.log", "lerna-debug.log", "crash.dump", "core",
	}
	for _, x := range exacts {
		sb.WriteString(x + "\n")
	}
	anchored := []string{
		"/dist/bundle.js",
		"/build/artifacts/*.bin",
		"docs/**/draft.md",
		"**/generated/*.go",
		"**/fixtures/**/*.snap",
		"packages/*/dist/**",
		"apps/*/out/**",
		"src/**/testdata/*.golden",
		"config/*.secret.yaml",
		"scripts/local-*.sh",
		"!important.log",
		"!docs/keep/draft.md",
		"!.env.example",
		"!vendor/keep.go",
		"!build/keep.txt",
		"*.generated.ts",
	}
	for _, a := range anchored {
		sb.WriteString(a + "\n")
	}
	return []byte(sb.String())
}

// --- Regression & Parity Tests ---

func TestProjAndFifIgnoreCompiledParity(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	rootRulesRaw := string(buildBenchGitignore120()) + strings.Join([]string{
		"build",
		"!build/",
		"prefix-*",
		"*_suffix",
		"file[0-9].txt",
		"*.foo.bar",
		"reign.txt",
		"!reign.txt",
		"reign.txt",
		"/",
	}, "\n") + "\n"
	subRulesRaw := strings.Join([]string{
		"*.subtmp",
		"!keep.log",
		"**/deep/*.out",
		"file[!0-9].dat",
		"dir/a[!x/]b",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(rootRulesRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".gitignore"), []byte(subRulesRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	projIg := &projIgnore{}
	projIg.pushDir(root)
	projIg.pushDir(sub)

	fifIg := &fifIgnore{}
	fifIg.load(root)
	fifIg.load(sub)

	refProj := func(p, name string, isDir bool) bool {
		ignored := false
		for _, layer := range projIg.layers {
			rel, err := filepath.Rel(layer.dir, p)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				continue
			}
			rel = filepath.ToSlash(rel)
			for _, r := range layer.rules {
				if r.dirOnly && !isDir {
					continue
				}
				var m bool
				if r.anchored {
					m = projMatchGlob(r.pattern, rel)
				} else {
					m = projMatchGlob(r.pattern, name)
				}
				if m {
					ignored = !r.negated
				}
			}
		}
		return ignored
	}

	refFif := func(p string, isDir bool) bool {
		ignored := false
		for _, layer := range fifIg.layers {
			rel := strings.TrimPrefix(p[len(layer.dir):], string(filepath.Separator))
			if rel == "" {
				continue
			}
			rel = filepath.ToSlash(rel)
			base := path.Base(rel)
			for _, r := range layer.rules {
				if r.dirOnly && !isDir {
					continue
				}
				var m bool
				if r.anchored {
					m = fifMatchGlob(r.pattern, rel)
				} else {
					m = fifMatchSegment(r.pattern, base)
				}
				if m {
					ignored = !r.negate
				}
			}
		}
		return ignored
	}

	rels := []string{
		"main.go",
		"debug.log",
		"important.log",
		"app.min.js",
		"app.js",
		"a.generated.ts",
		"a.ts",
		"a.foo.bar",
		"dist",
		"dist/bundle.js",
		"src/dist",
		"src/dist/keep.js",
		"build",
		"build/keep.txt",
		"build/artifacts/x.bin",
		"docs/draft.md",
		"docs/a/b/draft.md",
		"docs/keep/draft.md",
		"generated/out.go",
		"pkg/generated/out.go",
		"pkg/generated/out.ts",
		"packages/a/dist",
		"packages/a/dist/index.js",
		"packages/a/dist/nested/x.js",
		"prefix-123",
		"my_suffix",
		"file5.txt",
		"filea.txt",
		"reign.txt",
		".env",
		".env.example",
		"scripts/local-dev.sh",
		"scripts/prod.sh",
		"sub/keep.log",
		"sub/other.log",
		"sub/x.subtmp",
		"sub/a/deep/test.out",
		"sub/filea.dat",
		"sub/file3.dat",
		"sub/dir/azb",
		"sub/dir/axb",
	}
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		name := filepath.Base(full)
		for _, isDir := range []bool{false, true} {
			if got, want := projIg.ignored(full, name, isDir), refProj(full, name, isDir); got != want {
				t.Errorf("projIgnore(%q, isDir=%v) = %v, want %v", rel, isDir, got, want)
			}
			// fifIgnore prunes layers above p; test root+sub for paths inside sub.
			if strings.HasPrefix(rel, "sub/") {
				if got, want := fifIg.ignored(full, isDir), refFif(full, isDir); got != want {
					t.Errorf("fifIgnore(%q, isDir=%v) = %v, want %v", rel, isDir, got, want)
				}
			}
		}
	}

	// Verify compiledExcludes matches excluded() across all default + custom patterns.
	pats := append(slices.Clone(indexFileExclude), binaryFiles...)
	pats = append(pats, ".Trash-*", "*.tar.gz", "custom?[0-9].tmp")
	ce := compileExcludes(pats)
	for _, name := range []string{
		".git", ".DS_Store", "main.go", "app.exe", "photo.jpg", ".Trash-1000",
		"archive.tar.gz", "foo.gz", "customA5.tmp", "customAB.tmp", "a.sublime-workspace",
	} {
		if got, want := ce.match(name), excluded(name, pats); got != want {
			t.Errorf("compiledExcludes.match(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestProjectIndexCoalescingCancelAndFilesGen(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.go")
	if err := os.WriteFile(f1, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. filesGen only increments when file list actually changes.
	a := newApp("")
	a.addFolder(dir)
	gen1 := a.proj.filesGen
	a.indexFolders()
	if a.proj.filesGen != gen1 {
		t.Fatalf("unchanged reindex bumped filesGen from %d to %d", gen1, a.proj.filesGen)
	}
	f2 := filepath.Join(dir, "b.go")
	if err := os.WriteFile(f2, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.indexFolders()
	if a.proj.filesGen != gen1+1 {
		t.Fatalf("changed reindex did not bump filesGen: got %d, want %d", a.proj.filesGen, gen1+1)
	}

	// 2. Burst coalescing: 30 rapid indexFolders() calls coalesce to max concurrency 1 and at most 2 runs.
	origWalk := indexWalkFn
	t.Cleanup(func() { indexWalkFn = origWalk })

	var active, maxActive, runs atomic.Int32
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	var posted []func()
	postCh := make(chan struct{}, 32)

	indexWalkFn = func(ctx context.Context, folders, folderExcl, fileExcl []string) []string {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		n := runs.Add(1)
		if n == 1 {
			close(startedFirst)
			select {
			case <-releaseFirst:
			case <-ctx.Done():
				return nil
			}
		}
		return origWalk(ctx, folders, folderExcl, fileExcl)
	}

	a2 := newApp("")
	a2.proj.folders = []string{dir}
	a2.proj.indexPost = func(fn func()) {
		mu.Lock()
		posted = append(posted, fn)
		mu.Unlock()
		postCh <- struct{}{}
	}
	drainPost := func() {
		t.Helper()
		select {
		case <-postCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async indexFolders post")
		}
		mu.Lock()
		fns := posted
		posted = nil
		mu.Unlock()
		for _, fn := range fns {
			fn()
		}
	}

	a2.indexFolders()
	<-startedFirst
	for range 29 {
		a2.indexFolders()
	}
	if runs.Load() != 1 {
		t.Fatalf("burst spawned %d overlapping walks, want 1", runs.Load())
	}
	close(releaseFirst)
	drainPost() // finishes run 1, schedules exactly one follow-up run 2
	drainPost() // finishes run 2
	if got := runs.Load(); got != 2 {
		t.Fatalf("30 burst indexFolders calls ran %d walks, want 2", got)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent walks = %d, want 1", got)
	}

	// 3. Cancellation on project switch cancels in-flight context.
	canceled := make(chan struct{})
	startedCancel := make(chan struct{})
	indexWalkFn = func(ctx context.Context, folders, folderExcl, fileExcl []string) []string {
		close(startedCancel)
		<-ctx.Done()
		close(canceled)
		return nil
	}
	a2.indexFolders()
	<-startedCancel
	a2.clearProject()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("clearProject did not cancel in-flight indexFolders context")
	}
}

func TestWatchClassifyIgnoresLimeAtomicTempFiles(t *testing.T) {
	dir := "/repo/project"

	// Atomic save of an existing file: temp create/remove + FileWrite on target must not trigger structural reindex.
	structural, paths := classifyWatchEvents(dir, []mygo.FileEvent{
		{Op: mygo.FileCreate, Path: ".lime-ABCDEF123456"},
		{Op: mygo.FileWrite, Path: ".lime-ABCDEF123456"},
		{Op: mygo.FileRemove, Path: ".lime-ABCDEF123456"},
		{Op: mygo.FileWrite, Path: "sub/.lime-XYZ987"},
		{Op: mygo.FileWrite, Path: "main.go"},
	})
	if structural {
		t.Fatal("atomic-save temp files + FileWrite on main.go triggered structural reindex")
	}
	if want := []string{filepath.Join(dir, "main.go")}; !slices.Equal(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}

	// Creating a real new file or editing .gitignore still triggers structural reindex.
	structural, _ = classifyWatchEvents(dir, []mygo.FileEvent{{Op: mygo.FileCreate, Path: "added.go"}})
	if !structural {
		t.Fatal("FileCreate on added.go did not trigger structural reindex")
	}
	structural, _ = classifyWatchEvents(dir, []mygo.FileEvent{{Op: mygo.FileWrite, Path: ".gitignore"}})
	if !structural {
		t.Fatal("FileWrite on .gitignore did not trigger structural reindex")
	}
}

func TestFindInFilesNonASCIIFoldAndRegexPrefilterParity(t *testing.T) {
	texts := []string{
		"über ÜBER Überblick über\n",
		"Привет мир привет ПРИВЕТ\n",
		"Σίγμα σίγμα ςίγμα\n",
		"aaa1 aa1 aA2 AAa3\n",
		"CloseQueueClient() closequeueclient() CloseQueueClient123\n",
		"func CloseQueueClient() {}\n  func closequeueclient() {}\n",
		"fooBar FOObar foo_bar\n",
	}
	litQueries := []string{"Über", "über", "Привет", "привет", "Σίγμα", "ς"}
	for _, wholeWord := range []bool{false, true} {
		for _, q := range litQueries {
			lit, err := newMatcher(q, false, false, wholeWord)
			if err != nil {
				t.Fatal(err)
			}
			re, err := newMatcher(regexp.QuoteMeta(q), true, false, wholeWord)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range texts {
				for _, limit := range []int{1, 2, 50} {
					got := lit.find(text, limit)
					want := re.findRegex(text, limit)
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("literal q=%q word=%v limit=%d text=%q:\n got  %v\n want %v", q, wholeWord, limit, text, got, want)
					}
					if cnt := lit.count(text, limit); cnt != len(want) {
						t.Fatalf("count q=%q word=%v limit=%d = %d, want %d", q, wholeWord, limit, cnt, len(want))
					}
				}
			}
		}
	}

	regexQueries := []string{
		"close(queue)client",
		"(close)(queue)(client)",
		"close(queue)client\\d+",
		"^func\\s+close(queue)client",
		"aa\\d",
		"a(?-i)b",
		"(ü)ber",
		"(при)вет",
	}
	for _, wholeWord := range []bool{false, true} {
		for _, q := range regexQueries {
			m, err := newMatcher(q, true, false, wholeWord)
			if err != nil {
				t.Fatalf("newMatcher(%q): %v", q, err)
			}
			ref := regexp.MustCompile("(?m)(?i)" + q)
			for _, text := range texts {
				got := m.find(text, 50)
				var want [][]int
				for _, loc := range ref.FindAllStringIndex(text, -1) {
					if loc[0] != loc[1] && (!wholeWord || wholeWordAt(text, loc[0], loc[1])) {
						want = append(want, loc)
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("regex q=%q word=%v text=%q:\n got  %v\n want %v", q, wholeWord, text, got, want)
				}
			}
		}
	}

	// Verify capture replacement semantics ($1, $0) are preserved when regex is promoted to literal.
	m, err := newMatcher("close(queue)client", true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if m.lit == "" {
		t.Fatal("expected close(queue)client to promote to literal fast path")
	}
	b := editor.NewBuffer("CloseQueueClient() closeQUEUEclient()")
	if n := m.replace(b, "open[$1]peer"); n != 2 || b.String() != "open[Queue]peer() open[QUEUE]peer()" {
		t.Fatalf("replace with $1: n=%d got=%q", n, b.String())
	}
}

func TestFindInFilesMinifiedLineTruncationAndReplaceCountOnly(t *testing.T) {
	// Multibyte CJK rune straddling maxResultLine, plus a match far down a 1 MB single line.
	prefix := strings.Repeat("a", maxResultLine-2) + "中" + strings.Repeat("b", 500_000)
	text := prefix + "needleToken" + strings.Repeat("c", 500_000)
	m, err := newMatcher("needleToken", false, true, false)
	if err != nil {
		t.Fatal(err)
	}
	hits, n := m.lines(text, maxResults)
	if n != 1 || len(hits) != 1 {
		t.Fatalf("got n=%d hits=%d, want 1/1", n, len(hits))
	}
	if len(hits[0].text) > maxResultLine || !hits[0].truncated || !utf8.ValidString(hits[0].text) {
		t.Fatalf("unexpected truncated line: len=%d truncated=%v valid=%v", len(hits[0].text), hits[0].truncated, utf8.ValidString(hits[0].text))
	}
	wantOff := len(prefix)
	if hits[0].spans[0] != [2]int{wantOff, wantOff + len("needleToken")} {
		t.Fatalf("span = %v, want [%d %d]", hits[0].spans[0], wantOff, wantOff+len("needleToken"))
	}
	res := found{searched: 1, matches: 1, files: []fileHits{{src: source{name: "min.js", path: "/min.js"}, lines: hits}}}
	formatted, outHits, spans := formatResults("header", res)
	if !strings.Contains(formatted, "…\n") || len(spans) != 0 {
		t.Fatalf("formatResults should append ellipsis and omit off-window spans: spans=%v", spans)
	}
	if len(outHits) != 1 || outHits[0].start != wantOff || outHits[0].end != wantOff+len("needleToken") {
		t.Fatalf("hit jump target = %+v, want start=%d", outHits[0], wantOff)
	}

	// Count-only searchFilesMode matches full searchFiles counts and file list with nil lines.
	dir := t.TempDir()
	for i := range 5 {
		body := strings.Repeat("alpha beta alpha\n", i+1)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m2, _ := newMatcher("alpha", false, false, false)
	sc := scope{paths: []string{dir}}
	full := searchFiles(context.Background(), m2, sc, nil, defaultFallback, math.MaxInt)
	cntOnly := searchFilesMode(context.Background(), m2, sc, nil, defaultFallback, math.MaxInt, false)
	if cntOnly.searched != full.searched || cntOnly.matches != full.matches || len(cntOnly.files) != len(full.files) {
		t.Fatalf("countOnly=%+v != full=%+v", cntOnly, full)
	}
	for i, fh := range cntOnly.files {
		if fh.src.path != full.files[i].src.path || fh.lines != nil {
			t.Fatalf("file[%d]: path=%q lines=%v", i, fh.src.path, fh.lines)
		}
	}
}

func TestPanelVirtualizedReactivityAndHelpers(t *testing.T) {
	// 1. Panel arrow keys, typing, empty state, and closing have zero untracked reads or static effects.
	a := newApp("")
	d := a.add("sample.go", "package p\n\nfunc alpha() {}\nfunc beta() {}\n")
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	items := make([]item, maxShown)
	picked := -1
	for i := range items {
		idx := i
		items[i] = item{
			label:  fmt.Sprintf("item_%03d.go", i),
			detail: fmt.Sprintf("pkg/sub/item_%03d.go", i),
			pick:   func() { picked = idx },
		}
	}
	a.openPanel(&panel{
		placeholder: "Test Panel",
		list: func(q string) []item {
			if q == "nomatch" {
				return nil
			}
			return items
		},
	})
	tt := ui.NewTester(a.view, 1000, 700)
	defer tt.Close()
	tt.Frame()
	for range 15 {
		tt.Key(0, ui.KeyDown)
	}
	if a.panel.sel != 15 {
		t.Fatalf("after 15 Down keys: sel = %d, want 15", a.panel.sel)
	}
	tt.Key(0, ui.KeyUp)
	if a.panel.sel != 14 {
		t.Fatalf("after Up key: sel = %d, want 14", a.panel.sel)
	}
	tt.Type("nomatch")
	if len(a.panel.shown) != 0 || !tt.HasText("No matches") {
		t.Fatalf("empty query state failed: shown=%d", len(a.panel.shown))
	}
	for range len("nomatch") {
		tt.Key(0, ui.KeyBackspace)
	}
	if len(a.panel.shown) != maxShown {
		t.Fatalf("after clearing query: shown=%d, want %d", len(a.panel.shown), maxShown)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if picked != 1 || a.panel != nil {
		t.Fatalf("Enter picked=%d panel=%v, want 1 and nil", picked, a.panel)
	}
	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "panel.go") {
			t.Fatalf("untracked signal read in panel.go: %s", loc)
		}
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Fatalf("static effects: %v", s)
	}

	// Standalone panelView tester verifies zero untracked reads and zero static effects anywhere in panelView.
	aIso := newApp("")
	aIso.openPanel(&panel{
		placeholder: "Isolated",
		list: func(q string) []item {
			if q == "none" {
				return nil
			}
			return items
		},
	})
	ttIso := ui.NewTester(aIso.panelView, 1000, 700)
	defer ttIso.Close()
	ttIso.Frame()
	ttIso.Key(0, ui.KeyDown)
	ttIso.Key(0, ui.KeyDown)
	ttIso.Key(0, ui.KeyUp)
	ttIso.Type("none")
	ttIso.Key(0, ui.KeyBackspace)
	ttIso.Key(0, ui.KeyEscape)
	if u := ttIso.Untracked(); len(u) > 0 {
		t.Fatalf("isolated panelView untracked signal reads: %v", u)
	}
	if s := ttIso.StaticEffects(); len(s) > 0 {
		t.Fatalf("isolated panelView static effects: %v", s)
	}

	// 2. showGoto skips indexing for pure ":" and "@", and lazily indexes when switching to file query.
	origWalk := indexWalkFn
	t.Cleanup(func() { indexWalkFn = origWalk })
	var walkCount atomic.Int32
	indexWalkFn = func(ctx context.Context, folders, folderExcl, fileExcl []string) []string {
		walkCount.Add(1)
		return nil
	}
	a.proj.folders = []string{"/fake/folder"}
	a.showGoto(":")
	if walkCount.Load() != 0 {
		t.Fatalf("showGoto(\":\") triggered %d index walks, want 0", walkCount.Load())
	}
	a.cancelPanel()
	a.showGoto("@")
	if walkCount.Load() != 0 {
		t.Fatalf("showGoto(\"@\") triggered %d index walks, want 0", walkCount.Load())
	}
	_ = a.panel.list("main.go@")
	if walkCount.Load() != 1 {
		t.Fatalf("switching @ to main.go@ triggered %d index walks, want 1", walkCount.Load())
	}
	_ = a.panel.list("other.go@")
	if walkCount.Load() != 1 {
		t.Fatalf("subsequent query re-triggered index walk: %d, want 1", walkCount.Load())
	}
	a.cancelPanel()

	// 3. goToLine matches rune-by-rune decoding on multi-chunk UTF-8 lines.
	mixedLine := strings.Repeat("ab中🚀", 2000) // ~16 KB (> multiple rope chunks)
	md := a.add("utf8.txt", mixedLine+"\nsecond\n")
	for _, col := range []int{1, 2, 3, 4, 5, 100, 3000, 7999, 8000, 8001, 999999} {
		goToLine(md, 1, col)
		got := md.st.CursorPos()
		wantByte := 0
		for rem := col - 1; rem > 0 && wantByte < len(mixedLine); rem-- {
			_, w := utf8.DecodeRuneInString(mixedLine[wantByte:])
			wantByte += w
		}
		if got != (editor.Pos{Line: 0, Col: wantByte}) {
			t.Fatalf("goToLine(1, %d) = %+v, want {Line:0 Col:%d}", col, got, wantByte)
		}
	}

	// 4. readSymbols matches editor.NewBuffer symbol positions across LF, CRLF, and CR.
	dir := t.TempDir()
	for name, src := range map[string]string{
		"lf.go":   "package p\n\nfunc alpha() {}\n\ntype Beta struct{}\n",
		"crlf.go": "package p\r\n\r\nfunc alpha() {}\r\n\r\ntype Beta struct{}\r\n",
		"cr.go":   "package p\r\rfunc alpha() {}\r\rtype Beta struct{}\r",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		got, ok := readSymbols(p)
		if !ok {
			t.Fatalf("readSymbols(%q) returned ok=false", name)
		}
		buf := editor.NewBuffer(src)
		buf.SetLanguage(editor.LanguageFor(p))
		wantSyms := symbols(buf.Language(), buf.String())
		if len(got) != len(wantSyms) {
			t.Fatalf("%s: len=%d, want %d", name, len(got), len(wantSyms))
		}
		for i, ws := range wantSyms {
			if got[i].sym != ws || got[i].pos != buf.Pos(ws.at) {
				t.Fatalf("%s[%d]: got %+v, want sym=%+v pos=%+v", name, i, got[i], ws, buf.Pos(ws.at))
			}
		}
	}
}

func TestFuzzyUnicodeZeroAllocAndParity(t *testing.T) {
	refFuzzyRunes := func(q, s string) (int, bool) {
		var qr []rune
		for _, r := range q {
			if r != ' ' {
				qr = append(qr, unicode.ToLower(r))
			}
		}
		sr := []rune(s)
		if len(qr) == 0 {
			return -len(sr), true
		}
		sl := make([]rune, len(sr))
		lo, qi := -1, 0
		for i, r := range sr {
			lr := unicode.ToLower(r)
			sl[i] = lr
			if qi < len(qr) && lr == qr[qi] {
				if qi == 0 {
					lo = i
				}
				qi++
			}
		}
		if qi < len(qr) {
			return 0, false
		}
		hi := len(sr) - 1
		qi = len(qr) - 1
		for i := len(sr) - 1; i >= lo; i-- {
			if sl[i] == qr[qi] {
				if qi == len(qr)-1 {
					hi = i
				}
				qi--
				if qi < 0 {
					break
				}
			}
		}
		w := hi - lo + 1
		d, best := make([]int, w), make([]int, w)
		bonus := make([]int8, w)
		for k := range w {
			if isBoundaryRune(sr, lo+k) {
				bonus[k] = 3
			}
		}
		curM := fuzzyNegInf
		for k := range w {
			v := fuzzyNegInf
			if sl[lo+k] == qr[0] {
				v = 1 + int(bonus[k])
			}
			if v > curM {
				curM = v
			}
			d[k], best[k] = v, curM
		}
		for j := 1; j < len(qr); j++ {
			diagD, diagM, curM := fuzzyNegInf, fuzzyNegInf, fuzzyNegInf
			for k := range w {
				oldD, oldM := d[k], best[k]
				nextD := fuzzyNegInf
				if sl[lo+k] == qr[j] {
					if diagM > fuzzyNegInf {
						nextD = diagM + 1 + int(bonus[k])
					}
					if diagD > fuzzyNegInf && diagD+5 > nextD {
						nextD = diagD + 5
					}
				}
				if nextD > curM {
					curM = nextD
				}
				d[k], best[k] = nextD, curM
				diagD, diagM = oldD, oldM
			}
		}
		return best[w-1]*100 - len(sr), true
	}

	queries := []string{"设置", "组件", "组 件 k", "über", "привет", "k", "K", "i", "İ", "   ", "comp"}
	haystacks := []string{
		"/workspace/客户端/packages/pkg001/src/handler_00001.tsx",
		"/workspace/客户端/packages/pkg001/src/设置_panel.tsx",
		"/repo/组件/K.go",
		"/repo/组件/İ.go",
		"/repo/Überblick/Привет.go",
		"handler_00001.tsx",
	}
	for _, q := range queries {
		fq := prepareFuzzyQuery(q)
		for _, s := range haystacks {
			ws, wok := refFuzzyRunes(q, s)
			gs, gok := fq.match(s)
			if gs != ws || gok != wok {
				t.Errorf("fq(%q).match(%q) = (%d,%v), want (%d,%v)", q, s, gs, gok, ws, wok)
			}
		}
	}

	fq := prepareFuzzyQuery("设置")
	missPath := "/workspace/客户端/packages/pkg001/src/handler_00001.tsx"
	if allocs := testing.AllocsPerRun(100, func() {
		if _, ok := fq.match(missPath); ok {
			t.Fatal("unexpected match")
		}
	}); allocs != 0 {
		t.Fatalf("non-matching Unicode fuzzy query allocated %.1f allocs/op, want 0", allocs)
	}
}

func TestMatchFileIconPathRulesAndBoundedBasenameCache(t *testing.T) {
	if fileIconIdx().pathFallback {
		t.Fatal("expected all matchPath rules in icons_gen.go to classify without fallback")
	}

	compiled := make([]*regexp.Regexp, len(fileIconRules))
	for i, r := range fileIconRules {
		compiled[i] = regexp.MustCompile(r.pattern)
	}
	backupRe := regexp.MustCompile("~(?:orig|previous)$")
	tmplRe := regexp.MustCompile("(?i)^([^.]*\\.[^.]+)\\.(?:inc?|dist|tm?pl|te?mp|ti?dy)$")
	refMatch := func(p string) int {
		name := path.Base(p)
		filtered := tmplRe.ReplaceAllString(backupRe.ReplaceAllString(name, ""), "$1")
		find := func(s string, byPath bool) int {
			for i, r := range fileIconRules {
				if r.matchPath == byPath && compiled[i].MatchString(s) {
					return i
				}
			}
			return -1
		}
		pathStr := p
		if !strings.HasPrefix(pathStr, "/") {
			pathStr = "/" + pathStr
		}
		i := find(pathStr, true)
		if i < 0 {
			i = find(filtered, false)
		}
		if filtered != name && (i < 0 || fileIconRules[i].priority < 1) {
			i = find(name, false)
		}
		return i
	}

	cases := []string{
		"roles/web/tasks/main.yml",
		"/repo/roles/web/tasks/main.yml",
		"/repo/other/main.yml",
		"roles/web/vars/main.yaml",
		"group_vars/all.yml",
		"host_vars/prod.yaml",
		".git/HEAD",
		"/repo/.git/HEAD",
		"/repo/.git/refs/tags/v1.0",
		"/repo/.git/config",
		"/repo/.git/description",
		"/repo/foo.git/HEAD",
		".ssh/authorized_keys",
		"/home/u/.ssh/authorized_keys",
		"/home/u/.ssh/config",
		"/home/u/.ssh/id_ed25519",
		"/home/u/.ssh/foo.bar.tmp",
		"test/1-foo.js",
		"/repo/test/1-foo.js",
		"/repo/tests/2-bar.ts",
		"/repo/specs/3.baz.tsx",
		"/repo/t/t1000-basic.sh",
		"/repo/dir/my-test.sh",
		"/repo/dir/regular.sh",
		"/repo/dir/vault.yml",
		"/repo/dir/my-vault.yaml",
		"/repo/dir/myvault.yml",
		"/repo/roles/web/tasks/vault.yml",
		"/etc/hosts",
		"/private/etc/foo.conf",
		"/usr/share/misc/ascii",
		"/etc/apache2/magic",
		"/custom/myapache2/magic",
		"/usr/share/dev-foo/DESC",
		"/usr/man/man1/ls.1",
		"/usr/Resource/Font/Times",
		"/repo/cidfmap",
		"/repo/t/foo.rb",
		"/repo/UNIDATA/UnicodeData.txt",
		"/repo/UNIDATA/emoji/emoji-data.txt",
		"/repo/tests/deep/test_app.py",
		"/repo/dir/a.ſwp",
		"",
		"/repo/dir/",
	}

	clear(fileIconRuleOf)
	// Run twice (cold then warm) to ensure basename cache never leaks path-rule overrides.
	for pass := range 2 {
		for _, p := range cases {
			want := refMatch(p)
			got := matchFileIcon(p)
			if got != want {
				t.Fatalf("pass %d matchFileIcon(%q) = %d, want %d", pass, p, got, want)
			}
		}
	}

	// 10,000 repeated index.ts paths share a single basename cache entry.
	clear(fileIconRuleOf)
	wantTS := refMatch("/repo/packages/pkg0000/src/index.ts")
	for i := range 10000 {
		p := fmt.Sprintf("/repo/packages/pkg%04d/src/index.ts", i)
		if got := matchFileIcon(p); got != wantTS {
			t.Fatalf("matchFileIcon(%q) = %d, want %d", p, got, wantTS)
		}
	}
	if len(fileIconRuleOf) != 1 {
		t.Fatalf("10k index.ts paths created %d cache entries, want 1", len(fileIconRuleOf))
	}

	// Cache remains bounded at maxFileIconCache when fed >maxFileIconCache unique basenames.
	clear(fileIconRuleOf)
	for i := range maxFileIconCache + 500 {
		_ = matchFileIcon(fmt.Sprintf("/repo/src/unique_%05d.go", i))
		if len(fileIconRuleOf) > maxFileIconCache {
			t.Fatalf("cache size %d exceeded bound %d", len(fileIconRuleOf), maxFileIconCache)
		}
	}
}

// --- Benchmarks ---

func BenchmarkProjIgnore20kFiles120Rules(b *testing.B) {
	tmp := b.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), buildBenchGitignore120(), 0o644); err != nil {
		b.Fatal(err)
	}
	ig := &projIgnore{}
	ig.pushDir(tmp)

	type entry struct {
		path  string
		name  string
		isDir bool
	}
	entries := make([]entry, 20000)
	exts := []string{".go", ".ts", ".tsx", ".js", ".json", ".md", ".css", ".html", ".yaml", ".log"}
	for i := range entries {
		ext := exts[i%len(exts)]
		name := fmt.Sprintf("component_%05d%s", i, ext)
		if i%200 == 0 {
			name = "important.log"
		}
		p := filepath.Join(tmp, fmt.Sprintf("packages/pkg%02d/src/sub%02d/%s", i/1000, (i/50)%20, name))
		entries[i] = entry{path: p, name: name, isDir: false}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ignored := 0
		for _, e := range entries {
			if ig.ignored(e.path, e.name, e.isDir) {
				ignored++
			}
		}
		if ignored == 0 {
			b.Fatal("expected some ignored files")
		}
	}
}

func BenchmarkFifIgnore20kFiles120Rules(b *testing.B) {
	tmp := b.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), buildBenchGitignore120(), 0o644); err != nil {
		b.Fatal(err)
	}
	ig := &fifIgnore{}
	ig.load(tmp)

	paths := make([]string, 20000)
	exts := []string{".go", ".ts", ".tsx", ".js", ".json", ".md", ".css", ".html", ".yaml", ".log"}
	for i := range paths {
		ext := exts[i%len(exts)]
		name := fmt.Sprintf("component_%05d%s", i, ext)
		if i%200 == 0 {
			name = "important.log"
		}
		paths[i] = filepath.Join(tmp, fmt.Sprintf("packages/pkg%02d/src/sub%02d/%s", i/1000, (i/50)%20, name))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ignored := 0
		for _, p := range paths {
			if ig.ignored(p, false) {
				ignored++
			}
		}
		if ignored == 0 {
			b.Fatal("expected some ignored files")
		}
	}
}

func BenchmarkFifNonASCIIFold5MB(b *testing.B) {
	baseLine := "func handleRequest(ctx Context, cfg Config) error { return processPayload(ctx, cfg) }\n"
	reps := (5 << 20) / len(baseLine)
	base := strings.Repeat(baseLine, reps)
	cases := []struct {
		name  string
		query string
		tail  string
	}{
		{"Uber", "Über", "Überblick über alles\n"},
		{"Cyrillic", "Привет", "Привет мир привет\n"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			text := base + tc.tail
			m, err := newMatcher(tc.query, false, false, false)
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				got := m.find(text, maxResults)
				if len(got) != 2 {
					b.Fatalf("got %d matches, want 2", len(got))
				}
			}
		})
	}
}

func BenchmarkFifLinesMinified10MB(b *testing.B) {
	chunk := "var a=1,b=2,c=3,d=4,e=5,f=6,g=7,h=8,i=9,j=10;"
	reps := (10 << 20) / len(chunk)
	text := strings.Repeat(chunk, reps/2) + "needleToken" + strings.Repeat(chunk, reps/2)
	m, err := newMatcher("needleToken", false, true, false)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		hits, n := m.lines(text, maxResults)
		if n != 1 || len(hits) != 1 {
			b.Fatalf("got n=%d hits=%d, want 1/1", n, len(hits))
		}
	}
}

func BenchmarkFifSearchFilesNonMatching(b *testing.B) {
	dir := b.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), buildBenchGitignore120(), 0o644); err != nil {
		b.Fatal(err)
	}
	body := []byte(strings.Repeat("func processItem(id int, name string) error { return nil }\n", 300)) // ~17 KB
	for i := range 200 {
		sub := filepath.Join(dir, fmt.Sprintf("pkg%02d", i/20))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("file_%03d.go", i)), body, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	m, err := newMatcher("zzzzNeverMatchesToken", false, false, false)
	if err != nil {
		b.Fatal(err)
	}
	sc := scope{paths: []string{dir}}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res := searchFiles(context.Background(), m, sc, nil, defaultFallback, maxResults)
		if res.searched != 201 || res.matches != 0 {
			b.Fatalf("got searched=%d matches=%d", res.searched, res.matches)
		}
	}
}

func BenchmarkGotoNonASCIIRoot50kRareQuery(b *testing.B) {
	a := newApp("")
	root := "/workspace/客户端"
	a.proj.folders = []string{root}
	a.proj.files = make([]string, maxIndexed)
	for i := range a.proj.files {
		name := fmt.Sprintf("handler_%05d.tsx", i)
		if i == maxIndexed-1 {
			name = "设置_panel.tsx"
		}
		a.proj.files[i] = fmt.Sprintf("%s/packages/pkg%03d/src/pages/vendors/ui/%s", root, i/100, name)
	}
	a.proj.filesGen = 1
	var cache gotoCache
	var syms symbolFile
	_ = cache.list(a)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		got := a.gotoList("设置", &syms, &cache)
		if len(got) != 1 || got[0].label != "设置_panel.tsx" {
			b.Fatalf("got %d items, want 1", len(got))
		}
	}
}

func BenchmarkPanelArrowKey100Results(b *testing.B) {
	a := newApp("")
	a.newFile()
	items := make([]item, maxShown)
	for i := range items {
		items[i] = item{
			label:  fmt.Sprintf("component_%03d.tsx", i),
			detail: fmt.Sprintf("packages/pkg%02d/src/ui/component_%03d.tsx", i/10, i),
		}
	}
	a.openPanel(&panel{
		placeholder: "Goto Anything",
		list:        func(string) []item { return items },
	})
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			tt.Key(0, ui.KeyDown)
		} else {
			tt.Key(0, ui.KeyUp)
		}
	}
}

func BenchmarkMatchFileIcon10kSameBasename(b *testing.B) {
	paths := make([]string, 10000)
	for i := range paths {
		paths[i] = fmt.Sprintf("/repo/packages/pkg%04d/src/index.ts", i)
	}
	matchFileIcon("/repo/warm.go")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		clear(fileIconRuleOf)
		var acc int
		for _, p := range paths {
			acc += matchFileIcon(p)
		}
		if acc <= 0 {
			b.Fatal("expected matches")
		}
	}
}

func BenchmarkGoToLineMinified10MB(b *testing.B) {
	a := newApp("")
	d := a.add("minified.js", strings.Repeat("abcdefghij", 1<<20)) // 10 MB single line
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		goToLine(d, 1, 5)
	}
}

func BenchmarkReadSymbolsDiskFile(b *testing.B) {
	dir := b.TempDir()
	var sb strings.Builder
	sb.WriteString("package demo\n\n")
	for i := range 4000 {
		fmt.Fprintf(&sb, "func handler%04d(x int) int { return x + %d }\n", i, i)
	}
	p := filepath.Join(dir, "big.go")
	if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	a := newApp("")
	a.proj.folders = []string{dir}
	a.proj.files = []string{p}
	a.proj.filesGen = 1
	var cache gotoCache
	_ = cache.list(a)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var syms symbolFile
		got := a.symbolList("big.go", "handler3999", &syms, &cache)
		if len(got) != 1 || got[0].label != "handler3999" {
			b.Fatalf("unexpected symbolList result: %+v", got)
		}
	}
}
