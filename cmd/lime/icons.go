package main

import (
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

const (
	fileIconsDefault = "file-icons"
	fileIconsPierre  = "pierre"
)

type fileIconSet struct {
	name  string
	label func(locales.Messages) string
}

func (f fileIconSet) id() string { return "set_file_icons " + f.name }

var fileIconSets = []fileIconSet{
	{fileIconsDefault, locales.Messages.FileIconsDefault},
	{fileIconsPierre, locales.Messages.FileIconsPierre},
}

type fileIconRule struct {
	icon, dark, light string
	pattern           string
	priority          float64
	matchPath         bool
}

type fileIconGlyph struct {
	font, char string
	size       float64 // in CSS pixels, of a 16 pixel row
}

type rowIcon struct {
	svg        *ui.SVG
	dual       *ui.SVG // two-colour SVG; falls back to monochrome svg when overridden by selection tint
	font, char string
	scale      float32
	color      style.Color
}

func (ic rowIcon) tint(fallback style.Color) style.Color {
	if ic.color == (style.Color{}) {
		return fallback
	}
	return ic.color
}

func (ic rowIcon) view(size float32, tint style.Color) {
	if ic.dual != nil && ic.color.A > 0 && tint.R == ic.color.R && tint.G == ic.color.G && tint.B == ic.color.B {
		attrs := []style.Attr{style.Width(size), style.Height(size), style.NoShrink(true), style.TextColor(ic.color)}
		if tint.A < ic.color.A {
			attrs = append(attrs, style.Opacity(float32(tint.A)/float32(ic.color.A)))
		}
		ui.Image(ic.dual).Style(attrs...)
		return
	}
	if ic.svg != nil {
		ui.Icon(ic.svg).Style(style.Width(size), style.Height(size), style.NoShrink(true), style.TextColor(tint))
		return
	}
	ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		ui.Text(ic.char).Style(style.Font(ic.font), style.FontSize(size*ic.scale), style.TextColor(tint), style.SingleLine(true))
	})
}

var (
	folderIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="M4.5 4.5H12c.83 0 1.5.67 1.5 1.5v6c0 .83-.67 1.5-1.5 1.5H2A1.5 1.5 0 01.5 12V3.5a1 1 0 011-1h5a1 1 0 011 1v1" />
</svg>`))
	folderOpenIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<path fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round" d="m1.87 8 .7-2.74a1 1 0 01.96-.76h10.94a1 1 0 01.97 1.24l-1.75 7a1 1 0 01-.97.76H2A1.5 1.5 0 01.5 12V3.5a1 1 0 011-1h5a1 1 0 011 1v1" />
</svg>`))
)

// onIconFontLoaded redraws open windows when a lazily fetched icon font becomes ready.
var onIconFontLoaded func()

func fileIconFamily(font string) string {
	switch font {
	case "file-icons":
		return "fileicons-file-icons"
	case "fontawesome":
		return "fileicons-fontawesome"
	case "devopicons":
		return "fileicons-devopicons"
	case "octicons":
		return "fileicons-octicons"
	case "mfixx":
		return "fileicons-mfixx"
	default:
		return "fileicons-" + font
	}
}

type iconLitEntry struct {
	idx int
	cs  bool   // case-sensitive match against raw
	raw string // original literal (only checked when cs is true)
}

type iconHint struct {
	sub  string
	mask uint64
}

type iconRegexEntry struct {
	idx   int
	pat   string     // optional narrowed pattern when some branches were indexed in exact/ext
	hints []iconHint // lowercased ASCII substrings; at least one must appear in any match
}

func asciiHintBit(c byte) uint64 {
	c = lower(c)
	switch {
	case c >= 'a' && c <= 'z':
		return 1 << (c - 'a')
	case c >= '0' && c <= '9':
		return 1 << (26 + c - '0')
	case c == '.':
		return 1 << 36
	case c == '-':
		return 1 << 37
	case c == '_':
		return 1 << 38
	case c == '/':
		return 1 << 39
	}
	return 0
}

func asciiHintMask(s string) uint64 {
	var m uint64
	for i := 0; i < len(s); i++ {
		m |= asciiHintBit(s[i])
	}
	return m
}

func compileIconHints(raw []string) []iconHint {
	if len(raw) == 0 {
		return nil
	}
	out := make([]iconHint, len(raw))
	for i, s := range raw {
		out[i] = iconHint{sub: s, mask: asciiHintMask(s)}
	}
	return out
}

type iconIndex struct {
	exact                map[string][]iconLitEntry
	ext                  map[string][]iconLitEntry
	pathRules            []iconRegexEntry
	pathNameRules        []iconRegexEntry
	pathFallback         bool
	pathDirExact         map[string]struct{}
	pathDirExactMask     [128]uint64
	pathDirExactLastMask [128]bool
	pathDirPrefixes      []string
	pathDirPrefixMask    [128]bool
	pathDirSuffixes      []string
	pathDirSuffixMask    [128]bool
	nameRules            []iconRegexEntry
	compiledMu           sync.RWMutex
	compiled             []*regexp.Regexp
	partialRe            map[int]*regexp.Regexp
}

func (ix *iconIndex) regex(i int) *regexp.Regexp {
	ix.compiledMu.RLock()
	re := ix.compiled[i]
	ix.compiledMu.RUnlock()
	if re != nil {
		return re
	}
	re = regexp.MustCompile(fileIconRules[i].pattern)
	ix.compiledMu.Lock()
	ix.compiled[i] = re
	ix.compiledMu.Unlock()
	return re
}

func (ix *iconIndex) entryRegex(r iconRegexEntry) *regexp.Regexp {
	if r.pat == "" {
		return ix.regex(r.idx)
	}
	ix.compiledMu.RLock()
	re := ix.partialRe[r.idx]
	ix.compiledMu.RUnlock()
	if re != nil {
		return re
	}
	re = regexp.MustCompile(r.pat)
	ix.compiledMu.Lock()
	if ix.partialRe == nil {
		ix.partialRe = make(map[int]*regexp.Regexp)
	}
	ix.partialRe[r.idx] = re
	ix.compiledMu.Unlock()
	return re
}

func buildIconIndex() *iconIndex {
	ix := &iconIndex{
		exact:        make(map[string][]iconLitEntry, 256),
		ext:          make(map[string][]iconLitEntry, 1600),
		pathDirExact: make(map[string]struct{}, 64),
		compiled:     make([]*regexp.Regexp, len(fileIconRules)),
	}
	seenPrefix := make(map[string]bool)
	seenSuffix := make(map[string]bool)
	for i, r := range fileIconRules {
		if r.matchPath {
			entry := iconRegexEntry{idx: i, hints: compileIconHints(requiredASCIIHints(r.pattern))}
			ix.pathRules = append(ix.pathRules, entry)
			trig, ok := classifyPathRule(r.pattern)
			if !ok {
				ix.pathFallback = true
				continue
			}
			for _, seg := range trig.dirExact {
				ix.pathDirExact[seg] = struct{}{}
				if len(seg) > 0 && seg[0] < 128 {
					ix.pathDirExactMask[seg[0]] |= uint64(1) << min(len(seg), 63)
				}
				if len(seg) > 0 && seg[len(seg)-1] < 128 {
					ix.pathDirExactLastMask[seg[len(seg)-1]] = true
				}
			}
			for _, pre := range trig.dirPrefix {
				if !seenPrefix[pre] {
					seenPrefix[pre] = true
					ix.pathDirPrefixes = append(ix.pathDirPrefixes, pre)
					if len(pre) > 0 && pre[0] < 128 {
						ix.pathDirPrefixMask[pre[0]] = true
					}
				}
			}
			for _, suf := range trig.dirSuffix {
				if !seenSuffix[suf] {
					seenSuffix[suf] = true
					ix.pathDirSuffixes = append(ix.pathDirSuffixes, suf)
					if len(suf) > 0 && suf[len(suf)-1] < 128 {
						ix.pathDirSuffixMask[suf[len(suf)-1]] = true
					}
				}
			}
			if trig.nameOnly {
				var hints []iconHint
				if !trig.nameHintsUnbounded {
					hints = compileIconHints(trig.nameHints)
				}
				ix.pathNameRules = append(ix.pathNameRules, iconRegexEntry{
					idx:   i,
					hints: hints,
				})
			}
			continue
		}
		exacts, exts, remPat, ci := classifyNameRule(r.pattern)
		for _, e := range exacts {
			k := strings.ToLower(e)
			ix.exact[k] = append(ix.exact[k], iconLitEntry{idx: i, cs: !ci, raw: e})
		}
		for _, e := range exts {
			k := strings.ToLower(e)
			ix.ext[k] = append(ix.ext[k], iconLitEntry{idx: i, cs: !ci, raw: e})
		}
		if remPat != "" {
			pat := ""
			if len(exacts)+len(exts) > 0 {
				pat = remPat
			}
			ix.nameRules = append(ix.nameRules, iconRegexEntry{idx: i, pat: pat, hints: compileIconHints(requiredASCIIHints(remPat))})
		}
	}
	return ix
}

var fileIconIdx = sync.OnceValue(buildIconIndex)

// classifyNameRule splits a file-icons regex pattern's top-level branches into
// indexed exact-filename / dot-suffix literals and any remaining regex pattern.
func classifyNameRule(pat string) (exacts, exts []string, remPat string, ci bool) {
	p := pat
	if strings.HasPrefix(p, "(?i)") {
		ci = true
		p = p[4:]
	}
	branches := splitTopAlternation(p)
	if len(branches) == 0 {
		return nil, nil, pat, false
	}
	var rem []string
	for _, b := range branches {
		ex, sf, bok := parseSimpleBranch(b)
		if bok {
			exacts = append(exacts, ex...)
			exts = append(exts, sf...)
			continue
		}
		rem = append(rem, b)
	}
	if len(rem) == 0 {
		return exacts, exts, "", ci
	}
	if len(exacts)+len(exts) == 0 {
		return nil, nil, pat, ci
	}
	remPat = strings.Join(rem, "|")
	if ci {
		remPat = "(?i)" + remPat
	}
	return exacts, exts, remPat, ci
}

func splitTopAlternation(p string) []string {
	var out []string
	depth, inClass, start := 0, false, 0
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '\\' {
			i++
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		switch c {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			depth--
		case '|':
			if depth == 0 {
				out = append(out, p[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 || inClass {
		return nil
	}
	out = append(out, p[start:])
	return out
}

func parseSimpleBranch(b string) (exacts, exts []string, ok bool) {
	if !strings.HasSuffix(b, "$") {
		return nil, nil, false
	}
	body := b[:len(b)-1]
	isExact := false
	if strings.HasPrefix(body, "^") {
		isExact = true
		body = body[1:]
	} else if !strings.HasPrefix(body, `\.`) {
		return nil, nil, false
	}
	lits, lok := expandSimpleLiterals(body)
	if !lok || len(lits) == 0 {
		return nil, nil, false
	}
	if isExact {
		return lits, nil, true
	}
	for _, s := range lits {
		if len(s) < 2 || s[0] != '.' {
			return nil, nil, false
		}
	}
	return nil, lits, true
}

// expandSimpleLiterals expands a pattern fragment containing only literal
// characters, escaped punctuation, optional single chars (x?), small literal
// char classes ([cm]), and flat alternations ((?:a|b) or (a|b)).
func expandSimpleLiterals(s string) ([]string, bool) {
	results := [][]byte{{}}
	appendByte := func(ch byte) {
		for i := range results {
			results[i] = append(results[i], ch)
		}
	}
	cloneWithByte := func(b []byte, ch byte) []byte {
		out := make([]byte, len(b)+1)
		copy(out, b)
		out[len(b)] = ch
		return out
	}
	for i := 0; i < len(s); i++ {
		if len(results) > 16 {
			return nil, false
		}
		c := s[i]
		if c == '\\' {
			if i+1 >= len(s) {
				return nil, false
			}
			next := s[i+1]
			if !isEscapableLit(next) {
				return nil, false
			}
			i++
			if i+1 < len(s) && s[i+1] == '?' {
				i++
				n := len(results)
				for j := range n {
					results = append(results, cloneWithByte(results[j], next))
				}
			} else {
				appendByte(next)
			}
			continue
		}
		if c == '[' {
			end := strings.IndexByte(s[i+1:], ']')
			if end < 0 {
				return nil, false
			}
			inner := s[i+1 : i+1+end]
			if len(inner) == 0 || len(inner) > 4 || inner[0] == '^' {
				return nil, false
			}
			var chars [4]byte
			nc := 0
			for j := 0; j < len(inner); j++ {
				ch := inner[j]
				if ch == '\\' || ch == '-' || ch >= 0x80 {
					return nil, false
				}
				chars[nc] = ch
				nc++
			}
			i += 1 + end
			optional := false
			if i+1 < len(s) && s[i+1] == '?' {
				optional = true
				i++
			}
			mult := nc
			if optional {
				mult++
			}
			if len(results)*mult > 16 {
				return nil, false
			}
			nextRes := make([][]byte, 0, len(results)*mult)
			if optional {
				nextRes = append(nextRes, results...)
			}
			for _, r := range results {
				for j := range nc {
					nextRes = append(nextRes, cloneWithByte(r, chars[j]))
				}
			}
			results = nextRes
			continue
		}
		if c == '(' {
			end := findMatchingParen(s, i)
			if end < 0 {
				return nil, false
			}
			inner := s[i+1 : end]
			if strings.HasPrefix(inner, "?:") {
				inner = inner[2:]
			} else if strings.HasPrefix(inner, "?") {
				return nil, false
			}
			alts := splitTopAlternation(inner)
			if len(alts) == 0 {
				return nil, false
			}
			var expanded []string
			for _, a := range alts {
				sub, ok := expandSimpleLiterals(a)
				if !ok {
					return nil, false
				}
				expanded = append(expanded, sub...)
				if len(expanded) > 16 {
					return nil, false
				}
			}
			i = end
			optional := false
			if i+1 < len(s) && s[i+1] == '?' {
				optional = true
				i++
			}
			if len(results)*len(expanded) > 16 {
				return nil, false
			}
			nextRes := make([][]byte, 0, len(results)*(len(expanded)+1))
			if optional {
				nextRes = append(nextRes, results...)
			}
			for _, r := range results {
				for _, e := range expanded {
					buf := make([]byte, len(r)+len(e))
					copy(buf, r)
					copy(buf[len(r):], e)
					nextRes = append(nextRes, buf)
				}
			}
			results = nextRes
			continue
		}
		if isRegexMeta(c) {
			return nil, false
		}
		if i+1 < len(s) && s[i+1] == '?' {
			i++
			n := len(results)
			for j := range n {
				results = append(results, cloneWithByte(results[j], c))
			}
		} else {
			appendByte(c)
		}
	}
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = string(r)
	}
	return out, true
}

func isEscapableLit(c byte) bool {
	switch c {
	case '.', '-', '_', '+', '$', '@', '#', '~', '/':
		return true
	}
	return false
}

func isRegexMeta(c byte) bool {
	switch c {
	case '.', '*', '+', '?', '[', ']', '(', ')', '{', '}', '^', '$', '|', '\\':
		return true
	}
	return false
}

func findMatchingParen(s string, start int) int {
	depth, inClass := 0, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			i++
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		switch c {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// requiredASCIIHints returns a set of lowercase ASCII substrings such that any
// match of pat must contain at least one of them, or nil when not provable.
func requiredASCIIHints(pat string) []string {
	p := pat
	if strings.HasPrefix(p, "(?i)") {
		p = p[4:]
	} else if strings.HasPrefix(p, "(?i:") && findMatchingParen(p, 0) == len(p)-1 {
		p = p[4 : len(p)-1]
	}
	branches := splitTopAlternation(p)
	if len(branches) == 0 {
		return nil
	}
	var hints []string
	for _, b := range branches {
		bh := branchASCIIHints(b, 0)
		if len(bh) == 0 || len(hints)+len(bh) > 24 {
			return nil
		}
		hints = append(hints, bh...)
	}
	return hints
}

func branchASCIIHints(p string, depth int) []string {
	var best, cur []byte
	var groupBest []string
	flush := func() {
		if len(cur) > len(best) {
			best = append(best[:0], cur...)
		}
		cur = cur[:0]
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '\\' {
			if i+1 >= len(p) {
				flush()
				break
			}
			next := p[i+1]
			i++
			if !isEscapableLit(next) {
				flush()
				continue
			}
			if hasZeroQuantifier(p, i+1) {
				flush()
				i = skipQuantifier(p, i+1) - 1
				continue
			}
			cur = append(cur, lower(next))
			continue
		}
		if c == '(' {
			end := findMatchingParen(p, i)
			if end < 0 {
				return nil
			}
			optional := hasZeroQuantifier(p, end+1)
			flush()
			if !optional && depth < 3 {
				inner := p[i+1 : end]
				if strings.HasPrefix(inner, "?:") {
					inner = inner[2:]
				} else if strings.HasPrefix(inner, "(?i:") {
					inner = inner[4:]
				} else if strings.HasPrefix(inner, "?i:") {
					inner = inner[3:]
				} else if strings.HasPrefix(inner, "?") {
					inner = ""
				}
				if inner != "" {
					if alts := splitTopAlternation(inner); len(alts) > 0 {
						var gh []string
						ok := true
						for _, a := range alts {
							sub := branchASCIIHints(a, depth+1)
							if len(sub) == 0 || len(gh)+len(sub) > 16 {
								ok = false
								break
							}
							gh = append(gh, sub...)
						}
						if ok && len(gh) > 0 && (len(groupBest) == 0 || len(gh) < len(groupBest)) {
							groupBest = gh
						}
					}
				}
			}
			i = end
			if optional {
				i = skipQuantifier(p, end+1) - 1
			}
			continue
		}
		if c == '[' {
			flush()
			i++
			for i < len(p) && p[i] != ']' {
				if p[i] == '\\' {
					i++
				}
				i++
			}
			continue
		}
		if isRegexMeta(c) || c >= 0x80 {
			flush()
			continue
		}
		if hasZeroQuantifier(p, i+1) {
			flush()
			i = skipQuantifier(p, i+1) - 1
			continue
		}
		cur = append(cur, lower(c))
	}
	flush()
	if len(best) >= 2 {
		return []string{string(best)}
	}
	return groupBest
}

func hasZeroQuantifier(p string, at int) bool {
	if at >= len(p) {
		return false
	}
	switch p[at] {
	case '?', '*':
		return true
	case '{':
		return at+1 < len(p) && p[at+1] == '0'
	}
	return false
}

func skipQuantifier(p string, at int) int {
	if at >= len(p) {
		return at
	}
	if p[at] == '?' || p[at] == '*' || p[at] == '+' {
		return at + 1
	}
	if p[at] == '{' {
		for j := at + 1; j < len(p); j++ {
			if p[j] == '}' {
				return j + 1
			}
		}
	}
	return at
}

// containsFoldASCII reports whether s contains lowerSub (already lowercase ASCII)
// using ASCII case-insensitive comparison, with zero allocations.
func containsFoldASCII(s, lowerSub string) bool {
	n := len(lowerSub)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := lowerSub[0]
	upper := first
	if first >= 'a' && first <= 'z' {
		upper = first - ('a' - 'A')
	}
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != first && c != upper {
			continue
		}
		ok := true
		for j := 1; j < n; j++ {
			if lower(s[i+j]) != lowerSub[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// hasASCIIFoldRune reports whether s contains a non-ASCII rune (U+017F 'ſ' or
// U+212A 'K') that folds to an ASCII letter under RE2 (?i). Since all patterns
// in fileIconRules are pure ASCII, any other UTF-8 byte cannot match an ASCII
// literal and does not need the slow linear regex fallback.
func hasASCIIFoldRune(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x80 {
			continue
		}
		if c == 0xc5 && i+1 < len(s) && s[i+1] == 0xbf {
			return true
		}
		if c == 0xe2 && i+2 < len(s) && s[i+1] == 0x84 && s[i+2] == 0xaa {
			return true
		}
	}
	return false
}

func lowerKey(s string, buf *[64]byte) string {
	hasUpper := false
	for i := range len(s) {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	if len(s) <= len(buf) {
		for i := range len(s) {
			buf[i] = lower(s[i])
		}
		return string(buf[:len(s)])
	}
	b := make([]byte, len(s))
	for i := range len(s) {
		b[i] = lower(s[i])
	}
	return string(b)
}

func matchesAnyHint(s string, sMask uint64, hints []iconHint) bool {
	if len(hints) == 0 {
		return true
	}
	for _, h := range hints {
		if (sMask&h.mask) == h.mask && containsFoldASCII(s, h.sub) {
			return true
		}
	}
	return false
}

func (ix *iconIndex) matchLinear(s string, byPath bool) int {
	for i, r := range fileIconRules {
		if r.matchPath == byPath && ix.regex(i).MatchString(s) {
			return i
		}
	}
	return -1
}

func (ix *iconIndex) matchPath(s string) int {
	if hasASCIIFoldRune(s) {
		return ix.matchLinear(s, true)
	}
	sMask := asciiHintMask(s)
	for _, r := range ix.pathRules {
		if !matchesAnyHint(s, sMask, r.hints) {
			continue
		}
		if ix.entryRegex(r).MatchString(s) {
			return r.idx
		}
	}
	return -1
}

func (ix *iconIndex) matchName(s string) int {
	if hasASCIIFoldRune(s) {
		return ix.matchLinear(s, false)
	}
	best := len(fileIconRules)
	var buf [64]byte
	if entries := ix.exact[lowerKey(s, &buf)]; len(entries) > 0 {
		for _, e := range entries {
			if e.idx >= best {
				break
			}
			if !e.cs || s == e.raw {
				best = e.idx
				break
			}
		}
	}
	for off := strings.IndexByte(s, '.'); off >= 0; {
		suf := s[off:]
		if entries := ix.ext[lowerKey(suf, &buf)]; len(entries) > 0 {
			for _, e := range entries {
				if e.idx >= best {
					break
				}
				if !e.cs || suf == e.raw {
					best = e.idx
					break
				}
			}
		}
		next := strings.IndexByte(s[off+1:], '.')
		if next < 0 {
			break
		}
		off += 1 + next
	}
	sMask := asciiHintMask(s)
	for _, r := range ix.nameRules {
		if r.idx >= best {
			break
		}
		if !matchesAnyHint(s, sMask, r.hints) {
			continue
		}
		if ix.entryRegex(r).MatchString(s) {
			best = r.idx
			break
		}
	}
	if best == len(fileIconRules) {
		return -1
	}
	return best
}

// stripFileIconSuffixes removes file-icons' backup (~orig, ~previous) and
// template (.in, .inc, .dist, .tmpl, .tpl, .temp, .tmp, .tidy, .tdy) suffixes
// without running regular expressions on the common case.
func stripFileIconSuffixes(name string) string {
	s := name
	if strings.HasSuffix(s, "~orig") {
		s = s[:len(s)-len("~orig")]
	} else if strings.HasSuffix(s, "~previous") {
		s = s[:len(s)-len("~previous")]
	}
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 {
		return s
	}
	prefix := s[:dot]
	// Matches ^([^.]*\.[^.]+)\.(?:inc?|dist|tm?pl|te?mp|ti?dy)$ case-insensitively:
	// prefix must contain exactly one dot, with at least one char after it.
	firstDot := strings.IndexByte(prefix, '.')
	if firstDot < 0 || firstDot == len(prefix)-1 || strings.IndexByte(prefix[firstDot+1:], '.') >= 0 {
		return s
	}
	var buf [8]byte
	ext := s[dot+1:]
	if len(ext) < 2 || len(ext) > 4 {
		return s
	}
	for i := range len(ext) {
		buf[i] = lower(ext[i])
	}
	switch string(buf[:len(ext)]) {
	case "in", "inc", "dist", "tmpl", "tpl", "temp", "tmp", "tidy", "tdy":
		return prefix
	}
	return s
}

type pathTrigger struct {
	dirExact           []string
	dirPrefix          []string
	dirSuffix          []string
	nameOnly           bool
	nameHints          []string
	nameHintsUnbounded bool
}

func classifyPathRule(pat string) (pathTrigger, bool) {
	parsed, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return pathTrigger{}, false
	}
	var out pathTrigger
	if !classifyPathNode(parsed, &out) {
		return pathTrigger{}, false
	}
	return out, true
}

func classifyPathNode(re *syntax.Regexp, out *pathTrigger) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op == syntax.OpAlternate {
		for _, sub := range re.Sub {
			if !classifyPathNode(sub, out) {
				return false
			}
		}
		return true
	}
	if classifyPathBranchDir(re, false, out) {
		return true
	}
	if isBasenameOnlyBranch(re) {
		out.nameOnly = true
		if !out.nameHintsUnbounded {
			if hints := syntaxRequiredASCIIHints(re); len(hints) > 0 {
				out.nameHints = append(out.nameHints, hints...)
			} else {
				out.nameHints = nil
				out.nameHintsUnbounded = true
			}
		}
		return true
	}
	return false
}

type pathTokKind uint8

const (
	ptOther pathTokKind = iota
	ptSlash
	ptBegin
	ptEnd
	ptOptSlash     // optional group ending in a slash (e.g. (?:private/)?)
	ptOptSlashLead // optional/star group starting with a slash (e.g. (?:/sub)? or (/[^/]+)*)
)

type pathTok struct {
	kind pathTokKind
	re   *syntax.Regexp
	lit  string // for ptOther when split from OpLiteral
}

func isSlashCharClass(re *syntax.Regexp) bool {
	if re.Op != syntax.OpCharClass {
		return false
	}
	for i := 0; i+1 < len(re.Rune); i += 2 {
		if re.Rune[i] <= '/' && '/' <= re.Rune[i+1] {
			return true
		}
	}
	return false
}

func nodeStartsWithSlash(re *syntax.Regexp) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune) > 0 && re.Rune[0] == '/'
	case syntax.OpCharClass:
		return isSlashCharClass(re)
	case syntax.OpPlus:
		return len(re.Sub) == 1 && nodeStartsWithSlash(re.Sub[0])
	case syntax.OpConcat:
		if len(re.Sub) == 0 {
			return false
		}
		return nodeStartsWithSlash(re.Sub[0])
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, sub := range re.Sub {
			if !nodeStartsWithSlash(sub) {
				return false
			}
		}
		return true
	}
	return false
}

func nodeEndsInSlash(re *syntax.Regexp) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune) > 0 && re.Rune[len(re.Rune)-1] == '/'
	case syntax.OpCharClass:
		return isSlashCharClass(re)
	case syntax.OpPlus:
		return len(re.Sub) == 1 && nodeEndsInSlash(re.Sub[0])
	case syntax.OpConcat:
		if len(re.Sub) == 0 {
			return false
		}
		return nodeEndsInSlash(re.Sub[len(re.Sub)-1])
	case syntax.OpAlternate:
		if len(re.Sub) == 0 {
			return false
		}
		for _, sub := range re.Sub {
			if !nodeEndsInSlash(sub) {
				return false
			}
		}
		return true
	}
	return false
}

func isBeginOrSlashAlt(re *syntax.Regexp) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpAlternate || len(re.Sub) == 0 {
		return false
	}
	for _, sub := range re.Sub {
		for sub.Op == syntax.OpCapture && len(sub.Sub) == 1 {
			sub = sub.Sub[0]
		}
		if sub.Op == syntax.OpBeginText || nodeEndsInSlash(sub) {
			continue
		}
		return false
	}
	return true
}

func flattenPathTokens(re *syntax.Regexp, dst []pathTok) []pathTok {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			dst = flattenPathTokens(sub, dst)
		}
		return dst
	case syntax.OpBeginText:
		return append(dst, pathTok{kind: ptBegin})
	case syntax.OpEndText:
		return append(dst, pathTok{kind: ptEnd})
	case syntax.OpLiteral:
		s := string(re.Rune)
		start := 0
		for i := 0; i < len(s); i++ {
			if s[i] == '/' {
				if i > start {
					dst = append(dst, pathTok{kind: ptOther, lit: s[start:i]})
				}
				dst = append(dst, pathTok{kind: ptSlash})
				start = i + 1
			}
		}
		if start < len(s) {
			dst = append(dst, pathTok{kind: ptOther, lit: s[start:]})
		}
		return dst
	case syntax.OpCharClass:
		if isSlashCharClass(re) {
			return append(dst, pathTok{kind: ptSlash})
		}
	case syntax.OpPlus:
		if len(re.Sub) == 1 && nodeEndsInSlash(re.Sub[0]) {
			if sub := re.Sub[0]; sub.Op == syntax.OpLiteral && len(sub.Rune) == 1 && sub.Rune[0] == '/' {
				return append(dst, pathTok{kind: ptSlash})
			}
		}
	case syntax.OpQuest:
		if len(re.Sub) == 1 && nodeEndsInSlash(re.Sub[0]) {
			return append(dst, pathTok{kind: ptOptSlash, re: re})
		}
		if len(re.Sub) == 1 && nodeStartsWithSlash(re.Sub[0]) {
			return append(dst, pathTok{kind: ptOptSlashLead, re: re})
		}
	case syntax.OpStar:
		if len(re.Sub) == 1 && nodeStartsWithSlash(re.Sub[0]) {
			return append(dst, pathTok{kind: ptOptSlashLead, re: re})
		}
	case syntax.OpAlternate:
		if isBeginOrSlashAlt(re) {
			return append(dst, pathTok{kind: ptBegin})
		}
	}
	return append(dst, pathTok{kind: ptOther, re: re})
}

func expandSyntaxLits(re *syntax.Regexp, limit int) ([]string, bool) {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpEmptyMatch:
		return []string{""}, true
	case syntax.OpLiteral:
		var b strings.Builder
		for _, r := range re.Rune {
			if r >= 0x80 || r == '/' {
				return nil, false
			}
			b.WriteByte(lower(byte(r)))
		}
		return []string{b.String()}, true
	case syntax.OpCharClass:
		var out []string
		for i := 0; i+1 < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if hi >= 0x80 || hi-lo > 16 {
				return nil, false
			}
			for r := lo; r <= hi; r++ {
				if r == '/' {
					return nil, false
				}
				out = append(out, string(lower(byte(r))))
				if len(out) > limit {
					return nil, false
				}
			}
		}
		return out, len(out) > 0
	case syntax.OpQuest:
		if len(re.Sub) != 1 {
			return nil, false
		}
		sub, ok := expandSyntaxLits(re.Sub[0], limit)
		if !ok || len(sub)+1 > limit {
			return nil, false
		}
		return append([]string{""}, sub...), true
	case syntax.OpAlternate:
		var out []string
		for _, s := range re.Sub {
			sub, ok := expandSyntaxLits(s, limit)
			if !ok || len(out)+len(sub) > limit {
				return nil, false
			}
			out = append(out, sub...)
		}
		return out, len(out) > 0
	case syntax.OpConcat:
		acc := []string{""}
		for _, s := range re.Sub {
			sub, ok := expandSyntaxLits(s, limit)
			if !ok || len(acc)*len(sub) > limit {
				return nil, false
			}
			next := make([]string, 0, len(acc)*len(sub))
			for _, a := range acc {
				for _, b := range sub {
					next = append(next, a+b)
				}
			}
			acc = next
		}
		return acc, len(acc) > 0
	}
	return nil, false
}

func expandTokSliceLits(toks []pathTok, limit int) ([]string, bool) {
	acc := []string{""}
	for _, t := range toks {
		if t.kind != ptOther {
			return nil, false
		}
		var sub []string
		if t.re == nil {
			var b strings.Builder
			for i := 0; i < len(t.lit); i++ {
				if t.lit[i] >= 0x80 || t.lit[i] == '/' {
					return nil, false
				}
				b.WriteByte(lower(t.lit[i]))
			}
			sub = []string{b.String()}
		} else {
			var ok bool
			sub, ok = expandSyntaxLits(t.re, limit)
			if !ok {
				return nil, false
			}
		}
		if len(acc)*len(sub) > limit {
			return nil, false
		}
		next := make([]string, 0, len(acc)*len(sub))
		for _, a := range acc {
			for _, b := range sub {
				next = append(next, a+b)
			}
		}
		acc = next
	}
	for _, s := range acc {
		if s == "" {
			return nil, false
		}
	}
	return acc, len(acc) > 0
}

func leadingASCIIPrefix(toks []pathTok) string {
	var b strings.Builder
	for _, t := range toks {
		if t.kind != ptOther {
			break
		}
		if t.re == nil {
			for i := 0; i < len(t.lit); i++ {
				if t.lit[i] >= 0x80 || t.lit[i] == '/' {
					return b.String()
				}
				b.WriteByte(lower(t.lit[i]))
			}
			continue
		}
		re := t.re
		for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
			re = re.Sub[0]
		}
		if re.Op == syntax.OpLiteral {
			for _, r := range re.Rune {
				if r >= 0x80 || r == '/' {
					return b.String()
				}
				b.WriteByte(lower(byte(r)))
			}
			continue
		}
		break
	}
	return b.String()
}

func classifySegChunk(toks []pathTok, out *pathTrigger) bool {
	if len(toks) == 0 {
		return false
	}
	if lits, ok := expandTokSliceLits(toks, 16); ok {
		out.dirExact = append(out.dirExact, lits...)
		return true
	}
	if len(toks) == 1 && toks[0].re != nil {
		re := toks[0].re
		for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
			re = re.Sub[0]
		}
		if re.Op == syntax.OpAlternate && len(re.Sub) > 0 {
			var subOut pathTrigger
			for _, alt := range re.Sub {
				altToks := flattenPathTokens(alt, nil)
				if !classifySegChunk(altToks, &subOut) {
					return false
				}
			}
			out.dirExact = append(out.dirExact, subOut.dirExact...)
			out.dirPrefix = append(out.dirPrefix, subOut.dirPrefix...)
			return true
		}
	}
	if pre := leadingASCIIPrefix(toks); len(pre) >= 3 {
		out.dirPrefix = append(out.dirPrefix, pre)
		return true
	}
	return false
}

func classifyPathBranchDir(re *syntax.Regexp, segStart bool, out *pathTrigger) bool {
	toks := flattenPathTokens(re, nil)
	startKnown := segStart
	segFrom := 0
	for i, tok := range toks {
		switch tok.kind {
		case ptBegin:
			startKnown = true
			segFrom = i + 1
		case ptOptSlash:
			// After an optional slash-ended prefix following a boundary, we remain at a segment boundary.
			if startKnown && segFrom == i {
				segFrom = i + 1
			} else {
				startKnown = false
				segFrom = i + 1
			}
		case ptOptSlashLead:
			// An optional/star slash-prefixed group followed by a slash guarantees a '/' immediately here.
			if i+1 < len(toks) && toks[i+1].kind == ptSlash {
				chunk := toks[segFrom:i]
				if len(chunk) > 0 && startKnown {
					if classifySegChunk(chunk, out) {
						return true
					}
				}
			}
			startKnown = false
			segFrom = i + 1
		case ptSlash:
			chunk := toks[segFrom:i]
			if len(chunk) > 0 {
				if startKnown {
					if classifySegChunk(chunk, out) {
						return true
					}
				} else {
					if lits, ok := expandTokSliceLits(chunk, 16); ok {
						allLong := true
						for _, s := range lits {
							if len(s) < 3 {
								allLong = false
								break
							}
						}
						if allLong {
							out.dirSuffix = append(out.dirSuffix, lits...)
							return true
						}
					}
				}
			}
			startKnown = true
			segFrom = i + 1
		case ptOther:
			if tok.re != nil {
				sub := tok.re
				for sub.Op == syntax.OpCapture && len(sub.Sub) == 1 {
					sub = sub.Sub[0]
				}
				if sub.Op == syntax.OpAlternate && len(sub.Sub) > 0 {
					atBoundary := startKnown && segFrom == i
					var subOut pathTrigger
					allDir := true
					for _, alt := range sub.Sub {
						if !classifyPathBranchDir(alt, atBoundary, &subOut) {
							allDir = false
							break
						}
					}
					if allDir {
						out.dirExact = append(out.dirExact, subOut.dirExact...)
						out.dirPrefix = append(out.dirPrefix, subOut.dirPrefix...)
						out.dirSuffix = append(out.dirSuffix, subOut.dirSuffix...)
						return true
					}
				}
			}
		}
	}
	return false
}

func syntaxCanMatchSlash(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return true
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			if r == '/' {
				return true
			}
		}
		return false
	case syntax.OpCharClass:
		return isSlashCharClass(re)
	case syntax.OpBeginText, syntax.OpEndText, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpEmptyMatch:
		return false
	default:
		for _, sub := range re.Sub {
			if syntaxCanMatchSlash(sub) {
				return true
			}
		}
		return false
	}
}

func isBasenameOnlyBranch(re *syntax.Regexp) bool {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	var subs []*syntax.Regexp
	if re.Op == syntax.OpConcat {
		subs = re.Sub
	} else {
		subs = []*syntax.Regexp{re}
	}
	// Strip trailing $ anchors; must have at least one.
	endCount := 0
	for len(subs) > 0 && subs[len(subs)-1].Op == syntax.OpEndText {
		subs = subs[:len(subs)-1]
		endCount++
	}
	if endCount == 0 || len(subs) == 0 {
		return false
	}
	// Optional leading delimiter group matching ^, /, or .*(.|−|/).
	rest := subs
	first := subs[0]
	for first.Op == syntax.OpCapture && len(first.Sub) == 1 {
		first = first.Sub[0]
	}
	if isBeginOrSlashAlt(first) || isVaultPrefixAlt(first) {
		rest = subs[1:]
	}
	if len(rest) == 0 {
		return false
	}
	for _, s := range rest {
		if syntaxCanMatchSlash(s) {
			return false
		}
	}
	return true
}

func isVaultPrefixAlt(re *syntax.Regexp) bool {
	if re.Op != syntax.OpAlternate || len(re.Sub) != 2 {
		return false
	}
	a, b := re.Sub[0], re.Sub[1]
	if a.Op != syntax.OpBeginText {
		a, b = b, a
	}
	if a.Op != syntax.OpBeginText || b.Op != syntax.OpConcat || len(b.Sub) != 2 {
		return false
	}
	if b.Sub[0].Op != syntax.OpStar || len(b.Sub[0].Sub) != 1 || b.Sub[0].Sub[0].Op != syntax.OpAnyCharNotNL {
		return false
	}
	// Last element must be a single-char class or alt containing '/' (and e.g. '.' or '-').
	last := b.Sub[1]
	for last.Op == syntax.OpCapture && len(last.Sub) == 1 {
		last = last.Sub[0]
	}
	return last.Op == syntax.OpCharClass && isSlashCharClass(last)
}

func syntaxRequiredASCIIHints(re *syntax.Regexp) []string {
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	switch re.Op {
	case syntax.OpLiteral:
		var b strings.Builder
		for _, r := range re.Rune {
			if r >= 0x80 || r == '/' {
				return nil
			}
			b.WriteByte(lower(byte(r)))
		}
		if b.Len() >= 2 {
			return []string{b.String()}
		}
		return nil
	case syntax.OpAlternate:
		var out []string
		for _, sub := range re.Sub {
			h := syntaxRequiredASCIIHints(sub)
			if len(h) == 0 || len(out)+len(h) > 16 {
				return nil
			}
			out = append(out, h...)
		}
		return out
	case syntax.OpConcat:
		var bestLit string
		var cur strings.Builder
		var bestGroup []string
		flush := func() {
			if cur.Len() > len(bestLit) {
				bestLit = cur.String()
			}
			cur.Reset()
		}
		for _, sub := range re.Sub {
			s := sub
			for s.Op == syntax.OpCapture && len(s.Sub) == 1 {
				s = s.Sub[0]
			}
			if s.Op == syntax.OpLiteral {
				for _, r := range s.Rune {
					if r >= 0x80 || r == '/' {
						flush()
						continue
					}
					cur.WriteByte(lower(byte(r)))
				}
				continue
			}
			flush()
			if gh := syntaxRequiredASCIIHints(s); len(gh) > 0 && (len(bestGroup) == 0 || len(gh) < len(bestGroup)) {
				bestGroup = gh
			}
		}
		flush()
		if len(bestLit) >= 2 {
			return []string{bestLit}
		}
		return bestGroup
	}
	return nil
}

func hasPrefixFoldASCII(s, lowerPre string) bool {
	if len(s) < len(lowerPre) {
		return false
	}
	for i := range len(lowerPre) {
		if lower(s[i]) != lowerPre[i] {
			return false
		}
	}
	return true
}

func hasSuffixFoldASCII(s, lowerSuf string) bool {
	n := len(lowerSuf)
	if len(s) < n {
		return false
	}
	off := len(s) - n
	for i := range n {
		if lower(s[off+i]) != lowerSuf[i] {
			return false
		}
	}
	return true
}

func (ix *iconIndex) lookupDirExact(seg string) bool {
	var buf [64]byte
	_, ok := ix.pathDirExact[lowerKey(seg, &buf)]
	return ok
}

func (ix *iconIndex) segMayMatchPathRule(seg string) bool {
	c0 := lower(seg[0])
	cl := lower(seg[len(seg)-1])
	if c0 < 128 {
		if cl < 128 && ix.pathDirExactLastMask[cl] && ix.pathDirExactMask[c0]&(uint64(1)<<min(len(seg), 63)) != 0 {
			if ix.lookupDirExact(seg) {
				return true
			}
		}
		if ix.pathDirPrefixMask[c0] {
			for _, pre := range ix.pathDirPrefixes {
				if hasPrefixFoldASCII(seg, pre) {
					return true
				}
			}
		}
	}
	if cl < 128 && ix.pathDirSuffixMask[cl] {
		for _, suf := range ix.pathDirSuffixes {
			if hasSuffixFoldASCII(seg, suf) {
				return true
			}
		}
	}
	return false
}

// scanIconPath inspects p in a single pass, locating the last slash, detecting
// backslashes or ASCII-folding Unicode runes (ſ/K), and checking whether any
// directory segment can trigger a directory-dependent path rule.
func (ix *iconIndex) scanIconPath(p string) (lastSlash int, special bool, dirHit bool) {
	lastSlash = -1
	dirHit = ix.pathFallback
	segStart := 0
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '/' {
			if !dirHit && i > segStart {
				dirHit = ix.segMayMatchPathRule(p[segStart:i])
			}
			lastSlash = i
			segStart = i + 1
			continue
		}
		if c < 0x80 {
			if c == '\\' {
				return 0, true, false
			}
			continue
		}
		if c == 0xc5 && i+1 < len(p) && p[i+1] == 0xbf {
			return 0, true, false
		}
		if c == 0xe2 && i+2 < len(p) && p[i+1] == 0x84 && p[i+2] == 0xaa {
			return 0, true, false
		}
	}
	return lastSlash, false, dirHit
}

func (ix *iconIndex) matchNameOnlyPath(name string) int {
	if len(ix.pathNameRules) == 0 {
		return -1
	}
	sMask := asciiHintMask(name)
	var slashName string
	for _, r := range ix.pathNameRules {
		if !matchesAnyHint(name, sMask, r.hints) {
			continue
		}
		if slashName == "" {
			slashName = "/" + name
		}
		if ix.entryRegex(r).MatchString(slashName) {
			return r.idx
		}
	}
	return -1
}

const maxFileIconCache = 4096

// fileIconRuleOf caches basename -> matched rule index for paths that do not
// match any directory-dependent path rule. Bounded to maxFileIconCache entries.
var fileIconRuleOf = map[string]int{}

// matchFileIcon returns the rule of the file at p, as file-icons' path
// strategy finds it: by the path, then by the name without a backup's or
// a template's suffix, then by the whole name where that matched nothing
// of priority.
func matchFileIcon(p string) int {
	ix := fileIconIdx()
	if p == "" || p[len(p)-1] == '/' {
		return ix.matchFileIconUncached(p)
	}
	lastSlash, special, dirHit := ix.scanIconPath(p)
	if special {
		return ix.matchFileIconUncached(p)
	}
	name := p
	if lastSlash >= 0 {
		name = p[lastSlash+1:]
	}
	if dirHit {
		pathStr := p
		if p[0] != '/' {
			pathStr = "/" + p
		}
		if i := ix.matchPath(pathStr); i >= 0 {
			filtered := stripFileIconSuffixes(name)
			if filtered != name && fileIconRules[i].priority < 1 {
				i = ix.matchName(name)
			}
			return i
		}
	}
	if i, ok := fileIconRuleOf[name]; ok {
		return i
	}
	i := ix.matchNameOnlyPath(name)
	filtered := stripFileIconSuffixes(name)
	if i < 0 {
		i = ix.matchName(filtered)
	}
	if filtered != name && (i < 0 || fileIconRules[i].priority < 1) {
		i = ix.matchName(name)
	}
	if len(fileIconRuleOf) >= maxFileIconCache {
		clear(fileIconRuleOf)
	}
	fileIconRuleOf[name] = i
	return i
}

func (ix *iconIndex) matchFileIconUncached(p string) int {
	name := path.Base(p)
	filtered := stripFileIconSuffixes(name)
	pathStr := p
	if !strings.HasPrefix(pathStr, "/") {
		pathStr = "/" + pathStr
	}
	i := ix.matchPath(pathStr)
	if i < 0 {
		i = ix.matchName(filtered)
	}
	if filtered != name && (i < 0 || fileIconRules[i].priority < 1) {
		i = ix.matchName(name)
	}
	return i
}

func fileIcon(p string, dark bool) rowIcon {
	name, colour := "text", ""
	if p != "" {
		slash := p
		if filepath.Separator != '/' {
			slash = filepath.ToSlash(p)
		}
		if i := matchFileIcon(slash); i >= 0 {
			r := fileIconRules[i]
			name, colour = r.icon, r.light
			if dark {
				colour = r.dark
			}
		}
	}
	g := fileIconGlyphs[name]
	ensureIconFont(g.font)
	ic := rowIcon{font: fileIconFamily(g.font), char: g.char, scale: float32(g.size / 16)}
	if c, ok := fileIconColours[colour]; ok {
		if dark {
			ic.color = style.Hex(c[0])
		} else {
			ic.color = style.Hex(c[1])
		}
	}
	return ic
}

func (a *app) fileIcon(p string) rowIcon {
	if a.set.FileIcons == fileIconsPierre {
		return pierreFileIcon(p, a.scheme.dark)
	}
	return fileIcon(p, a.scheme.dark)
}

func (a *app) folderIcon(open bool) rowIcon {
	if a.set.FileIcons == fileIconsPierre {
		return pierreFolderIcon(open, a.scheme.accent)
	}
	if open {
		return rowIcon{svg: folderOpenIcon, color: a.scheme.accent}
	}
	return rowIcon{svg: folderIcon}
}
