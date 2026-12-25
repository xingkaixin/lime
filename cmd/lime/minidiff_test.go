package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestMiniDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	file, untracked := filepath.Join(dir, "a.txt"), filepath.Join(dir, "new file.txt")
	git := func(args ...string) {
		t.Helper()
		if _, err := runGit(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	os.WriteFile(file, []byte("one\n"), 0o644)
	git("add", ".")
	git("commit", "-q", "-m", "first")
	os.WriteFile(file, []byte("one\ntwo\n"), 0o644)
	git("add", ".")
	os.WriteFile(file, []byte("one\ntwo\nthree\n"), 0o644)
	os.WriteFile(untracked, []byte("new\n"), 0o644)

	a := newApp("")
	// Before the file, whose text git reads after it.
	a.open([]string{untracked, file})
	a.reloadChanged()
	base := func(path string) string { return a.docAt(path).st.DiffBase.String() }
	if base(file) != "one\ntwo\n" || base(untracked) != "new\n" {
		t.Fatalf("bases: %q, %q", base(file), base(untracked))
	}

	d := a.docAt(file)
	d.st.Buffer.Set("one\ntwo\nthree\nfour\n")
	a.save(d)
	if base(file) != "one\ntwo\n" {
		t.Fatalf("saved: %q", base(file))
	}

	d.st.Buffer.Set("zero\n")
	a.showUnsavedChanges(d)
	if cmp := a.current().cmp; cmp == nil || cmp.diff.Old.String() != "one\ntwo\nthree\nfour\n" {
		t.Fatal("Show Unsaved Changes compares with no text on disk")
	}
	a.save(d)
	if got := a.current().cmp.diff.Old.String(); got != "zero\n" {
		t.Fatalf("Show Unsaved Changes after saving: %q", got)
	}

	a.set.GitDiffTarget = "head"
	a.reloadChanged()
	if base(file) != "one\n" {
		t.Fatalf("head: %q", base(file))
	}
}

func TestGitTextsWorktrees(t *testing.T) {
	root, git := newRepo(t)
	write := func(dir, name, text string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := write(root, "src/a.txt", "first")
	second := write(root, "docs/sub dir/a.txt", "second")
	specialName := "cafe\u0301/b.txt"
	if runtime.GOOS != "windows" {
		specialName = "cafe\u0301/b\nc.txt"
	}
	special := write(root, specialName, "special")
	git("add", ".")
	git("commit", "-qm", "base")
	wt := filepath.Join(root, "linked")
	git("worktree", "add", "-q", "--detach", wt)
	linked := write(wt, "src/a.txt", "linked")
	git("-C", wt, "add", "src/a.txt")
	nested := filepath.Join(root, "inner")
	inner := write(nested, "src/a.txt", "inner")
	git("-C", nested, "init", "-q")
	git("-C", nested, "add", ".")
	missing := write(root, "docs/not tracked.txt", "disk")
	if caseInsensitiveDir(root) {
		second = filepath.Join(root, "DOCS/sub dir/a.txt")
	}

	paths := []string{first, missing, linked, inner, special, second}
	want := []string{"first", "", "linked", "inner", "special", "second"}
	got, same := gitTexts(paths, "", nil)
	known := make([]string, len(paths))
	for i, o := range got {
		if o.text != want[i] || (o.id == "") != (want[i] == "") || same[i] {
			t.Fatalf("index %q: %+v, unchanged %t", paths[i], o, same[i])
		}
		known[i] = o.id
	}
	head := []object{{id: known[0]}, {}, got[0], {}, {id: known[4]}, {id: known[5]}}
	got, same = gitTexts(paths, "HEAD", known)
	if !slices.Equal(got, head) || !slices.Equal(same, []bool{true, false, false, false, true, true}) {
		t.Fatalf("HEAD: %+v, unchanged %v", got, same)
	}
}

func BenchmarkReloadGitBases(b *testing.B) {
	root := makeBenchGitRepo(b, 25_088)
	paths := make([]string, 128)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("pkg%03d/file000.go", i))
	}
	a := newApp("")
	a.open(paths)
	a.reloadChanged()
	for b.Loop() {
		a.reloadChanged()
	}
	if a.docCount() != len(paths) {
		b.Fatalf("opened %d tabs, want %d", a.docCount(), len(paths))
	}
	for _, d := range a.allDocs() {
		if d.baseGen != b.N+1 || d.base == "" || d.st.DiffBase == nil || d.st.DiffBase.String() != "package p\n" {
			b.Fatalf("wrong base for %s after %d refreshes", d.path, b.N)
		}
	}
}
