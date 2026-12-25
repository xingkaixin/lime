package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

func TestCommitMessageEdits(t *testing.T) {
	a := newApp("")
	a.side = gitPanel
	a.git.root, a.changes.root = "/repo", "/repo"
	a.changes.files[staged] = []change{{status: 'M', path: "file.go"}}
	tt := ui.NewTester(a.view, 900, 600)
	if err := tt.Click(locales.ChangesMessage()); err != nil {
		t.Fatal(err)
	}
	rev := a.sideRev.Peek()
	check := func(message string, disabled bool) {
		t.Helper()
		btn, ok := tt.AccessByRole(ui.RoleButton, locales.ChangesCommit())
		if !ok || btn.Disabled != disabled || a.changes.message != message {
			t.Fatalf("message %q, commit found %v, disabled %v, want %q, disabled %v", a.changes.message, ok, btn.Disabled, message, disabled)
		}
	}
	check("", true)
	tt.Type(" ")
	check(" ", true)
	tt.Type("新")
	check(" 新", false)
	tt.Key(0, ui.KeyBackspace)
	check(" ", true)
	tt.Key(0, ui.KeyBackspace)
	check("", true)
	if a.sideRev.Peek() != rev {
		t.Fatal("editing the message refreshed the side bar")
	}
}

func BenchmarkCommitMessageTyping(b *testing.B) {
	for _, diff := range []bool{false, true} {
		b.Run(fmt.Sprintf("diff=%t", diff), func(b *testing.B) {
			a := newApp("")
			a.side = gitPanel
			a.changes = makeBenchChanges(50, 20)
			a.git.root = a.changes.root
			a.changes.files[staged], a.changes.files[unstaged] = a.changes.files[unstaged], nil
			if diff {
				a.git.dir = a.git.root
				cv := &commitView{commit: commit{hash: stagedChanges}, root: a.git.root, loaded: true, dirty: true}
				old, next := strings.Repeat("const x = 1\n", 100), strings.Repeat("const x = 2\n", 100)
				hunks := editor.DiffPatch("file.go", "file.go", old, next).Hunks
				for _, ch := range a.changes.files[staged] {
					cv.files = append(cv.files, &commitFile{
						change: ch, added: 100, deleted: 100, hunks: hunks,
						old: splitText(old, ch.path), new: splitText(next, ch.path),
					})
				}
				d := newDoc("", "")
				d.kind, d.commit = commitDoc, cv
				a.group().docs = append(a.group().docs, d)
				a.show(d)
			}
			tt := ui.NewTester(a.view, 1200, 800)
			if err := tt.Click(locales.ChangesMessage()); err != nil {
				b.Fatal(err)
			}
			if diff && !tt.HasText("+100000") {
				b.Fatal("staged diff not visible")
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				want := "x"
				if i%2 == 0 {
					tt.Type("x")
				} else {
					tt.Key(0, ui.KeyBackspace)
					want = ""
				}
				if a.changes.message != want {
					b.Fatalf("message %q, want %q", a.changes.message, want)
				}
			}
		})
	}
}
