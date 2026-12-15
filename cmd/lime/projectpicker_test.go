package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"lime/locales"
)

func TestSwitchProjectSnapshotsAndRestores(t *testing.T) {
	stateDir := t.TempDir()
	dirA := filepath.Join(t.TempDir(), "alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	os.Mkdir(dirA, 0o755)
	os.Mkdir(dirB, 0o755)
	fileA := filepath.Join(dirA, "a.txt")
	fileB := filepath.Join(dirB, "b.txt")
	os.WriteFile(fileA, []byte("disk A\n"), 0o644)
	os.WriteFile(fileB, []byte("disk B\n"), 0o644)

	a := newApp(stateDir)
	a.open([]string{dirA, fileA})
	a.current().st.Buffer.Set("unsaved A\n")

	// Switch to beta in-place: alpha's unsaved tab is snapshotted, not leaked into beta.
	a.switchProject(dirB)
	if !slices.Equal(a.proj.folders, []string{dirB}) {
		t.Fatalf("folders after switch = %v, want [%s]", a.proj.folders, dirB)
	}
	if a.docAt(fileA) != nil {
		t.Fatalf("alpha file leaked into beta window")
	}
	a.open([]string{fileB})
	a.current().st.Buffer.Set("unsaved B\n")

	// Persist session and reload in a fresh lime instance.
	if err := a.l.saveSession(); err != nil {
		t.Fatal(err)
	}
	l2 := newLime(stateDir)
	l2.restoreSession()
	w := l2.wins[0]
	if got := w.projectKey(); got != dirB {
		t.Fatalf("restored project = %q, want %q", got, dirB)
	}
	if d := w.docAt(fileB); d == nil || d.st.Buffer.String() != "unsaved B\n" {
		t.Fatalf("restored beta doc = %v", d)
	}

	// Switch back to alpha: restores alpha's unsaved buffer from session.json.
	w.switchProject(dirA)
	if got := w.projectKey(); got != dirA {
		t.Fatalf("switched back project = %q, want %q", got, dirA)
	}
	if d := w.docAt(fileA); d == nil || d.st.Buffer.String() != "unsaved A\n" {
		t.Fatalf("restored alpha doc after switch back = %v", d)
	}

	// Close project snapshots alpha and leaves an empty window; reopening brings it back.
	w.closeProject()
	if w.projectKey() != "" {
		t.Fatalf("projectKey after closeProject = %q, want empty", w.projectKey())
	}
	w.switchProject(dirA)
	if d := w.docAt(fileA); d == nil || d.st.Buffer.String() != "unsaved A\n" {
		t.Fatalf("reopening closed alpha lost unsaved edit: %v", d)
	}
}

func TestSwitchProjectPreservesScratchDirtyFromEmptyWindow(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "alpha")
	os.Mkdir(dirA, 0o755)
	fileA := filepath.Join(dirA, "a.txt")
	os.WriteFile(fileA, []byte("hello\n"), 0o644)

	a := newApp("")
	a.open([]string{dirA, fileA})
	a.closeProject()

	// Type unsaved scratch text in the project-less window, then switch to alpha.
	scratch := a.current()
	scratch.st.Buffer.Set("scratch notes\n")
	a.switchProject(dirA)

	if a.docAt(fileA) == nil {
		t.Fatal("alpha's saved file did not restore")
	}
	foundScratch := false
	for _, d := range a.allDocs() {
		if d.path == "" && d.st.Buffer.String() == "scratch notes\n" {
			foundScratch = true
			break
		}
	}
	if !foundScratch {
		t.Fatal("unsaved scratch buffer from empty window was lost on project switch")
	}
}

func TestOpenProjectInNewWindowAndDedup(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	os.Mkdir(dirA, 0o755)
	os.Mkdir(dirB, 0o755)

	a := newApp("")
	a.switchProject(dirA)
	a.openProjectInNewWindow(dirB)
	if len(a.l.wins) != 2 {
		t.Fatalf("windows = %d, want 2", len(a.l.wins))
	}
	if a.projectKey() != dirA || a.l.wins[1].projectKey() != dirB {
		t.Fatalf("projects = %q, %q", a.projectKey(), a.l.wins[1].projectKey())
	}

	// Switching to a project already open in another window does not replace this window.
	a.switchProject(dirB)
	if a.projectKey() != dirA {
		t.Fatalf("window 1 project changed to %q when beta was already open in window 2", a.projectKey())
	}

	// Open in New Window and drag/CLI open() also deduplicate against an already open window.
	a.openProjectInNewWindow(dirB)
	if len(a.l.wins) != 2 {
		t.Fatalf("windows after duplicate openProjectInNewWindow = %d, want 2", len(a.l.wins))
	}
	fileB := filepath.Join(dirB, "b.txt")
	os.WriteFile(fileB, []byte("b\n"), 0o644)
	a.open([]string{dirB, fileB})
	if a.projectKey() != dirA || a.l.wins[1].docAt(fileB) == nil {
		t.Fatalf("open(dirB, fileB) did not route to existing window: w0=%q w1doc=%v", a.projectKey(), a.l.wins[1].docAt(fileB))
	}
	// CLI arg-by-arg open also routes subsequent files to the existing project window (S12).
	fileB2 := filepath.Join(dirB, "b2.txt")
	os.WriteFile(fileB2, []byte("b2\n"), 0o644)
	a.openCLI([]string{dirB, fileB2})
	if a.docAt(fileB2) != nil || a.l.wins[1].docAt(fileB2) == nil {
		t.Fatalf("openCLI(dirB, fileB2) did not route fileB2 to existing window")
	}
	// Save Project As refuses to overwrite another open window's project key (S19).
	projB := filepath.Join(dirB, "beta.sublime-project")
	if err := a.l.wins[1].saveProject(projB); err != nil {
		t.Fatal(err)
	}
	if err := a.saveProject(projB); err == nil {
		t.Fatal("saveProject allowed colliding with another open window's project key")
	}
	// Closing beta with unsaved edits still prevents saving alpha over beta's dirty snapshot (S22).
	a.l.wins[1].current().st.Buffer.Set("beta unsaved\n")
	a.l.wins[1].closeProject()
	if err := a.saveProject(projB); err == nil {
		t.Fatal("saveProject allowed overwriting a closed project's dirty snapshot")
	}

	// Save Project As clears the old project's stale dirty snapshot (S24).
	a.l.wins[1].switchProject(projB)
	a.l.wins[1].current().st.Buffer.Set("") // discard edits
	projC := filepath.Join(dirB, "gamma.sublime-project")
	if err := a.l.wins[1].saveProject(projC); err != nil {
		t.Fatal(err)
	}
	if err := a.l.wins[1].saveProject(projB); err != nil {
		t.Fatalf("saving back to old project key failed due to stale dirty snapshot: %v", err)
	}
}

func TestProjectPickerUIAndTitleBar(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	os.Mkdir(dirA, 0o755)
	os.Mkdir(dirB, 0o755)

	a := newApp("")
	a.l.addRecent(nil, []string{dirA, dirB})
	tt := ui.NewTester(a.view, 960, 640)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 78})
	tt.Frame()

	// Empty window shows "Open Recent Project" in the title bar.
	if !tt.HasText(locales.TitleOpenRecentProject()) {
		t.Fatalf("empty title bar missing %q: %v", locales.TitleOpenRecentProject(), tt.Texts())
	}

	// Clicking the title bar button opens the project picker popover.
	if err := tt.Click(locales.MenuQuickSwitchProject()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.projPicker == nil || !tt.HasText("alpha") || !tt.HasText("beta") {
		t.Fatalf("picker did not open with recent projects: %v", tt.Texts())
	}

	// Re-opening while already open keeps TextInput bound to the active picker (S15).
	a.openProjectPicker()
	tt.Frame()
	// Typing filters recent projects and Enter opens the match in this window.
	tt.Type("alpha")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.projPicker != nil || a.projectKey() != dirA {
		t.Fatalf("after picking alpha: picker=%v project=%q", a.projPicker, a.projectKey())
	}

	if err := tt.Click(locales.TitleQuickOpen()); err != nil || a.panel == nil {
		t.Fatalf("title bar did not open Goto Anything: %v", err)
	}
	tt.Key(0, ui.KeyEscape)

	// Title bar keeps showing the project name even when the sidebar is hidden.
	a.showPanel(noPanel)
	tt.Frame()
	if !tt.HasText("alpha") {
		t.Fatalf("title bar lost project name with sidebar hidden: %v", tt.Texts())
	}

	// Re-open picker via button, verify "This Window" + "Recent Projects", remove beta.
	if err := tt.Click(locales.MenuQuickSwitchProject()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.ProjectThisWindow()) || !tt.HasText("beta") {
		t.Fatalf("picker missing sections: %v", tt.Texts())
	}
	// beta is keyboard-selected (index 0), so its action buttons are visible.
	if err := tt.Click(locales.ProjectRemoveFromRecent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.Contains(a.l.recent.Folders, dirB) {
		t.Fatalf("beta still in recent folders after remove: %v", a.l.recent.Folders)
	}

	// Escape closes the popover cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.projPicker != nil {
		t.Fatal("Escape did not close project picker")
	}

	// Switch between two populated single-pane projects and verify the visible editor receives input.
	fileA := filepath.Join(dirA, "a.txt")
	fileB := filepath.Join(dirB, "b.txt")
	os.WriteFile(fileA, []byte("A"), 0o644)
	os.WriteFile(fileB, []byte("B"), 0o644)
	a.open([]string{fileA})
	a.switchProject(dirB)
	a.open([]string{fileB})
	tt.Frame()
	a.switchProject(dirA)
	tt.Frame()
	tt.Type("!")
	tt.Frame()
	if got := a.docAt(fileA).st.Buffer.String(); !strings.Contains(got, "!") {
		t.Fatalf("visible editor after same-layout project switch did not receive input: %q", got)
	}

	for _, loc := range tt.Untracked() {
		if strings.Contains(loc, "projectpicker.go") {
			t.Fatalf("untracked signal read in projectpicker.go: %s", loc)
		}
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

func TestSingleProjectLegacyMigration(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "one")
	dir2 := filepath.Join(t.TempDir(), "two")
	os.Mkdir(dir1, 0o755)
	os.Mkdir(dir2, 0o755)

	// Legacy multi-folder .sublime-project loads only the first folder.
	projPath := filepath.Join(t.TempDir(), "multi.sublime-project")
	os.WriteFile(projPath, []byte("{\"folders\": [{\"path\": \""+filepath.ToSlash(dir1)+"\"}, {\"path\": \""+filepath.ToSlash(dir2)+"\"}]}"), 0o644)
	a := newApp("")
	if err := a.openProject(projPath); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.proj.folders, []string{dir1}) {
		t.Fatalf("multi-folder project loaded %v, want [%s]", a.proj.folders, dir1)
	}

	// Legacy sessionWindow with multiple folders caps to the first folder.
	b := newApp("")
	b.restore(sessionWindow{Folders: []string{dir1, dir2}})
	if !slices.Equal(b.proj.folders, []string{dir1}) {
		t.Fatalf("legacy session restored %v, want [%s]", b.proj.folders, dir1)
	}

	// Reopening a snapshotted .sublime-project whose folders were emptied clears stale folders (S21).
	a.closeProject()
	os.WriteFile(projPath, []byte(`{"folders": []}`), 0o644)
	if err := a.openProject(projPath); err != nil {
		t.Fatal(err)
	}
	if len(a.proj.folders) != 0 {
		t.Fatalf("emptied .sublime-project kept stale folders: %v", a.proj.folders)
	}
}

func TestDirtyWorkspaceSurvivesRemoveAndDetectsDiskEdit(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	os.Mkdir(dirA, 0o755)
	os.Mkdir(dirB, 0o755)
	fileA := filepath.Join(dirA, "a.txt")
	os.WriteFile(fileA, []byte("v1\n"), 0o644)

	a := newApp("")
	a.open([]string{dirA, fileA})
	a.current().st.Buffer.Set("unsaved local\n")

	// Switch away, remove alpha from recent list, then modify a.txt externally on disk.
	a.switchProject(dirB)
	a.l.removeRecentFolder(dirA)
	if slices.Contains(a.l.recent.Folders, dirA) {
		t.Fatal("alpha was not removed from recents")
	}
	os.WriteFile(fileA, []byte("external edit\n"), 0o644)
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(fileA, later, later)

	// Reopening alpha via open() from a closed/projectless window restores the dirty snapshot
	// and still flags changedOnDisk() so Save will not silently overwrite external edits.
	a.closeProject()
	a.open([]string{dirA, fileA})
	d := a.docAt(fileA)
	if d == nil || d.st.Buffer.String() != "unsaved local\n" {
		t.Fatalf("dirty workspace lost after removeRecentFolder + reopen: %v", d)
	}
	if a.docCount() != 1 {
		t.Fatalf("reopening dirA+fileA duplicated restored tab: count=%d", a.docCount())
	}
	if !d.changedOnDisk() {
		t.Fatal("restored dirty doc failed to detect external disk edit")
	}

	// A new non-existent file edited before switching away detects external creation on disk (S3).
	newFile := filepath.Join(dirA, "created_later.txt")
	dNew := a.add(newFile, "")
	dNew.st.Buffer.Set("local new\n")
	a.switchProject(dirB)
	os.WriteFile(newFile, []byte("created externally\n"), 0o644)
	a.switchProject(dirA)
	if got := a.docAt(newFile); got == nil || !got.changedOnDisk() {
		t.Fatalf("restored newly-created dirty doc failed to detect external creation: %v", got)
	}

	// Conflicting dirty edits in workspace and projectless window preserve BOTH edits without data loss (S17).
	a.closeProject()
	a.open([]string{fileA})
	a.current().st.Buffer.Set("edit from empty window\n")
	a.switchProject(dirA)
	if got := a.docAt(fileA).st.Buffer.String(); got != "unsaved local\n" {
		t.Fatalf("workspace unsaved edit lost on conflict: %q", got)
	}
	foundDetached := false
	for _, doc := range a.allDocs() {
		if doc.path == "" && doc.st.Buffer.String() == "edit from empty window\n" {
			foundDetached = true
		}
	}
	if !foundDetached {
		t.Fatal("carried conflicting edit from empty window was lost")
	}
}

func TestRenameUpdatesInactiveWorkspaceDocPaths(t *testing.T) {
	parent := t.TempDir()
	dirA := filepath.Join(parent, "alpha")
	dirB := filepath.Join(parent, "beta")
	os.Mkdir(dirA, 0o755)
	os.Mkdir(dirB, 0o755)
	fileA := filepath.Join(dirA, "a.txt")
	os.WriteFile(fileA, []byte("hello\n"), 0o644)

	a := newApp("")
	a.open([]string{dirA, fileA})
	a.switchProject(dirB)

	renamedDirA := filepath.Join(parent, "alpha-renamed")
	if err := os.Rename(dirA, renamedDirA); err != nil {
		t.Fatal(err)
	}
	a.l.renameRecent(dirA, renamedDirA)

	a.switchProject(renamedDirA)
	wantFile := filepath.Join(renamedDirA, "a.txt")
	if d := a.docAt(wantFile); d == nil {
		t.Fatalf("inactive workspace doc path was not updated on rename; docs=%v", a.allDocs())
	}
}
