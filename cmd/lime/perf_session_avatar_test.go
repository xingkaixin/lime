package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func BenchmarkSessionAutosave48MBDirty(b *testing.B) {
	dir := b.TempDir()
	l := newLime(dir)
	a := l.newWindow()
	chunk := strings.Repeat("func example(x int) int { return x + 1 } // padding text\n", (16<<20)/57)
	for range 3 {
		a.newFile()
		a.current().st.Buffer.Set(chunk)
	}
	a.newFile()
	tiny := a.current()
	tiny.st.Buffer.Set("hello\n")

	// Prime initial save so the 3 huge dirty tabs are already persisted once.
	l.sessionChanged()
	l.sessionGen++
	if err := l.writeSession(l.sessionFor(true), l.sessionGen); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			tiny.st.Buffer.Set("hello!\n")
		} else {
			tiny.st.Buffer.Set("hello?\n")
		}
		if !l.sessionChanged() {
			b.Fatal("expected session change")
		}
		l.sessionGen++
		if err := l.writeSession(l.sessionFor(true), l.sessionGen); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if fi, err := os.Stat(l.sessionPath()); err == nil {
		b.ReportMetric(float64(fi.Size()), "session_json_B")
	}
}

func BenchmarkSessionAutosave48MBDirtyWithWorkspace(b *testing.B) {
	dir := b.TempDir()
	projA := filepath.Join(b.TempDir(), "projA")
	projB := filepath.Join(b.TempDir(), "projB")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		b.Fatal(err)
	}
	l := newLime(dir)
	a := l.newWindow()
	a.switchProject(projA)
	chunk := strings.Repeat("func workspaceDirty(x int) int { return x * 3 } // padding\n", (16<<20)/59)
	for range 3 {
		a.newFile()
		a.current().st.Buffer.Set(chunk)
	}
	// Switching to projB stores projA's 48 MiB of dirty buffers in l.workspaces.
	a.switchProject(projB)
	tiny := a.current()
	tiny.st.Buffer.Set("hello\n")

	l.sessionChanged()
	l.sessionGen++
	if err := l.writeSession(l.sessionFor(true), l.sessionGen); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			tiny.st.Buffer.Set("hello!\n")
		} else {
			tiny.st.Buffer.Set("hello?\n")
		}
		if !l.sessionChanged() {
			b.Fatal("expected session change")
		}
		l.sessionGen++
		if err := l.writeSession(l.sessionFor(true), l.sessionGen); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if fi, err := os.Stat(l.sessionPath()); err == nil {
		b.ReportMetric(float64(fi.Size()), "session_json_B")
	}
}

func BenchmarkSessionRestore100Tabs100KB(b *testing.B) {
	wsDir := b.TempDir()
	stateDir := b.TempDir()
	line := "package sample\n\nfunc ComputeValue(a, b int) int {\n\treturn a*31 + b\n}\n"
	content := []byte(strings.Repeat(line, (100<<10)/len(line)))
	docs := make([]sessionDoc, 100)
	for i := range docs {
		p := filepath.Join(wsDir, fmt.Sprintf("file_%03d.go", i))
		if err := os.WriteFile(p, content, 0o644); err != nil {
			b.Fatal(err)
		}
		docs[i] = sessionDoc{Path: p, Syntax: "Go", Sels: [][2]int{{10, 10}}}
	}
	s := session{
		Windows: []sessionWindow{{
			Layout:  "Single",
			Focus:   0,
			Folders: []string{wsDir},
			SideBar: "files",
			Groups:  []sessionGroup{{Active: 0, Docs: docs}},
		}},
	}
	raw, err := json.Marshal(s)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "session.json"), raw, 0o600); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		l := newLime(stateDir)
		l.restoreSession()
		if len(l.wins) != 1 || l.wins[0].docCount() != 100 {
			b.Fatalf("restored %d wins / %d docs", len(l.wins), l.wins[0].docCount())
		}
	}
}

func BenchmarkDocAt300OpenTabsDepth6(b *testing.B) {
	root := b.TempDir()
	deep := filepath.Join(root, "d1", "d2", "d3", "d4", "d5", "d6")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		b.Fatal(err)
	}
	files := make([]string, 300)
	for i := range files {
		p := filepath.Join(deep, fmt.Sprintf("tab_%03d.go", i))
		if err := os.WriteFile(p, []byte("package p\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		files[i] = p
	}
	target := filepath.Join(deep, "unopened.go")
	if err := os.WriteFile(target, []byte("package p\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	a := newApp("")
	a.open(files)
	if a.docCount() != 300 {
		b.Fatalf("opened %d docs, want 300", a.docCount())
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if d := a.docAt(target); d != nil {
			b.Fatalf("unexpected doc match: %s", d.path)
		}
	}
}

func BenchmarkOpen160FilesSameDir(b *testing.B) {
	root := b.TempDir()
	deep := filepath.Join(root, "d1", "d2", "d3", "d4", "d5", "d6")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		b.Fatal(err)
	}
	files := make([]string, 160)
	for i := range files {
		p := filepath.Join(deep, fmt.Sprintf("open_%03d.go", i))
		if err := os.WriteFile(p, []byte("package p\nfunc f() {}\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		files[i] = p
	}
	b.ReportAllocs()
	b.StopTimer()
	for range b.N {
		a := newApp("")
		b.StartTimer()
		a.open(files)
		b.StopTimer()
		if a.docCount() != len(files) {
			b.Fatalf("opened %d docs, want %d", a.docCount(), len(files))
		}
	}
}

func BenchmarkCloseTabs300(b *testing.B) {
	const n = 300
	b.ReportAllocs()
	b.StopTimer()
	for range b.N {
		a := newApp("")
		for i := range n {
			p := fmt.Sprintf("module%03d/src/file%03d.go", i, i)
			a.addDocNoWatch(newDocWithStamp(p, "package p\n", stamp{}))
		}
		b.StartTimer()
		a.closeTabs(a.group().docs, func(*doc) bool { return true })
		b.StopTimer()
		if a.docCount() != 0 || len(a.closed) != n {
			b.Fatalf("remaining=%d closed=%d", a.docCount(), len(a.closed))
		}
	}
}

func TestSessionDraftAutosaveBackwardCompatAndGC(t *testing.T) {
	stateDir := t.TempDir()
	wsDir := t.TempDir()
	diskPath := filepath.Join(wsDir, "notes.txt")
	if err := os.WriteFile(diskPath, []byte("disk original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Legacy inline session.json (pre-draft format) restores seamlessly.
	legacyText := strings.Repeat("legacy inline text line\n", 400)
	legacyRaw := []byte("\xc4\xe3\xba\xc3\n")
	legacy := session{
		Windows: []sessionWindow{{
			Layout:  "Single",
			Focus:   0,
			SideBar: "files",
			Groups: []sessionGroup{{
				Active: 0,
				Docs: []sessionDoc{
					{Path: diskPath, Text: &legacyText, Syntax: "Plain Text"},
					{Raw: legacyRaw, Syntax: "Plain Text"},
				},
			}},
		}},
	}
	legacyBytes, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "session.json"), legacyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	lLegacy := newLime(stateDir)
	lLegacy.restoreSession()
	if len(lLegacy.wins) != 1 || lLegacy.wins[0].docCount() != 2 {
		t.Fatalf("legacy restore got %d wins", len(lLegacy.wins))
	}
	d0 := lLegacy.wins[0].groups[0].docs[0]
	d1 := lLegacy.wins[0].groups[0].docs[1]
	if d0.st.Buffer.String() != legacyText || !d0.dirty() {
		t.Fatal("legacy inline Text doc did not restore")
	}
	if d0.st.Buffer.Undo(); d0.st.Buffer.String() != "disk original\n" {
		t.Fatalf("legacy Undo gave %q, want disk original", d0.st.Buffer.String())
	}
	if d1.st.Buffer.String() != string(legacyRaw) {
		t.Fatalf("legacy inline Raw doc gave %q, want %q", d1.st.Buffer.String(), string(legacyRaw))
	}

	// 2. Draft-backed incremental autosave: large dirty buffer written once and reused.
	draftDir := t.TempDir()
	l := newLime(draftDir)
	a := l.newWindow()
	a.open([]string{diskPath})
	big := a.current()
	bigText := strings.Repeat("draft content line 0123456789\n", 1024) // ~30 KiB >= 4 KiB
	big.st.Buffer.Set(bigText)
	a.newFile()
	tiny := a.current()
	tiny.st.Buffer.Set("tiny-1")
	a.newFile()
	nonUTF8 := a.current()
	rawBig := strings.Repeat("\xc4\xe3\xba\xc3\n", 1024) // ~5 KiB non-UTF8
	nonUTF8.st.Buffer.Set(rawBig)

	// Place a stale crash-leftover orphan file in drafts/ to verify GC cleans it.
	if err := os.MkdirAll(l.draftsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(l.draftsDir(), "orphan-leftover")
	if err := os.WriteFile(orphan, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := l.saveSession(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan draft to be removed, stat err=%v", err)
	}
	sRaw, err := os.ReadFile(l.sessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(sRaw) >= 4096 {
		t.Fatalf("session.json unexpectedly large (%d bytes); draft offloading failed", len(sRaw))
	}
	firstDraftID := big.draftID
	if firstDraftID == "" {
		t.Fatal("expected big dirty doc to receive a draftID")
	}
	draftFile := filepath.Join(l.draftsDir(), firstDraftID)
	fi1, err := os.Stat(draftFile)
	if err != nil {
		t.Fatalf("draft file missing: %v", err)
	}

	// Edit ONLY the tiny tab and autosave again: big draft must NOT be rewritten.
	tiny.st.Buffer.Set("tiny-2")
	l.sessionGen++
	sNext := l.sessionFor(true)
	if sNext.Windows[0].Groups[0].Docs[0].unsaved != nil {
		t.Fatal("unchanged draft-backed doc still attached unsaved snapshot")
	}
	if err := l.writeSession(sNext, l.sessionGen); err != nil {
		t.Fatal(err)
	}
	if big.draftID != firstDraftID {
		t.Fatalf("draftID changed on unrelated edit: %q -> %q", firstDraftID, big.draftID)
	}
	fi2, err := os.Stat(draftFile)
	if err != nil || !fi2.ModTime().Equal(fi1.ModTime()) {
		t.Fatalf("unchanged draft file was rewritten or vanished: err=%v", err)
	}

	// Restore into a fresh lime instance and verify all buffers (including non-UTF8) + Undo.
	l2 := newLime(draftDir)
	l2.restoreSession()
	w2 := l2.wins[0]
	if w2.docCount() != 3 {
		t.Fatalf("restored %d docs, want 3", w2.docCount())
	}
	rbig := w2.groups[0].docs[0]
	rtiny := w2.groups[0].docs[1]
	rraw := w2.groups[0].docs[2]
	if rbig.st.Buffer.String() != bigText || !rbig.dirty() {
		t.Fatal("draft-backed text did not restore identically")
	}
	if rtiny.st.Buffer.String() != "tiny-2" {
		t.Fatalf("tiny text = %q, want tiny-2", rtiny.st.Buffer.String())
	}
	if rraw.st.Buffer.String() != rawBig {
		t.Fatal("non-UTF8 draft-backed text did not restore byte-for-byte")
	}
	if rbig.draftID != firstDraftID || !l2.hasDraft(firstDraftID) {
		t.Fatal("restored draft doc did not preserve draftID / writtenDrafts state")
	}

	// 3. Edit big doc: writes a new draft file and GCs the old one.
	bigText2 := bigText + "appended line\n"
	big.st.Buffer.Set(bigText2)
	if err := l.saveSession(); err != nil {
		t.Fatal(err)
	}
	if big.draftID == firstDraftID {
		t.Fatal("edited dirty doc reused previous draftID")
	}
	if _, err := os.Stat(draftFile); !os.IsNotExist(err) {
		t.Fatalf("old draft file was not garbage collected: err=%v", err)
	}

	// 4. Save big doc and close nonUTF8 -> all draft files must be GC'd.
	a.save(big)
	a.remove(nonUTF8)
	if err := l.saveSession(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(l.draftsDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 draft files after cleaning all dirty docs, got %d", len(entries))
	}

	// 5. Graceful fallback when a draft file is missing or has an invalid path traversal ID.
	badDir := t.TempDir()
	badSession := session{
		Windows: []sessionWindow{{
			Layout:  "Single",
			Groups:  []sessionGroup{{Active: 0, Docs: []sessionDoc{{Path: diskPath, Draft: "missing-id", Syntax: "Plain Text"}, {Path: diskPath, Draft: "../escape", Syntax: "Plain Text"}}}},
			SideBar: "files",
		}},
	}
	badRaw, _ := json.Marshal(badSession)
	if err := os.WriteFile(filepath.Join(badDir, "session.json"), badRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	lBad := newLime(badDir)
	lBad.restoreSession()
	if len(lBad.wins) != 1 || lBad.wins[0].docCount() != 2 {
		t.Fatalf("fallback restore got %d docs, want 2", lBad.wins[0].docCount())
	}
	if got := lBad.wins[0].groups[0].docs[0].st.Buffer.String(); got != bigText2 {
		t.Fatalf("missing draft did not fall back to disk file: got len %d, want %d", len(got), len(bigText2))
	}
}

func TestSessionWorkspaceDraftOffloading(t *testing.T) {
	stateDir := t.TempDir()
	projA := filepath.Join(t.TempDir(), "alpha")
	projB := filepath.Join(t.TempDir(), "beta")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(projA, "big.go")
	if err := os.WriteFile(fileA, []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	l := newLime(stateDir)
	a := l.newWindow()
	a.open([]string{projA, fileA})
	dirtyA := strings.Repeat("func alpha() {}\n", 1024) // ~16 KiB
	a.current().st.Buffer.Set(dirtyA)

	// Switch to projB before any session save; workspace holds snapshot in memory.
	a.switchProject(projB)
	if !workspaceHasUnsaved(l.workspaces[projA]) {
		t.Fatal("workspaceHasUnsaved returned false for draft-backed workspace")
	}

	// Switch back immediately (before saveSession) -> restores directly from in-memory snapshot.
	a.switchProject(projA)
	if d := a.docAt(fileA); d == nil || d.st.Buffer.String() != dirtyA {
		t.Fatal("immediate switch back lost in-memory workspace draft")
	}

	// Switch to projB again and persist session.json -> workspace draft offloaded to disk.
	a.switchProject(projB)
	if err := l.saveSession(); err != nil {
		t.Fatal(err)
	}
	sRaw, err := os.ReadFile(l.sessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(sRaw) >= 4096 {
		t.Fatalf("session.json with workspace draft too large: %d bytes", len(sRaw))
	}

	// Fresh lime instance restores session.json and switches back to projA from draft file.
	l2 := newLime(stateDir)
	l2.restoreSession()
	w2 := l2.wins[0]
	w2.switchProject(projA)
	if d := w2.docAt(fileA); d == nil || d.st.Buffer.String() != dirtyA || !d.dirty() {
		t.Fatal("restored workspace switch back lost draft-backed dirty text")
	}
}

func TestSessionRestoreLazyDiffBaseAndSelections(t *testing.T) {
	wsDir := t.TempDir()
	stateDir := t.TempDir()
	docs := make([]sessionDoc, 6)
	for i := range docs {
		p := filepath.Join(wsDir, fmt.Sprintf("f%d.go", i))
		text := fmt.Sprintf("package p%d\nfunc f%d() int { return %d }\n", i, i, i)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		docs[i] = sessionDoc{Path: p, Syntax: "Go", Sels: [][2]int{{12, 18}}}
	}
	binPath := filepath.Join(wsDir, "data.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(wsDir, "pic.png")
	if err := os.WriteFile(imgPath, makeSampleAvatarPNG(t, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	docs = append(docs,
		sessionDoc{Path: binPath, Syntax: "Plain Text"},
		sessionDoc{Path: imgPath, Syntax: "Plain Text"},
	)

	s := session{
		Windows: []sessionWindow{{
			Layout:  "Single",
			Focus:   0,
			SideBar: "files",
			Groups:  []sessionGroup{{Active: 0, Docs: docs}},
		}},
	}
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(stateDir, "session.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	l := newLime(stateDir)
	l.restoreSession()
	a := l.wins[0]
	if a.docCount() != 8 {
		t.Fatalf("restored %d docs, want 8", a.docCount())
	}
	active := a.groups[0].docs[0]
	inactive := a.groups[0].docs[3]
	if active.st.DiffBase == nil || active.st.DiffBase.String() != active.st.Buffer.String() {
		t.Fatal("active restored tab missing DiffBase")
	}
	if got := active.st.Selection(); got != (editor.Selection{Anchor: 12, Head: 18}) {
		t.Fatalf("active restored selection = %+v, want {12 18}", got)
	}
	if inactive.st.DiffBase != nil {
		t.Fatal("inactive restored tab eagerly allocated DiffBase")
	}
	// Saving session before ever visiting inactive tab preserves its selection.
	snap := l.session()
	if got := snap.Windows[0].Groups[0].Docs[3].Sels; !slices.Equal(got, [][2]int{{12, 18}}) {
		t.Fatalf("unvisited tab lost selections on re-save: %v", got)
	}
	// Switching to inactive tab materializes DiffBase and selections identically.
	a.show(inactive)
	if inactive.st.DiffBase == nil || inactive.st.DiffBase.String() != inactive.st.Buffer.String() {
		t.Fatal("inactive tab did not materialize DiffBase on show")
	}
	if got := inactive.st.Selection(); got != (editor.Selection{Anchor: 12, Head: 18}) {
		t.Fatalf("inactive selection after show = %+v, want {12 18}", got)
	}
	if a.groups[0].docs[6].kind != binaryDoc || a.groups[0].docs[7].kind != imageDoc {
		t.Fatalf("binary/image kinds = %d/%d, want %d/%d", a.groups[0].docs[6].kind, a.groups[0].docs[7].kind, binaryDoc, imageDoc)
	}
}

func TestDocAtCanonicalCacheAndSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on windows")
	}
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	otherDir := filepath.Join(root, "other")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "linkdir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(realDir, "a.go")
	f2 := filepath.Join(otherDir, "target.go")
	if err := os.WriteFile(f1, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(realDir, "alias.go")
	if err := os.Symlink(f2, fileLink); err != nil {
		t.Fatal(err)
	}

	a := newApp("")
	// Batch open includes regular file + file-level symlink + target of that symlink.
	a.open([]string{filepath.Join(linkDir, "a.go"), fileLink, f2})
	if a.docCount() != 2 {
		t.Fatalf("expected file symlink and target to deduplicate to 2 tabs, got %d", a.docCount())
	}
	if a.docAt(f1) == nil || a.docAt(filepath.Join(linkDir, "a.go")) != a.docAt(f1) {
		t.Fatal("docAt failed to match real path and symlinked directory path")
	}
	if a.docAt(fileLink) == nil || a.docAt(f2) != a.docAt(fileLink) {
		t.Fatal("docAt failed to match file-level symlink and target")
	}

	// Rename doc path and verify canonical cache auto-invalidates.
	f1Renamed := filepath.Join(realDir, "a_renamed.go")
	if err := os.Rename(f1, f1Renamed); err != nil {
		t.Fatal(err)
	}
	d1 := a.docAt(f1)
	d1.path = f1Renamed
	if a.docAt(filepath.Join(linkDir, "a_renamed.go")) != d1 {
		t.Fatal("canonical cache did not invalidate after path rename")
	}
	if a.docAt(f1) != nil {
		t.Fatal("stale canonical cache still matched old path after rename")
	}
}

func TestRemoveDocsBulkParityAndDependentViews(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 6)
	for i := range files {
		p := filepath.Join(dir, fmt.Sprintf("f%d.md", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("# Title %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		files[i] = p
	}

	a := newApp("")
	a.open(files)
	docs := slices.Clone(a.group().docs)
	// Make f2 dirty so closeTabs skips it.
	docs[2].st.Buffer.Set("# Dirty\n")
	// Open a markdown preview of f1 in a second window to verify cross-window view closing.
	w2 := a.l.newWindow()
	preview := newDoc("", "")
	preview.kind = mdDoc
	preview.md = &mdPreview{src: docs[1]}
	w2.addDocNoWatch(preview)
	// Open a diff view of f0 in the same window.
	diffTab := newDoc("", "")
	diffTab.kind = diffDoc
	diffTab.cmp = &comparison{src: docs[0]}
	a.addDocNoWatch(diffTab)

	// Record jumps and select f3 as active before closing [f0, f1, f2, f3, f4].
	a.jumps.back = []spot{{d: docs[0]}, {d: docs[2]}, {d: docs[5]}}
	a.jumps.forward = []spot{{d: docs[1]}, {d: docs[5]}}
	a.jumps.last = spot{d: docs[3]}
	a.show(docs[3])

	a.closeTabs(docs[:5], func(*doc) bool { return true })

	// f2 (dirty) and f5 (not in targets) must survive; f0, f1, f3, f4 and both dependent views must close.
	if a.docCount() != 2 {
		t.Fatalf("remaining docs = %d, want 2", a.docCount())
	}
	if a.group().docs[0] != docs[2] || a.group().docs[1] != docs[5] {
		t.Fatalf("wrong surviving docs")
	}
	// Active was docs[3] (between docs[2] and docs[5]): next surviving tab to the right is docs[5] (index 1).
	if a.current() != docs[5] {
		t.Fatalf("active doc = %v, want docs[5]", a.current().path)
	}
	if w2.docCount() != 0 {
		t.Fatalf("cross-window markdown preview was not closed: %d remaining", w2.docCount())
	}
	wantClosed := []string{files[0], files[1], files[3], files[4]}
	if !slices.Equal(a.closed, wantClosed) {
		t.Fatalf("closed order = %v, want %v", a.closed, wantClosed)
	}
	if len(a.jumps.back) != 2 || a.jumps.back[0].d != docs[2] || a.jumps.back[1].d != docs[5] {
		t.Fatalf("jumps.back not filtered cleanly: %+v", a.jumps.back)
	}
	if len(a.jumps.forward) != 1 || a.jumps.forward[0].d != docs[5] {
		t.Fatalf("jumps.forward not filtered cleanly: %+v", a.jumps.forward)
	}
	if a.jumps.last.d != nil {
		t.Fatalf("jumps.last retained closed doc: %+v", a.jumps.last)
	}
	for _, d := range a.mru {
		if d != docs[2] && d != docs[5] {
			t.Fatalf("MRU retained closed doc %q", d.path)
		}
	}
}

func makeSampleAvatarPNG(tb testing.TB, size int) []byte {
	tb.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(size, 1)),
				G: uint8((y * 255) / max(size, 1)),
				B: uint8(((x ^ y) * 3) & 0xff),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func TestAvatarBlackhole40Authors(t *testing.T) {
	avatarCircuit.reset()
	t.Cleanup(avatarCircuit.reset)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var connsMu sync.Mutex
	var held []net.Conn
	var tcpConns atomic.Int64
	defer func() {
		ln.Close()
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
			tcpConns.Add(1)
			connsMu.Lock()
			held = append(held, c)
			connsMu.Unlock()
		}
	}()

	prevClient := avatarClient
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", ln.Addr().String())
		},
		DisableKeepAlives: true,
	}
	avatarClient = &http.Client{
		Timeout:   200 * time.Millisecond,
		Transport: tr,
	}
	defer func() {
		avatarClient = prevClient
		tr.CloseIdleConnections()
	}()

	dir := t.TempDir()
	start := time.Now()
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			_ = loadAvatar(dir, fmt.Sprintf("blackhole-%02d@example.test", i))
		})
	}
	wg.Wait()
	elapsed := time.Since(start)
	conns := tcpConns.Load()
	t.Logf("AvatarBlackhole40Authors: elapsed=%v tcp_conns=%d", elapsed, conns)
	if conns > int64(cap(avatarFetchSlots)) {
		t.Fatalf("expected circuit breaker to cap tcp_conns <= %d, got %d", cap(avatarFetchSlots), conns)
	}
	if elapsed > 750*time.Millisecond {
		t.Fatalf("expected fast drain under blackhole (<750ms), got %v", elapsed)
	}
}

func TestAvatarDroppedConnectionAndRecovery(t *testing.T) {
	avatarCircuit.reset()
	prevClient := avatarClient
	prevNow := avatarNow
	prevBase := avatarBackoffBase
	prevMax := avatarBackoffMax
	prevAllow := avatarAllowNoWin
	prevUpdate := avatarUpdate
	t.Cleanup(func() {
		avatarCircuit.reset()
		avatarClient = prevClient
		avatarNow = prevNow
		avatarBackoffBase = prevBase
		avatarBackoffMax = prevMax
		avatarAllowNoWin = prevAllow
		avatarUpdate = prevUpdate
	})

	var mode atomic.Int32 // 0=drop/503, 1=404, 2=200 OK
	var hits atomic.Int64
	pngData := makeSampleAvatarPNG(t, 128)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("service unavailable"))
		case 1:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("not found"))
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		}
	}))
	defer srv.Close()

	srvURL := srv.URL
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", strings.TrimPrefix(srvURL, "http://"))
		},
	}
	// Redirect HTTPS avatar requests onto local HTTP test server cleanly via RoundTripper.
	avatarClient = &http.Client{
		Timeout: 2 * time.Second,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(srvURL, "http://")
			return tr.RoundTrip(cloned)
		}),
	}
	defer tr.CloseIdleConnections()

	var clockMu sync.Mutex
	curTime := time.Unix(1_700_000_000, 0)
	avatarNow = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}
	avatarBackoffBase = 15 * time.Second
	avatarBackoffMax = 60 * time.Second

	dir := t.TempDir()

	// 1. 404 is NOT a network failure: does not trip circuit even after 5 consecutive 404s.
	mode.Store(1)
	for i := range 5 {
		if bm, transient := loadAvatarResult(dir, fmt.Sprintf("missing%d@example.test", i)); bm != nil || transient {
			t.Fatalf("404 returned bm=%v transient=%v, want nil/false", bm, transient)
		}
	}
	if open, _ := avatarCircuit.state(avatarNow()); open {
		t.Fatal("404 responses tripped circuit breaker")
	}

	// 2. 3 consecutive 503s trip the circuit with 15s backoff.
	mode.Store(0)
	hitsBefore := hits.Load()
	for i := range 3 {
		if _, transient := loadAvatarResult(dir, fmt.Sprintf("err%d@example.test", i)); !transient {
			t.Fatal("expected transient failure on 503")
		}
	}
	if got := hits.Load() - hitsBefore; got != 3 {
		t.Fatalf("expected 3 requests to trip circuit, got %d", got)
	}
	open, until := avatarCircuit.state(avatarNow())
	if !open || until.Sub(avatarNow()) != 15*time.Second {
		t.Fatalf("after 1st trip: open=%v wait=%v, want true/15s", open, until.Sub(avatarNow()))
	}

	// Requests during cooldown skip immediately without hitting the server.
	hitsAtOpen := hits.Load()
	if _, transient := loadAvatarResult(dir, "skipped@example.test"); !transient {
		t.Fatal("expected transient skip while circuit is open")
	}
	if hits.Load() != hitsAtOpen {
		t.Fatal("circuit open did not suppress HTTP request")
	}

	// 3. Probe failure escalates backoff exponentially: 15s -> 30s -> 60s.
	advance(15 * time.Second)
	_, _ = loadAvatarResult(dir, "probe1@example.test")
	if _, until := avatarCircuit.state(avatarNow()); until.Sub(avatarNow()) != 30*time.Second {
		t.Fatalf("after 2nd trip backoff = %v, want 30s", until.Sub(avatarNow()))
	}
	advance(30 * time.Second)
	_, _ = loadAvatarResult(dir, "probe2@example.test")
	if _, until := avatarCircuit.state(avatarNow()); until.Sub(avatarNow()) != 60*time.Second {
		t.Fatalf("after 3rd trip backoff = %v, want 60s", until.Sub(avatarNow()))
	}

	// 4. End-to-end lime.avatar retry after cooldown when network recovers.
	avatarAllowNoWin = true
	var uiMu sync.Mutex
	var doneCh = make(chan struct{}, 16)
	avatarUpdate = func(_ *app, fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		doneCh <- struct{}{}
	}
	l := newLime(dir)
	a := l.newWindow()
	sig := l.avatar(a, "recover@example.test")
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial failed avatar load")
	}
	if sig.Peek() != nil {
		t.Fatal("expected nil bitmap while circuit is open")
	}

	// Network returns and cooldown elapses: calling l.avatar retries and populates SAME signal.
	mode.Store(2)
	advance(60 * time.Second)
	sig2 := l.avatar(a, "Recover@Example.Test")
	if sig2 != sig {
		t.Fatal("mixed-case retry created a different signal")
	}
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for recovered avatar load")
	}
	bm := sig.Peek()
	if bm == nil {
		t.Fatal("avatar did not recover after cooldown and network restoration")
	}
	if w, h := bm.Size(); w != avatarMaxPixels || h != avatarMaxPixels {
		t.Fatalf("recovered avatar size = %dx%d, want %dx%d", w, h, avatarMaxPixels, avatarMaxPixels)
	}
	if open, _ := avatarCircuit.state(avatarNow()); open {
		t.Fatal("circuit did not reset after successful recovery probe")
	}
	// Verify atomic cache write left no .tmp files behind.
	entries, err := os.ReadDir(filepath.Join(dir, "avatars"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file in avatar cache: %s", e.Name())
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAvatarCacheNormalizationAndLRUBound(t *testing.T) {
	l := newLime("")
	a := l.newWindow()

	s1 := l.avatar(a, "Alice@Example.COM")
	s2 := l.avatar(a, "alice@example.com")
	if s1 != s2 {
		t.Fatal("mixed-case emails did not share the same avatar signal")
	}

	// Populate more than maxCachedAvatars and verify LRU keeps recently touched entry.
	for i := range maxCachedAvatars + 100 {
		if i == 200 {
			// Touch alice again so she moves to front and survives the remaining 156 inserts.
			if l.avatar(a, "ALICE@example.com") != s1 {
				t.Fatal("alice was evicted prematurely")
			}
		}
		_ = l.avatar(a, fmt.Sprintf("user-%04d@example.test", i))
	}
	if l.avatars.len() != maxCachedAvatars {
		t.Fatalf("avatar cache size = %d, want %d", l.avatars.len(), maxCachedAvatars)
	}
	if l.avatars.get("alice@example.com") == nil {
		t.Fatal("recently touched LRU entry was evicted")
	}
	if l.avatars.get("user-0000@example.test") != nil {
		t.Fatal("oldest LRU entry was not evicted")
	}
}

func TestAvatarMemory500Decoded(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "avatars")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pngData := makeSampleAvatarPNG(t, 128)
	emails := make([]string, 500)
	for i := range emails {
		emails[i] = fmt.Sprintf("author%04d@example.test", i)
		sum := sha256.Sum256([]byte(emails[i]))
		p := filepath.Join(cacheDir, hex.EncodeToString(sum[:]))
		if err := os.WriteFile(p, pngData, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runtime.GC()
	runtime.GC()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)

	bms := make([]*ui.Bitmap, 0, len(emails))
	for _, em := range emails {
		bm := loadAvatar(dir, em)
		if bm == nil {
			t.Fatalf("failed to decode cached avatar for %s", em)
		}
		if w, h := bm.Size(); w != avatarMaxPixels || h != avatarMaxPixels {
			t.Fatalf("decoded size = %dx%d, want %dx%d", w, h, avatarMaxPixels, avatarMaxPixels)
		}
		bms = append(bms, bm)
	}

	runtime.GC()
	runtime.GC()
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	runtime.KeepAlive(bms)

	var delta uint64
	if m1.HeapAlloc > m0.HeapAlloc {
		delta = m1.HeapAlloc - m0.HeapAlloc
	}
	mb := float64(delta) / (1024 * 1024)
	kbEach := float64(delta) / float64(len(emails)) / 1024
	t.Logf("AvatarMemory500Decoded: heap_delta=%.2f MB (%.2f KB/avatar)", mb, kbEach)
	if mb > 10.0 {
		t.Fatalf("expected 500 scaled avatars < 10 MB, got %.2f MB", mb)
	}
}
