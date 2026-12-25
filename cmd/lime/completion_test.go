package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestWordCompletion(t *testing.T) {
	a := newApp("")
	a.add("", "alpaca\n")
	goTab := func(text string) *editor.State {
		st := a.add("", text).st
		st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
		st.Select(st.Buffer.Len(), st.Buffer.Len())
		return st
	}
	st := goTab("alphabet\n")
	tt := ui.NewTester(a.view, 800, 500)
	typeKeys := func(s string) {
		for _, r := range s {
			tt.Type(string(r))
		}
	}
	enter := func(want, why string) {
		t.Helper()
		tt.Key(0, ui.KeyEnter)
		if got := st.Buffer.String(); !strings.HasSuffix(got, want) {
			t.Fatalf("%s, Enter: %q, want it to end %q", why, got, want)
		}
	}

	typeKeys("alp")
	enter("\nalpaca", "alp")
	typeKeys(" alphabet")
	enter(" alphabet\n", "alphabet, a word of the text")
	typeKeys("// alp")
	enter("// alp\n// ", "a comment")
	tt.Key(ui.Ctrl, ui.KeySpace)
	enter("// alphabet", "Ctrl+Space")

	source := a.add("", "getName\n")
	st = goTab("get\nset\n")
	st.SetSelections(editor.Selection{Anchor: 7, Head: 7}, editor.Selection{Anchor: 3, Head: 3})
	tt.Frame()
	typeKeys("N")
	enter("getN\n\nsetN\n\n", "carets after get and set")

	st.Select(st.Buffer.Len(), st.Buffer.Len())
	typeKeys("getNa")
	a.remove(source)
	tt.Frame()
	if a.others != nil {
		t.Error("completions retained the closed tab's word list")
	}
	enter("getNa\n", "suggestion from a closed tab")
}

func TestMultilineCommentCompletion(t *testing.T) {
	a := newApp("")
	a.add("", "alpaca\n")
	d := a.add("", "/*\n")
	st := d.st
	st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	st.Select(st.Buffer.Len(), st.Buffer.Len())
	tt := ui.NewTester(a.view, 800, 500)
	typeKeys := func(s string) {
		for _, r := range s {
			tt.Type(string(r))
		}
	}
	enter := func(want, why string) {
		t.Helper()
		tt.Key(0, ui.KeyEnter)
		if got := st.Buffer.String(); !strings.HasSuffix(got, want) {
			t.Fatalf("%s, Enter: %q, want suffix %q", why, got, want)
		}
	}

	typeKeys("alpa")
	enter("/*\nalpa\n", "inside Go block comment")
	typeKeys("*/ alpac")
	enter("*/ alpaca", "same line after closing */")
	tt.Key(0, ui.KeyEnter)
	typeKeys("alpac")
	enter("\nalpaca", "next line after closing */")
}

func TestInCommentMultiline(t *testing.T) {
	cases := []struct {
		name string
		lang string
		text string
		pos  editor.Pos
		want bool
	}{
		{"go before block", "Go", "x /*\nfoo\n*/\nbar", editor.Pos{Line: 0, Col: 1}, false},
		{"go inside block line 0", "Go", "/*\nfoo\n*/\nbar", editor.Pos{Line: 0, Col: 2}, true},
		{"go inside block col 0", "Go", "/*\nfoo\n*/\nbar", editor.Pos{Line: 1, Col: 0}, true},
		{"go inside block line 1", "Go", "/*\nfoo\n*/\nbar", editor.Pos{Line: 1, Col: 3}, true},
		{"go right after close", "Go", "/*\nfoo\n*/\nbar", editor.Pos{Line: 2, Col: 2}, false},
		{"go after close same line", "Go", "/*\nfoo\n*/ bar", editor.Pos{Line: 2, Col: 6}, false},
		{"go after close next line", "Go", "/*\nfoo\n*/\nbar", editor.Pos{Line: 3, Col: 3}, false},
		{"go open in string", "Go", "s := \"/*\"\nbar", editor.Pos{Line: 1, Col: 3}, false},
		{"go open in raw string", "Go", "s := `\n/*\n`\nbar", editor.Pos{Line: 3, Col: 3}, false},
		{"go open in line comment", "Go", "// /*\nbar", editor.Pos{Line: 1, Col: 3}, false},
		{"css inside block", "CSS", "/*\ncolor: red\n*/\nbody {}", editor.Pos{Line: 1, Col: 5}, true},
		{"css after block", "CSS", "/*\ncolor: red\n*/\nbody {}", editor.Pos{Line: 3, Col: 4}, false},
		{"html inside comment", "HTML", "<!--\ndiv\n-->\ndiv", editor.Pos{Line: 1, Col: 3}, true},
		{"html right after close", "HTML", "<!--\ndiv\n-->\ndiv", editor.Pos{Line: 2, Col: 3}, false},
		{"html after comment", "HTML", "<!--\ndiv\n-->\ndiv", editor.Pos{Line: 3, Col: 3}, false},
		{"rust nested still open", "Rust", "/*\n/* inner */\nstill\n*/\ncode", editor.Pos{Line: 2, Col: 5}, true},
		{"rust nested closed", "Rust", "/*\n/* inner */\nstill\n*/\ncode", editor.Pos{Line: 4, Col: 4}, false},
	}
	for _, tc := range cases {
		b := editor.NewBuffer(tc.text)
		b.SetLanguage(editor.LanguageNamed(tc.lang))
		if got := inComment(b, tc.pos); got != tc.want {
			t.Errorf("%s: inComment(%+v) = %v, want %v", tc.name, tc.pos, got, tc.want)
		}
	}
}

func TestLexCacheInvalidationAndReuse(t *testing.T) {
	goLang := *editor.LanguageNamed("Go")
	baseTok := goLang.Tokenizer
	calls := 0
	goLang.Tokenizer = editor.TokenizerFunc(func(line string, state uint64, toks []editor.Token) ([]editor.Token, uint64) {
		calls++
		return baseTok.Tokenize(line, state, toks)
	})

	var cache lexCache
	b := editor.NewBuffer("/*\nline1\nline2\nline3")
	b.SetLanguage(&goLang)

	if !inCommentAt(b, editor.Pos{Line: 3, Col: 5}, &cache) {
		t.Fatal("expected line 3 inside block comment")
	}
	if len(cache.states) != 4 || calls != 4 {
		t.Fatalf("initial cached states=%d calls=%d, want 4 and 4", len(cache.states), calls)
	}

	calls = 0
	end := b.Len()
	b.Edit(editor.Edit{Start: end, End: end, Text: "x"})
	if !inCommentAt(b, editor.Pos{Line: 3, Col: 6}, &cache) {
		t.Fatal("expected line 3 still inside block comment after edit on line 3")
	}
	if calls != 1 {
		t.Fatalf("edit on line 3 tokenized %d lines, want 1", calls)
	}

	calls = 0
	line1End := b.Offset(editor.Pos{Line: 1, Col: 5})
	b.Edit(editor.Edit{Start: line1End, End: line1End, Text: " */"})
	if inCommentAt(b, editor.Pos{Line: 3, Col: 6}, &cache) {
		t.Fatal("expected line 3 outside block comment after closing on line 1")
	}
	if calls != 3 {
		t.Fatalf("edit on line 1 tokenized %d lines, want 3 (lines 1, 2, 3)", calls)
	}

	b.Set("<!--\nline1")
	b.SetLanguage(editor.LanguageNamed("HTML"))
	if !inCommentAt(b, editor.Pos{Line: 1, Col: 5}, &cache) {
		t.Fatal("expected HTML comment after language switch")
	}
}

func assertWordListParity(t *testing.T, got, want *wordList, label string) {
	t.Helper()
	dead := 0
	live := 0
	for i, word := range got.words {
		c := got.counts[i]
		if c < 0 {
			t.Fatalf("%s: negative count %d for %q", label, c, word)
		}
		if c == 0 {
			dead++
			if got.has(word, "") {
				t.Fatalf("%s: dead word %q still reported by has()", label, word)
			}
			if _, ok := want.index[word]; ok {
				t.Fatalf("%s: word %q has count 0, want %d", label, word, want.counts[want.index[word]])
			}
			continue
		}
		live++
		wi, ok := want.index[word]
		if !ok {
			t.Fatalf("%s: unexpected live word %q (count %d)", label, word, c)
		}
		if want.counts[wi] != c {
			t.Fatalf("%s: count(%q) = %d, want %d", label, word, c, want.counts[wi])
		}
		if got.has(word, word) != want.has(word, word) {
			t.Fatalf("%s: has(%q, exclude) = %v, want %v", label, word, got.has(word, word), want.has(word, word))
		}
	}
	if got.dead != dead {
		t.Fatalf("%s: dead = %d, want %d", label, got.dead, dead)
	}
	if live != len(want.words) {
		t.Fatalf("%s: live words = %d, want %d", label, live, len(want.words))
	}
	gotOrder := make([]string, len(got.order))
	for i, idx := range got.order {
		if got.counts[idx] <= 0 {
			t.Fatalf("%s: order[%d] points to dead word %q", label, i, got.words[idx])
		}
		gotOrder[i] = got.words[idx]
	}
	if !slices.Equal(gotOrder, want.words) {
		t.Fatalf("%s: word order = %v, want %v", label, gotOrder, want.words)
	}
}

func TestIncrementalWordListParity(t *testing.T) {
	a := newApp("")
	d := a.add("main.go", "alpha foobar beta\n")
	d.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	b := d.st.Buffer

	w := a.wordList(d)
	check := func(label string, samePtr bool) {
		t.Helper()
		next := a.wordList(d)
		if samePtr && next != w {
			t.Fatalf("%s: expected incremental in-place update", label)
		}
		w = next
		want := scanWords(b.Snapshot(), wordChars(b))
		assertWordListParity(t, w, want, label)
	}

	// Split and merge a word.
	b.Edit(editor.Edit{Start: 9, End: 9, Text: " "})
	check("split foobar", true)
	if w.has("foobar", "") || !w.has("foo", "") || !w.has("bar", "") {
		t.Fatalf("after split: foobar=%v foo=%v bar=%v", w.has("foobar", ""), w.has("foo", ""), w.has("bar", ""))
	}
	b.Edit(editor.Edit{Start: 9, End: 10, Text: ""})
	check("merge foobar", true)

	// Delete the last occurrence of a word and revive it.
	b.Edit(editor.Edit{Start: 13, End: 17, Text: ""})
	check("delete beta", true)
	if w.has("beta", "") {
		t.Fatal("deleted word beta should not be present")
	}
	b.Edit(editor.Edit{Start: 13, End: 13, Text: "beta"})
	check("revive beta", true)

	// Single-char words and digit-prefixed tokens.
	b.Edit(editor.Edit{Start: b.Len(), End: b.Len(), Text: "a 123\n"})
	check("append single-char and digits", true)
	posA := strings.LastIndex(b.String(), "a 123")
	b.Edit(editor.Edit{Start: posA + 1, End: posA + 1, Text: "b"})
	check("grow single-char to ab", true)
	b.Edit(editor.Edit{Start: posA + 1, End: posA + 2, Text: ""})
	check("shrink ab to single-char", true)
	b.Edit(editor.Edit{Start: 0, End: 0, Text: "1"})
	check("prefix digit to alpha", true)
	b.Edit(editor.Edit{Start: 0, End: 1, Text: ""})
	check("remove digit prefix from alpha", true)

	// Prepend a new word before existing words, move a later word earlier,
	// and delete the first occurrence of a duplicated word.
	b.Edit(editor.Edit{Start: 0, End: 0, Text: "alto "})
	check("prepend alto before alpha", true)
	b.Edit(editor.Edit{Start: 0, End: 0, Text: "beta "})
	check("move existing later word beta earlier", true)
	b.Edit(editor.Edit{Start: 0, End: len("beta "), Text: ""})
	check("delete first occurrence of duplicated beta", false)

	// Multi-cursor edit across distant spans.
	b.Edit(
		editor.Edit{Start: 5, End: 5, Text: "X"},
		editor.Edit{Start: 17, End: 17, Text: "Y"},
	)
	check("multi-cursor distant edits", true)

	// Identical text with bumped version.
	b.Set(b.String())
	check("no-op content replace", true)

	// Large edit falls back to full scan, and empty buffer resets cleanly.
	b.Edit(editor.Edit{Start: 0, End: 0, Text: strings.Repeat("word ", 1200)})
	check("large paste fallback", false)
	b.Set("")
	check("clear buffer", false)

	// Dead-entry compaction when >50% of >256 tracked words become dead.
	var sb strings.Builder
	for i := range 300 {
		fmt.Fprintf(&sb, "tok%03d ", i)
	}
	b.Set(sb.String())
	w = a.wordList(d)
	initial := w
	compacted := false
	for i := range 160 {
		prefix := fmt.Sprintf("tok%03d ", i)
		b.Edit(editor.Edit{Start: 0, End: len(prefix), Text: ""})
		next := a.wordList(d)
		if next != initial {
			compacted = true
			if next.dead != 0 {
				t.Fatalf("compacted wordList still has dead=%d", next.dead)
			}
			initial = next
		}
		w = next
		assertWordListParity(t, w, scanWords(b.Snapshot(), wordChars(b)), fmt.Sprintf("delete tok%03d", i))
	}
	if !compacted {
		t.Fatal("expected dead-entry threshold to trigger full rescan compaction")
	}
}

func TestIncrementalWordListUnicodeAndWordChars(t *testing.T) {
	a := newApp("")
	// Include a >128-byte multi-byte word so expandWordLeft/Right crosses 64-byte block boundaries on both sides.
	longUTF8 := strings.Repeat("é", 80)
	d := a.add("style.css", "café Áb 中 "+longUTF8+" font-size: 12px;\n")
	d.st.Buffer.SetLanguage(editor.LanguageNamed("CSS"))
	b := d.st.Buffer

	w := a.wordList(d)
	check := func(label string, samePtr bool) {
		t.Helper()
		next := a.wordList(d)
		if samePtr && next != w {
			t.Fatalf("%s: expected incremental update", label)
		}
		w = next
		assertWordListParity(t, w, scanWords(b.Snapshot(), wordChars(b)), label)
	}

	// Shared UTF-8 prefix byte: é (c3 a9) -> è (c3 a8).
	i := strings.Index(b.String(), "é")
	b.Edit(editor.Edit{Start: i, End: i + len("é"), Text: "è"})
	check("utf8 shared prefix byte", true)

	// Shared UTF-8 suffix byte: Á (c3 81) -> ā (c4 81).
	i = strings.Index(b.String(), "Á")
	b.Edit(editor.Edit{Start: i, End: i + len("Á"), Text: "ā"})
	check("utf8 shared suffix byte", true)

	// Single CJK rune -> 2-rune word -> single rune.
	i = strings.Index(b.String(), "中") + len("中")
	b.Edit(editor.Edit{Start: i, End: i, Text: "文"})
	check("cjk grow to 2 runes", true)
	b.Edit(editor.Edit{Start: i, End: i + len("文"), Text: ""})
	check("cjk shrink to 1 rune", true)

	// Edit mid-word inside >128-byte UTF-8 word (80 bytes on each side).
	i = strings.Index(b.String(), longUTF8) + len("é")*40
	b.Edit(editor.Edit{Start: i, End: i, Text: "x"})
	check("long utf8 word edit", true)

	// CSS custom WordChars ('-'): edit hyphenated word, then switch language to Go.
	i = strings.Index(b.String(), "size")
	b.Edit(editor.Edit{Start: i, End: i + len("size"), Text: "weight"})
	check("css hyphenated word edit", true)
	if w.has("font-size", "") || !w.has("font-weight", "") {
		t.Fatalf("css word update failed: font-size=%v font-weight=%v", w.has("font-size", ""), w.has("font-weight", ""))
	}

	b.SetLanguage(editor.LanguageNamed("Go"))
	check("language switch rescans", false)
	if w.has("font-weight", "") || !w.has("font", "") || !w.has("weight", "") {
		t.Fatalf("after switching to Go: font-weight=%v font=%v weight=%v", w.has("font-weight", ""), w.has("font", ""), w.has("weight", ""))
	}
}

func TestIncrementalOtherWordsInvalidation(t *testing.T) {
	a := newApp("")
	d1 := a.add("one.go", "alpha beta\n")
	d1.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))
	d2 := a.add("two.go", "gamma\n")
	d2.st.Buffer.SetLanguage(editor.LanguageNamed("Go"))

	o1 := a.otherWords(d2)
	if !o1.has["alpha"] || !o1.has["beta"] {
		t.Fatalf("initial otherWords missing words: %v", o1.words)
	}
	w1 := d1.words

	// Delete beta from d1 in place: otherWords must rebuild and drop beta.
	d1.st.Buffer.Edit(editor.Edit{Start: 6, End: 10, Text: ""})
	o2 := a.otherWords(d2)
	if d1.words != w1 {
		t.Fatal("expected d1.words to update in place")
	}
	if o2 == o1 {
		t.Fatal("otherWords did not invalidate after in-place deletion")
	}
	if o2.has["beta"] || slices.Contains(o2.words, "beta") || !o2.has["alpha"] {
		t.Fatalf("after deleting beta, otherWords = %v (has=%v)", o2.words, o2.has)
	}

	// Add delta in d1 in place: otherWords must rebuild and include delta.
	d1.st.Buffer.Edit(editor.Edit{Start: 6, End: 6, Text: "delta"})
	o3 := a.otherWords(d2)
	if o3 == o2 || !o3.has["delta"] {
		t.Fatalf("after adding delta, otherWords = %v (same=%v)", o3.words, o3 == o2)
	}

	// Duplicate an already-present word in d1: active set is unchanged, cache stays valid.
	end := d1.st.Buffer.Len()
	d1.st.Buffer.Edit(editor.Edit{Start: end, End: end, Text: "alpha\n"})
	o4 := a.otherWords(d2)
	if o4 != o3 {
		t.Fatal("otherWords rebuilt even though active word set did not change")
	}
}

func TestBackgroundWordListKeepsPrevious(t *testing.T) {
	var keys strings.Builder
	for i := range 300 {
		fmt.Fprintf(&keys, "key%03d ", i)
	}
	b := editor.NewBuffer(keys.String() + strings.Repeat("tail ", syncScanLimit/5+1))
	original := b.Snapshot()
	first := scanWords(original, "")
	b.Edit(editor.Edit{Start: 0, End: len("key000"), Text: "newkey"})
	edited := b.Snapshot()
	current := first.backgroundWords(edited, "")
	if current.dead != 1 || !reflect.DeepEqual(first, scanWords(original, "")) {
		t.Fatal("expected an incremental update without changing the published list")
	}
	assertWordListParity(t, current, scanWords(edited, ""), "replace one")

	// Compaction rejects the incremental update after it has already removed words.
	b.Edit(editor.Edit{Start: 0, End: keys.Len() - 1, Text: "replacement"})
	next := current.backgroundWords(b.Snapshot(), "")
	if next == first || next == current || next.dead != 0 || next.version != b.Version() {
		t.Fatal("expected a complete rescan after compaction")
	}
	assertWordListParity(t, current, scanWords(edited, ""), "published during compaction")
	assertWordListParity(t, next, scanWords(b.Snapshot(), ""), "after compaction")
}
