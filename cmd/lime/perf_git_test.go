package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

func makeRepoWith500Modified20KBFiles(tb testing.TB) (dir, commitHash string) {
	tb.Helper()
	dir, git := newRepo(tb)

	const numFiles = 500
	const linesPerFile = 350 // ~20 KB per file
	var baseLines []string
	baseLines = append(baseLines, "package bench")
	for i := 1; i < linesPerFile; i++ {
		baseLines = append(baseLines, fmt.Sprintf("var line%04d = %q", i, fmt.Sprintf("payload-%04d-0123456789abcdef0123456789abcdef", i)))
	}
	baseContent := strings.Join(baseLines, "\n") + "\n"
	modLines := append([]string(nil), baseLines...)
	modLines[linesPerFile/2] = "var lineMOD = \"changed-value-in-middle-of-file\""
	modContent := strings.Join(modLines, "\n") + "\n"

	for i := range numFiles {
		p := filepath.Join(dir, fmt.Sprintf("pkg%02d", i/25), fmt.Sprintf("file_%03d.go", i))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(baseContent), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")

	for i := range numFiles {
		p := filepath.Join(dir, fmt.Sprintf("pkg%02d", i/25), fmt.Sprintf("file_%03d.go", i))
		if err := os.WriteFile(p, []byte(modContent), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "modify 500 files")
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		tb.Fatal(err)
	}
	return dir, strings.TrimSpace(out)
}

func makeRepoWith20MBBlob(tb testing.TB) (dir, commitHash string) {
	tb.Helper()
	dir, git := newRepo(tb)

	if err := os.WriteFile(filepath.Join(dir, "small.txt"), []byte("hello\n"), 0o644); err != nil {
		tb.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")

	line := strings.Repeat("abcdefghij", 10) + "\n"
	big := strings.Repeat(line, (20<<20)/len(line))
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0o644); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "small.txt"), []byte("hello\nworld\n"), 0o644); err != nil {
		tb.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "add 20MB blob")
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		tb.Fatal(err)
	}
	return dir, strings.TrimSpace(out)
}

func makeRepoWith2000Remotes(tb testing.TB, loose bool) (dir, filePath, baseHash, unpushedHash string) {
	tb.Helper()
	dir, git := newRepo(tb)

	filePath = filepath.Join(dir, "main.go")
	if err := os.WriteFile(filePath, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		tb.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		tb.Fatal(err)
	}
	baseHash = strings.TrimSpace(out)

	var fi strings.Builder
	fi.Grow(2000 * 140)
	for i := 1; i <= 2000; i++ {
		fmt.Fprintf(&fi, "commit refs/remotes/origin/br-%04d\ncommitter dev <dev@example.com> %d +0000\ndata 8\nbr-%04d\nfrom %s\n\n",
			i, 1700000000+i, i, baseHash)
	}
	if _, err := gitWith(dir, fi.String(), "fast-import", "--quiet"); err != nil {
		tb.Fatal(err)
	}
	if loose {
		packs, _ := filepath.Glob(filepath.Join(dir, ".git", "objects", "pack", "*.pack"))
		for _, p := range packs {
			tmpPack := p + ".tmp"
			if err := os.Rename(p, tmpPack); err != nil {
				tb.Fatal(err)
			}
			idx := strings.TrimSuffix(p, ".pack") + ".idx"
			_ = os.Remove(idx)
			cmd := exec.Command("git", "-C", dir, "unpack-objects", "-q")
			f, err := os.Open(tmpPack)
			if err != nil {
				tb.Fatal(err)
			}
			cmd.Stdin = f
			if out, err := cmd.CombinedOutput(); err != nil {
				f.Close()
				tb.Fatalf("unpack-objects: %v: %s", err, out)
			}
			f.Close()
			_ = os.Remove(tmpPack)
		}
	}

	git("remote", "add", "origin", "git@github.com:org/repo.git")
	git("config", "branch.main.remote", "origin")
	git("config", "branch.main.merge", "refs/heads/br-0001")

	for i := 1; i <= 5; i++ {
		git("branch", fmt.Sprintf("local-%d", i), baseHash)
	}

	if err := os.WriteFile(filePath, []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		tb.Fatal(err)
	}
	git("commit", "-q", "-am", "unpushed")
	out, err = runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		tb.Fatal(err)
	}
	unpushedHash = strings.TrimSpace(out)
	return dir, filePath, baseHash, unpushedHash
}

func makeRepoWith300Commits(tb testing.TB) (dir, targetFile string) {
	tb.Helper()
	dir, git := newRepo(tb)

	var fi strings.Builder
	fi.Grow(300 * 160)
	for i := 1; i <= 300; i++ {
		msg := fmt.Sprintf("commit %03d", i)
		fmt.Fprintf(&fi, "commit refs/heads/main\nmark :%d\ncommitter dev <dev@example.com> %d +0000\ndata %d\n%s\n",
			i, 1700000000+i*60, len(msg), msg)
		if i > 1 {
			fmt.Fprintf(&fi, "from :%d\n", i-1)
		}
		body := fmt.Sprintf("line %d\n", i)
		fmt.Fprintf(&fi, "M 100644 inline file.txt\ndata %d\n%s\n", len(body), body)
	}
	if _, err := gitWith(dir, fi.String(), "fast-import", "--quiet"); err != nil {
		tb.Fatal(err)
	}
	git("checkout", "-q", "-f", "main")
	git("remote", "add", "origin", "git@github.com:org/repo.git")
	return dir, "file.txt"
}

func makeSyntheticBlameOutput(lines int) string {
	var sb strings.Builder
	sb.Grow(lines * 280)
	padding := strings.Repeat("x", 180)
	for i := range lines {
		hash := fmt.Sprintf("%040x", (i%100)+1)
		fmt.Fprintf(&sb, "%s %d %d 1\n", hash, i+1, i+1)
		if i < 100 {
			fmt.Fprintf(&sb, "author Author %03d\nauthor-mail <a%03d@example.com>\nauthor-time 1700000000\nsummary commit %03d %s\nfilename src/file.go\n", i, i, i, padding)
		} else {
			fmt.Fprintf(&sb, "author-tz +0000\ncommitter-tz +0000\nprevious %040x src/file.go\nfilename src/file.go\n", (i%100)+2)
		}
		fmt.Fprintf(&sb, "\t// line %06d %s\n", i, padding)
	}
	return sb.String()
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
}

func TestPerfCommitViewLazyBlobGuardAndReactiveUI(t *testing.T) {
	dir, git := newRepo(t)

	var baseLines []string
	baseLines = append(baseLines, "package demo")
	for i := 1; i <= 120; i++ {
		baseLines = append(baseLines, fmt.Sprintf("func f%03d() int { return %d }", i, i))
	}
	baseSrc := strings.Join(baseLines, "\n") + "\n"
	modLines := append([]string(nil), baseLines...)
	modLines[60] = "func f060() int { return 999 }"
	modSrc := strings.Join(modLines, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(dir, "mod.go"), []byte(baseSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")

	// Stage a modified normal file + an oversized (> largeFile) text file.
	bigLine := strings.Repeat("abcdefghij", 10) + "\n"
	bigSrc := strings.Repeat(bigLine, int(largeFile)/len(bigLine)+100)
	if err := os.WriteFile(filepath.Join(dir, "mod.go"), []byte(modSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(bigSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "mod.go", "big.txt")

	checkFiles := func(label string, files []*commitFile) *commitFile {
		t.Helper()
		byPath := map[string]*commitFile{}
		for _, f := range files {
			byPath[f.path] = f
		}
		big := byPath["big.txt"]
		if big == nil || !big.folded || len(big.hunks) != 0 || len(big.old.lines) != 0 || len(big.new.lines) != 0 {
			t.Fatalf("%s big.txt should be folded and unread, got %+v", label, big)
		}
		mod := byPath["mod.go"]
		if mod == nil || mod.folded || mod.full || len(mod.old.lines) != 0 || len(mod.new.lines) != 0 || len(mod.hunks) != 1 {
			t.Fatalf("%s mod.go should be lazily hunk-backed without full lines, got full=%v old=%d new=%d hunks=%d",
				label, mod != nil && mod.full, len(mod.old.lines), len(mod.new.lines), len(mod.hunks))
		}
		if mod.added != 1 || mod.deleted != 1 {
			t.Fatalf("%s mod.go counts = +%d/-%d, want +1/-1", label, mod.added, mod.deleted)
		}
		return mod
	}

	// Verify stagedChanges size guard + lazy blob loading.
	_, stagedFiles := readCommit(dir, stagedChanges, "")
	checkFiles("staged", stagedFiles)

	// Commit and verify historical commit size guard + lazy blob loading.
	git("commit", "-q", "-m", "big and mod")
	out, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSpace(out)
	_, commitFiles := readCommit(dir, hash, "")
	checkFiles("commit", commitFiles)

	// Mount in UI, verify hunk renders, gap expands lazily, sideRev bump stays clean,
	// and MyGo reactive invariants (Untracked / StaticEffects) remain empty.
	a := newApp("")
	a.open([]string{dir})
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()

	cv := a.showCommit(commit{hash: hash, short: hash[:7], subject: "big and mod"})
	tt.Frame()
	if !tt.HasText("func f060() int { return 999 }") {
		t.Fatalf("expected lazy hunk line to render, texts: %q", tt.Texts())
	}
	if tt.HasText("func f010() int { return 10 }") {
		t.Fatal("unchanged gap line should not be visible before expanding gap")
	}

	// Click the top gap row to lazily fetch full old/new blobs and expand unchanged lines.
	var modFile *commitFile
	for _, f := range cv.files {
		if f.path == "mod.go" {
			modFile = f
		}
	}
	if modFile == nil || modFile.full {
		t.Fatalf("expected mod.go lazy before gap click, got %+v", modFile)
	}
	if err := tt.Click(locales.CommitUnchangedLines(57)); err != nil {
		t.Fatalf("clicking gap row failed: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if !modFile.full || len(modFile.new.lines) != 121 {
		t.Fatalf("after gap expansion: full=%v lines=%d, want full=true lines=121", modFile.full, len(modFile.new.lines))
	}
	if !tt.HasText("func f010() int { return 10 }") {
		t.Fatalf("expected expanded line f010 to render after gap click, texts: %q", tt.Texts())
	}

	// Exercise sideRev bump, unified toggle, and theme/settings bump.
	a.touchSide()
	tt.Frame()
	a.layDiffs(cv, !cv.unified)
	bump(a.current().rev)
	tt.Frame()
	bump(a.l.rev)
	tt.Frame()

	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "commitview.go") || strings.Contains(loc, "settings.go:286") {
			t.Fatalf("commitTab has untracked signal read: %s", loc)
		}
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("commitTab has static effects: %v", se)
	}
}

func TestPerfCommitViewCancelledReadCommit(t *testing.T) {
	dir, _ := makeRepoWith20MBBlob(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body, files := readCommitCtx(ctx, dir, "HEAD", "")
	if body != "" || len(files) != 0 {
		t.Fatalf("canceled readCommitCtx returned body=%q files=%d", body, len(files))
	}
}

func TestPerfBlameParseRetainedHeap(t *testing.T) {
	runtime.GC()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	raw := makeSyntheticBlameOutput(40000) // ~14.8 MB
	rawLen := len(raw)
	parsed := parseBlame(raw)
	raw = ""

	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)

	if len(parsed) != 40000 || parsed[0] == nil || parsed[0].author != "Author 000" || parsed[0].path != "src/file.go" {
		t.Fatalf("unexpected parsed blame: len=%d first=%+v", len(parsed), parsed[0])
	}
	retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	runtime.KeepAlive(parsed)
	if retained > int64(rawLen)/4 {
		t.Fatalf("parseBlame retained %d bytes from %d-byte stdout (backing string pinned!)", retained, rawLen)
	}
}

func TestPerfBlameFocusNoOpAndCommitInvalidates(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "first")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	defer tt.Close()
	tt.Frame()
	d := a.current()
	if d.blame == nil || !d.blame.read || d.blame.stale {
		t.Fatalf("initial blame state: %+v", d.blame)
	}

	// No-op focus refresh: neither disk nor git changed -> blame must stay fresh
	// without re-running git blame.
	genBefore := d.blame.gen
	a.reloadChanged()
	tt.Frame()
	if d.blame.stale || d.blame.gen != genBefore {
		t.Fatalf("no-op reloadChanged invalidated blame: stale=%v gen=%d (want %d)", d.blame.stale, d.blame.gen, genBefore)
	}

	// Stage and commit a change: index blob stays identical across git commit,
	// but HEAD moves -> readBases must detect HEAD change and re-blame line 2 as "second".
	if err := os.WriteFile(file, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	a.reloadChanged()
	tt.Frame()
	if bl := d.blame.lineOf(d, 2); bl == nil || bl.hash != uncommitted {
		t.Fatalf("before commit line 2 blame = %+v, want uncommitted", bl)
	}
	genBeforeCommit := d.blame.gen
	git("commit", "-q", "-m", "second")
	a.reloadChanged()
	tt.Frame()
	if d.blame.gen == genBeforeCommit {
		t.Fatal("HEAD move after commit did not invalidate and re-run blame")
	}
	if bl := d.blame.lineOf(d, 2); bl == nil || bl.subject != "second" {
		t.Fatalf("after commit line 2 blame = %+v, want 'second'", bl)
	}
}

func TestPerfBlameLargeFileSingleLineAndUpgradeToFull(t *testing.T) {
	dir, git := newRepo(t)
	file := filepath.Join(dir, "big.go")

	const nLines = singleLineBlameThreshold + 200
	var lines []string
	lines = append(lines, "package big")
	for i := 1; i < nLines; i++ {
		lines = append(lines, fmt.Sprintf("var v%04d = %d", i, i))
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "first big")

	lines[900] = "var v0900 = 99999"
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-q", "-am", "second big")

	a := newApp("")
	a.open([]string{file})
	a.reloadChanged()
	tt := ui.NewTester(a.view, 900, 600)
	defer tt.Close()
	tt.Frame()
	d := a.current()

	// Large file with Toggle Blame OFF must not eagerly run full-file git blame.
	if d.blame == nil {
		t.Fatal("expected blame state initialized")
	}
	if d.blame.read || len(d.blame.lines) != 0 {
		t.Fatalf("large file eagerly ran full blame: read=%v lines=%d", d.blame.read, len(d.blame.lines))
	}

	// Rest caret on line 900 -> single-line -L blame populates inline inlay without full blame.
	end900 := d.st.Buffer.Snapshot().LineEnd(900)
	d.st.Select(end900, end900)
	d.st.Refresh()
	tt.Frame()
	tt.Advance(blameDelay)
	tt.Frame()
	inlays := editorInlays(d.st)
	if !d.blame.inline || len(inlays) != 1 || !strings.Contains(inlays[0].Text, "second big") {
		t.Fatalf("single-line inline blame = %+v (inline=%v)", inlays, d.blame.inline)
	}
	if d.blame.read || len(d.blame.lines) != 0 {
		t.Fatalf("single-line inline blame unexpectedly loaded full file: read=%v lines=%d", d.blame.read, len(d.blame.lines))
	}

	// Enabling Toggle Blame upgrades cleanly to full-file blame.
	a.run("toggle_blame")
	tt.Frame()
	if !d.blame.shown || !d.blame.read || len(d.blame.lines) != nLines {
		t.Fatalf("toggle_blame upgrade: shown=%v read=%v lines=%d (want %d)", d.blame.shown, d.blame.read, len(d.blame.lines), nLines)
	}
	if bl := d.blame.lineOf(d, 900); bl == nil || bl.subject != "second big" {
		t.Fatalf("full blame line 900 = %+v, want 'second big'", bl)
	}
	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "blame.go") {
			t.Fatalf("blame UI has untracked signal read: %s", loc)
		}
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("blame UI has static effects: %v", se)
	}
}

func TestPerfHistoryCachedNoOpAndInvalidatesOnCommit(t *testing.T) {
	dir, file := makeRepoWith300Commits(t)
	a := newApp("")
	a.git = readRepo(dir)
	a.hist.root = a.git.root
	a.hist.file = file
	a.readHistory()
	if !a.hist.loaded || len(a.hist.commits) != 300 {
		t.Fatalf("initial history: loaded=%v len=%d", a.hist.loaded, len(a.hist.commits))
	}
	firstPtr := &a.hist.commits[0]
	firstHead := a.hist.head

	// Repeated readHistory while HEAD has not moved reuses cached commits.
	a.readHistory()
	if &a.hist.commits[0] != firstPtr || a.hist.head != firstHead {
		t.Fatal("expected cached no-op readHistory to reuse commits slice")
	}

	// New commit moves HEAD and invalidates the cache.
	if err := os.WriteFile(filepath.Join(dir, file), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(dir, "commit", "-q", "-am", "commit 301"); err != nil {
		t.Fatal(err)
	}
	a.readHistory()
	if a.hist.head == firstHead || len(a.hist.commits) != 300 || a.hist.commits[0].subject != "commit 301" {
		t.Fatalf("after new commit: head=%q subject=%q", a.hist.head, a.hist.commits[0].subject)
	}
}

func TestPerfRemoteStalledPullDoesNotBlockLocalStageAndAbortsPromptly(t *testing.T) {
	clearProxyEnv(t)

	// Local TCP blackhole: accepts connections and never sends any bytes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var connsMu sync.Mutex
	var held []net.Conn
	defer func() {
		connsMu.Lock()
		for _, c := range held {
			c.Close()
		}
		connsMu.Unlock()
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connsMu.Lock()
			held = append(held, c)
			connsMu.Unlock()
		}
	}()

	dir, git := newRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("remote", "add", "origin", fmt.Sprintf("http://%s/repo.git", ln.Addr()))
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("config", "branch.main.remote", "origin")
	git("config", "branch.main.merge", "refs/heads/main")

	oldTimeout, oldLowSpeed, oldReport := remoteTimeout, remoteLowSpeedTime, reportRemoteError
	remoteTimeout = 10 * time.Second
	remoteLowSpeedTime = 1
	var reportedErr atomic.Value
	reportRemoteError = func(title, body string) { reportedErr.Store(body) }
	defer func() {
		remoteTimeout, remoteLowSpeedTime, reportRemoteError = oldTimeout, oldLowSpeed, oldReport
	}()

	a := newApp("")
	a.open([]string{dir})
	root := a.git.root

	pullStart := time.Now()
	pullDone := make(chan struct{})
	go func() {
		defer close(pullDone)
		a.pull()
	}()

	// Wait until git fetch is actively connected and stalled on the blackhole.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		connsMu.Lock()
		n := len(held)
		connsMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Local git add under repoLock(root) must NOT be blocked by the hung pull.
	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	mu := repoLock(root)
	mu.Lock()
	_, addErr := gitWith(root, "", "add", "local.txt")
	mu.Unlock()
	addElapsed := time.Since(t0)
	if addErr != nil {
		t.Fatalf("local git add failed: %v", addErr)
	}
	if addElapsed > 100*time.Millisecond {
		t.Fatalf("local git add blocked for %v while pull was stalled (want < 100ms)", addElapsed)
	}

	<-pullDone
	pullElapsed := time.Since(pullStart)
	if pullElapsed >= 6*time.Second {
		t.Fatalf("stalled pull waited %v instead of aborting promptly via http.lowSpeedTime", pullElapsed)
	}
	if a.remote != "" {
		t.Fatalf("a.remote stayed %q after stalled pull failed", a.remote)
	}
	if msg, _ := reportedErr.Load().(string); msg == "" {
		t.Fatal("expected error to be reported for stalled pull")
	}
}

func TestPerfRemotePullConnectionDropRecoveryAndRebase(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	// Server that accepts and immediately closes/drops the TCP connection.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	bare := t.TempDir()
	if _, err := runGit(bare, "init", "-q", "--bare", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	dir, git := newRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "one")
	git("remote", "add", "origin", bare)
	git("push", "-q", "-u", "origin", "main")

	// Push a remote commit from a second clone, and make a local commit to exercise pull.rebase.
	other := t.TempDir()
	if _, err := runGit(other, "clone", "-q", bare, "."); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "remote.txt"), []byte("r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(other, "-c", "user.name=t", "-c", "user.email=t@t", "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(other, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "remote commit"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(other, "push", "-q"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("l\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "local.txt")
	git("commit", "-q", "-m", "local commit")
	git("config", "pull.rebase", "true")

	// Attempt 1: point origin at dropping server -> fails fast and leaves a.remote clean.
	git("remote", "set-url", "origin", fmt.Sprintf("http://%s/repo.git", ln.Addr()))
	oldReport := reportRemoteError
	var errCount atomic.Int32
	reportRemoteError = func(title, body string) { errCount.Add(1) }
	defer func() { reportRemoteError = oldReport }()

	a := newApp("")
	a.open([]string{dir})
	a.pull()
	if a.remote != "" {
		t.Fatalf("a.remote = %q after connection drop, want empty", a.remote)
	}
	if errCount.Load() != 1 {
		t.Fatalf("errCount = %d after connection drop, want 1", errCount.Load())
	}

	git("remote", "set-url", "origin", bare)
	git("config", "pull.ff", "only")
	before, err := runGit(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := runRemotePull(ctx, dir, readGitConfigMap(ctx, dir)); err == nil {
		t.Fatal("pull.ff=only must reject divergent history even with pull.rebase=true")
	}
	if after, err := runGit(dir, "rev-parse", "HEAD"); err != nil || after != before {
		t.Fatalf("rejected pull changed HEAD from %q to %q: %v", before, after, err)
	}
	git("config", "--unset", "pull.ff")
	a.pull()
	if a.remote != "" {
		t.Fatalf("a.remote = %q after recovery pull, want empty", a.remote)
	}
	if errCount.Load() != 1 {
		t.Fatalf("unexpected error during recovery pull: errCount=%d", errCount.Load())
	}
	logOut, _ := runGit(dir, "log", "-3", "--format=%s")
	if !strings.Contains(logOut, "local commit") || !strings.Contains(logOut, "remote commit") {
		t.Fatalf("expected rebased history with both commits, got:\n%s", logOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "remote.txt")); err != nil {
		t.Fatalf("expected remote.txt after recovery pull: %v", err)
	}
}

func TestPerfRemoteFetchSkipsReloadChangedAndCancelProtectsNewProject(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	// Part 1: Verify fetch updates ahead/behind without reloading open files.
	bare := t.TempDir()
	if _, err := runGit(bare, "init", "-q", "--bare", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	dir, git := newRepo(t)
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "one")
	git("remote", "add", "origin", bare)
	git("push", "-q", "-u", "origin", "main")

	other := t.TempDir()
	if _, err := runGit(other, "clone", "-q", bare, "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(other, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(other, "push", "-q"); err != nil {
		t.Fatal(err)
	}

	a := newApp("")
	a.open([]string{dir, file})
	a.reloadChanged()
	d := a.docAt(file)
	baseGenBefore := d.baseGen

	a.fetch()
	if a.git.behind != 1 {
		t.Fatalf("after fetch: behind=%d, want 1", a.git.behind)
	}
	if d.baseGen != baseGenBefore {
		t.Fatalf("fetch unexpectedly triggered reloadChanged/readBases (baseGen %d -> %d)", baseGenBefore, d.baseGen)
	}

	// Part 2: Verify canceling an in-flight remote op on project switch does not
	// clobber the new project's a.remote or show a stale error dialog.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	connected := make(chan struct{}, 1)
	go func() {
		var held []net.Conn
		defer func() {
			for _, c := range held {
				c.Close()
			}
		}()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}()

	repoA, gitA := newRepo(t)
	gitA("commit", "-q", "--allow-empty", "-m", "init")
	gitA("remote", "add", "origin", fmt.Sprintf("http://%s/repoA.git", ln.Addr()))
	repoB, gitB := newRepo(t)
	gitB("commit", "-q", "--allow-empty", "-m", "initB")

	oldReport := reportRemoteError
	var staleDialogs atomic.Int32
	reportRemoteError = func(title, body string) { staleDialogs.Add(1) }
	defer func() { reportRemoteError = oldReport }()

	// Simulate async background completion by running fetch on a goroutine and canceling via readGit on repoB.
	app2 := newApp("")
	app2.git = readRepo(repoA)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	op := &remoteOp{root: app2.git.root, cancel: cancel}
	remoteOpsMu.Lock()
	remoteOps[app2] = op
	remoteOpsMu.Unlock()

	var fetchErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, fetchErr = gitWithContext(ctx, op.root, "", append(remoteTransportArgs(), "fetch")...)
	}()
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fetch to connect to blackhole")
	}

	// Switch project to repoB and start a new remote indicator on repoB.
	app2.proj.folders = []string{repoB}
	app2.remote = locales.StatusFetching()
	app2.readGit()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("switching project did not cancel repoA's in-flight remote op")
	}
	if fetchErr == nil || !op.canceled.Load() {
		t.Fatalf("expected canceled error, fetchErr=%v canceled=%v", fetchErr, op.canceled.Load())
	}
	if app2.remote != locales.StatusFetching() {
		t.Fatalf("stale repoA op clobbered repoB's a.remote: %q", app2.remote)
	}
	if staleDialogs.Load() != 0 {
		t.Fatalf("canceled op emitted %d error dialogs, want 0", staleDialogs.Load())
	}
}

func BenchmarkReadCommit500ModifiedFiles20KB(b *testing.B) {
	dir, hash := makeRepoWith500Modified20KBFiles(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, files := readCommit(dir, hash, "")
		if len(files) != 500 {
			b.Fatalf("got %d files, want 500", len(files))
		}
	}
}

func BenchmarkReadCommit20MBBlob(b *testing.B) {
	dir, hash := makeRepoWith20MBBlob(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, files := readCommit(dir, hash, "")
		if len(files) != 2 {
			b.Fatalf("got %d files, want 2", len(files))
		}
	}
}

func BenchmarkCommitTabSideRev1000Files(b *testing.B) {
	a := newApp("")
	cv := &commitView{
		commit: commit{hash: "0123456789abcdef0123456789abcdef01234567", short: "0123456", subject: "1000 files"},
		root:   "/repo",
		loaded: true,
		dirty:  true,
	}
	oldFT := splitText("package p\nconst x = 1\n", "a.go")
	newFT := splitText("package p\nconst x = 2\n", "a.go")
	hunks := editor.DiffPatch("a.go", "a.go", "package p\nconst x = 1\n", "package p\nconst x = 2\n").Hunks
	for i := range 1000 {
		cv.files = append(cv.files, &commitFile{
			change:  change{status: 'M', path: fmt.Sprintf("pkg/file_%04d.go", i)},
			added:   1,
			deleted: 1,
			hunks:   hunks,
			old:     oldFT,
			new:     newFT,
		})
	}
	d := newDoc("", "")
	d.kind, d.commit = commitDoc, cv
	a.group().docs = append(a.group().docs, d)
	a.show(d)

	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.touchSide()
		tt.Frame()
	}
}

func BenchmarkReadBranches2000Remotes(b *testing.B) {
	dir, _, _, _ := makeRepoWith2000Remotes(b, true)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		br := readBranches(dir)
		if len(br.remote) != 2000 {
			b.Fatalf("got %d remote branches, want 2000", len(br.remote))
		}
	}
}

func BenchmarkShowDeleteBranch2000Remotes(b *testing.B) {
	dir, _, _, _ := makeRepoWith2000Remotes(b, true)
	a := newApp("")
	a.git = readRepo(dir)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.showDeleteBranch()
		if a.panel == nil {
			b.Fatal("expected delete branch panel")
		}
		a.panel = nil
	}
}

func BenchmarkReadPermalink2000Remotes(b *testing.B) {
	dir, filePath, baseHash, unpushedHash := makeRepoWith2000Remotes(b, true)

	b.Run("Unpushed", func(b *testing.B) {
		if _, err := runGit(dir, "reset", "--hard", "-q", unpushedHash); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, pushed, _, err := readPermalink(filePath, 0, 0)
			if err != nil || pushed {
				b.Fatalf("unpushed: pushed=%v err=%v", pushed, err)
			}
		}
	})

	b.Run("Pushed", func(b *testing.B) {
		if _, err := runGit(dir, "reset", "--hard", "-q", baseHash); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, pushed, _, err := readPermalink(filePath, 0, 0)
			if err != nil || !pushed {
				b.Fatalf("pushed: pushed=%v err=%v", pushed, err)
			}
		}
	})
}

func BenchmarkHistoryNoOpFocusRefresh(b *testing.B) {
	dir, file := makeRepoWith300Commits(b)
	a := newApp("")
	a.git = readRepo(dir)
	a.hist.root = a.git.root
	a.hist.file = file
	a.readHistory()
	if len(a.hist.commits) != 300 {
		b.Fatalf("got %d commits, want 300", len(a.hist.commits))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.readHistory()
	}
}
