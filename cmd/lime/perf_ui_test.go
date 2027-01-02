package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"lime/locales"
)

func assertCleanReactivity(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestPerfTabBar200TabsReactivityAndParity(t *testing.T) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 198 {
		a.add(fmt.Sprintf("/repo/pkg%02d/file_%03d.go", i%10, i), fmt.Sprintf("package p%d\n\nfunc f() {}\n", i))
	}
	a.add(filepath.Join("/repo", "alpha", "shared.go"), "package alpha\n")
	dDupB := a.add(filepath.Join("/repo", "beta", "shared.go"), "package beta\n")

	tt := ui.NewTester(a.view, 1200, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	if !tt.HasExactText("alpha") || !tt.HasExactText("beta") {
		t.Fatalf("missing disambiguating tab dirs for shared.go")
	}

	// Wheel scroll must update g.scroll without bumping global tabsRev.
	g := a.groups[0]
	beforeScroll := g.scroll
	beforeRev := a.tabsRev.Peek()
	tt.Scroll(ui.Point{X: g.bar.X + 120, Y: g.bar.Y + 14}, 0, -120)
	if g.scroll == beforeScroll {
		t.Fatalf("wheel scroll did not move tab bar: scroll=%v", g.scroll)
	}
	if a.tabsRev.Peek() != beforeRev {
		t.Fatalf("wheel scroll bumped tabsRev: %d -> %d", beforeRev, a.tabsRev.Peek())
	}

	// Overflow scroll buttons must also scroll without bumping tabsRev.
	beforeBtnScroll := g.scroll
	beforeBtnRev := a.tabsRev.Peek()
	if err := tt.Click(locales.TabScrollLeft()); err != nil {
		t.Fatalf("click left scroll button: %v", err)
	}
	if g.scroll >= beforeBtnScroll {
		t.Fatalf("left scroll button did not scroll: %v -> %v", beforeBtnScroll, g.scroll)
	}
	if a.tabsRev.Peek() != beforeBtnRev {
		t.Fatalf("overflow scroll button bumped tabsRev: %d -> %d", beforeBtnRev, a.tabsRev.Peek())
	}

	// Switch tabs and verify status bar + dirty dot + rename parity.
	for range 10 {
		prev := a.current()
		tt.Key(ui.Ctrl, ui.KeyPageDown)
		if a.current() == prev {
			t.Fatal("Ctrl+PageDown did not switch tab")
		}
	}

	a.show(dDupB)
	tt.Frame()
	dDupB.st.Buffer.Edit(editor.Edit{Start: 0, End: 0, Text: "// dirty\n"})
	tt.Frame()
	if !dDupB.dirty() {
		t.Fatal("expected dDupB dirty")
	}
	a.renamed(dDupB.path, filepath.Join("/repo", "gamma", "shared.go"))
	tt.Frame()
	if !tt.HasExactText("gamma") || tt.HasExactText("beta") {
		t.Fatalf("renamed tab dir did not update: alpha=%v beta=%v gamma=%v",
			tt.HasExactText("alpha"), tt.HasExactText("beta"), tt.HasExactText("gamma"))
	}

	// Switch to Pierre dual-color icon pack and back while switching tabs.
	a.run("set_file_icons pierre")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyPageUp)
	a.run("set_file_icons file-icons")
	tt.Frame()

	assertCleanReactivity(t, tt)
}

func TestPerfTabSwitcher200TabsVirtualized(t *testing.T) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 200 {
		a.add(fmt.Sprintf("/repo/pkg%02d/tab_%03d.go", i%10, i), fmt.Sprintf("package t%d\n", i))
	}
	tt := ui.NewTester(a.view, 1200, 760)
	defer tt.Close()
	tt.Frame()

	tt.HoldModifiers(ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyTab)
	box, ok := tt.Find(locales.TabSwitcher())
	if !ok {
		t.Fatal("tab switcher did not open")
	}

	// Distant MRU items at the bottom should not be mounted by the virtualized switcher list.
	// Each mounted tab contributes 2 entries in tt.Texts() (Label + Text): 400 from tab bar + 2*visible from switcher.
	topCount, botCount, totalTabs := 0, 0, 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "tab_") {
			totalTabs++
		}
		switch txt {
		case "tab_198.go":
			topCount++
		case "tab_000.go":
			botCount++
		}
	}
	switcherMounted := (totalTabs - 400) / 2
	if topCount != 4 || botCount != 2 || switcherMounted <= 0 || switcherMounted > 30 {
		t.Fatalf("tab switcher virtualization broken: topCount=%d botCount=%d switcherMounted=%d", topCount, botCount, switcherMounted)
	}

	// Cycle 35 times so the virtualized list must scroll to keep selection in view.
	for range 35 {
		tt.Key(ui.Ctrl, ui.KeyTab)
	}
	curName := a.current().name()
	r, ok := tt.Find(curName)
	if !ok {
		t.Fatalf("selected switcher row %q not mounted/found after cycling", curName)
	}
	if r.Y < box.Y-1 || r.Y+r.H > box.Y+box.H+1 {
		t.Fatalf("selected switcher row %q at %+v outside switcher box %+v", curName, r, box)
	}

	// Reverse direction and commit by releasing Ctrl.
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyTab)
	want := a.current()
	tt.HoldModifiers(0)
	tt.Frame()
	if _, open := tt.Find(locales.TabSwitcher()); open {
		t.Fatal("tab switcher did not close on Ctrl release")
	}
	if a.current() != want || a.mru[0] != want {
		t.Fatalf("committed %v, want %v", a.current().name(), want.name())
	}

	assertCleanReactivity(t, tt)
}

func TestPerfShortcuts213VirtualizedAndSearch(t *testing.T) {
	a := newApp("")
	a.add("main.go", "package main\n")
	a.prefs.page = pageShortcuts
	a.showSettings()

	tt := ui.NewTester(a.view, 1000, 700)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// Top shortcut is visible; bottom-most group shortcut should be virtualized out.
	if !tt.HasText(locales.MenuNewFile()) {
		t.Fatalf("expected top shortcut %q visible", locales.MenuNewFile())
	}
	if tt.HasText(locales.ShortcutFindInTerminal()) {
		t.Fatalf("expected bottom-most shortcut %q to be virtualized offscreen", locales.ShortcutFindInTerminal())
	}

	// Search brings bottom shortcut into view immediately.
	a.prefs.query = "Find in Terminal"
	a.prefs.querySig.Set("Find in Terminal")
	tt.Frame()
	if !tt.HasText(locales.ShortcutFindInTerminal()) {
		t.Fatalf("search did not display %q", locales.ShortcutFindInTerminal())
	}

	// Non-matching query displays empty state.
	a.prefs.query = "zzz_nonexistent_shortcut"
	a.prefs.querySig.Set("zzz_nonexistent_shortcut")
	tt.Frame()
	if !tt.HasText(locales.SettingsShortcutsNone()) {
		t.Fatalf("missing empty state text %q", locales.SettingsShortcutsNone())
	}

	// Clear query and test reactive conflict display + reset.
	a.prefs.query = ""
	a.prefs.querySig.Set("")
	tt.Frame()
	a.l.setKeys("duplicate_line", []appKey{{mods: ui.Cmd, key: ui.KeyD, id: "duplicate_line"}})
	tt.Frame()
	a.prefs.conflicts = true
	a.prefs.conflictsSig.Set(true)
	tt.Frame()
	if !tt.HasText(locales.SettingsShortcutsResolve()) {
		t.Fatalf("conflicts view missing footer text")
	}
	a.l.resetKeys()
	tt.Frame()

	assertCleanReactivity(t, tt)
}

func TestPerfSidebarDeep30AndIconReactivity(t *testing.T) {
	root, files := setupDeepSidebar(t, 30, 80)
	a := newApp("")
	a.set.InlineBlame = false
	a.setFolderNoIndex(root)
	cur := root
	for d := range 30 {
		cur = filepath.Join(cur, fmt.Sprintf("lvl%02d", d))
		*a.proj.isOpen(cur, false) = true
	}
	a.proj.treeValid = false
	a.marks = gitMarks{
		folders: []string{root},
		bases: map[string]gitBase{
			root: {
				marks: map[string]gitMark{
					"lvl00":       gitModified,
					"lvl00/lvl01": gitIgnored,
				},
			},
		},
	}
	a.open(files[:3])

	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// Scroll down into depth-30 leaf files and back up.
	pt := ui.Point{X: 100, Y: 300}
	for range 8 {
		tt.Scroll(pt, 0, 240)
	}
	if !tt.HasText("leaf_000.go") {
		t.Fatalf("expected depth-30 leaf_000.go visible after scrolling")
	}

	// Switch tabs with default icons and Pierre dual-color icons.
	tt.Key(ui.Ctrl, ui.KeyPageDown)
	a.run("set_file_icons pierre")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyPageDown)
	a.run("set_file_icons file-icons")
	tt.Frame()

	assertCleanReactivity(t, tt)
}

func TestPerfMarkdownTitledDefsAndParity(t *testing.T) {
	// Harsh CommonMark link reference definitions & edge cases parity check.
	var b strings.Builder
	b.WriteString("# Harsh Markdown\n\n")
	b.WriteString("Links: [a][ref 1], [b][REF 2], [c][ref 3], [d][ref 4], [e][STRASSE], [f][ff], [g][foo \\[bar\\]], [h][dup].\n\n")
	b.WriteString("Code with backslashes: `a\\\\b` and path `c:\\\\dir\\\\file`.\n\n")
	b.WriteString("> Blockquote ref [multi\n> line label].\n\n")
	for i := range 35 {
		fmt.Fprintf(&b, "## Section %02d\n\nSee [item][s%02d] and `x\\y`.\n\n```go\nfmt.Println(\"a\\\\b\\n\")\n```\n\n", i, i)
	}
	b.WriteString(strings.Repeat("Padding paragraph to ensure split mode.\n\n", 120))
	b.WriteString("## References\n\n")
	b.WriteString("[ref 1]: https://example.com/1 \"Double Quoted Title\"\n")
	b.WriteString("[ref 2]: https://example.com/2 'Single Quoted Title'\n")
	b.WriteString("[ref 3]: <https://example.com/3?a=1&b=2> (Paren Title)\n")
	b.WriteString("[ref 4]: https://example.com/foo(bar)\n  \"Multiline Title\"\n")
	b.WriteString("[Straße]: https://example.com/strasse \"Unicode Fold\"\n")
	b.WriteString("[ﬀ]: https://example.com/ligature\n")
	b.WriteString("[foo \\[bar\\]]: https://example.com/escaped \"Escaped\"\n")
	b.WriteString("[multi line label]: https://example.com/blockquote\n")
	b.WriteString("[dup]: https://example.com/first \"First Wins\"\n")
	b.WriteString("[dup]: https://example.com/second \"Second Loses\"\n")
	for i := range 35 {
		fmt.Fprintf(&b, "[s%02d]: https://example.com/s/%02d \"Title %02d\"\n", i, i, i)
	}
	b.WriteString(strings.Repeat("[unused]: https://example.com/unused \"Unused\"\n", 200))

	full := b.String()
	p := &mdPreview{}
	p.show(full, 1)
	if len(p.parts) < 35 {
		t.Fatalf("expected split parts, got %d", len(p.parts))
	}

	checkParity := func(label, text string) {
		t.Helper()
		var got strings.Builder
		for _, pt := range p.parts {
			got.WriteString(parser.Parse(pt.source()).HTML())
		}
		if want := parser.Parse(text).HTML(); got.String() != want {
			t.Fatalf("%s: part HTML mismatch\ngot len=%d want len=%d", label, got.Len(), len(want))
		}
	}
	checkParity("initial", full)

	// Verify matchingDefs does NOT bail out to full def block on titled defs + backslashes.
	if src := p.parts[1].source(); len(src) > len(p.parts[1].text)+256 {
		t.Fatalf("matchingDefs bailed out on titled def + code backslash: src len=%d part len=%d", len(src), len(p.parts[1].text))
	}

	// Single-part fast-path edit (body + heading edit) must preserve parity.
	edited1 := strings.Replace(full, "## Section 05", "## Section Five", 1)
	p.show(edited1, 2)
	checkParity("single-part heading edit", edited1)
	if idx := p.headingPartIndex("section-five"); idx < 0 {
		t.Fatal("headingPartIndex failed to find edited heading after fast-path edit")
	}

	// Editing a heading into plain text (structural merge) must fall back and preserve parity.
	edited2 := strings.Replace(edited1, "## Section 06", "Not a heading 06", 1)
	p.show(edited2, 3)
	checkParity("heading removed", edited2)

	// Editing a link reference destination must rebuild defIndex and preserve parity.
	edited3 := strings.Replace(edited2, "https://example.com/s/05", "https://example.org/s/05", 1)
	p.show(edited3, 4)
	checkParity("ref destination edited", edited3)

	// Inserting an unclosed fence must fall back and preserve parity.
	edited4 := strings.Replace(edited3, "See [item][s02]", "```txt\nunclosed fence\nSee [item][s02]", 1)
	p.show(edited4, 5)
	checkParity("unclosed fence", edited4)

	// Verify toggling unrelated setting (WordWrap) does NOT tear down preview ui.List.
	a := newApp("")
	src := a.add("/repo/README.md", full)
	tt := ui.NewTester(a.view, 1180, 720)
	defer tt.Close()
	a.openPreview(src, true)
	tt.Frame()
	prev := a.groups[1].current().md
	listBefore := prev.listEl
	if listBefore == nil {
		t.Fatal("expected split preview listEl")
	}
	a.run("toggle_word_wrap")
	tt.Frame()
	if prev.listEl != listBefore {
		t.Fatal("toggling WordWrap tore down and recreated markdown preview ui.List")
	}

	assertCleanReactivity(t, tt)
}

func TestPerfApplyThemeCachesPointerOnUnrelatedSettings(t *testing.T) {
	a := newApp("")
	a.add("main.go", "package main\n")
	var ctx *ui.Context
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		a.view()
	}, 900, 600)
	defer tt.Close()
	tt.Frame()

	before := ui.Untrack(ctx.Theme)
	a.run("toggle_word_wrap")
	tt.Frame()
	a.run("toggle_inline_blame")
	tt.Frame()
	after := ui.Untrack(ctx.Theme)
	if after != before {
		t.Fatalf("unrelated setting toggle replaced *ui.Theme pointer: %p -> %p", before, after)
	}

	// Changing color scheme MUST update the theme pointer.
	a.set.Appearance = darkMode
	a.set.DarkTheme = "Monokai"
	bump(a.l.rev)
	tt.Frame()
	if ui.Untrack(ctx.Theme) == before {
		t.Fatal("changing color scheme did not update *ui.Theme")
	}

	assertCleanReactivity(t, tt)
}

func TestPerfTerminalTitleBurstAndSearchCoalescing(t *testing.T) {
	a := newApp("")
	a.add("main.go", "package main\n")
	created := installFakeTerminals(a)

	var posts atomic.Int64
	var ctx *ui.Context
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		a.view()
	}, 1000, 700)
	defer tt.Close()
	tt.Frame()

	a.term.postUpdate = func(fn func()) {
		posts.Add(1)
		ctx.Post(fn)
	}

	a.showTerminal()
	tt.Frame()
	sess := (*created)[0]

	// 1. Dock hidden: 10,000 OSC title bursts from goroutines must schedule 0 UI updates & 0 termRev bumps.
	a.hideTerminal()
	tt.Frame()
	posts.Store(0)
	termRevBefore := a.termRev.Peek()

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 2500 {
				sess.opts.onTitle(fmt.Sprintf("hidden-%d-%d", id, i))
			}
		}(g)
	}
	wg.Wait()
	sess.opts.onTitle("hidden-final")
	tt.Frame()

	if got := posts.Load(); got != 0 {
		t.Fatalf("hidden terminal scheduled %d UI updates, want 0", got)
	}
	if a.termRev.Peek() != termRevBefore {
		t.Fatalf("hidden terminal bumped termRev: %d -> %d", termRevBefore, a.termRev.Peek())
	}

	// Reopening dock must show the latest hidden title immediately.
	a.showTerminal()
	tt.Frame()
	if !tt.HasText("hidden-final") {
		t.Fatalf("reopened terminal did not show latest hidden title: %q", tt.Texts())
	}

	// 2. Dock visible: 10,000 OSC title bursts before next frame must coalesce into 1 UI update & 0 termRev bumps.
	posts.Store(0)
	termRevBefore = a.termRev.Peek()
	for i := range 10_000 {
		sess.opts.onTitle(fmt.Sprintf("osc-%04d", i))
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("10,000 visible title updates scheduled %d UI updates, want 1", got)
	}
	tt.Frame()
	if a.termRev.Peek() != termRevBefore {
		t.Fatalf("visible title update bumped global termRev: %d -> %d", termRevBefore, a.termRev.Peek())
	}
	if !tt.HasText("osc-9999") {
		t.Fatalf("visible terminal did not show final coalesced title osc-9999: %q", tt.Texts())
	}

	// 3. Unchanged titles must be deduplicated with 0 UI updates.
	posts.Store(0)
	for range 1000 {
		sess.opts.onTitle("osc-9999")
	}
	if got := posts.Load(); got != 0 {
		t.Fatalf("unchanged title scheduled %d UI updates, want 0", got)
	}

	// 4. Streaming onSearch updates must use dedicated signal and bump termRev 0 times.
	a.showTerminalFind()
	a.term.findQuery = "needle"
	a.term.findQuerySig.Set("needle")
	tt.Frame()
	termRevBefore = a.termRev.Peek()
	for i := 1; i <= 500; i++ {
		sess.opts.onSearch(termSearchStatus{Text: "needle", Selected: 5, Total: i, Searching: i < 500})
	}
	tt.Frame()
	if a.termRev.Peek() != termRevBefore {
		t.Fatalf("streaming onSearch bumped global termRev: %d -> %d", termRevBefore, a.termRev.Peek())
	}
	if !tt.HasText("5/500") {
		t.Fatalf("terminal find status missing 5/500: %q", tt.Texts())
	}

	assertCleanReactivity(t, tt)
}

func BenchmarkTabBarSwitch200Tabs(b *testing.B) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 200 {
		a.add(fmt.Sprintf("/repo/pkg%02d/file_%03d.go", i%10, i), fmt.Sprintf("package p%d\n\nfunc f() {}\n", i))
	}
	tt := ui.NewTester(a.view, 1200, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		prev := a.current()
		tt.Key(ui.Ctrl, ui.KeyPageDown)
		if a.current() == prev {
			b.Fatal("tab did not switch")
		}
	}
}

func BenchmarkTabBarScroll200Tabs(b *testing.B) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 200 {
		a.add(fmt.Sprintf("/repo/pkg%02d/file_%03d.go", i%10, i), "package p\n")
	}
	tt := ui.NewTester(a.view, 1200, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	g := a.groups[0]
	pt := ui.Point{X: g.bar.X + 120, Y: g.bar.Y + 14}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		dy := float32(-60)
		if i&1 == 1 {
			dy = 60
		}
		tt.Scroll(pt, 0, dy)
	}
}

func BenchmarkTabSwitcherCycle200Tabs(b *testing.B) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 200 {
		a.add(fmt.Sprintf("/repo/pkg%02d/file_%03d.go", i%10, i), fmt.Sprintf("package p%d\n", i))
	}
	tt := ui.NewTester(a.view, 1200, 760)
	defer tt.Close()
	tt.Frame()
	tt.HoldModifiers(ui.Ctrl)
	tt.Key(ui.Ctrl, ui.KeyTab)
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Key(ui.Ctrl, ui.KeyTab)
	}
	b.StopTimer()
	tt.HoldModifiers(0)
	tt.Frame()
}

func BenchmarkShortcutsSearchKeystroke(b *testing.B) {
	a := newApp("")
	a.add("main.go", "package main\n")
	a.prefs.page = pageShortcuts
	a.showSettings()
	tt := ui.NewTester(a.view, 1000, 700)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	queries := []string{"f", "fi", "fin", "find", "fin", "fi", "f", ""}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		q := queries[i%len(queries)]
		a.prefs.query = q
		a.prefs.querySig.Set(q)
		tt.Frame()
	}
}

func BenchmarkMarkdownPreviewLargeTitledDefsEdit(b *testing.B) {
	var text, defs strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&text, "## Section %04d\n\nLearn [more][ref %04d] about %04d with path `a\\b`.\n\n", i, i, i)
		text.WriteString("```go\nfmt.Println(\"hello\\n\")\n```\n\n")
		fmt.Fprintf(&defs, "[ref %04d]: https://example.com/page/%04d \"Title for page %04d\"\n", i, i, i)
	}
	a := newApp("")
	src := a.add("preview.md", text.String()+defs.String())
	tt := ui.NewTester(a.view, 1180, 720)
	defer tt.Close()
	a.openPreview(src, true)
	tt.Frame()
	p := a.groups[1].current().md
	const at = len("## Section ")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		ch := "B"
		if i&1 == 1 {
			ch = "0"
		}
		src.st.Buffer.Edit(editor.Edit{Start: at, End: at + 1, Text: ch})
		tt.Frame()
		tt.Advance(previewPause)
		if p.ver != src.st.Buffer.Version() {
			b.Fatal("stale preview")
		}
	}
}

func setupDeepSidebar(tb testing.TB, depth, leaves int) (string, []string) {
	tb.Helper()
	root := tb.TempDir()
	cur := root
	for d := range depth {
		cur = filepath.Join(cur, fmt.Sprintf("lvl%02d", d))
		if err := os.MkdirAll(cur, 0o755); err != nil {
			tb.Fatal(err)
		}
	}
	var files []string
	for i := range leaves {
		p := filepath.Join(cur, fmt.Sprintf("leaf_%03d.go", i))
		if err := os.WriteFile(p, []byte("package leaf\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		files = append(files, p)
	}
	return root, files
}

func BenchmarkSidebarDeep30SwitchTab(b *testing.B) {
	root, files := setupDeepSidebar(b, 30, 80)
	a := newApp("")
	a.set.InlineBlame = false
	a.setFolderNoIndex(root)
	cur := root
	for d := range 30 {
		cur = filepath.Join(cur, fmt.Sprintf("lvl%02d", d))
		*a.proj.isOpen(cur, false) = true
	}
	a.proj.treeValid = false
	a.open(files[:2])
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		prev := a.current()
		tt.Key(ui.Ctrl, ui.KeyPageDown)
		if a.current() == prev {
			b.Fatal("tab did not switch")
		}
	}
}

func BenchmarkSidebarDeep30Scroll(b *testing.B) {
	root, files := setupDeepSidebar(b, 30, 200)
	a := newApp("")
	a.set.InlineBlame = false
	a.setFolderNoIndex(root)
	cur := root
	for d := range 30 {
		cur = filepath.Join(cur, fmt.Sprintf("lvl%02d", d))
		*a.proj.isOpen(cur, false) = true
	}
	a.proj.treeValid = false
	a.open(files[:1])
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	pt := ui.Point{X: 100, Y: 300}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		dy := float32(200)
		if i%4 >= 2 {
			dy = -200
		}
		tt.Scroll(pt, 0, dy)
	}
}

func BenchmarkSettingsToggleWithMarkdownAndTabs(b *testing.B) {
	a := newApp("")
	a.set.InlineBlame = false
	for i := range 40 {
		a.add(fmt.Sprintf("/repo/pkg/file_%02d.go", i), "package p\n")
	}
	var md strings.Builder
	for i := range 200 {
		fmt.Fprintf(&md, "## Heading %03d\n\nParagraph text for section %03d.\n\n", i, i)
	}
	src := a.add("/repo/README.md", md.String())
	tt := ui.NewTester(a.view, 1200, 800)
	defer tt.Close()
	a.openPreview(src, true)
	tt.Frame()
	tt.Frame()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.run("toggle_word_wrap")
		tt.Frame()
	}
}

func BenchmarkTerminalSearchUpdates(b *testing.B) {
	a := newApp("")
	a.add("main.go", "package main\n")
	created := installFakeTerminals(a)
	tt := ui.NewTester(a.view, 1000, 700)
	defer tt.Close()
	a.showTerminal()
	tt.Frame()
	a.showTerminalFind()
	a.term.findQuery = "err"
	a.term.findQuerySig.Set("err")
	tt.Frame()
	sess := (*created)[0]

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		sess.opts.onSearch(termSearchStatus{
			Text:      "err",
			Selected:  1,
			Total:     i + 1,
			Searching: true,
		})
		tt.Frame()
	}
}

func BenchmarkTerminalTitleBurst10k(b *testing.B) {
	titles := make([]string, 10_000)
	for i := range titles {
		titles[i] = fmt.Sprintf("build-step-%05d", i)
	}
	for _, open := range []bool{false, true} {
		name := "Hidden"
		if open {
			name = "Visible"
		}
		b.Run(name, func(b *testing.B) {
			a := newApp("")
			a.add("main.go", "package main\n")
			created := installFakeTerminals(a)
			tt := ui.NewTester(a.view, 1000, 700)
			defer tt.Close()
			a.showTerminal()
			tt.Frame()
			if !open {
				a.hideTerminal()
				tt.Frame()
			}
			sess := (*created)[0]
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for _, title := range titles {
					sess.opts.onTitle(title)
				}
				tt.Frame()
			}
		})
	}
}
