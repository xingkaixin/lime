package main

import (
	"encoding/json"
	"maps"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestWalkFoldersGitignoreAndSidebarVisibility(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel, body string) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	writeFile(".gitignore", strings.Join([]string{
		"# dependencies",
		"node_modules/",
		"*.log",
		"!important.log",
		"/dist/",
		"**/generated/*.go",
	}, "\n")+"\n")

	mainGo := writeFile("main.go", "package main\n")
	writeFile("node_modules/pkg/index.js", "module.exports = {}\n")
	writeFile("debug.log", "debug\n")
	importantLog := writeFile("important.log", "keep\n")
	writeFile("dist/bundle.js", "bundled\n")
	nestedDist := writeFile("src/dist/keep.js", "ok\n")
	writeFile("pkg/generated/out.go", "package generated\n")

	a := newApp("")
	a.addFolder(dir)

	wantIndexed := []string{filepath.Join(dir, ".gitignore"), importantLog, mainGo, nestedDist}
	gotIndexed := slices.Clone(a.proj.files)
	slices.Sort(wantIndexed)
	slices.Sort(gotIndexed)
	if !slices.Equal(gotIndexed, wantIndexed) {
		t.Fatalf("indexed files = %v, want %v", gotIndexed, wantIndexed)
	}

	entries := a.shownDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, want := range []string{"node_modules", "dist", "debug.log", "main.go"} {
		if !slices.Contains(names, want) {
			t.Fatalf("sidebar missing gitignored entry %q; got %v", want, names)
		}
	}
}

func TestCustomExcludePatterns(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		".git/HEAD",
		"vendor/lib.go",
		"build/out.txt",
		"src/main.go",
		"notes.bak",
		"secret.txt",
		"old.pyc",
		"app.exe",
		".DS_Store",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfgDir := t.TempDir()
	if err := os.WriteFile(settingsPath(cfgDir), []byte(`{"font_size": 14}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newApp(cfgDir)
	a.addFolder(dir)
	if slices.Contains(a.proj.files, filepath.Join(dir, ".git", "HEAD")) ||
		slices.Contains(a.proj.files, filepath.Join(dir, "old.pyc")) ||
		slices.Contains(a.proj.files, filepath.Join(dir, "app.exe")) ||
		slices.Contains(a.proj.files, filepath.Join(dir, ".DS_Store")) {
		t.Fatalf("default excludes did not apply: %v", a.proj.files)
	}
	if !slices.Contains(a.proj.files, filepath.Join(dir, "vendor", "lib.go")) {
		t.Fatalf("vendor/lib.go should be indexed under defaults: %v", a.proj.files)
	}
	var defaultSidebar []string
	for _, e := range a.shownDir(dir) {
		defaultSidebar = append(defaultSidebar, e.Name())
	}
	if !slices.Contains(defaultSidebar, "app.exe") || !slices.Contains(defaultSidebar, "old.pyc") {
		t.Fatalf("sidebar should show binary files under defaults; got %v", defaultSidebar)
	}
	if slices.Contains(defaultSidebar, ".DS_Store") || slices.Contains(defaultSidebar, ".git") {
		t.Fatalf("sidebar should hide default metadata excludes; got %v", defaultSidebar)
	}

	// Git worktree/submodule .git regular files must also be hidden by default.
	worktreeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(worktreeDir, ".git"), []byte("gitdir: ../repo/.git/worktrees/wt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, e := range a.shownDir(worktreeDir) {
		if e.Name() == ".git" {
			t.Fatalf("sidebar should hide .git file in worktrees/submodules")
		}
	}
	if slices.Contains(walkFolders([]string{worktreeDir}), filepath.Join(worktreeDir, ".git")) {
		t.Fatalf("walkFolders should skip .git file in worktrees/submodules")
	}

	a.set.FolderExcludePatterns = []string{"vendor", "build", ".git"}
	a.set.FileExcludePatterns = []string{"*.bak", "secret.txt"}
	a.refreshFolders()

	for _, excludedPath := range []string{
		filepath.Join(dir, "vendor", "lib.go"),
		filepath.Join(dir, "build", "out.txt"),
		filepath.Join(dir, "notes.bak"),
		filepath.Join(dir, "secret.txt"),
	} {
		if slices.Contains(a.proj.files, excludedPath) {
			t.Fatalf("custom excluded path %q still indexed: %v", excludedPath, a.proj.files)
		}
	}
	if !slices.Contains(a.proj.files, filepath.Join(dir, "src", "main.go")) ||
		!slices.Contains(a.proj.files, filepath.Join(dir, "old.pyc")) ||
		!slices.Contains(a.proj.files, filepath.Join(dir, "app.exe")) {
		t.Fatalf("expected non-excluded files in index: %v", a.proj.files)
	}

	var sidebarNames []string
	for _, e := range a.shownDir(dir) {
		sidebarNames = append(sidebarNames, e.Name())
	}
	for _, hidden := range []string{"vendor", "build", ".git", "notes.bak", "secret.txt"} {
		if slices.Contains(sidebarNames, hidden) {
			t.Fatalf("sidebar should exclude %q; got %v", hidden, sidebarNames)
		}
	}
	if !slices.Contains(sidebarNames, "src") || !slices.Contains(sidebarNames, "old.pyc") || !slices.Contains(sidebarNames, "app.exe") {
		t.Fatalf("sidebar missing expected entries: %v", sidebarNames)
	}

	// Find in Files respects the same default and custom file_exclude_patterns.
	exePath := filepath.Join(dir, "app.exe")
	if err := os.WriteFile(exePath, []byte("needle_in_exe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	searchWith := func(where string) found {
		a.fif.query = "needle_in_exe"
		a.fif.where = where
		m, sc, open, ctx := a.prepareSearch(&a.fif.finding)
		return searchFiles(ctx, m, sc, open, a.set.FallbackEncoding, maxResults)
	}
	a.set.FileExcludePatterns = nil
	if res := searchWith(""); res.matches != 0 {
		t.Fatalf("default Find in Files should skip app.exe, got %d matches", res.matches)
	}
	if res := searchWith(exePath); res.matches != 0 {
		t.Fatalf("default single-file Find in Files should skip app.exe, got %d matches", res.matches)
	}
	a.set.FileExcludePatterns = []string{}
	if res := searchWith(""); res.matches != 1 {
		t.Fatalf("Find in Files with empty file_exclude_patterns should match app.exe, got %d", res.matches)
	}
	if res := searchWith(exePath); res.matches != 1 {
		t.Fatalf("single-file Find in Files with empty file_exclude_patterns should match app.exe, got %d", res.matches)
	}
}

func TestSublimeProjectJSONCAndPreservation(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	extraDir := filepath.Join(root, "extra")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}

	projPath := filepath.Join(root, "demo.sublime-project")
	jsonc := "\xef\xbb\xbf{\n" +
		"\t// Leading comment\n" +
		"\t\"folders\": [\n" +
		"\t\t{\n" +
		"\t\t\t\"name\": \"Main App\",\n" +
		"\t\t\t\"path\": \"app\",\n" +
		"\t\t\t\"folder_exclude_patterns\": [\"dist\",],\n" +
		"\t\t\t\"file_exclude_patterns\": [\"*.bak\",],\n" +
		"\t\t},\n" +
		"\t\t{\n" +
		"\t\t\t\"name\": \"Extra\",\n" +
		"\t\t\t\"path\": \"extra\",\n" +
		"\t\t},\n" +
		"\t],\n" +
		"\t/* Block comment with // inside */\n" +
		"\t\"settings\": {\n" +
		"\t\t\"tab_size\": 2,\n" +
		"\t\t\"homepage\": \"https://example.com//not-a-comment/*ok*/\",\n" +
		"\t},\n" +
		"\t\"build_systems\": [\n" +
		"\t\t{\"name\": \"Go Build\", \"cmd\": [\"go\", \"build\"],},\n" +
		"\t],\n" +
		"}\n"
	if err := os.WriteFile(projPath, []byte(jsonc), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp("")
	if err := a.openProject(projPath); err != nil {
		t.Fatalf("openProject JSONC: %v", err)
	}
	if !slices.Equal(a.proj.folders, []string{appDir}) {
		t.Fatalf("folders = %v, want [%s]", a.proj.folders, appDir)
	}

	snapshot := a.session()
	legacy := snapshot
	legacy.ProjectMeta, legacy.FolderMeta, legacy.ExtraFolders = nil, nil, nil
	legacyMulti := snapshot
	legacyMulti.Folders = []string{appDir, extraDir}
	legacyMulti.FolderMeta = maps.Clone(snapshot.FolderMeta)
	legacyMulti.FolderMeta[extraDir] = snapshot.ExtraFolders[0].Meta
	legacyMulti.ExtraFolders = nil
	for _, ss := range []sessionWindow{legacy, legacyMulti, snapshot} {
		a = newApp("")
		a.restore(ss)
		if len(a.proj.meta["settings"]) == 0 || len(a.proj.folderMeta[appDir]["name"]) == 0 || !slices.Equal(a.proj.folders, []string{appDir}) {
			t.Fatal("session lost project metadata or folder")
		}
	}
	if err := a.saveProject(projPath); err != nil {
		t.Fatalf("saveProject: %v", err)
	}

	saved, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Folders      []map[string]any `json:"folders"`
		Settings     map[string]any   `json:"settings"`
		BuildSystems []map[string]any `json:"build_systems"`
	}
	if err := json.Unmarshal(saved, &raw); err != nil {
		t.Fatalf("saved project is not strict JSON: %v\n%s", err, saved)
	}
	if len(raw.Folders) != 2 {
		t.Fatalf("folders len = %d, want 2", len(raw.Folders))
	}
	if raw.Folders[1]["name"] != "Extra" || raw.Folders[1]["path"] != "extra" {
		t.Fatalf("second folder metadata lost: %#v", raw.Folders[1])
	}
	// Save Project As to a subdirectory recalculates relative paths for extra folders.
	subProj := filepath.Join(appDir, "sub.sublime-project")
	if err := a.saveProject(subProj); err != nil {
		t.Fatalf("saveProject sub: %v", err)
	}
	subSaved, err := os.ReadFile(subProj)
	if err != nil {
		t.Fatal(err)
	}
	var subRaw struct {
		Folders []map[string]any `json:"folders"`
	}
	if err := json.Unmarshal(subSaved, &subRaw); err != nil || len(subRaw.Folders) != 2 || subRaw.Folders[1]["path"] != "../extra" {
		t.Fatalf("sub saveProject extra path = %#v, err=%v", subRaw.Folders, err)
	}
	if raw.Folders[0]["name"] != "Main App" || raw.Folders[0]["path"] != "app" {
		t.Fatalf("first folder metadata lost: %#v", raw.Folders[0])
	}
	if _, ok := raw.Folders[0]["folder_exclude_patterns"]; !ok {
		t.Fatalf("folder_exclude_patterns lost: %#v", raw.Folders[0])
	}
	if _, ok := raw.Folders[0]["file_exclude_patterns"]; !ok {
		t.Fatalf("file_exclude_patterns lost: %#v", raw.Folders[0])
	}
	if raw.Settings["tab_size"] != float64(2) || raw.Settings["homepage"] != "https://example.com//not-a-comment/*ok*/" {
		t.Fatalf("top-level settings lost: %#v", raw.Settings)
	}
	if len(raw.BuildSystems) != 1 || raw.BuildSystems[0]["name"] != "Go Build" {
		t.Fatalf("build_systems lost: %#v", raw.BuildSystems)
	}
}

func TestNestedCreateAndEscapeGuard(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := newApp("")
	a.addFolder(dir)

	a.startCreate(dir, false)
	a.proj.create.name = "a/b/c.go"
	a.finishCreate()

	target := filepath.Join(dir, "a", "b", "c.go")
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("nested file not created: %v", err)
	}
	if d := a.current(); d == nil || d.path != target {
		t.Fatalf("created file not opened: %v", d)
	}
	if !*a.proj.isOpen(filepath.Join(dir, "a"), false) || !*a.proj.isOpen(filepath.Join(dir, "a", "b"), false) {
		t.Fatal("intermediate created folders should be expanded in sidebar")
	}

	if err := os.Symlink(parent, filepath.Join(dir, "link")); err == nil {
		if err := createNew(dir, filepath.Join(dir, "link", "outside"), false); err == nil {
			t.Fatal("created through an escaping symlink")
		}
	}
	a.startCreate(dir, true)
	a.proj.create.name = "x/y/z"
	a.finishCreate()
	if fi, err := os.Stat(filepath.Join(dir, "x", "y", "z")); err != nil || !fi.IsDir() {
		t.Fatalf("nested folder not created: %v", err)
	}

	for _, bad := range []string{"../escape.go", "a/../../escape.go", "..", ".", "/abs/escape.go"} {
		if _, err := projResolveCreate(dir, bad); err == nil {
			t.Fatalf("projResolveCreate(%q) succeeded, want error", bad)
		}
		a.startCreate(dir, false)
		a.proj.create.name = bad
		a.finishCreate()
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.go")); err == nil {
		t.Fatal("escape path created a file outside project directory")
	}
}

func TestMultiWindowRenamedAndDiscardViews(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "doc.md")
	newPath := filepath.Join(dir, "guide.md")
	otherPath := filepath.Join(dir, "other.md")
	if err := os.WriteFile(oldPath, []byte("# Hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, []byte("# Other\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	origTrash := projTrashItem
	projTrashItem = os.RemoveAll
	t.Cleanup(func() { projTrashItem = origTrash })

	l := newLime("")
	w1 := l.newWindow()
	w2 := l.newWindow()
	w1.addFolder(dir)
	w2.addFolder(dir)

	w1.open([]string{oldPath})
	w2.open([]string{oldPath, otherPath})
	d1 := w1.docAt(oldPath)
	d2 := w2.docAt(oldPath)
	otherDoc := w2.docAt(otherPath)

	w1.openPreview(d1, false)
	w2.compareDocs(d2, otherDoc)
	if w1.docCount() != 2 || w2.docCount() != 3 {
		t.Fatalf("unexpected initial tab counts: w1=%d w2=%d", w1.docCount(), w2.docCount())
	}

	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	w1.renamed(oldPath, newPath)
	if d1.path != newPath || d2.path != newPath {
		t.Fatalf("multi-window rename: d1=%q d2=%q, want %q", d1.path, d2.path, newPath)
	}

	if err := w1.discard(newPath); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("discard did not remove file: %v", err)
	}
	if w1.docCount() != 0 {
		t.Fatalf("w1 still has %d tabs after discard (orphan preview?)", w1.docCount())
	}
	if w2.docCount() != 1 || w2.allDocs()[0] != otherDoc {
		t.Fatalf("w2 tabs after discard = %d, want only otherDoc (orphan diff?)", w2.docCount())
	}
}

func TestRenamedProjectInQuickSwitch(t *testing.T) {
	a := newApp("")
	dir := t.TempDir()
	from, to := filepath.Join(dir, "old.sublime-project"), filepath.Join(dir, "new.sublime-project")
	a.proj.path = from
	a.l.addRecent(nil, []string{from})
	a.renamed(from, to)
	a.showWorkspaces()
	curKey, showCur, recents := a.projectPickerMatches("")
	if a.projPicker == nil || a.proj.path != to || curKey != to || !showCur || len(recents) != 0 || projectLabel(curKey) != "new" {
		t.Fatalf("project %q, picker cur=%q show=%v recents=%v", a.proj.path, curKey, showCur, recents)
	}
}

func TestWatchBatchReindexAndReload(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(filePath, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp("")
	a.addFolder(dir)
	a.open([]string{filePath})
	d := a.docAt(filePath)
	a.proj.watchBatch = &projWatchBatch{}
	batch := a.proj.watchBatch

	_ = a.shownDir(dir)
	addedPath := filepath.Join(dir, "added.go")
	if err := os.WriteFile(addedPath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.applyWatchBatch(batch, map[string]bool{dir: true}, nil, true)
	if !slices.Contains(a.proj.files, addedPath) {
		t.Fatalf("watch reindex missed new file %q: %v", addedPath, a.proj.files)
	}
	if _, cached := a.proj.dirs[dir]; cached {
		t.Fatal("watch structural batch did not invalidate cached dir entries")
	}

	if err := os.WriteFile(filePath, []byte("v2 updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filePath, future, future)
	a.applyWatchBatch(batch, nil, map[string]bool{filePath: true}, false)
	if got := d.st.Buffer.String(); got != "v2 updated\n" {
		t.Fatalf("watch write did not reload open tab: got %q", got)
	}
}

func TestSettingsAtomicSaveAndUIControls(t *testing.T) {
	cfgDir := t.TempDir()
	if err := writeSettingsAtomic(cfgDir, []byte("{\"font_size\":15}\n")); err != nil {
		t.Fatalf("writeSettingsAtomic: %v", err)
	}
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("unexpected files after atomic write: %v", entries)
	}

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSettingsAtomic(blocker, []byte("{}\n")); err == nil {
		t.Fatal("expected error when settings dir is a file")
	}

	saveDir := t.TempDir()
	a := newApp(saveDir)
	a.showSettings()
	tt := ui.NewTester(a.view, 900, 650)

	if !tt.HasText("Fallback Encoding") {
		t.Fatal("General settings page missing Fallback Encoding")
	}

	if err := tt.Click("Editor"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{
		"Word Wrap",
		"Indent Guides",
		"Scroll Past End",
		"Auto Complete",
		"Inline Blame",
		"Diff Target",
	} {
		if !tt.HasText(label) {
			t.Fatalf("Editor settings page missing %q", label)
		}
	}

	clickRole := func(role ui.AccessRole, name string) {
		t.Helper()
		info, ok := tt.AccessByRole(role, name)
		if !ok {
			t.Fatalf("missing control %q with role %v", name, role)
		}
		tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	}
	if !bool(a.set.ScrollPastEnd) || !a.set.WordWrap {
		t.Fatalf("unexpected defaults: word_wrap=%v scroll_past_end=%v", a.set.WordWrap, a.set.ScrollPastEnd)
	}
	clickRole(ui.RoleSwitch, "Word Wrap")
	clickRole(ui.RoleSwitch, "Scroll Past End")
	tt.Frame()
	if a.set.WordWrap || bool(a.set.ScrollPastEnd) {
		t.Fatalf("switches did not update settings: word_wrap=%v scroll_past_end=%v", a.set.WordWrap, a.set.ScrollPastEnd)
	}

	a.set.Rulers = rulers{80}
	a.l.saveSettings()
	tt.Frame()
	beforeInfo, err := os.Stat(settingsPath(saveDir))
	if err != nil {
		t.Fatal(err)
	}
	past := beforeInfo.ModTime().Add(-5 * time.Second)
	_ = os.Chtimes(settingsPath(saveDir), past, past)

	clickRole(ui.RoleTextField, "Rulers")
	tt.Type(",")
	tt.Frame()
	afterComma, err := os.Stat(settingsPath(saveDir))
	if err != nil {
		t.Fatal(err)
	}
	if !afterComma.ModTime().Equal(past) {
		t.Fatal("typing a trailing comma in Rulers rewrote settings.json even though parsed rulers did not change")
	}

	tt.Type(" 100")
	tt.Frame()
	if !slices.Equal(a.set.Rulers, rulers{80, 100}) {
		t.Fatalf("rulers = %v, want [80 100]", a.set.Rulers)
	}
	afterNew, err := os.Stat(settingsPath(saveDir))
	if err != nil {
		t.Fatal(err)
	}
	if afterNew.ModTime().Equal(past) {
		t.Fatal("changing Rulers value did not save settings.json")
	}
}

func TestIndexGitTrackedAndExcluded(t *testing.T) {
	dir, git := newRepo(t)
	for _, rel := range []string{"tracked/keep.go", "local.txt", "untracked.go"} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "tracked/keep.go")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("tracked/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("local.txt\n"), 0644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(nested, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(nested, "child.go")
	if err := os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	files := walkFolders([]string{dir})
	if !slices.Contains(files, child) || !slices.Contains(files, filepath.Join(dir, "tracked", "keep.go")) || slices.Contains(files, filepath.Join(dir, "local.txt")) {
		t.Fatal(files)
	}
}

func TestWalkFoldersGitEdgeCases(t *testing.T) {
	dir, git := newRepo(t)
	writeFile := func(rel, body string) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Set up a submodule source repo.
	subSrc, subGit := newRepo(t)
	if err := os.WriteFile(filepath.Join(subSrc, "submod.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subGit("add", ".")
	subGit("commit", "-q", "-m", "sub")

	normal := writeFile("pkg/normal.go", "package pkg\n")
	writeFile("pkg/deleted.go", "package pkg\n")
	writeFile("pkg/replaced_dir.go", "package pkg\n")
	writeFile("pkg/assume_gone.go", "package pkg\n")
	writeFile("pkg/skip_gone.go", "package pkg\n")
	writeFile("pkg/ignored.png", "png\n")
	writeFile("vendor/skipped.go", "package vendor\n")
	writeFile("conflict.go", "base\n")

	if runtime.GOOS != "windows" {
		if err := os.Symlink(normal, filepath.Join(dir, "tracked_link_file.go")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "pkg"), filepath.Join(dir, "tracked_link_dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "tracked_link_broken.go")); err != nil {
			t.Fatal(err)
		}
		writeFile("pkg/replaced_link_ok.go", "orig\n")
		writeFile("pkg/replaced_link_broken.go", "orig\n")
	}

	git("add", ".")
	git("commit", "-q", "-m", "base")
	git("-c", "protocol.file.allow=always", "submodule", "add", "-q", subSrc, "sub.bak")
	git("commit", "-q", "-m", "add submodule")

	// Create a merge conflict on conflict.go so stages 1/2/3 all exist in the index.
	git("checkout", "-q", "-b", "other")
	writeFile("conflict.go", "other\n")
	git("commit", "-q", "-am", "other")
	git("checkout", "-q", "-")
	writeFile("conflict.go", "main\n")
	git("commit", "-q", "-am", "main")
	_, _ = runGit(dir, "merge", "other")

	// Mutate worktree after commit without staging.
	if err := os.Remove(filepath.Join(dir, "pkg", "deleted.go")); err != nil {
		t.Fatal(err)
	}
	replacedDir := filepath.Join(dir, "pkg", "replaced_dir.go")
	if err := os.Remove(replacedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(replacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insideReplacedDir := writeFile("pkg/replaced_dir.go/child.go", "package child\n")

	git("update-index", "--assume-unchanged", "pkg/assume_gone.go")
	git("update-index", "--skip-worktree", "pkg/skip_gone.go")
	if err := os.Remove(filepath.Join(dir, "pkg", "assume_gone.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "pkg", "skip_gone.go")); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		pOk := filepath.Join(dir, "pkg", "replaced_link_ok.go")
		_ = os.Remove(pOk)
		if err := os.Symlink(normal, pOk); err != nil {
			t.Fatal(err)
		}
		pBroken := filepath.Join(dir, "pkg", "replaced_link_broken.go")
		_ = os.Remove(pBroken)
		if err := os.Symlink(filepath.Join(dir, "missing"), pBroken); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(normal, filepath.Join(dir, "untracked_link_file.go")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "pkg"), filepath.Join(dir, "untracked_link_dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "untracked_link_broken.go")); err != nil {
			t.Fatal(err)
		}
	}

	untracked := writeFile("untracked.go", "package main\n")
	writeFile("untracked.bak", "bak\n")
	var batchUntracked []string
	for i := range 80 {
		batchUntracked = append(batchUntracked, writeFile(fmt.Sprintf("many/u%02d.go", i), "package many\n"))
	}

	// Untracked nested git repo matching fileExcl (*.bak) must still be walked,
	// while one matching folderExcl (vendor) must be skipped.
	nestedOk := filepath.Join(dir, "nested.bak")
	if err := os.Mkdir(nestedOk, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(nestedOk, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	nestedOkFile := filepath.Join(nestedOk, "inside.go")
	if err := os.WriteFile(nestedOkFile, []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	folderExcl := []string{".git", "vendor"}
	fileExcl := []string{"*.bak"}
	files := walkFoldersWith([]string{dir}, folderExcl, fileExcl)

	// Verify no duplicates (e.g. merge conflict stages 1/2/3).
	seen := make(map[string]int, len(files))
	for _, f := range files {
		seen[f]++
		if seen[f] > 1 {
			t.Fatalf("duplicate indexed file %q", f)
		}
	}

	mustHave := append([]string{
		normal,
		insideReplacedDir,
		filepath.Join(dir, "conflict.go"),
		untracked,
		filepath.Join(dir, "sub.bak", "submod.go"),
		nestedOkFile,
	}, batchUntracked...)
	mustSkip := []string{
		filepath.Join(dir, "pkg", "deleted.go"),
		replacedDir,
		filepath.Join(dir, "pkg", "assume_gone.go"),
		filepath.Join(dir, "pkg", "skip_gone.go"),
		filepath.Join(dir, "pkg", "ignored.png"),
		filepath.Join(dir, "vendor", "skipped.go"),
		filepath.Join(dir, "untracked.bak"),
	}
	if runtime.GOOS != "windows" {
		mustHave = append(mustHave,
			filepath.Join(dir, "tracked_link_file.go"),
			filepath.Join(dir, "pkg", "replaced_link_ok.go"),
			filepath.Join(dir, "untracked_link_file.go"),
		)
		mustSkip = append(mustSkip,
			filepath.Join(dir, "tracked_link_dir"),
			filepath.Join(dir, "tracked_link_broken.go"),
			filepath.Join(dir, "pkg", "replaced_link_broken.go"),
			filepath.Join(dir, "untracked_link_dir"),
			filepath.Join(dir, "untracked_link_broken.go"),
		)
	}
	for _, want := range mustHave {
		if !slices.Contains(files, want) {
			t.Errorf("missing expected file %q in %v", want, files)
		}
	}
	for _, bad := range mustSkip {
		if slices.Contains(files, bad) {
			t.Errorf("unexpected excluded/invalid file %q in %v", bad, files)
		}
	}

	// Opening a subdirectory of the repo directly must also respect deletions and exclusions.
	subFiles := walkFoldersWith([]string{filepath.Join(dir, "pkg")}, folderExcl, fileExcl)
	if !slices.Contains(subFiles, normal) || !slices.Contains(subFiles, insideReplacedDir) {
		t.Fatalf("subdir walk missing expected files: %v", subFiles)
	}
	for _, bad := range []string{
		filepath.Join(dir, "pkg", "deleted.go"),
		replacedDir,
		filepath.Join(dir, "pkg", "assume_gone.go"),
		filepath.Join(dir, "pkg", "skip_gone.go"),
		filepath.Join(dir, "pkg", "ignored.png"),
	} {
		if slices.Contains(subFiles, bad) {
			t.Errorf("subdir walk included invalid file %q in %v", bad, subFiles)
		}
	}
}

func TestWalkFoldersGitOrderAndCap(t *testing.T) {
	dir, git := newRepo(t)
	writeFile := func(rel, body string) string {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	aClean := writeFile("a_clean.go", "package a\n")
	bMod := writeFile("b_mod.go", "package b\n")
	cClean := writeFile("c_clean.go", "package c\n")
	dMod := writeFile("d_mod.go", "package d\n")
	eClean := writeFile("e_clean.go", "package e\n")
	git("add", ".")
	git("commit", "-q", "-m", "base")

	// Modify b_mod and d_mod so they require stat, and add untracked files.
	writeFile("b_mod.go", "package b // modified\n")
	writeFile("d_mod.go", "package d // modified\n")
	u1 := writeFile("z_untracked1.go", "package z1\n")
	u2 := writeFile("z_untracked2.go", "package z2\n")

	wantAll := []string{u1, u2, aClean, bMod, cClean, dMod, eClean}
	gotAll, _, ok := walkGitFolder(dir, []string{".git"}, nil, nil, nil, 100)
	if !ok {
		t.Fatal("walkGitFolder returned ok=false")
	}
	if !slices.Equal(gotAll, wantAll) {
		t.Fatalf("order mismatch:\n got %v\nwant %v", gotAll, wantAll)
	}

	// Cap inside tracked section must keep untracked + modified files in exact order.
	gotCap, _, ok := walkGitFolder(dir, []string{".git"}, nil, nil, nil, 5)
	if !ok {
		t.Fatal("walkGitFolder(cap=5) returned ok=false")
	}
	if !slices.Equal(gotCap, wantAll[:5]) {
		t.Fatalf("cap=5 mismatch:\n got %v\nwant %v", gotCap, wantAll[:5])
	}

	// Many untracked files exceeding gitStatBatch stop at limit without dropping early entries.
	for i := range gitStatBatch + 60 {
		writeFile(fmt.Sprintf("untracked/f%04d.go", i), "package u\n")
	}
	gotUntrackedCap, _, ok := walkGitFolder(dir, []string{".git"}, nil, nil, nil, 40)
	if !ok {
		t.Fatal("walkGitFolder(cap=40) returned ok=false")
	}
	if len(gotUntrackedCap) != 40 {
		t.Fatalf("got %d files, want 40", len(gotUntrackedCap))
	}
}

func makeBenchGitRepo(b *testing.B, nFiles int) string {
	b.Helper()
	dir := b.TempDir()
	if _, err := runGit(dir, "init", "-q"); err != nil {
		b.Fatal(err)
	}
	const perDir = 50
	nDirs := (nFiles + perDir - 1) / perDir
	created := 0
	for d := range nDirs {
		sub := filepath.Join(dir, fmt.Sprintf("pkg%03d", d))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			b.Fatal(err)
		}
		for f := range perDir {
			if created >= nFiles {
				break
			}
			p := filepath.Join(sub, fmt.Sprintf("file%03d.go", f))
			if err := os.WriteFile(p, []byte("package p\n"), 0o644); err != nil {
				b.Fatal(err)
			}
			created++
		}
	}
	if _, err := runGit(dir, "-c", "user.name=t", "-c", "user.email=t@t", "add", "."); err != nil {
		b.Fatal(err)
	}
	if _, err := runGit(dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init"); err != nil {
		b.Fatal(err)
	}
	return dir
}

func BenchmarkWalkFoldersGit(b *testing.B) {
	for _, n := range []int{20, 5000, 20000} {
		b.Run(fmt.Sprintf("files_%d", n), func(b *testing.B) {
			dir := makeBenchGitRepo(b, n)
			// Warm OS dentry/page cache.
			if got := walkFolders([]string{dir}); len(got) != n {
				b.Fatalf("got %d files, want %d", len(got), n)
			}
			b.ResetTimer()
			for b.Loop() {
				got := walkFolders([]string{dir})
				if len(got) != n {
					b.Fatalf("got %d files, want %d", len(got), n)
				}
			}
		})
	}
}
