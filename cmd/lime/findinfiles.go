package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/bits"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// The places of the Where field that are no path, as Sublime Text writes
// them.
const (
	openFolders = "<open folders>"
	openFiles   = "<open files>"
)

const maxResults = 10000

// maxResultLine is how much of a matched line the results show, for a
// minified file all on one line.
const maxResultLine = 500

type findInFiles struct {
	open                       bool
	query, where, replace      string
	caseSens, wholeWord, regex bool
	querySig, whereSig, repSig *ui.Signal[string]
	csSig, wwSig, rxSig        *ui.Signal[bool]
	focus                      bool
	input                      ui.Element
	tab                        *doc
	finding, replacing         job
}

func (f *findInFiles) ensureSignals() {
	if f.querySig == nil {
		f.querySig = ui.NewSignal(f.query)
		f.whereSig = ui.NewSignal(f.where)
		f.repSig = ui.NewSignal(f.replace)
		f.csSig = ui.NewSignal(f.caseSens)
		f.wwSig = ui.NewSignal(f.wholeWord)
		f.rxSig = ui.NewSignal(f.regex)
	}
}

func (f *findInFiles) syncToSignals() {
	f.ensureSignals()
	f.querySig.Set(f.query)
	f.whereSig.Set(f.where)
	f.repSig.Set(f.replace)
	f.csSig.Set(f.caseSens)
	f.wwSig.Set(f.wholeWord)
	f.rxSig.Set(f.regex)
}

type job struct{ cancel context.CancelFunc }

func (j *job) start() context.Context {
	j.stop()
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	return ctx
}

func (j *job) stop() {
	if j.cancel != nil {
		j.cancel()
		j.cancel = nil
	}
}

func (j *job) running() bool { return j.cancel != nil }

func (j *job) finish(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	j.stop()
	return true
}

func (a *app) showFindInFiles(where string) {
	f := &a.fif
	if !f.open {
		f.caseSens, f.wholeWord, f.regex = a.find.caseSens, a.find.wholeWord, a.find.regex
	}
	f.open, f.focus = true, true
	if d := a.current(); d != nil && d.kind == textDoc {
		if t := selectionQuery(d.st); t != "" {
			f.query = t
		}
	}
	if f.query == "" {
		f.query = a.find.query
	}
	switch {
	case where != "":
		f.where = where
	case f.where == "" && len(a.proj.folders) > 0:
		f.where = openFolders
	case f.where == "":
		f.where = openFiles
	}
	f.syncToSignals()
	a.touchFif()
}

func (a *app) closeFindInFiles() {
	a.fif.open = false
	a.fif.replacing.stop()
	a.touchFif()
	a.focusGroup(a.focus)
}

type matcher struct {
	re                *regexp.Regexp
	anchoredRe        *regexp.Regexp
	prefixPrefilter   *matcher
	containsPrefilter *matcher
	fullContext       bool
	lit               string
	lower, upper      string
	litRunes          []rune
	firstFolds        []string
	asciiLit          bool
	hasS, hasK        bool
	pairOff           int
	caseSens          bool
	wholeWord, regex  bool
}

func newMatcher(query string, regex, caseSens, wholeWord bool) (*matcher, error) {
	m := &matcher{wholeWord: wholeWord, regex: regex}
	if regex || strings.ContainsRune(query, utf8.RuneError) {
		expr := query
		if !regex {
			expr = regexp.QuoteMeta(expr)
		}
		if !caseSens {
			expr = "(?i)" + expr
		}
		expr = "(?m)" + expr
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		m.re = re
		parsed, err := syntax.Parse(expr, syntax.Perl)
		if err != nil {
			return m, nil
		}
		if lit, litCS, ok := fifExtractExactLiteral(parsed); ok {
			// Keep m.re for replacement expansion ($0, $1, ${name}).
			query = lit
			caseSens = litCS
		} else {
			m.fullContext = fifHasStartCtx(parsed)
			if !m.fullContext {
				if pre, preCS, ok := fifExtractPrefixLiteral(parsed); ok && len(pre) >= 2 {
					if anchored, err := regexp.Compile(`\A(?:` + expr + ")"); err == nil {
						if pf, err := newLiteralMatcher(pre, preCS); err == nil {
							m.anchoredRe = anchored
							m.prefixPrefilter = pf
						}
					}
				}
			}
			if m.prefixPrefilter == nil {
				if req, reqCS, ok := fifExtractRequiredLiteral(parsed); ok && len(req) >= 2 {
					if pf, err := newLiteralMatcher(req, reqCS); err == nil {
						m.containsPrefilter = pf
					}
				}
			}
			return m, nil
		}
	}
	initLiteralMatcher(m, query, caseSens)
	return m, nil
}

func newLiteralMatcher(query string, caseSens bool) (*matcher, error) {
	m := &matcher{}
	initLiteralMatcher(m, query, caseSens)
	return m, nil
}

func initLiteralMatcher(m *matcher, query string, caseSens bool) {
	m.lit, m.caseSens = query, caseSens
	if !caseSens && query != "" {
		m.asciiLit = ascii(query)
		if m.asciiLit {
			lb, ub := make([]byte, len(query)), make([]byte, len(query))
			for i := range len(query) {
				c := query[i]
				switch {
				case c >= 'A' && c <= 'Z':
					lb[i], ub[i] = c+'a'-'A', c
				case c >= 'a' && c <= 'z':
					lb[i], ub[i] = c, c-'a'+'A'
				default:
					lb[i], ub[i] = c, c
				}
				if lb[i] == 's' {
					m.hasS = true
				} else if lb[i] == 'k' {
					m.hasK = true
				}
			}
			m.lower, m.upper = string(lb), string(ub)
			if len(query) >= 2 {
				m.pairOff = fifBestPair(m.lower)
			}
		}
		m.litRunes = []rune(query)
		m.firstFolds = fifRuneFolds(m.litRunes[0])
	}
}

func fifLiteralHasCasedRune(runes []rune) bool {
	for _, r := range runes {
		if unicode.SimpleFold(r) != r {
			return true
		}
	}
	return false
}

// fifExtractExactLiteral unwraps trivial OpCapture/OpConcat/OpEmptyMatch nodes
// to recover a pure literal with uniform case sensitivity (excluding RuneError,
// which in RE2 also matches invalid UTF-8 bytes).
func fifExtractExactLiteral(re *syntax.Regexp) (string, bool, bool) {
	var runes []rune
	hasCased := false
	foldCase := false
	var walk func(n *syntax.Regexp) bool
	walk = func(n *syntax.Regexp) bool {
		switch n.Op {
		case syntax.OpEmptyMatch:
			return true
		case syntax.OpCapture:
			return len(n.Sub) == 1 && walk(n.Sub[0])
		case syntax.OpConcat:
			for _, sub := range n.Sub {
				if !walk(sub) {
					return false
				}
			}
			return true
		case syntax.OpLiteral:
			for _, r := range n.Rune {
				if r == utf8.RuneError {
					return false
				}
			}
			fc := n.Flags&syntax.FoldCase != 0
			if fifLiteralHasCasedRune(n.Rune) {
				if hasCased && foldCase != fc {
					return false
				}
				hasCased = true
				foldCase = fc
			}
			runes = append(runes, n.Rune...)
			return true
		default:
			return false
		}
	}
	if !walk(re) || len(runes) == 0 {
		return "", false, false
	}
	return string(runes), !foldCase, true
}

// fifExtractPrefixLiteral extracts a mandatory leading literal with uniform
// case sensitivity from re (unwrapping captures/concats).
func fifExtractPrefixLiteral(re *syntax.Regexp) (string, bool, bool) {
	var runes []rune
	hasCased := false
	foldCase := false
	var walk func(n *syntax.Regexp) bool // returns true to continue consuming prefix
	walk = func(n *syntax.Regexp) bool {
		switch n.Op {
		case syntax.OpEmptyMatch:
			return true
		case syntax.OpCapture:
			return len(n.Sub) == 1 && walk(n.Sub[0])
		case syntax.OpConcat:
			for _, sub := range n.Sub {
				if !walk(sub) {
					return false
				}
			}
			return true
		case syntax.OpLiteral:
			for _, r := range n.Rune {
				if r == utf8.RuneError {
					return false
				}
			}
			fc := n.Flags&syntax.FoldCase != 0
			if fifLiteralHasCasedRune(n.Rune) {
				if hasCased && foldCase != fc {
					return false
				}
				hasCased = true
				foldCase = fc
			}
			runes = append(runes, n.Rune...)
			return true
		default:
			return false
		}
	}
	walk(re)
	if len(runes) < 2 {
		return "", false, false
	}
	return string(runes), !foldCase, true
}

// fifExtractRequiredLiteral extracts the longest mandatory literal substring
// with uniform case sensitivity from a top-level concat/capture sequence.
func fifExtractRequiredLiteral(re *syntax.Regexp) (string, bool, bool) {
	var best string
	var bestCS bool
	var cur []rune
	hasCased := false
	foldCase := false
	flush := func() {
		if len(cur) > 0 {
			s := string(cur)
			if len(s) > len(best) {
				best = s
				bestCS = !foldCase
			}
		}
		cur = cur[:0]
		hasCased = false
		foldCase = false
	}
	var walk func(n *syntax.Regexp)
	walk = func(n *syntax.Regexp) {
		switch n.Op {
		case syntax.OpEmptyMatch:
		case syntax.OpCapture:
			if len(n.Sub) == 1 {
				walk(n.Sub[0])
			} else {
				flush()
			}
		case syntax.OpConcat:
			for _, sub := range n.Sub {
				walk(sub)
			}
		case syntax.OpLiteral:
			for _, r := range n.Rune {
				if r == utf8.RuneError {
					flush()
					return
				}
			}
			fc := n.Flags&syntax.FoldCase != 0
			if fifLiteralHasCasedRune(n.Rune) {
				if hasCased && foldCase != fc {
					flush()
				}
				hasCased = true
				foldCase = fc
			}
			cur = append(cur, n.Rune...)
		default:
			flush()
		}
	}
	walk(re)
	flush()
	if len(best) < 2 {
		return "", false, false
	}
	return best, bestCS, true
}

func fifHasStartCtx(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpBeginText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	}
	for _, sub := range re.Sub {
		if fifHasStartCtx(sub) {
			return true
		}
	}
	return false
}

func fifRuneFolds(r rune) []string {
	if r >= 'A' && r <= 'Z' {
		r += 'a' - 'A'
	}
	var asciiFolds, otherFolds []string
	for f := r; ; {
		s := string(f)
		if len(s) == 1 {
			asciiFolds = append(asciiFolds, s)
		} else {
			otherFolds = append(otherFolds, s)
		}
		f = unicode.SimpleFold(f)
		if f == r {
			break
		}
	}
	return append(asciiFolds, otherFolds...)
}

func fifEqualFoldRune(a, b rune) bool {
	if a == b {
		return true
	}
	if b < a {
		a, b = b, a
	}
	if b < utf8.RuneSelf {
		return 'A' <= a && a <= 'Z' && b == a+'a'-'A'
	}
	r := unicode.SimpleFold(a)
	for r != a && r < b {
		r = unicode.SimpleFold(r)
	}
	return r == b
}

func fifMatchFold(text string, pos int, runes []rune) (int, bool) {
	for _, want := range runes {
		if pos >= len(text) {
			return 0, false
		}
		got, w := utf8.DecodeRuneInString(text[pos:])
		if !fifEqualFoldRune(got, want) {
			return 0, false
		}
		pos += w
	}
	return pos, true
}

// replace replaces the matches in b with with, as one step of undo, and
// tells how many. A regular expression's replacement expands $1 and
// ${name}, as the find panel's does.
func (m *matcher) replace(b *editor.Buffer, with string) int {
	text := b.String()
	var edits []editor.Edit
	if !m.regex {
		for _, sub := range m.find(text, math.MaxInt) {
			edits = append(edits, editor.Edit{Start: sub[0], End: sub[1], Text: with})
		}
	} else {
		for _, sub := range m.re.FindAllStringSubmatchIndex(text, -1) {
			if sub[0] == sub[1] || m.wholeWord && !wholeWordAt(text, sub[0], sub[1]) {
				continue
			}
			r := string(m.re.ExpandString(nil, with, text, sub))
			edits = append(edits, editor.Edit{Start: sub[0], End: sub[1], Text: r})
		}
	}
	if len(edits) > 0 {
		b.Edit(edits...)
	}
	return len(edits)
}

type lineHit struct {
	line      int
	text      string
	truncated bool
	spans     [][2]int
}

func (m *matcher) find(text string, limit int) [][]int {
	if limit <= 0 {
		return nil
	}
	if m.re != nil && m.lit == "" {
		return m.findRegex(text, limit)
	}
	if m.caseSens {
		return m.findLiteral(text, limit)
	}
	return m.findLiteralFold(text, limit)
}

func (m *matcher) findLiteral(text string, limit int) [][]int {
	if m.lit == "" {
		return nil
	}
	var kept [][]int
	n := len(m.lit)
	for pos := 0; pos+n <= len(text) && len(kept) < limit; {
		i := strings.Index(text[pos:], m.lit)
		if i < 0 {
			break
		}
		a := pos + i
		b := a + n
		if !m.wholeWord || wholeWordAt(text, a, b) {
			kept = append(kept, []int{a, b})
		}
		pos = b
	}
	return kept
}

func advanceByteCursor(text string, pos int, cur *int, b byte) {
	if *cur == -2 || *cur >= pos {
		return
	}
	if i := strings.IndexByte(text[pos:], b); i >= 0 {
		*cur = pos + i
	} else {
		*cur = -2
	}
}

func advanceStringCursor(text string, pos int, cur *int, sub string) {
	if *cur == -2 || *cur >= pos {
		return
	}
	if i := strings.Index(text[pos:], sub); i >= 0 {
		*cur = pos + i
	} else {
		*cur = -2
	}
}

const (
	swarLo = 0x0101010101010101
	swarHi = 0x8080808080808080
	swarLC = 0x2020202020202020
)

func fifByteRarity(b byte) int {
	switch b {
	case ' ', '\n', '\t', '\r':
		return 0
	case 'e', 't', 'a', 'o', 'i', 'n', 's', 'r':
		return 1
	case 'h', 'l', 'd', 'c':
		return 2
	case 'u', 'm', 'f', 'p', 'g', 'w', 'y', 'b', '_':
		return 3
	case 'v', 'k', 'x', 'j', 'q', 'z':
		return 5
	default:
		return 4
	}
}

func fifBestPair(lower string) int {
	bestOff, bestScore := 0, -1
	for i := range len(lower) - 1 {
		b0, b1 := lower[i], lower[i+1]
		score := fifByteRarity(b0) + fifByteRarity(b1)
		if b0 != b1 {
			// Distinct bytes prevent a uniform run (e.g. "XXXX...") from matching every position.
			score += 100
		}
		if score > bestScore {
			bestOff, bestScore = i, score
		}
	}
	return bestOff
}

// In Unicode SimpleFold, only U+017F ('ſ') and U+212A ('K') fold to ASCII
// ('s' and 'k'), so an ASCII literal has fixed byte length unless those appear.
func (m *matcher) hasSpecialFold(text string) bool {
	return m.hasS && strings.Contains(text, "\u017f") || m.hasK && strings.Contains(text, "\u212a")
}

func swarBytePattern(b byte) (uint64, uint64) {
	var cm uint64
	if b >= 'a' && b <= 'z' {
		// For b in 'a'..'z', (c | 0x20) == b holds iff c is b or its uppercase ASCII twin.
		cm = swarLC
	}
	return cm, uint64(b) * swarLo
}

func loadU64LE(s string) uint64 {
	_ = s[7]
	return uint64(s[0]) |
		uint64(s[1])<<8 |
		uint64(s[2])<<16 |
		uint64(s[3])<<24 |
		uint64(s[4])<<32 |
		uint64(s[5])<<40 |
		uint64(s[6])<<48 |
		uint64(s[7])<<56
}

// Kept as a leaf function so the register allocator holds all masks in registers
// across the 32-byte SWAR loop without stack spills.
func scanASCIIPair32(s string, prevZ1, cm1, pat1, cm2, pat2 uint64) (int, uint64) {
	n := len(s)
	i := 0
	for ; i+32 <= n; i += 32 {
		c := s[i : i+32]

		w0 := loadU64LE(c[0:8])
		x1 := (w0 | cm1) ^ pat1
		z1 := (x1 - swarLo) &^ x1
		x2 := (w0 | cm2) ^ pat2
		z2 := (x2 - swarLo) &^ x2
		b0 := ((z1 << 8) | (prevZ1 >> 56)) & z2
		prevZ1 = z1

		w1 := loadU64LE(c[8:16])
		x1 = (w1 | cm1) ^ pat1
		z1 = (x1 - swarLo) &^ x1
		x2 = (w1 | cm2) ^ pat2
		z2 = (x2 - swarLo) &^ x2
		b1 := ((z1 << 8) | (prevZ1 >> 56)) & z2
		prevZ1 = z1

		w2 := loadU64LE(c[16:24])
		x1 = (w2 | cm1) ^ pat1
		z1 = (x1 - swarLo) &^ x1
		x2 = (w2 | cm2) ^ pat2
		z2 = (x2 - swarLo) &^ x2
		b2 := ((z1 << 8) | (prevZ1 >> 56)) & z2
		prevZ1 = z1

		w3 := loadU64LE(c[24:32])
		x1 = (w3 | cm1) ^ pat1
		z1 = (x1 - swarLo) &^ x1
		x2 = (w3 | cm2) ^ pat2
		z2 = (x2 - swarLo) &^ x2
		b3 := ((z1 << 8) | (prevZ1 >> 56)) & z2
		prevZ1 = z1

		if ((b0 | b1 | b2 | b3) & swarHi) != 0 {
			if hit := b0 & swarHi; hit != 0 {
				return i, hit
			}
			if hit := b1 & swarHi; hit != 0 {
				return i + 8, hit
			}
			if hit := b2 & swarHi; hit != 0 {
				return i + 16, hit
			}
			return i + 24, b3 & swarHi
		}
	}
	return i, 0
}

func (m *matcher) asciiMatchAt(text string, a int) bool {
	for k := range len(m.lower) {
		c := text[a+k]
		if c != m.lower[k] && c != m.upper[k] {
			return false
		}
	}
	return true
}

func (m *matcher) findASCIIFold(text string, limit int) [][]int {
	n := len(m.lit)
	if len(text) < n {
		return nil
	}
	off := m.pairOff
	cm1, pat1 := swarBytePattern(m.lower[off])
	cm2, pat2 := swarBytePattern(m.lower[off+1])
	lo0, hi0 := m.lower[off], m.upper[off]
	maxStart := len(text) - n
	s := text[off : maxStart+off+2]
	var kept [][]int
	for pos := 0; pos <= maxStart && len(kept) < limit; {
		var prevZ1 uint64
		if c := s[pos]; c == lo0 || c == hi0 {
			prevZ1 = 1 << 63
		}
		di, both := scanASCIIPair32(s[pos+1:], prevZ1, cm1, pat1, cm2, pat2)
		if both != 0 {
			base := pos + 1 + di
			pos = base + 7
			for both != 0 {
				k := bits.TrailingZeros64(both) >> 3
				a := base + k - 1
				if m.asciiMatchAt(text, a) {
					if !m.wholeWord || wholeWordAt(text, a, a+n) {
						kept = append(kept, []int{a, a + n})
					}
					pos = a + n
					break
				}
				both &= both - 1
			}
			continue
		}
		for a := pos + di; a <= maxStart && len(kept) < limit; a++ {
			if m.asciiMatchAt(text, a) {
				if !m.wholeWord || wholeWordAt(text, a, a+n) {
					kept = append(kept, []int{a, a + n})
				}
				a += n - 1
			}
		}
		break
	}
	return kept
}

func (m *matcher) findLiteralFold(text string, limit int) [][]int {
	if m.lit == "" {
		return nil
	}
	if m.asciiLit && len(m.lit) >= 2 && !m.hasSpecialFold(text) {
		return m.findASCIIFold(text, limit)
	}
	var kept [][]int
	n := len(m.lit)

	// Fast O(N) monotonic-cursor SIMD scan for ASCII and multi-byte first runes.
	var mode int // 1: 1-byte, 2: 2-byte, 3: 2-byte + multi-byte fold (s/k), 0: general string cursors
	var c0, c1 byte
	var s2 string
	if len(m.firstFolds) == 1 && len(m.firstFolds[0]) == 1 {
		mode, c0 = 1, m.firstFolds[0][0]
	} else if len(m.firstFolds) == 2 && len(m.firstFolds[0]) == 1 && len(m.firstFolds[1]) == 1 {
		mode, c0, c1 = 2, m.firstFolds[0][0], m.firstFolds[1][0]
	} else if len(m.firstFolds) == 3 && len(m.firstFolds[0]) == 1 && len(m.firstFolds[1]) == 1 {
		mode, c0, c1, s2 = 3, m.firstFolds[0][0], m.firstFolds[1][0], m.firstFolds[2]
	}
	n0, n1, n2 := -1, -1, -1
	var strCursorBuf [8]int
	var sc []int
	if mode == 0 && len(m.firstFolds) > 1 {
		if len(m.firstFolds) <= len(strCursorBuf) {
			sc = strCursorBuf[:len(m.firstFolds)]
		} else {
			sc = make([]int, len(m.firstFolds))
		}
		for i := range sc {
			sc[i] = -1
		}
	}

	for pos := 0; pos < len(text) && len(kept) < limit; {
		var a, firstW int
		switch mode {
		case 1:
			i := strings.IndexByte(text[pos:], c0)
			if i < 0 {
				return kept
			}
			a, firstW = pos+i, 1
		case 2:
			if c := text[pos]; c == c0 || c == c1 {
				a = pos
			} else {
				advanceByteCursor(text, pos+1, &n0, c0)
				advanceByteCursor(text, pos+1, &n1, c1)
				switch {
				case n0 == -2 && n1 == -2:
					return kept
				case n0 == -2:
					a = n1
				case n1 == -2 || n0 < n1:
					a = n0
				default:
					a = n1
				}
			}
			firstW = 1
		case 3:
			if c := text[pos]; c == c0 || c == c1 {
				a, firstW = pos, 1
			} else {
				advanceByteCursor(text, pos, &n0, c0)
				advanceByteCursor(text, pos, &n1, c1)
				advanceStringCursor(text, pos, &n2, s2)
				a = -1
				if n0 >= 0 {
					a = n0
				}
				if n1 >= 0 && (a < 0 || n1 < a) {
					a = n1
				}
				if n2 >= 0 && (a < 0 || n2 < a) {
					a = n2
				}
				if a < 0 {
					return kept
				}
				if a == n2 {
					firstW = len(s2)
				} else {
					firstW = 1
				}
			}
		default:
			if len(m.firstFolds) == 1 {
				i := strings.Index(text[pos:], m.firstFolds[0])
				if i < 0 {
					return kept
				}
				a, firstW = pos+i, len(m.firstFolds[0])
			} else {
				bestIdx := -1
				a = -1
				for j, f := range m.firstFolds {
					advanceStringCursor(text, pos, &sc[j], f)
					if sc[j] >= 0 && (a < 0 || sc[j] < a) {
						a = sc[j]
						bestIdx = j
					}
				}
				if bestIdx < 0 {
					return kept
				}
				firstW = len(m.firstFolds[bestIdx])
			}
		}

		var b int
		var ok bool
		if m.asciiLit && firstW == 1 {
			if a+n <= len(text) {
				matched := true
				nonASCII := false
				for k := 1; k < n; k++ {
					c := text[a+k]
					if c != m.lower[k] && c != m.upper[k] {
						if c >= utf8.RuneSelf {
							nonASCII = true
						}
						matched = false
						break
					}
				}
				if matched {
					b, ok = a+n, true
				} else if nonASCII {
					b, ok = fifMatchFold(text, a+firstW, m.litRunes[1:])
				}
			}
		} else {
			b, ok = fifMatchFold(text, a+firstW, m.litRunes[1:])
		}
		if !ok {
			pos = a + firstW
			continue
		}
		if !m.wholeWord || wholeWordAt(text, a, b) {
			kept = append(kept, []int{a, b})
		}
		pos = b
	}
	return kept
}

func (m *matcher) findRegex(text string, limit int) [][]int {
	if m.containsPrefilter != nil && len(m.containsPrefilter.find(text, 1)) == 0 {
		return nil
	}
	var kept [][]int
	if m.prefixPrefilter != nil && m.anchoredRe != nil {
		for pos := 0; pos < len(text) && len(kept) < limit; {
			hit := m.prefixPrefilter.find(text[pos:], 1)
			if len(hit) == 0 {
				break
			}
			a := pos + hit[0][0]
			loc := m.anchoredRe.FindStringIndex(text[a:])
			if loc != nil && loc[1] > 0 {
				b := a + loc[1]
				if !m.wholeWord || wholeWordAt(text, a, b) {
					kept = append(kept, []int{a, b})
				}
				pos = b
				continue
			}
			_, w := utf8.DecodeRuneInString(text[a:])
			pos = a + max(w, 1)
		}
		return kept
	}
	if m.fullContext {
		for n := limit; ; n = min(len(text)+1, n*2) {
			all := m.re.FindAllStringIndex(text, n)
			kept = kept[:0]
			for _, loc := range all {
				if loc[0] != loc[1] && (!m.wholeWord || wholeWordAt(text, loc[0], loc[1])) {
					kept = append(kept, loc)
					if len(kept) == limit {
						return kept
					}
				}
			}
			if len(all) < n || n >= len(text)+1 {
				return kept
			}
		}
	}
	for pos := 0; pos <= len(text) && len(kept) < limit; {
		loc := m.re.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		a, b := pos+loc[0], pos+loc[1]
		if a == b {
			if a >= len(text) {
				break
			}
			_, w := utf8.DecodeRuneInString(text[a:])
			pos = a + w
			continue
		}
		if !m.wholeWord || wholeWordAt(text, a, b) {
			kept = append(kept, []int{a, b})
		}
		pos = b
	}
	return kept
}

func (m *matcher) count(text string, limit int) int {
	if limit <= 0 {
		return 0
	}
	if m.re == nil || m.lit != "" {
		if m.caseSens {
			if m.lit == "" {
				return 0
			}
			count, n := 0, len(m.lit)
			for pos := 0; pos+n <= len(text) && count < limit; {
				i := strings.Index(text[pos:], m.lit)
				if i < 0 {
					break
				}
				a := pos + i
				b := a + n
				if !m.wholeWord || wholeWordAt(text, a, b) {
					count++
				}
				pos = b
			}
			return count
		}
		if m.asciiLit && len(m.lit) >= 2 && !m.hasSpecialFold(text) {
			return m.countASCIIFold(text, limit)
		}
	}
	return len(m.find(text, limit))
}

func (m *matcher) countASCIIFold(text string, limit int) int {
	n := len(m.lit)
	if len(text) < n {
		return 0
	}
	off := m.pairOff
	cm1, pat1 := swarBytePattern(m.lower[off])
	cm2, pat2 := swarBytePattern(m.lower[off+1])
	lo0, hi0 := m.lower[off], m.upper[off]
	maxStart := len(text) - n
	s := text[off : maxStart+off+2]
	count := 0
	for pos := 0; pos <= maxStart && count < limit; {
		var prevZ1 uint64
		if c := s[pos]; c == lo0 || c == hi0 {
			prevZ1 = 1 << 63
		}
		di, both := scanASCIIPair32(s[pos+1:], prevZ1, cm1, pat1, cm2, pat2)
		if both != 0 {
			base := pos + 1 + di
			pos = base + 7
			for both != 0 {
				k := bits.TrailingZeros64(both) >> 3
				a := base + k - 1
				if m.asciiMatchAt(text, a) {
					if !m.wholeWord || wholeWordAt(text, a, a+n) {
						count++
					}
					pos = a + n
					break
				}
				both &= both - 1
			}
			continue
		}
		for a := pos + di; a <= maxStart && count < limit; a++ {
			if m.asciiMatchAt(text, a) {
				if !m.wholeWord || wholeWordAt(text, a, a+n) {
					count++
				}
				a += n - 1
			}
		}
		break
	}
	return count
}

func (m *matcher) lines(text string, limit int) ([]lineHit, int) {
	var hits []lineHit
	found := m.find(text, limit)
	line, start, end, at := 0, 0, -1, 0
	for _, sub := range found {
		a, b := sub[0], sub[1]
		if a > end {
			for i := strings.IndexByte(text[at:a], '\n'); i >= 0; i = strings.IndexByte(text[at:a], '\n') {
				line, at = line+1, at+i+1
				start = at
			}
			at, end = a, len(text)
			if i := strings.IndexByte(text[a:], '\n'); i >= 0 {
				end = a + i
			}
			lineText := text[start:end]
			truncated := false
			if len(lineText) > maxResultLine {
				cut := maxResultLine
				for cut > 0 && !utf8.RuneStart(lineText[cut]) {
					cut--
				}
				lineText = lineText[:cut]
				truncated = true
			}
			// Always clone truncated line text so workers can reuse read buffers
			// without pinning multi-MB searched files in memory.
			lineText = strings.Clone(lineText)
			hits = append(hits, lineHit{line: line, text: lineText, truncated: truncated})
		}
		h := &hits[len(hits)-1]
		h.spans = append(h.spans, [2]int{a - start, min(b, end) - start})
	}
	return hits, len(found)
}

func wholeWordAt(text string, a, b int) bool {
	if r, _ := utf8.DecodeLastRuneInString(text[:a]); a > 0 && isWordRune(r, "") {
		return false
	}
	if r, _ := utf8.DecodeRuneInString(text[b:]); b < len(text) && isWordRune(r, "") {
		return false
	}
	return true
}

type scope struct {
	paths, folders       []string
	include, exclude     []string
	folderExcl, fileExcl []string
}

func parseWhere(where string, folders []string) scope {
	sc := scope{folders: slices.Clone(folders)}
	placed := false
	for p := range strings.SplitSeq(where, ",") {
		switch p = strings.TrimSpace(p); {
		case p == "":
		case p == openFolders:
			sc.paths, placed = append(sc.paths, folders...), true
		case p == openFiles:
			sc.paths, placed = append(sc.paths, p), true
		case filepath.IsAbs(p):
			sc.paths, placed = append(sc.paths, filepath.Clean(p)), true
		case strings.HasPrefix(p, "-"):
			sc.exclude = append(sc.exclude, strings.TrimSuffix(filepath.ToSlash(p[1:]), "/"))
		default:
			sc.include = append(sc.include, filepath.ToSlash(p))
		}
	}
	switch {
	case placed:
	case len(folders) > 0:
		sc.paths = slices.Clone(folders)
	default:
		sc.paths = []string{openFiles}
	}
	return sc
}

func fifMatchWhere(name, rel string, patterns []string) bool {
	for _, pat := range patterns {
		if strings.Contains(pat, "/") {
			if rel != "" && fifMatchGlob(pat, rel) {
				return true
			}
			continue
		}
		if fifMatchSegment(pat, name) {
			return true
		}
	}
	return false
}

func (sc *scope) wants(name, rel string) bool {
	return !fifMatchWhere(name, rel, sc.exclude) && (len(sc.include) == 0 || fifMatchWhere(name, rel, sc.include))
}

func (sc *scope) wantsOpen(s source) bool {
	rel := filepath.Base(s.name)
	relative := func(file string, roots []string, resolve bool) string {
		if file == "" {
			return ""
		}
		var root string
		for _, dir := range roots {
			if dir == openFiles {
				continue
			}
			if resolve {
				dir = realPath(dir)
			}
			if len(dir) > len(root) && file != dir && fifIsUnder(file, dir) {
				root = dir
			}
		}
		if root == "" {
			return ""
		}
		return filepath.ToSlash(strings.TrimPrefix(file[len(root):], string(filepath.Separator)))
	}
	var r string
	canonical := realPath(s.path)
	for _, roots := range [][]string{sc.paths, sc.folders} {
		r = relative(s.path, roots, false)
		resolved := relative(canonical, roots, true)
		if r == "" || resolved != "" && strings.Count(resolved, "/") < strings.Count(r, "/") {
			r = resolved
		}
		if r != "" {
			break
		}
	}
	if r != "" {
		rel = r
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if fifMatchWhere(path.Base(dir), dir, sc.exclude) {
				return false
			}
		}
	}
	return sc.wants(filepath.Base(s.name), rel)
}

type source struct {
	name, path string
	d          *doc
	text       editor.Snapshot
}

type fileHits struct {
	src   source
	lines []lineHit
}

type found struct {
	files    []fileHits
	searched int
	matches  int
}

type fifTask struct {
	seq int
	src source
}

type fifResult struct {
	seq     int
	src     source
	ok      bool
	lines   []lineHit
	matches int
}

func fifTrimHits(lines []lineHit, rem int) []lineHit {
	var out []lineHit
	for _, l := range lines {
		if rem <= 0 {
			break
		}
		if len(l.spans) <= rem {
			out = append(out, l)
			rem -= len(l.spans)
		} else {
			l.spans = l.spans[:rem]
			out = append(out, l)
			break
		}
	}
	return out
}

type fifIgnoreRule struct {
	pattern  string
	negate   bool
	dirOnly  bool
	anchored bool
}

type fifIgnoreLayer struct {
	dir      string
	rules    []fifIgnoreRule
	compiled *compiledFifIgnoreLayer
}

type compiledFifIgnoreLayer struct {
	hasNegate        bool
	hasAnchored      bool
	exactAny         map[string]ignoreRuleRef
	exactDir         map[string]ignoreRuleRef
	extAny           map[string]ignoreRuleRef
	extDir           map[string]ignoreRuleRef
	suffixByExt      map[string][]ignoreSuffixRule
	suffixPlain      []ignoreSuffixRule
	prefixPlain      []ignorePrefixRule
	simpleGlobs      []ignoreGlobRule
	anchoredExactAny map[string]ignoreRuleRef
	anchoredExactDir map[string]ignoreRuleRef
	anchoredGlobs    []ignoreGlobRule
}

func compileFifIgnoreLayer(rules []fifIgnoreRule) *compiledFifIgnoreLayer {
	cl := &compiledFifIgnoreLayer{}
	for idx, r := range rules {
		if r.negate {
			cl.hasNegate = true
		}
		ref := ignoreRuleRef{idx: idx, negate: r.negate}
		pat := r.pattern
		if !r.anchored {
			if !hasGlobMeta(pat) {
				if r.dirOnly {
					if cl.exactDir == nil {
						cl.exactDir = make(map[string]ignoreRuleRef)
					}
					cl.exactDir[pat] = ref
				} else {
					if cl.exactAny == nil {
						cl.exactAny = make(map[string]ignoreRuleRef)
					}
					cl.exactAny[pat] = ref
				}
				continue
			}
			if strings.HasPrefix(pat, "*") && !hasGlobMeta(pat[1:]) {
				suf := pat[1:]
				if len(suf) >= 2 && suf[0] == '.' && strings.IndexByte(suf[1:], '.') < 0 {
					if r.dirOnly {
						if cl.extDir == nil {
							cl.extDir = make(map[string]ignoreRuleRef)
						}
						cl.extDir[suf] = ref
					} else {
						if cl.extAny == nil {
							cl.extAny = make(map[string]ignoreRuleRef)
						}
						cl.extAny[suf] = ref
					}
					continue
				}
				sr := ignoreSuffixRule{idx: idx, negate: r.negate, dirOnly: r.dirOnly, suffix: suf}
				if dot := strings.LastIndexByte(suf, '.'); dot >= 0 && dot+1 < len(suf) {
					ext := suf[dot:]
					if cl.suffixByExt == nil {
						cl.suffixByExt = make(map[string][]ignoreSuffixRule)
					}
					cl.suffixByExt[ext] = append(cl.suffixByExt[ext], sr)
				} else {
					cl.suffixPlain = append(cl.suffixPlain, sr)
				}
				continue
			}
			if strings.HasSuffix(pat, "*") && !hasGlobMeta(pat[:len(pat)-1]) {
				cl.prefixPlain = append(cl.prefixPlain, ignorePrefixRule{
					idx: idx, negate: r.negate, dirOnly: r.dirOnly, prefix: pat[:len(pat)-1],
				})
				continue
			}
			cl.simpleGlobs = append(cl.simpleGlobs, ignoreGlobRule{
				idx: idx, negate: r.negate, dirOnly: r.dirOnly, pattern: pat,
			})
			continue
		}

		cl.hasAnchored = true
		if !hasGlobMeta(pat) {
			if r.dirOnly {
				if cl.anchoredExactDir == nil {
					cl.anchoredExactDir = make(map[string]ignoreRuleRef)
				}
				cl.anchoredExactDir[pat] = ref
			} else {
				if cl.anchoredExactAny == nil {
					cl.anchoredExactAny = make(map[string]ignoreRuleRef)
				}
				cl.anchoredExactAny[pat] = ref
			}
			continue
		}
		gr := ignoreGlobRule{
			idx: idx, negate: r.negate, dirOnly: r.dirOnly, pattern: pat,
			hasDoubleStar: strings.ContainsAny(pat, "/[") || strings.Contains(pat, "**"),
		}
		if gr.hasDoubleStar {
			gr.pSegs = fifSplitGlob(pat)
		}
		if !strings.ContainsAny(pat, "[\\") {
			segs := gr.pSegs
			if segs == nil {
				segs = strings.Split(pat, "/")
			}
			if len(segs) > 0 && segs[0] != "**" && !hasGlobMeta(segs[0]) {
				gr.firstLit = segs[0]
			}
			if last := segs[len(segs)-1]; last != "**" {
				if !hasGlobMeta(last) {
					gr.lastLit = last
				} else if strings.HasPrefix(last, "*.") && !hasGlobMeta(last[2:]) {
					gr.lastExt = last[1:]
				}
			}
			for k := 1; k < len(segs)-1; k++ {
				s := segs[k]
				if s == "" || s == "**" || hasGlobMeta(s) {
					continue
				}
				hasBefore := false
				for j := range k {
					if segs[j] != "**" {
						hasBefore = true
						break
					}
				}
				hasAfter := false
				for j := k + 1; j < len(segs); j++ {
					if segs[j] != "**" || (j == len(segs)-1 && len(segs) > 1) {
						hasAfter = true
						break
					}
				}
				sub := s
				if hasBefore {
					sub = "/" + sub
				}
				if hasAfter {
					sub = sub + "/"
				}
				if len(sub) > len(gr.mustSub) {
					gr.mustSub = sub
				}
			}
		}
		cl.anchoredGlobs = append(cl.anchoredGlobs, gr)
	}
	for k, list := range cl.suffixByExt {
		slices.Reverse(list)
		cl.suffixByExt[k] = list
	}
	slices.Reverse(cl.suffixPlain)
	slices.Reverse(cl.prefixPlain)
	slices.Reverse(cl.simpleGlobs)
	slices.Reverse(cl.anchoredGlobs)
	return cl
}

func (gr *ignoreGlobRule) matchAnchoredFif(rel, base string) bool {
	if gr.firstLit != "" && !hasPathSegmentPrefix(rel, gr.firstLit) {
		return false
	}
	if gr.lastLit != "" && base != gr.lastLit {
		return false
	}
	if gr.lastExt != "" && !strings.HasSuffix(base, gr.lastExt) {
		return false
	}
	if gr.mustSub != "" && !strings.Contains(rel, gr.mustSub) {
		return false
	}
	if gr.hasDoubleStar {
		return fifMatchSegmentsBuf(gr.pSegs, rel)
	}
	return fifMatchSegment(gr.pattern, rel)
}

func (cl *compiledFifIgnoreLayer) eval(rel, base string, isDir bool) (matched bool, ignored bool) {
	if !cl.hasNegate {
		if _, ok := cl.exactAny[base]; ok {
			return true, true
		}
		if isDir {
			if _, ok := cl.exactDir[base]; ok {
				return true, true
			}
		}
		if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
			ext := base[dot:]
			if _, ok := cl.extAny[ext]; ok {
				return true, true
			}
			if isDir {
				if _, ok := cl.extDir[ext]; ok {
					return true, true
				}
			}
			for _, sr := range cl.suffixByExt[ext] {
				if (!sr.dirOnly || isDir) && strings.HasSuffix(base, sr.suffix) {
					return true, true
				}
			}
		}
		for _, sr := range cl.suffixPlain {
			if (!sr.dirOnly || isDir) && strings.HasSuffix(base, sr.suffix) {
				return true, true
			}
		}
		for _, pr := range cl.prefixPlain {
			if (!pr.dirOnly || isDir) && strings.HasPrefix(base, pr.prefix) {
				return true, true
			}
		}
		for i := range cl.simpleGlobs {
			gr := &cl.simpleGlobs[i]
			if (!gr.dirOnly || isDir) && fifMatchSegment(gr.pattern, base) {
				return true, true
			}
		}
		if cl.hasAnchored {
			if _, ok := cl.anchoredExactAny[rel]; ok {
				return true, true
			}
			if isDir {
				if _, ok := cl.anchoredExactDir[rel]; ok {
					return true, true
				}
			}
			for i := range cl.anchoredGlobs {
				gr := &cl.anchoredGlobs[i]
				if (!gr.dirOnly || isDir) && gr.matchAnchoredFif(rel, base) {
					return true, true
				}
			}
		}
		return false, false
	}

	bestIdx := -1
	bestNegate := false
	consider := func(ref ignoreRuleRef) {
		if ref.idx > bestIdx {
			bestIdx = ref.idx
			bestNegate = ref.negate
		}
	}
	if ref, ok := cl.exactAny[base]; ok {
		consider(ref)
	}
	if isDir {
		if ref, ok := cl.exactDir[base]; ok {
			consider(ref)
		}
	}
	if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
		ext := base[dot:]
		if ref, ok := cl.extAny[ext]; ok {
			consider(ref)
		}
		if isDir {
			if ref, ok := cl.extDir[ext]; ok {
				consider(ref)
			}
		}
		for _, sr := range cl.suffixByExt[ext] {
			if sr.idx <= bestIdx {
				break
			}
			if (!sr.dirOnly || isDir) && strings.HasSuffix(base, sr.suffix) {
				bestIdx, bestNegate = sr.idx, sr.negate
				break
			}
		}
	}
	for _, sr := range cl.suffixPlain {
		if sr.idx <= bestIdx {
			break
		}
		if (!sr.dirOnly || isDir) && strings.HasSuffix(base, sr.suffix) {
			bestIdx, bestNegate = sr.idx, sr.negate
			break
		}
	}
	for _, pr := range cl.prefixPlain {
		if pr.idx <= bestIdx {
			break
		}
		if (!pr.dirOnly || isDir) && strings.HasPrefix(base, pr.prefix) {
			bestIdx, bestNegate = pr.idx, pr.negate
			break
		}
	}
	for i := range cl.simpleGlobs {
		gr := &cl.simpleGlobs[i]
		if gr.idx <= bestIdx {
			break
		}
		if (!gr.dirOnly || isDir) && fifMatchSegment(gr.pattern, base) {
			bestIdx, bestNegate = gr.idx, gr.negate
			break
		}
	}
	if cl.hasAnchored {
		if ref, ok := cl.anchoredExactAny[rel]; ok {
			consider(ref)
		}
		if isDir {
			if ref, ok := cl.anchoredExactDir[rel]; ok {
				consider(ref)
			}
		}
		for i := range cl.anchoredGlobs {
			gr := &cl.anchoredGlobs[i]
			if gr.idx <= bestIdx {
				break
			}
			if (!gr.dirOnly || isDir) && gr.matchAnchoredFif(rel, base) {
				bestIdx, bestNegate = gr.idx, gr.negate
				break
			}
		}
	}
	if bestIdx < 0 {
		return false, false
	}
	return true, !bestNegate
}

// fifIgnore matches paths against stacked .gitignore files while walking a
// directory tree depth-first.
type fifIgnore struct {
	layers []fifIgnoreLayer
}

func newFifIgnore(root string) *fifIgnore {
	ig := &fifIgnore{}
	var ancestors []string
	for dir := filepath.Dir(root); ; {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			ancestors = append(ancestors, dir)
			for i := len(ancestors) - 1; i >= 0; i-- {
				ig.load(ancestors[i])
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		ancestors = append(ancestors, dir)
		dir = parent
	}
	return ig
}

func (ig *fifIgnore) load(dir string) {
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return
	}
	if rules := fifParseIgnore(string(data)); len(rules) > 0 {
		ig.layers = append(ig.layers, fifIgnoreLayer{
			dir:      dir,
			rules:    rules,
			compiled: compileFifIgnoreLayer(rules),
		})
	}
}

func (ig *fifIgnore) prune(p string) {
	for len(ig.layers) > 0 && !fifIsUnder(p, ig.layers[len(ig.layers)-1].dir) {
		ig.layers = ig.layers[:len(ig.layers)-1]
	}
}

func (ig *fifIgnore) ignored(p string, isDir bool) bool {
	ignored := false
	for i := range ig.layers {
		layer := &ig.layers[i]
		if layer.compiled == nil {
			layer.compiled = compileFifIgnoreLayer(layer.rules)
		}
		cl := layer.compiled
		if ignored && !cl.hasNegate {
			continue
		}
		rel := strings.TrimPrefix(p[len(layer.dir):], string(filepath.Separator))
		if rel == "" {
			continue
		}
		if filepath.Separator != '/' {
			rel = filepath.ToSlash(rel)
		}
		base := rel
		if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
			base = rel[slash+1:]
		}
		if matched, ign := cl.eval(rel, base, isDir); matched {
			ignored = ign
			if ignored {
				canUnignore := false
				for j := i + 1; j < len(ig.layers); j++ {
					lj := &ig.layers[j]
					if lj.compiled == nil {
						lj.compiled = compileFifIgnoreLayer(lj.rules)
					}
					if lj.compiled.hasNegate {
						canUnignore = true
						break
					}
				}
				if !canUnignore {
					return true
				}
			}
		}
	}
	return ignored
}

func fifIsUnder(p, dir string) bool {
	if p == dir {
		return true
	}
	if strings.HasSuffix(dir, string(filepath.Separator)) {
		return strings.HasPrefix(p, dir)
	}
	return strings.HasPrefix(p, dir) && len(p) > len(dir) && p[len(dir)] == filepath.Separator
}

func fifParseIgnore(content string) []fifIgnoreRule {
	var rules []fifIgnoreRule
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		line = fifTrimTrailingSpaces(line)
		if line == "" || line[0] == '#' {
			continue
		}
		negate := false
		if line[0] == '!' {
			negate = true
			line = line[1:]
		}
		dirOnly := strings.HasSuffix(line, "/")
		if dirOnly {
			line = strings.TrimRight(line, "/")
		}
		if line == "" {
			continue
		}
		anchored := strings.HasPrefix(line, "/")
		if anchored {
			line = strings.TrimLeft(line, "/")
		} else if strings.Contains(line, "/") {
			anchored = true
		}
		if line == "" {
			continue
		}
		rules = append(rules, fifIgnoreRule{
			pattern:  fifIgnorePattern(line),
			negate:   negate,
			dirOnly:  dirOnly,
			anchored: anchored,
		})
	}
	return rules
}

// Git spells a negated character class [!...] where path.Match uses [^...].
func fifIgnorePattern(p string) string {
	if !strings.Contains(p, "[") {
		return p
	}
	var out strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		out.WriteByte(c)
		switch c {
		case '\\':
			if i+1 < len(p) {
				i++
				out.WriteByte(p[i])
			}
		case ']':
			inClass = false
		case '[':
			if inClass {
				continue
			}
			inClass = true
			if i+1 < len(p) && (p[i+1] == '!' || p[i+1] == '^') {
				i++
				out.WriteByte('^')
			}
			if i+1 < len(p) && p[i+1] == ']' {
				i++
				out.WriteString(`\]`)
			}
		}
	}
	return out.String()
}

func fifTrimTrailingSpaces(s string) string {
	for len(s) > 0 && s[len(s)-1] == ' ' {
		bs := 0
		for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

func fifMatchSegment(pat, name string) bool {
	ok, err := path.Match(pat, name)
	return err == nil && ok
}

func fifSplitGlob(pat string) []string {
	var segments []string
	start := 0
	inClass := false
	for i := 0; i < len(pat); i++ {
		switch pat[i] {
		case '\\':
			if !inClass && i+1 < len(pat) && pat[i+1] == '/' {
				if pat[start:i] == "**" {
					// Git requires at least one directory before an escaped separator.
					segments = append(segments, "*")
				}
				segments = append(segments, pat[start:i])
				start = i + 2
			}
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				segments = append(segments, pat[start:i])
				start = i + 1
			}
		}
	}
	segments = append(segments, pat[start:])
	return segments
}

func fifMatchSegmentsBuf(pat []string, rel string) bool {
	var segBuf [32]string
	return fifMatchSegments(pat, splitSlashBuf(rel, &segBuf))
}

func fifMatchGlob(pat, rel string) bool {
	if !strings.ContainsAny(pat, "/[") && !strings.Contains(pat, "**") {
		return fifMatchSegment(pat, rel)
	}
	return fifMatchSegmentsBuf(fifSplitGlob(pat), rel)
}

func fifMatchSegments(pat, name []string) bool {
	pi, ni := 0, 0
	starP, starN := -1, -1
	for ni < len(name) {
		if pi < len(pat) && pat[pi] == "**" {
			starP, starN = pi, ni
			pi++
		} else if pi < len(pat) && fifMatchSegment(pat[pi], name[ni]) {
			pi++
			ni++
		} else if starP >= 0 {
			pi = starP + 1
			starN++
			ni = starN
		} else {
			return false
		}
	}
	return pi == len(pat)
}

// searchFiles looks for m in sc until ctx is done or it finds limit
// matches, in the text of the open files' tabs rather than on disk. It
// blocks, so call it off the main thread.
func searchFiles(ctx context.Context, m *matcher, sc scope, open []source, fallback string, limit int) found {
	return searchFilesMode(ctx, m, sc, open, fallback, limit, true)
}

func searchFilesMode(ctx context.Context, m *matcher, sc scope, open []source, fallback string, limit int, collectLines bool) found {
	var res found
	if limit <= 0 || ctx.Err() != nil {
		return res
	}
	searchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	workers := max(runtime.GOMAXPROCS(0), 1)
	tasks := make(chan fifTask, workers*4)
	results := make(chan fifResult, workers*4)
	sem := make(chan struct{}, workers*8)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var rb fifReadBuf
			for task := range tasks {
				if searchCtx.Err() != nil {
					return
				}
				var text string
				var ok bool
				if task.src.d != nil {
					text = task.src.text.String()
					ok = !binary(text)
				} else {
					text, ok = readSearchedInto(&rb, task.src.path, fallback)
				}
				r := fifResult{seq: task.seq, src: task.src, ok: ok}
				if ok && searchCtx.Err() == nil {
					if collectLines {
						r.lines, r.matches = m.lines(text, limit)
					} else {
						r.matches = m.count(text, limit)
					}
				}
				rb.trim()
				select {
				case results <- r:
				case <-searchCtx.Done():
					return
				}
			}
		}()
	}

	walkDone := make(chan struct{})
	go func() {
		defer close(walkDone)
		defer close(tasks)
		// Files are told apart by their real paths: a link to a file, as
		// CLAUDE.md to AGENTS.md, is the file, whose tab has its text.
		seen := make(map[string]bool)
		byReal := make(map[string]source)
		for _, s := range open {
			if s.path != "" {
				byReal[realPath(s.path)] = s
			}
		}
		seq := 0
		dispatch := func(s source, real string) bool {
			if real != "" {
				if seen[real] {
					return true
				}
				seen[real] = true
			}
			select {
			case sem <- struct{}{}:
			case <-searchCtx.Done():
				return false
			}
			t := fifTask{seq: seq, src: s}
			seq++
			select {
			case tasks <- t:
				return true
			case <-searchCtx.Done():
				return false
			}
		}
		folderExcl := sc.folderExcl
		if folderExcl == nil {
			folderExcl = folderExclude
		}
		fileExcl := sc.fileExcl
		if fileExcl == nil {
			fileExcl = indexFileExclude
		}
		fe := compileExcludes(folderExcl)
		fie := compileExcludes(fileExcl, binaryFiles)
		for _, p := range sc.paths {
			if searchCtx.Err() != nil {
				return
			}
			if p == openFiles {
				for _, s := range open {
					if searchCtx.Err() != nil {
						return
					}
					if sc.wantsOpen(s) && !dispatch(s, realPath(s.path)) {
						return
					}
				}
				continue
			}
			p = filepath.Clean(p)
			fi, err := os.Stat(p)
			if err != nil {
				continue
			}
			root := realPath(p)
			if !fi.IsDir() {
				if fi.Mode().IsRegular() {
					name := filepath.Base(p)
					if sc.wants(name, "") && !fie.match(name) {
						s, ok := byReal[root]
						if !ok {
							s = source{name: p, path: p}
						}
						if !dispatch(s, root) {
							return
						}
					}
				}
				continue
			}
			ig := newFifIgnore(p)
			filepath.WalkDir(p, func(path string, e fs.DirEntry, err error) error {
				if searchCtx.Err() != nil {
					return filepath.SkipAll
				}
				if err != nil {
					return nil
				}
				ig.prune(path)
				rel := ""
				if path != p {
					rel = strings.TrimPrefix(path[len(p):], string(filepath.Separator))
					if filepath.Separator != '/' {
						rel = filepath.ToSlash(rel)
					}
				}
				switch name := e.Name(); {
				case e.IsDir():
					if path != p && (fe.match(name) || fifMatchWhere(name, rel, sc.exclude) || ig.ignored(path, true)) {
						return filepath.SkipDir
					}
					ig.load(path)
				case !regular(path, e.Type()):
				case sc.wants(name, rel) && !fie.match(name) && !ig.ignored(path, false):
					real := filepath.Join(root, path[len(p):])
					if e.Type()&fs.ModeSymlink != 0 {
						real = realPath(path)
					}
					s, ok := byReal[real]
					if !ok {
						s = source{name: path, path: path}
					}
					if !dispatch(s, real) {
						return filepath.SkipAll
					}
				}
				return nil
			})
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	pending := make(map[int]fifResult)
	nextSeq := 0
collect:
	for r := range results {
		pending[r.seq] = r
		for {
			cur, ok := pending[nextSeq]
			if !ok {
				break
			}
			delete(pending, nextSeq)
			nextSeq++
			<-sem
			if !cur.ok {
				continue
			}
			res.searched++
			if cur.matches > 0 {
				if !collectLines {
					res.files = append(res.files, fileHits{src: cur.src})
					if cur.matches > limit-res.matches {
						res.matches = limit
					} else {
						res.matches += cur.matches
					}
				} else if res.matches+cur.matches <= limit {
					res.files = append(res.files, fileHits{cur.src, cur.lines})
					res.matches += cur.matches
				} else {
					res.files = append(res.files, fileHits{cur.src, fifTrimHits(cur.lines, limit-res.matches)})
					res.matches = limit
				}
			}
			if res.matches >= limit {
				cancel()
				break collect
			}
		}
	}
	cancel()
	<-walkDone
	wg.Wait()
	return res
}

func realPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// regular reports whether the file at path, of type t, is a file of its
// own, or a link to one: a FIFO would block reading it.
func regular(path string, t fs.FileMode) bool {
	if t&fs.ModeSymlink != 0 {
		fi, err := os.Stat(path)
		return err == nil && fi.Mode().IsRegular()
	}
	return t.IsRegular()
}

const maxRetainedReadBuf = 256 << 10

type fifReadBuf struct {
	buf []byte
}

func (rb *fifReadBuf) trim() {
	if cap(rb.buf) > maxRetainedReadBuf {
		rb.buf = nil
	}
}

// readSearchedInto reads the file at path into rb's reusable buffer, returning
// a string valid only until the next call with the same rb.
func readSearchedInto(rb *fifReadBuf, path, fallback string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() > largeFile {
		return "", false
	}
	const headLen = 8000
	wantCap := headLen
	if sz := int(fi.Size()); sz+1 > wantCap {
		wantCap = min(sz+1, largeFile+1)
	}
	if cap(rb.buf) < wantCap {
		rb.buf = make([]byte, wantCap)
	} else {
		rb.buf = rb.buf[:wantCap]
	}
	n, err := io.ReadFull(f, rb.buf[:headLen])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", false
	}
	hasUTF16BOM := n >= 2 && ((rb.buf[0] == 0xff && rb.buf[1] == 0xfe) || (rb.buf[0] == 0xfe && rb.buf[1] == 0xff))
	if !hasUTF16BOM && bytes.IndexByte(rb.buf[:n], 0) >= 0 {
		return "", false
	}
	total := n
	if n == headLen {
		for {
			if total == len(rb.buf) {
				if total > largeFile {
					return "", false
				}
				nextCap := min(max(len(rb.buf)*2, 16384), largeFile+1)
				grown := make([]byte, nextCap)
				copy(grown, rb.buf[:total])
				rb.buf = grown
			}
			m, rerr := f.Read(rb.buf[total:])
			total += m
			if total > largeFile {
				return "", false
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return "", false
			}
		}
	}
	var raw string
	if total > 0 {
		raw = unsafe.String(unsafe.SliceData(rb.buf), total)
	}
	text, _ := openText(raw, fallback)
	if hasUTF16BOM && binary(text) {
		return "", false
	}
	if strings.IndexByte(text, '\r') >= 0 {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
	}
	return text, true
}

// readSearched reads the file at path as its tab would have it, decoded
// with fallback and with \r\n and \r normalized to \n, skipping files
// larger than largeFile or binary files.
func readSearched(path, fallback string) (string, bool) {
	var rb fifReadBuf
	text, ok := readSearchedInto(&rb, path, fallback)
	if !ok {
		return "", false
	}
	return strings.Clone(text), true
}

func (a *app) prepareSearch(j *job) (*matcher, scope, []source, context.Context) {
	f := &a.fif
	if f.query == "" {
		return nil, scope{}, nil, nil
	}
	m, err := newMatcher(f.query, f.regex, f.caseSens, f.wholeWord)
	if err != nil {
		a.notifyError(locales.StatusInvalidRegex())
		return nil, scope{}, nil, nil
	}
	var open []source
	for _, d := range a.allDocs() {
		if d.kind == textDoc {
			s := source{name: d.name(), path: d.path, d: d, text: d.st.Buffer.Snapshot()}
			if d.path != "" {
				s.name = d.path
			}
			open = append(open, s)
		}
	}
	sc := parseWhere(f.where, a.proj.folders)
	sc.folderExcl = append([]string{}, a.set.folderExcludes()...)
	sc.fileExcl = append([]string{}, a.set.indexFileExcludes()...)
	return m, sc, open, j.start()
}

func (a *app) searchInFiles() {
	f := &a.fif
	m, sc, open, ctx := a.prepareSearch(&f.finding)
	if m == nil {
		return
	}
	f.open = false
	d := a.resultsTab()
	d.results.show(d, locales.FindResultsSearching(f.query)+"\n", nil, nil)
	query, opts, fallback := f.query, searchOptions(f), a.set.FallbackEncoding
	a.background(func() func() {
		res := searchFiles(ctx, m, sc, open, fallback, maxResults)
		return func() {
			if !f.finding.finish(ctx) {
				return
			}
			text, hits, spans := formatResults(locales.FindResultsHeader(res.searched, query)+opts, res)
			d.results.show(d, text, hits, spans)
		}
	})
}

// replaceInFiles finds the panel's query as searchInFiles does, with no
// limit, then asks to replace the matches, as Sublime Text does.
func (a *app) replaceInFiles() {
	f := &a.fif
	m, sc, open, ctx := a.prepareSearch(&f.replacing)
	if m == nil {
		return
	}
	with, fallback := f.replace, a.set.FallbackEncoding
	a.background(func() func() {
		res := searchFilesMode(ctx, m, sc, open, fallback, math.MaxInt, false)
		return func() {
			if !f.replacing.finish(ctx) {
				return
			}
			if res.matches == 0 {
				a.notify(locales.PanelNoMatches())
				return
			}
			go func() {
				r, err := mygo.Dialog.Message(mygo.MessageOptions{
					Parent:             a.win,
					Type:               mygo.MessageQuestion,
					Message:            locales.DialogReplaceInFiles(res.matches, len(res.files)),
					Buttons:            []string{locales.ButtonReplace(), locales.ButtonCancel()},
					CancelButton:       1,
					DestructiveButtons: []int{0},
				})
				if err == nil && r.Button == 0 {
					a.win.Update(func() { a.replaceFound(m, with, res) })
				}
			}()
		}
	})
}

// replaceFound replaces the matches of m with with in the files of res,
// as their tabs have them now, opening those not open. Saving them is the
// user's.
func (a *app) replaceFound(m *matcher, with string, res found) {
	a.fif.open = false
	type canonDoc struct {
		canon string
		d     *doc
	}
	openSet := make(map[*doc]bool)
	byPath := make(map[string]*doc)
	byFold := make(map[string][]canonDoc)
	indexDoc := func(d *doc) {
		openSet[d] = true
		if d.path == "" {
			return
		}
		if _, exists := byPath[d.path]; !exists {
			byPath[d.path] = d
		}
		ck := openedPathKey(d.path)
		fk := foldBucketKey(ck)
		byFold[fk] = append(byFold[fk], canonDoc{ck, d})
	}
	for _, g := range a.groups {
		for _, d := range g.docs {
			indexDoc(d)
		}
	}
	lookup := func(p string) *doc {
		if d := byPath[p]; d != nil {
			return d
		}
		keyP := openedPathKey(p)
		for _, e := range byFold[foldBucketKey(keyP)] {
			if sameOpenedKeys(e.canon, keyP) {
				byPath[p] = e.d
				return e.d
			}
		}
		return nil
	}
	resolved := make([]*doc, len(res.files))
	var missing []string
	var missingIdx []int
	for i, fh := range res.files {
		if fh.src.d != nil && openSet[fh.src.d] {
			resolved[i] = fh.src.d
			continue
		}
		if p := fh.src.path; p != "" {
			if d := lookup(p); d != nil {
				resolved[i] = d
			} else {
				missing = append(missing, p)
				missingIdx = append(missingIdx, i)
			}
		}
	}
	if len(missing) > 0 {
		a.open(missing)
		for _, g := range a.groups {
			for _, d := range g.docs {
				if !openSet[d] {
					indexDoc(d)
				}
			}
		}
		for j, idx := range missingIdx {
			resolved[idx] = lookup(missing[j])
		}
	}
	n, files := 0, 0
	for _, d := range resolved {
		if d == nil || d.kind != textDoc {
			continue
		}
		if k := m.replace(d.st.Buffer, with); k > 0 {
			n, files = n+k, files+1
		}
	}
	a.notify(locales.StatusReplacedInFiles(n, files))
}

// tabOf returns the tab of the file at path, or of a link to it, or of
// what it links to: a second tab of the file would save over the first.
func (a *app) tabOf(path string) *doc {
	if d := a.docAt(path); d != nil {
		return d
	}
	real := realPath(path)
	for _, d := range a.allDocs() {
		if d.path != "" && realPath(d.path) == real {
			return d
		}
	}
	return nil
}

func searchOptions(f *findInFiles) string {
	var opts []string
	if f.regex {
		opts = append(opts, locales.FindRegex())
	}
	if f.caseSens {
		opts = append(opts, locales.FindCaseSensitive())
	}
	if f.wholeWord {
		opts = append(opts, locales.FindWholeWord())
	}
	if len(opts) == 0 {
		return ""
	}
	return " (" + strings.Join(opts, ", ") + ")"
}

func formatResults(header string, res found) (string, []hit, [][2]int) {
	var b strings.Builder
	var hits []hit
	var spans [][2]int
	row := 0
	line := func(s string) {
		b.WriteString(s)
		b.WriteByte('\n')
		row++
	}
	line(header)
	line("")
	for _, f := range res.files {
		head := row
		line(f.src.name + ":")
		var untitled weak.Pointer[doc]
		if f.src.path == "" {
			untitled = weak.Make(f.src.d)
		}
		for _, l := range f.lines {
			prefix := fmt.Sprintf("%5d: ", l.line+1)
			text := l.text
			cut := len(text)
			truncated := l.truncated
			if len(text) > maxResultLine {
				cut = maxResultLine
				for cut > 0 && !utf8.RuneStart(text[cut]) {
					cut--
				}
				text = text[:cut]
				truncated = true
			}
			if truncated {
				text += "…"
			}
			at := b.Len() + len(prefix)
			for _, sp := range l.spans {
				if sp[0] < cut {
					spans = append(spans, [2]int{at + sp[0], at + min(sp[1], cut)})
				}
			}
			hits = append(hits, hit{row: row, head: head, path: f.src.path, untitled: untitled, line: l.line, start: l.spans[0][0], end: l.spans[0][1]})
			line(prefix + text)
		}
		line("")
	}
	if res.matches >= maxResults {
		line(locales.FindResultsLimit(maxResults))
	}
	line(locales.FindResultsSummary(res.matches, len(res.files)))
	return b.String(), hits, spans
}

type results struct {
	hits    []hit
	spans   [][2]int
	marks   []editor.TextBackground
	color   style.Color
	at      int
	clicked bool
}

type hit struct {
	row, head  int
	path       string
	untitled   weak.Pointer[doc]
	line       int
	start, end int
}

func (r *results) show(d *doc, text string, hits []hit, spans [][2]int) {
	d.st.Buffer.Reset(text)
	d.saved = d.st.Buffer.Snapshot()
	d.st.Select(0, 0)
	r.hits, r.spans, r.marks, r.color, r.at = hits, spans, nil, style.Color{}, -1
	bump(d.rev)
}

func (a *app) resultsTab() *doc {
	d := a.fif.tab
	if gi, _ := a.locate(d); d == nil || gi < 0 {
		d = newDoc("", "")
		d.kind, d.results = findDoc, &results{at: -1}
		d.st.ReadOnly, d.st.LineNumbers, d.st.NoFolding, d.st.NoIndentGuides = true, editor.LineNumbersOff, true, true
		g := a.group()
		g.docs = append(g.docs, d)
		a.fif.tab = d
	}
	a.show(d)
	return d
}

func (a *app) resultsView(g *group, d *doc) {
	c := ui.Current()
	r := d.results
	syncMarks := func() {
		if col := a.scheme.find.Alpha(0.3); r.marks == nil || col != r.color {
			r.color, r.marks = col, make([]editor.TextBackground, len(r.spans))
			for i, sp := range r.spans {
				r.marks[i] = editor.TextBackground{Start: sp[0], End: sp[1], Color: col}
			}
		}
		d.st.TextBackgrounds = r.marks
	}
	syncMarks()
	d.st.OnInput = func(ev editor.InputEvent) bool {
		switch {
		case ev.Kind == editor.InputKeyDown && ev.Key == ui.KeyEnter && ev.Mods == 0:
			a.openResult(d, d.st.CursorPos().Line)
			return true
		case ev.Kind == editor.InputPointerDown:
			r.clicked = ev.Button == 0 && ev.Clicks == 2
		case ev.Kind == editor.InputPointerUp && r.clicked:
			r.clicked = false
			a.openResult(d, d.st.CursorPos().Line)
		}
		return false
	}
	d.st.NoScrollbars = !a.set.ShowScrollBars
	d.st.Refresh()
	ui.Effect(func() {
		a.l.rev.Get()
		c.Theme()
		d.rev.Get()
		a.configureEditor(d, g)
		syncMarks()
		d.st.NoScrollbars = !a.set.ShowScrollBars
		d.st.Refresh()
	})
	e := editor.View(d.st).Key(key(d)).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).FocusBind(a.focusedSig, place{g, d})
	if a.focused == (place{g, d}) {
		e.AutoFocus()
	}
}

func (a *app) openResult(d *doc, row int) {
	r := d.results
	i, _ := slices.BinarySearchFunc(r.hits, row, func(h hit, row int) int { return h.row - row })
	if i == len(r.hits) || r.hits[i].row != row && r.hits[i].head != row {
		return
	}
	r.at = i
	a.openHit(r.hits[i])
}

func (a *app) stepResult(step int) {
	d := a.fif.tab
	if gi, _ := a.locate(d); d == nil || gi < 0 || len(d.results.hits) == 0 {
		return
	}
	r := d.results
	n := len(r.hits)
	switch {
	case r.at < 0 && step > 0:
		r.at = 0
	case r.at < 0:
		r.at = n - 1
	default:
		r.at = ((r.at+step)%n + n) % n
	}
	h := r.hits[r.at]
	d.st.GoTo(editor.Pos{Line: h.row})
	a.openHit(h)
}

func (a *app) openHit(h hit) {
	d := h.untitled.Value()
	if h.path != "" {
		a.open([]string{h.path})
		d = a.docAt(h.path)
	} else if gi, _ := a.locate(d); gi >= 0 {
		a.show(d)
	} else {
		return
	}
	if d == nil || d.kind != textDoc {
		return
	}
	t := d.st.Buffer.Snapshot()
	line := min(h.line, t.LineCount()-1)
	from, to := t.LineStart(line), t.LineEnd(line)
	d.st.GoTo(editor.Pos{Line: line})
	d.st.Select(min(from+h.start, to), min(from+h.end, to))
	d.st.Refresh()
}

func (a *app) findInFilesBar() {
	c := ui.Current()
	f := &a.fif
	f.ensureSignals()
	ui.Show(func() bool {
		a.fifRev.Get()
		return f.open
	}, func() {
		ui.Watch(func() string { return f.querySig.Get() }, func(v, _ string) { f.query = v })
		ui.Watch(func() string { return f.whereSig.Get() }, func(v, _ string) { f.where = v })
		ui.Watch(func() string { return f.repSig.Get() }, func(v, _ string) { f.replace = v })
		ui.Watch(func() bool { return f.csSig.Get() }, func(v, _ bool) { f.caseSens = v })
		ui.Watch(func() bool { return f.wwSig.Get() }, func(v, _ bool) { f.wholeWord = v })
		ui.Watch(func() bool { return f.rxSig.Get() }, func(v, _ bool) { f.regex = v })

		rowH := func() float32 {
			a.l.rev.Get()
			return max(float32(28), c.Theme().FontSize+14)
		}
		small := func() float32 {
			a.l.rev.Get()
			c.Theme()
			return a.uiFontSize(-1)
		}
		toggle := func(on *ui.Signal[bool], label, tip string) {
			ui.ToggleBase(on).Style(
				style.Width(findToggleW), style.Height(22), style.Align(style.Center), style.Justify(style.Center), style.Radius(4),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					bg := style.Transparent
					if on.Get() {
						bg = a.scheme.accent.Alpha(0.18)
					}
					return style.Background(bg)
				}),
				style.Hover(style.Background(style.Palette.SurfaceHover)),
				colorFadeAnim,
			).TabStop(false).Label(tip).Tooltip(tip).KeepFocus().Children(func() {
				ui.Text(label).Style(style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					fg := a.scheme.chrome().muted
					if on.Get() {
						fg = a.scheme.accent
					}
					return style.Of(style.FontSize(small()), style.TextColor(fg))
				}))
			})
		}
		fieldBox := func(value *ui.Signal[string], label string, submit func(), wire func(*ui.TextInputElement), trail func()) {
			padRight := float32(8)
			if trail != nil {
				padRight = 3
			}
			ui.Row().Style(
				style.Grow(1), style.MinWidth(findQueryW), style.Padding(0, padRight, 0, 8), style.Gap(4),
				style.Align(style.Center), style.BorderWidth(1), style.Radius(6),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					sc, ch := a.scheme, a.scheme.chrome()
					return style.Of(style.Height(rowH()), style.Background(sc.bg), style.BorderColor(ch.line))
				}),
			).Children(func() {
				in := ui.TextInputBase(value).Placeholder(label).OnSubmit(submit)
				if wire != nil {
					wire(in)
				}
				in.Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Label(label)
				if trail != nil {
					trail()
				}
			})
		}
		button := func(label string, primary bool, run func()) {
			ui.ButtonBase().Style(
				style.Width(findSlotW), style.Align(style.Center), style.Justify(style.Center), style.Radius(5),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					ch := a.scheme.chrome()
					if primary {
						return style.Of(
							style.Height(rowH()), style.Background(a.scheme.accent),
							style.Hover(style.Background(a.scheme.accent.Mix(textOn(a.scheme.accent), 0.12))),
						)
					}
					return style.Of(
						style.Height(rowH()), style.BorderWidth(1), style.BorderColor(ch.line), style.Background(ch.panel),
						style.Hover(style.Background(style.Palette.SurfaceHover)),
					)
				}),
				colorFadeAnim,
			).Label(label).KeepFocus().OnClick(run).Children(func() {
				ui.Text(label).Style(style.SingleLine(true), style.Ellipsis("…"), style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					fg := a.scheme.chrome().text
					if primary {
						fg = textOn(a.scheme.accent)
					}
					return style.Of(style.FontSize(small()), style.TextColor(fg))
				}))
			})
		}
		fieldLabel := func(text string) {
			ui.Text(text).Style(
				style.Width(52), style.NoShrink(true), style.TextAlign(style.End), style.SingleLine(true),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					return style.Of(style.FontSize(small()), style.TextColor(a.scheme.chrome().muted))
				}),
			)
		}
		row := func(fill func()) {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(fill)
		}

		bar := ui.Column().Style(
			style.Width(style.Fill), style.NoShrink(true), style.Gap(6), style.Padding(8, 10),
			style.BorderWidth(1, 0, 0, 0),
			style.Dynamic(func() style.Attr {
				a.l.rev.Get()
				c.Theme()
				ch := a.scheme.chrome()
				return style.Of(style.Background(ch.bg), style.BorderColor(ch.hair))
			}),
			findBarAnim,
		)
		bar.OnShortcut(0, ui.KeyEscape, a.closeFindInFiles)
		bar.Children(func() {
			row(func() {
				fieldLabel(locales.Find())
				fieldBox(f.querySig, locales.Find(), a.searchInFiles, func(in *ui.TextInputElement) {
					in.Ref(&f.input).AutoFocus()
				}, func() {
					ui.Row().Style(style.Gap(2), style.NoShrink(true), style.Align(style.Center)).Children(func() {
						toggle(f.rxSig, ".*", locales.FindRegex())
						toggle(f.csSig, "Aa", locales.FindCaseSensitive())
						toggle(f.wwSig, "ab", locales.FindWholeWord())
					})
				})
				button(locales.Find(), true, a.searchInFiles)
			})
			row(func() {
				fieldLabel(locales.FindWhere())
				fieldBox(f.whereSig, locales.FindWhere(), a.searchInFiles, nil, nil)
				ui.Text(func() string {
					a.fifRev.Get()
					if f.replacing.running() {
						return locales.FindSearching()
					}
					return ""
				}).Style(
					style.Width(findSlotW), style.NoShrink(true), style.TextAlign(style.Center), style.SingleLine(true), style.Ellipsis("…"),
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						return style.Of(style.FontSize(small()), style.TextColor(a.scheme.chrome().muted))
					}),
				).Role(ui.RoleStatus)
			})
			row(func() {
				fieldLabel(locales.Replace())
				fieldBox(f.repSig, locales.Replace(), a.replaceInFiles, nil, nil)
				ui.Show(func() bool {
					a.fifRev.Get()
					return f.replacing.running()
				}, func() {
					button(locales.ButtonCancel(), false, func() {
						f.replacing.stop()
						a.touchFif()
					})
				}, func() {
					button(locales.Replace(), false, a.replaceInFiles)
				})
			})
		})
		ui.Effect(func() {
			a.fifRev.Get()
			if f.focus {
				f.focus = false
				f.input.Focus()
			}
		})
	})
}
