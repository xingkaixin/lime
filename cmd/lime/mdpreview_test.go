package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestMarkdownPreview(t *testing.T) {
	dir := t.TempDir()
	readme, guide := filepath.Join(dir, "README.md"), filepath.Join(dir, "docs", "my guide.md")
	os.MkdirAll(filepath.Dir(guide), 0o755)
	os.WriteFile(guide, []byte("# Guide\n"), 0o644)
	text := "# Title\n\nSee [the guide](docs/my%20guide.md), [the site][SITE] and [the end][end].\n\n## Body\n\n" +
		strings.Repeat("Text.\n\n", 3000) + "## The End\n\n[Visit again][site].\n\n" + strings.Repeat("Text.\n\n", 50) +
		"## References\n\n[site]: https://example.com\n[end]: #the-end\n" +
		strings.Repeat("[unused]: https://example.com/unused\n", 128)
	os.WriteFile(readme, []byte(text), 0o644)
	a := newApp("")
	a.open([]string{readme})
	src := a.current()
	tt := ui.NewTester(a.view, 900, 600)

	tt.Key(ui.Cmd, ui.KeyK)
	if _, raw := tt.TextInputActive(); !raw {
		t.Fatal("Cmd+K left input methods on, which would take V")
	}
	// A window has V's text before the frame that runs the chord, which
	// the tester would run in between.
	tt.Type("v")
	tt.Key(0, ui.KeyV)
	if len(a.groups) != 2 || a.current() != src || !src.st.Focused() {
		t.Fatalf("Cmd+K V: %d groups, current %q, focused %v", len(a.groups), a.current().name(), src.st.Focused())
	}
	p := a.groups[1].current()
	if p == nil || p.md == nil || p.md.src != src || !tt.HasText("Preview: README.md") {
		t.Fatalf("Cmd+K V: no preview beside the tab in %q", tt.Texts())
	}
	image := filepath.Join(dir, "docs", "my image.svg")
	if err := os.WriteFile(image, []byte(`<svg width="8" height="8"><circle cx="4" cy="4" r="3"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"docs/my%20image.svg", image, "file:" + image} {
		if img, err := p.md.opts.LoadImage(t.Context(), src); err != nil || img == nil {
			t.Fatalf("load preview image %q: %v", src, err)
		}
	}
	if got := src.st.Buffer.String(); got[:1] != "#" {
		t.Fatalf("Cmd+K V typed into the tab: %q", got)
	}

	n := len("# Title\n\n")
	src.st.Buffer.Edit(editor.Edit{Start: n, End: n, Text: "More text.\n\n"})
	tt.Frame()
	if tt.HasText("More text.") {
		t.Fatal("the preview parsed the text before typing paused")
	}
	tt.Advance(previewPause)
	if !tt.HasText("More text.") {
		t.Fatalf("the preview did not follow the edit: %q", tt.Texts())
	}

	clickLink := func(para, prefix string) {
		t.Helper()
		r, ok := tt.Find(para)
		if !ok {
			t.Fatalf("missing paragraph %q", para)
		}
		w := ui.ShapeText(prefix, s.Of(s.FontSize(p.md.theme.FontSize)), 0).Width
		tt.ClickAt(ui.Point{X: r.X + w, Y: r.Y + r.H/2})
	}
	const linksPara = "See the guide, the site and the end."
	clickLink(linksPara, "See the guide, the s")
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"https://example.com"}) {
		t.Fatalf("opened %q", got)
	}
	if tt.HasText("Visit again.") {
		t.Fatal("the end is already mounted")
	}
	n = strings.Index(src.st.Buffer.String(), "example.com")
	src.st.Buffer.Edit(editor.Edit{Start: n, End: n + len("example.com"), Text: "example.org"})
	tt.Frame()
	tt.Advance(previewPause)
	clickLink(linksPara, "See the guide, the s")
	clickLink(linksPara, "See the guide, the site and the e")
	if r, ok := tt.Find("The End"); !ok || r.Y < 0 || r.Y > 100 {
		t.Fatalf("the end's link left its heading at %v, shown %v", r.Y, ok)
	}
	clickLink("Visit again.", "Vis")
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"https://example.com", "https://example.org", "https://example.org"}) {
		t.Fatalf("opened %q after editing the reference", got)
	}
	p.md.listEl.ScrollTo(0, s.Start)
	tt.Frame()
	clickLink(linksPara, "See the g")
	if d := a.current(); d.path != guide {
		t.Fatalf("the guide's link opened %q", d.path)
	}
	if !slices.Contains(a.groups[1].docs, p) {
		t.Fatal("the guide took the preview's place")
	}

	a.remove(src)
	if slices.ContainsFunc(a.allDocs(), func(d *doc) bool { return d.md != nil }) {
		t.Fatal("the preview stayed open without its tab")
	}
}

func TestPreviewParts(t *testing.T) {
	var b strings.Builder
	b.WriteString("# Parts\n\nSee [the start][mid] and [the end][end].\n\n[mid]: https://example.com/mid\n\n")
	for i := range 40 {
		fmt.Fprintf(&b, "Setext %d\n========\n\n## Closed %d ##\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n- one\n- two\n\n```go\ncode()\n```\n\n> A quote.\n\n", i, i)
	}
	b.WriteString(strings.Repeat("A paragraph, long enough to fill a part without a heading.\n\n", 200))
	b.WriteString(strings.Repeat("[unused]: https://example.com/unused\n", 128))
	b.WriteString("[end]: https://example.com/end \"The end\"\n")
	text := b.String()
	p := &mdPreview{}
	p.show(text, 1)
	if len(p.parts) < 40 {
		t.Fatalf("%d parts", len(p.parts))
	}
	var got strings.Builder
	for _, pt := range p.parts {
		got.WriteString(parser.Parse(pt.source()).HTML())
	}
	if want := parser.Parse(text).HTML(); got.String() != want {
		t.Fatalf("the parts read\n%s\nthe text\n%s", got.String(), want)
	}
}

func TestPreviewAnchorScroll(t *testing.T) {
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	text := "# Title\n\nSee [the end](#the-end).\n\n" +
		strings.Repeat("Text.\n\n", 80) + "## The End\n\n" + strings.Repeat("Text.\n\n", 80)
	os.WriteFile(readme, []byte(text), 0o644)
	a := newApp("")
	a.open([]string{readme})
	a.openPreview(a.current(), false)
	tt := ui.NewTester(a.view, 900, 600)

	p := a.current().md
	if len(p.parts) != 1 || p.parts[0].headLevel != 0 {
		t.Fatalf("expected unsplit preview, got %d parts", len(p.parts))
	}
	r, ok := tt.Find("See the end.")
	if !ok {
		t.Fatalf("missing paragraph in %q", tt.Texts())
	}
	w := ui.ShapeText("See the e", s.Of(s.FontSize(p.theme.FontSize)), 0).Width
	tt.ClickAt(ui.Point{X: r.X + w, Y: r.Y + r.H/2})
	if r, ok := tt.Find("The End"); !ok || r.H <= 0 || r.Y < 0 || r.Y > 100 {
		t.Fatalf("the end's link left its heading at %v, shown %v", r, ok)
	}
}

func BenchmarkMarkdownPreviewEditReferences(b *testing.B) {
	var text, defs strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&text, "## Section %04d\n\nLearn [more][p%04d] about %04d.\n\n", i, i, i)
		text.WriteString("Read the **installation** guide before continuing.\n\n")
		fmt.Fprintf(&defs, "[p%04d]: https://example.com/page/%04d\n", i, i)
	}
	a := newApp("")
	src := a.add("preview.md", text.String()+defs.String())
	tt := ui.NewTester(a.view, 1180, 720)
	defer tt.Close()
	a.openPreview(src, true)
	tt.Frame()
	p := a.groups[1].current().md
	const at = len("## Section ")
	var first string
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		first = []string{"B", "0"}[i%2]
		src.st.Buffer.Edit(editor.Edit{Start: at, End: at + 1, Text: first})
		tt.Frame()
		tt.Advance(previewPause)
		if p.ver != src.st.Buffer.Version() {
			b.Fatal("stale preview")
		}
	}
	if !tt.HasText("Section " + first + "000") {
		b.Fatal("edited heading not displayed")
	}
}
