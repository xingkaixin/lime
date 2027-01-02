package main

import (
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// definers are the keywords, of any language, whose next name is defined
// there. MyGo's tokenizers mark keywords, but not the names they define.
var definers = map[string]bool{
	"actor": true, "class": true, "const": true, "def": true, "enum": true, "fn": true, "fun": true,
	"func": true, "function": true, "input": true, "interface": true, "message": true, "mixin": true,
	"mod": true, "module": true, "object": true, "protocol": true, "record": true, "rpc": true,
	"scalar": true, "service": true, "struct": true, "trait": true, "type": true, "typealias": true,
	"union": true,
}

type symbol struct {
	name  string
	at    int
	level int
}

func scanSymbolLine(
	l *editor.Language,
	isGo bool,
	line string,
	at int,
	allowHeading bool,
	state uint64,
	toks []editor.Token,
	groupEnd int,
	scanGroup func(open int, constants bool) ([]symbol, int),
	syms []symbol,
) ([]symbol, []editor.Token, uint64, int) {
	if len(line) > maxTokenizeLine {
		return syms, toks, state, groupEnd
	}
	toks, state = l.Tokenizer.Tokenize(line, state, toks[:0])
	if allowHeading {
		if h, ok := heading(line, toks); ok {
			h.name = strings.Clone(h.name)
			h.at += at
			syms = append(syms, h)
		}
	}
	start, prev := 0, editor.TokenText
	for _, t := range toks {
		word := line[start:t.End]
		if at+start < groupEnd {
			start = t.End
			continue
		}
		switch {
		case t.Kind == editor.TokenKeyword && definers[word]:
			if isGo && (word == "type" || word == "const") && strings.HasPrefix(line[skipSpace(line, t.End):], "(") {
				open := at + skipSpace(line, t.End)
				var grouped []symbol
				grouped, groupEnd = scanGroup(open, word == "const")
				syms = append(syms, grouped...)
			} else if name, i := definedAfter(line, t.End, l.WordChars); name != "" {
				syms = append(syms, symbol{strings.Clone(name), at + i, 0})
			}
		case t.Kind == editor.TokenFunction && (prev == editor.TokenType || prev == editor.TokenVariable):
			syms = append(syms, symbol{strings.Clone(word), at + start, 0})
		}
		if t.Kind != editor.TokenText {
			prev = t.Kind
		}
		start = t.End
	}
	return syms, toks, state, groupEnd
}

// symbols lists the definitions of text in language l: the name after a
// definer, or a function after a type or a name, as C's int f(; and the
// headings of Markdown.
func symbols(l *editor.Language, text string) []symbol {
	if l == nil || l.Tokenizer == nil {
		return nil
	}
	isGo := l.Name == "Go"
	var syms []symbol
	var toks []editor.Token
	var state uint64
	var goText []byte
	scanGroup := func(open int, constants bool) ([]symbol, int) {
		if goText == nil {
			goText = []byte(text)
		}
		grouped, end, _ := goGroupSymbols(goText[open:], open, constants)
		return grouped, end
	}
	groupEnd := 0
	at := 0
	for line := range strings.SplitSeq(text, "\n") {
		lineEnd := at + len(line)
		if lineEnd < groupEnd {
			at = lineEnd + 1
			continue
		}
		if at < groupEnd {
			// goGroupSymbols stopped at the closing ')' on this line, where the Go
			// lexer is back in its neutral code state.
			state = 0
			if len(line) <= maxTokenizeLine && groupEnd < lineEnd {
				syms, toks, state, groupEnd = scanSymbolLine(l, isGo, line[groupEnd-at:], groupEnd, false, state, toks, groupEnd, scanGroup, syms)
			}
			at = lineEnd + 1
			continue
		}
		syms, toks, state, groupEnd = scanSymbolLine(l, isGo, line, at, true, state, toks, groupEnd, scanGroup, syms)
		at = lineEnd + 1
	}
	return syms
}

func symbolsSnapshot(l *editor.Language, snap editor.Snapshot) []symbol {
	if l == nil || l.Tokenizer == nil || snap.Len() == 0 {
		return nil
	}
	isGo := l.Name == "Go"
	var syms []symbol
	var toks []editor.Token
	var state uint64
	var goScratch []byte
	scanGroup := func(open int, constants bool) ([]symbol, int) {
		return goGroupSymbolsSnapshot(snap, open, constants, &goScratch)
	}
	var lineBuf []byte
	n := snap.Len()
	pos := 0
	groupEnd := 0
	for pos < n {
		lineStart := pos
		nextPos := n
		allowHeading := true
		if pos == groupEnd && pos > 0 && snapshotByteAt(snap, pos-1) != '\n' {
			allowHeading = false
		}
		processLine := func(line string, at int) bool {
			lineEnd := at + len(line)
			syms, toks, state, groupEnd = scanSymbolLine(l, isGo, line, at, allowHeading, state, toks, groupEnd, scanGroup, syms)
			allowHeading = true
			if groupEnd > lineEnd {
				state = 0
				if groupEnd >= n {
					nextPos = n
					return false
				}
				ln := snap.LineOf(groupEnd)
				ls, le := snap.LineStart(ln), snap.LineEnd(ln)
				if le == groupEnd || le-ls > maxTokenizeLine {
					nextPos = le + 1
				} else {
					nextPos = groupEnd
				}
				return false
			}
			return true
		}
		lineBuf = lineBuf[:0]
		jumped := false
		curOff := pos
		snap.Chunks(pos, n, func(chunk string) bool {
			for i := 0; i < len(chunk); {
				nl := strings.IndexByte(chunk[i:], '\n')
				if nl < 0 {
					rem := chunk[i:]
					if len(lineBuf)+len(rem) > maxTokenizeLine || (len(lineBuf) == 0 && curOff == lineStart && len(rem) >= 512) {
						le := snap.LineEnd(snap.LineOf(lineStart))
						if le-lineStart > maxTokenizeLine {
							nextPos = le + 1
							jumped = true
							return false
						}
					}
					lineBuf = append(lineBuf, rem...)
					curOff += len(rem)
					return true
				}
				seg := chunk[i : i+nl]
				var line string
				if len(lineBuf) == 0 {
					line = seg
				} else {
					if len(lineBuf)+len(seg) <= maxTokenizeLine {
						lineBuf = append(lineBuf, seg...)
						line = string(lineBuf)
					} else {
						lineBuf = lineBuf[:0]
						curOff += nl + 1
						lineStart = curOff
						i += nl + 1
						allowHeading = true
						continue
					}
					lineBuf = lineBuf[:0]
				}
				if !processLine(line, lineStart) {
					jumped = true
					return false
				}
				curOff += nl + 1
				lineStart = curOff
				i += nl + 1
			}
			return true
		})
		if jumped {
			pos = nextPos
			continue
		}
		if len(lineBuf) > 0 && len(lineBuf) <= maxTokenizeLine {
			processLine(string(lineBuf), lineStart)
		}
		break
	}
	return syms
}

func goGroupSymbolsSnapshot(snap editor.Snapshot, open int, constants bool, scratch *[]byte) ([]symbol, int) {
	rem := snap.Len() - open
	if rem <= 0 {
		return nil, open
	}
	win := min(rem, 4096)
	for {
		if cap(*scratch) < win {
			*scratch = make([]byte, win)
		}
		buf := snapshotCopy((*scratch)[:win], snap, open, open+win)
		syms, end, closed := goGroupSymbols(buf, open, constants)
		if closed || win >= rem {
			return syms, end
		}
		win = min(rem, win*4)
	}
}

// The Go scanner inserts semicolons, so a continued expression cannot start a declaration.
func goGroupSymbols(src []byte, offset int, constants bool) ([]symbol, int, bool) {
	var scan scanner.Scanner
	file := token.NewFileSet().AddFile("", -1, len(src))
	scan.Init(file, src, func(token.Position, string) {}, 0)
	scan.Scan()
	parens, nested := 0, 0
	expectName, afterName := true, false
	var out []symbol
	for {
		pos, t, word := scan.Scan()
		at := offset + file.Offset(pos)
		switch t {
		case token.EOF:
			return out, at, false
		case token.RPAREN:
			if parens == 0 {
				return out, at + 1, true
			}
			parens--
		case token.LPAREN:
			parens++
		case token.RBRACE, token.RBRACK:
			nested = max(0, nested-1)
		case token.LBRACE, token.LBRACK:
			nested++
		case token.IDENT:
			if parens == 0 && nested == 0 && expectName {
				if word != "_" {
					out = append(out, symbol{strings.Clone(word), at, 0})
				}
				expectName, afterName = false, constants
				continue
			}
		case token.SEMICOLON, token.COMMA:
			if parens == 0 && nested == 0 && (t == token.SEMICOLON || afterName) {
				expectName, afterName = true, false
				continue
			}
		}
		expectName, afterName = false, false
	}
}

// heading is the symbol of line when it is a Markdown heading of #s.
// Setext headings are left out: their underline also ends a front matter.
func heading(line string, toks []editor.Token) (symbol, bool) {
	t := strings.TrimLeft(line, " ")
	if len(toks) == 0 || toks[0].Kind != editor.TokenHeading || !strings.HasPrefix(t, "#") {
		return symbol{}, false
	}
	level := len(t) - len(strings.TrimLeft(t, "#"))
	rest := strings.TrimLeft(t[level:], " \t")
	text := strings.TrimRight(rest, " \t")
	if s := strings.TrimRight(text, "#"); s == "" || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\t") {
		text = strings.TrimRight(s, " \t")
	}
	if text == "" {
		return symbol{}, false
	}
	return symbol{text, len(line) - len(rest), level}, true
}

// definedAfter is the name a definer ending at i in line defines, and
// where it is in line: past a Go method's receiver, and the last of a
// path, as Lua's function M.f or Ruby's def self.f.
func definedAfter(line string, i int, chars string) (string, int) {
	i = skipSpace(line, i)
	if strings.HasPrefix(line[i:], "(") {
		j := strings.IndexByte(line[i:], ')')
		if j < 0 {
			return "", 0
		}
		i = skipSpace(line, i+j+1)
	}
	name, at := "", 0
	for {
		e := wordEnd(line, i, chars)
		if e == i {
			return name, at
		}
		name, at = line[i:e], i
		if e == len(line) || line[e] != '.' && line[e] != ':' {
			return name, at
		}
		i = e + 1
	}
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func isWordRune(r rune, chars string) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(chars, r)
}

func wordEnd(s string, i int, chars string) int {
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r, chars) {
			break
		}
		i += n
	}
	return i
}

type symCacheEntry struct {
	version uint64
	lang    *editor.Language
	syms    []symbol
}

func cachedSymbols(d *doc) []symbol {
	b := d.st.Buffer
	ver, lang := b.Version(), b.Language()
	if d.symbols.version != ver || d.symbols.lang != lang {
		d.symbols = symCacheEntry{version: ver, lang: lang, syms: symbolsSnapshot(lang, b.Snapshot())}
	}
	return d.symbols.syms
}

type definition struct {
	d  *doc
	at int
}

// gotoDefinition goes to the definition of the word at offset off of d,
// as Sublime Text's goto_definition does, but from the open tabs rather
// than an index: d's definitions, else those of the window's other tabs,
// listed when there are more than one.
func (a *app) gotoDefinition(d *doc, off int) {
	var chars string
	if l := d.st.Buffer.Language(); l != nil {
		chars = l.WordChars
	}
	snap := d.st.Buffer.Snapshot()
	tbl := makeASCIIWordTable(chars)
	start := snapshotWordLeft(snap, off, chars, &tbl)
	end := snapshotWordRight(snap, off, chars, &tbl)
	if start == end {
		return
	}
	name := snap.Slice(start, end)
	defs := definitionsIn(d, name)
	if len(defs) == 0 {
		for _, o := range a.allDocs() {
			if o != d && o.kind == textDoc {
				defs = append(defs, definitionsIn(o, name)...)
			}
		}
	}
	switch len(defs) {
	case 0:
		a.notify(locales.StatusNoDefinition(name))
	case 1:
		a.showDefinition(defs[0])
	default:
		items := make([]item, len(defs))
		for i, def := range defs {
			p := def.d.st.Buffer.Pos(def.at)
			items[i] = item{
				label:  strings.TrimSpace(def.d.st.Buffer.Line(p.Line)),
				detail: def.d.name() + ":" + strconv.Itoa(p.Line+1),
				pick:   func() { a.showDefinition(def) },
			}
		}
		a.openPanel(&panel{list: func(q string) []item { return ranked(items, byLabel(q)) }})
	}
}

func definitionsIn(d *doc, name string) []definition {
	var defs []definition
	for _, s := range cachedSymbols(d) {
		if s.name == name && s.level == 0 {
			defs = append(defs, definition{d, s.at})
		}
	}
	return defs
}

func (a *app) showDefinition(def definition) {
	a.show(def.d)
	def.d.st.GoTo(def.d.st.Buffer.Pos(def.at))
}
