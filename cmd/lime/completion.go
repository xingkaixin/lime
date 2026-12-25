package main

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
	"weak"

	"github.com/egoist/mygo/ui/editor"
)

// completeSizeLimit is Sublime Text's auto_complete_size_limit: a larger
// text has no words to complete, nor completes as it is typed.
const completeSizeLimit = 4 << 20

// syncScanLimit is the largest text scanned for words while completions
// wait, in about a millisecond. A larger one is scanned in the
// background, and its words as last found serve meanwhile.
const syncScanLimit = 128 << 10

type wordList struct {
	version uint64
	rev     uint64
	chars   string
	snap    editor.Snapshot
	tbl     [256]bool
	words   []string
	index   map[string]int
	counts  []int
	first   []int
	order   []int
	dead    int
	spare   weak.Pointer[wordList]
}

func (w *wordList) has(word, exclude string) bool {
	i, ok := w.index[word]
	if !ok {
		return false
	}
	c := w.counts[i]
	if exclude != "" && word == exclude {
		return c > 1
	}
	return c > 0
}

var noWords wordList

func makeASCIIWordTable(chars string) (tbl [256]bool) {
	for c := byte('a'); c <= 'z'; c++ {
		tbl[c] = true
	}
	for c := byte('A'); c <= 'Z'; c++ {
		tbl[c] = true
	}
	for c := byte('0'); c <= '9'; c++ {
		tbl[c] = true
	}
	tbl['_'] = true
	for i := 0; i < len(chars); i++ {
		if chars[i] < utf8.RuneSelf {
			tbl[chars[i]] = true
		}
	}
	return tbl
}

func (w *wordList) addWordAt(word string, pos int) {
	if idx, ok := w.index[word]; ok {
		w.counts[idx]++
		return
	}
	cloned := strings.Clone(word)
	idx := len(w.words)
	w.index[cloned] = idx
	w.words = append(w.words, cloned)
	w.counts = append(w.counts, 1)
	w.first = append(w.first, pos)
	w.order = append(w.order, idx)
	w.rev++
}

func (w *wordList) removeWord(word string) {
	idx, ok := w.index[word]
	if !ok || w.counts[idx] <= 0 {
		return
	}
	w.counts[idx]--
	if w.counts[idx] == 0 {
		w.dead++
		w.rev++
	}
}

func scanWordsText(text string, baseOff int, chars string, tbl *[256]bool, onWord func(word string, pos int)) {
	n := len(text)
	for i := 0; i < n; {
		b := text[i]
		if b < utf8.RuneSelf {
			if !tbl[b] {
				i++
				continue
			}
			j := i + 1
			for j < n {
				c := text[j]
				if c < utf8.RuneSelf {
					if !tbl[c] {
						break
					}
					j++
				} else {
					r, rw := utf8.DecodeRuneInString(text[j:])
					if !isWordRune(r, chars) {
						break
					}
					j += rw
				}
			}
			// A word of one character completes nothing, and numbers, which
			// typing would otherwise complete, take Enter from a new line.
			if j > i+1 && (b < '0' || b > '9') {
				onWord(text[i:j], baseOff+i)
			}
			i = j
			continue
		}
		r, rw := utf8.DecodeRuneInString(text[i:])
		if !isWordRune(r, chars) {
			i += rw
			continue
		}
		j := i + rw
		for j < n {
			c := text[j]
			if c < utf8.RuneSelf {
				if !tbl[c] {
					break
				}
				j++
			} else {
				r2, rw2 := utf8.DecodeRuneInString(text[j:])
				if !isWordRune(r2, chars) {
					break
				}
				j += rw2
			}
		}
		if j > i+rw && !unicode.IsDigit(r) {
			onWord(text[i:j], baseOff+i)
		}
		i = j
	}
}

func scanWordsRange(s editor.Snapshot, start, end int, chars string, tbl *[256]bool, onWord func(word string, pos int)) {
	if start >= end {
		return
	}
	var carry []byte
	carryStart := 0
	chunkOff := start
	rem := end - start
	s.Chunks(start, end, func(chunk string) bool {
		rem -= len(chunk)
		if len(carry) > 0 {
			// Finish any word that started at the end of a previous chunk.
			j := 0
			for j < len(chunk) {
				c := chunk[j]
				if c < utf8.RuneSelf {
					if !tbl[c] {
						break
					}
					j++
				} else {
					r, rw := utf8.DecodeRuneInString(chunk[j:])
					if !isWordRune(r, chars) {
						break
					}
					j += rw
				}
			}
			carry = append(carry, chunk[:j]...)
			if j == len(chunk) {
				chunkOff += len(chunk)
				return true
			}
			scanWordsText(string(carry), carryStart, chars, tbl, onWord)
			carry = carry[:0]
			chunk = chunk[j:]
			chunkOff += j
		}
		if len(chunk) == 0 {
			return true
		}
		if rem == 0 {
			scanWordsText(chunk, chunkOff, chars, tbl, onWord)
			chunkOff += len(chunk)
			return true
		}
		// If the chunk ends mid-word, hold the tail until the next chunk or EOF.
		cut := len(chunk)
		for cut > 0 {
			if chunk[cut-1] < utf8.RuneSelf {
				if !tbl[chunk[cut-1]] {
					break
				}
				cut--
			} else {
				r, rw := utf8.DecodeLastRuneInString(chunk[:cut])
				if !isWordRune(r, chars) {
					break
				}
				cut -= rw
			}
		}
		if cut > 0 {
			scanWordsText(chunk[:cut], chunkOff, chars, tbl, onWord)
		}
		if cut < len(chunk) {
			carry = append(carry[:0], chunk[cut:]...)
			carryStart = chunkOff + cut
		}
		chunkOff += len(chunk)
		return true
	})
	if len(carry) > 0 {
		scanWordsText(string(carry), carryStart, chars, tbl, onWord)
	}
}

func scanWords(s editor.Snapshot, chars string) *wordList {
	w := &wordList{version: s.Version(), chars: chars, index: make(map[string]int)}
	if s.Len() > completeSizeLimit {
		return w
	}
	w.snap = s
	w.tbl = makeASCIIWordTable(chars)
	scanWordsRange(s, 0, s.Len(), chars, &w.tbl, w.addWordAt)
	return w
}

func isUTF8Cont(b byte) bool {
	return b&0xc0 == 0x80
}

func snapshotByteAt(s editor.Snapshot, off int) byte {
	var b byte
	s.Chunks(off, off+1, func(chunk string) bool {
		if len(chunk) > 0 {
			b = chunk[0]
			return false
		}
		return true
	})
	return b
}

func snapshotCopy(dst []byte, s editor.Snapshot, start, end int) []byte {
	n := 0
	s.Chunks(start, end, func(chunk string) bool {
		n += copy(dst[n:], chunk)
		return n < len(dst)
	})
	return dst[:n]
}

func expandWordLeft(s editor.Snapshot, off int, chars string, tbl *[256]bool, maxBack int) (int, bool) {
	pos := off
	var buf [256]byte
	step := 64
	for pos > 0 {
		if off-pos > maxBack {
			return 0, false
		}
		start := max(0, pos-step)
		step = len(buf)
		data := snapshotCopy(buf[:], s, start, pos)
		i := len(data)
		for i > 0 {
			c := data[i-1]
			if c < utf8.RuneSelf {
				if !tbl[c] {
					return start + i, true
				}
				i--
				continue
			}
			// Keep at least 4 bytes before decoding so a block boundary never splits a UTF-8 rune.
			if i < 4 && start > 0 {
				break
			}
			r, rw := utf8.DecodeLastRune(data[:i])
			if !isWordRune(r, chars) {
				return start + i, true
			}
			i -= rw
		}
		pos = start + i
	}
	if off-pos > maxBack {
		return 0, false
	}
	return pos, true
}

func expandWordRight(s editor.Snapshot, off int, chars string, tbl *[256]bool, maxFwd int) (int, bool) {
	n := s.Len()
	pos := off
	var buf [256]byte
	step := 64
	for pos < n {
		if pos-off > maxFwd {
			return 0, false
		}
		end := min(n, pos+step)
		step = len(buf)
		data := snapshotCopy(buf[:], s, pos, end)
		i := 0
		for i < len(data) {
			c := data[i]
			if c < utf8.RuneSelf {
				if !tbl[c] {
					return pos + i, true
				}
				i++
				continue
			}
			if len(data)-i < 4 && end < n {
				break
			}
			r, rw := utf8.DecodeRune(data[i:])
			if !isWordRune(r, chars) {
				return pos + i, true
			}
			i += rw
		}
		pos += i
	}
	if pos-off > maxFwd {
		return 0, false
	}
	return pos, true
}

func (w *wordList) update(s editor.Snapshot, chars string) bool {
	old := w.snap
	oldLen, newLen := old.Len(), s.Len()
	if w.chars != chars || oldLen == 0 || newLen == 0 || newLen > completeSizeLimit {
		return false
	}
	cp := commonPrefix(old, s, min(oldLen, newLen))
	if cp == oldLen && cp == newLen {
		w.version = s.Version()
		w.snap = s
		return true
	}
	cs := commonSuffix(old, s, cp)
	oldEnd, newEnd := oldLen-cs, newLen-cs
	maxSpan := min(max(4096, newLen/4), syncScanLimit)
	if (oldEnd-cp)+(newEnd-cp) > maxSpan {
		return false
	}
	// Byte-level prefix/suffix diffs can split a multi-byte UTF-8 rune.
	for steps := 0; steps < 4 && cp > 0; steps++ {
		if (cp < oldLen && isUTF8Cont(snapshotByteAt(old, cp))) || (cp < newLen && isUTF8Cont(snapshotByteAt(s, cp))) {
			cp--
		} else {
			break
		}
	}
	for steps := 0; steps < 4 && oldEnd < oldLen; steps++ {
		if isUTF8Cont(snapshotByteAt(old, oldEnd)) {
			oldEnd++
			newEnd++
		} else {
			break
		}
	}
	left, ok := expandWordLeft(old, cp, w.chars, &w.tbl, maxSpan/2)
	if !ok {
		return false
	}
	oldRight, ok := expandWordRight(old, oldEnd, w.chars, &w.tbl, maxSpan/2)
	if !ok {
		return false
	}
	newRight := newEnd + (oldRight - oldEnd)
	if (oldRight-left)+(newRight-left) > maxSpan {
		return false
	}
	lo := sort.Search(len(w.order), func(k int) bool { return w.first[w.order[k]] >= left })
	hi := lo + sort.Search(len(w.order)-lo, func(k int) bool { return w.first[w.order[lo+k]] >= oldRight })
	scanWordsRange(old, left, oldRight, w.chars, &w.tbl, func(word string, _ int) {
		w.removeWord(word)
	})
	for _, idx := range w.order[lo:hi] {
		w.first[idx] = -1
	}
	if delta := newRight - oldRight; delta != 0 {
		for _, idx := range w.order[hi:] {
			w.first[idx] += delta
		}
	}
	var newMid []int
	var movedFromTail map[int]bool
	scanWordsRange(s, left, newRight, w.chars, &w.tbl, func(word string, pos int) {
		idx, ok := w.index[word]
		if !ok {
			cloned := strings.Clone(word)
			idx = len(w.words)
			w.index[cloned] = idx
			w.words = append(w.words, cloned)
			w.counts = append(w.counts, 1)
			w.first = append(w.first, pos)
			w.rev++
			newMid = append(newMid, idx)
			return
		}
		wasDead := w.counts[idx] == 0
		if wasDead {
			w.dead--
			w.rev++
		}
		w.counts[idx]++
		if wasDead || w.first[idx] < 0 {
			w.first[idx] = pos
			newMid = append(newMid, idx)
		} else if w.first[idx] >= newRight {
			w.first[idx] = pos
			newMid = append(newMid, idx)
			if movedFromTail == nil {
				movedFromTail = make(map[int]bool)
			}
			movedFromTail[idx] = true
			w.rev++
		}
	})
	for _, idx := range w.order[lo:hi] {
		if w.counts[idx] > 0 && w.first[idx] < 0 {
			// Deleted the first occurrence of a word that still exists later; rescan to preserve exact order.
			return false
		}
	}
	if !slices.Equal(w.order[lo:hi], newMid) {
		w.rev++
	}
	if movedFromTail == nil && len(newMid) == hi-lo {
		copy(w.order[lo:hi], newMid)
	} else {
		tailStart := hi
		tailLen := len(w.order) - tailStart
		if movedFromTail != nil {
			dst := tailStart
			for _, idx := range w.order[tailStart:] {
				if !movedFromTail[idx] {
					w.order[dst] = idx
					dst++
				}
			}
			tailLen = dst - tailStart
		}
		newOrderLen := lo + len(newMid) + tailLen
		if newOrderLen > cap(w.order) {
			grown := make([]int, newOrderLen, max(newOrderLen, cap(w.order)*2))
			copy(grown, w.order[:lo])
			copy(grown[lo:], newMid)
			copy(grown[lo+len(newMid):], w.order[tailStart:tailStart+tailLen])
			w.order = grown
		} else {
			w.order = w.order[:max(len(w.order), newOrderLen)]
			copy(w.order[lo+len(newMid):newOrderLen], w.order[tailStart:tailStart+tailLen])
			copy(w.order[lo:lo+len(newMid)], newMid)
			w.order = w.order[:newOrderLen]
		}
	}
	w.version = s.Version()
	w.snap = s
	return !(w.dead > len(w.words)/2 && len(w.words) > 256)
}

func (w *wordList) backgroundWords(s editor.Snapshot, chars string) *wordList {
	if w == nil || s.Len() > completeSizeLimit || w.chars != chars {
		return scanWords(s, chars)
	}
	// The menu still reads w. Reuse the list it replaced when available,
	// without keeping a second large index alive between edits.
	next := w.spare.Value()
	if next == nil {
		next = new(wordList)
		*next = *w
		next.words = slices.Clone(w.words)
		next.index = maps.Clone(w.index)
		next.counts = slices.Clone(w.counts)
		next.first = slices.Clone(w.first)
		next.order = slices.Clone(w.order)
	}
	if !next.update(s, chars) {
		next = scanWords(s, chars)
	}
	next.spare = weak.Make(w)
	return next
}

func (a *app) wordList(d *doc) *wordList {
	s := d.st.Buffer.Snapshot()
	chars := wordChars(d.st.Buffer)
	w := d.words
	switch {
	case w != nil && w.version == s.Version() && w.chars == chars || d.scanning:
	case (s.Len() <= syncScanLimit || a.win == nil) && w != nil && w.update(s, chars):
	case s.Len() <= syncScanLimit || a.win == nil:
		w = scanWords(s, chars)
		d.words = w
	default:
		d.scanning = true
		go func() {
			found := w.backgroundWords(s, chars)
			a.win.Update(func() {
				d.words, d.scanning = found, false
				// The completions asked for meanwhile get the words found.
				if r := d.asked; (r.Explicit || r.Prefix != "") && d == a.current() && d.st.Buffer.Version() == r.Version && d.st.Cursor() == r.Offset {
					a.complete(d, r)
				}
			})
		}()
	}
	if w == nil {
		return &noWords
	}
	return w
}

type tabWords struct {
	lists []*wordList
	revs  []uint64
	words []string
	has   map[string]bool
}

func (a *app) otherWords(d *doc) *tabWords {
	var lists []*wordList
	var revs []uint64
	for _, o := range a.allDocs() {
		if o != d && o.kind == textDoc {
			w := a.wordList(o)
			lists = append(lists, w)
			revs = append(revs, w.rev)
		}
	}
	if a.others == nil || !slices.Equal(lists, a.others.lists) || !slices.Equal(revs, a.others.revs) {
		t := &tabWords{lists: lists, revs: revs, has: make(map[string]bool)}
		for _, w := range lists {
			for _, i := range w.order {
				word := w.words[i]
				if !t.has[word] {
					t.has[word] = true
					t.words = append(t.words, word)
				}
			}
		}
		a.others = t
	}
	return a.others
}

func wordChars(b *editor.Buffer) string {
	if l := b.Language(); l != nil {
		return l.WordChars
	}
	return ""
}

func wordStart(s string, i int, chars string) int {
	for i > 0 {
		r, n := utf8.DecodeLastRuneInString(s[:i])
		if !isWordRune(r, chars) {
			break
		}
		i -= n
	}
	return i
}

// matchesPrefix reports whether s contains all characters of prefix in order,
// ignoring case, matching editor.State's completion subsequence filter.
func matchesPrefix(prefix, s string) bool {
	if prefix == "" {
		return true
	}
	pi := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		p := prefix[pi]
		if c >= utf8.RuneSelf || p >= utf8.RuneSelf {
			return matchesPrefixUnicode(prefix[pi:], s[i:])
		}
		if lower(c) == lower(p) {
			pi++
			if pi == len(prefix) {
				return true
			}
		}
	}
	return false
}

func matchesPrefixUnicode(prefix, s string) bool {
	if prefix == "" {
		return true
	}
	pi := 0
	pr, pn := utf8.DecodeRuneInString(prefix)
	pl := unicode.ToLower(pr)
	for _, r := range s {
		if unicode.ToLower(r) == pl {
			pi += pn
			if pi == len(prefix) {
				return true
			}
			pr, pn = utf8.DecodeRuneInString(prefix[pi:])
			pl = unicode.ToLower(pr)
		}
	}
	return false
}

// complete answers d's request for completions with the words of the
// window's tabs, d's first, as Sublime Text's auto_complete does.
func (a *app) complete(d *doc, r editor.CompletionRequest) {
	b := d.st.Buffer
	p := b.Pos(r.Offset)
	if !r.Explicit && (!a.set.AutoComplete || r.Prefix == "" || !completesTyping(b) || inCommentAt(b, p, &d.lex) || !sameWords(d.st, r.Prefix)) {
		return
	}
	d.asked = r
	own, others := a.wordList(d), a.otherWords(d)
	if !d.scanning {
		d.asked = editor.CompletionRequest{}
	}
	exclude := ""
	if own.version == b.Version() {
		chars := wordChars(b)
		line := b.Line(p.Line)
		exclude = line[wordStart(line, p.Col, chars):wordEnd(line, p.Col, chars)]
	}
	// The word typed, a word itself, would be chosen first, and Enter
	// would complete it rather than break the line.
	if !r.Explicit && (own.has(r.Prefix, exclude) || others.has[r.Prefix]) {
		d.st.ShowCompletions(-1, nil)
		return
	}
	var items []editor.Completion
	if r.Prefix == "" {
		items = make([]editor.Completion, 0, len(own.words)+len(others.words))
	}
	for _, i := range own.order {
		w := own.words[i]
		c := own.counts[i]
		if exclude != "" && w == exclude && c <= 1 {
			continue
		}
		if r.Prefix == "" || matchesPrefix(r.Prefix, w) {
			items = append(items, editor.Completion{Label: w})
		}
	}
	for _, w := range others.words {
		if r.Prefix != "" && !matchesPrefix(r.Prefix, w) {
			continue
		}
		if own.has(w, exclude) {
			continue
		}
		items = append(items, editor.Completion{Label: w})
	}
	d.st.ShowCompletions(r.Offset-len(r.Prefix), items)
}

// typing closes the completions before text is typed that makes the word
// typed one of them, for complete to decide whether they show: the
// editor would otherwise narrow them down itself.
func (a *app) typing(d *doc, ev editor.InputEvent) {
	if ev.Kind != editor.InputText || d.words == nil || a.others == nil {
		return
	}
	b := d.st.Buffer
	chars := wordChars(b)
	if strings.ContainsFunc(ev.Text, func(r rune) bool { return !isWordRune(r, chars) }) {
		return
	}
	p := b.Pos(d.st.Cursor())
	line := b.Line(p.Line)
	start := wordStart(line, p.Col, chars)
	exclude := ""
	if d.words.version == b.Version() {
		exclude = line[start:wordEnd(line, p.Col, chars)]
	}
	if word := line[start:p.Col] + ev.Text; d.words.has(word, exclude) || a.others.has[word] {
		d.st.ShowCompletions(-1, nil)
	}
}

// completesTyping reports whether typing in b shows completions, as
// Sublime Text's auto_complete_selector has it: in code, not prose.
func completesTyping(b *editor.Buffer) bool {
	l := b.Language()
	return l != nil && l.Name != "Markdown" && b.Len() <= completeSizeLimit
}

// maxTokenizeLine matches MyGo's maxTokenize so minified lines do not stall completion.
const maxTokenizeLine = 10000

type lexCache struct {
	lang   *editor.Language
	snap   editor.Snapshot
	states []uint64
}

func (c *lexCache) stateAt(snap editor.Snapshot, l *editor.Language, line int) uint64 {
	if line <= 0 {
		return 0
	}
	if c == nil {
		_, state := propagateLineStates(nil, snap, l.Tokenizer, 0, line, false)
		return state
	}
	if c.lang != l || len(c.states) == 0 {
		c.lang = l
		c.snap = snap
		c.states = append(c.states[:0], 0)
	} else if c.snap.Version() != snap.Version() {
		oldSnap := c.snap
		oldStates := c.states
		limit := snap.LineStart(min(line, len(oldStates)-1))
		cp := commonPrefix(oldSnap, snap, limit)
		valid := snap.LineOf(cp) + 1
		c.snap = snap
		if valid < len(oldStates) {
			if line-(valid-1) <= 64 {
				c.states = oldStates[:valid]
			} else {
				cs := commonSuffix(oldSnap, snap, cp)
				lineDelta := snap.LineCount() - oldSnap.LineCount()
				newEditEnd := snap.Len() - cs
				suffixLine := snap.LineOf(newEditEnd) + 1
				// Preserve the old tail shifted by lineDelta so we can stop as soon as
				// lexer state converges back to the previously cached state.
				if suffixLine <= line && suffixLine-lineDelta < len(oldStates) {
					oldTailStart := max(suffixLine-lineDelta, 0)
					oldTailLen := len(oldStates) - oldTailStart
					newTotal := suffixLine + oldTailLen
					if newTotal > len(oldStates) {
						oldStates = slices.Grow(oldStates, newTotal-len(oldStates))[:newTotal]
					}
					copy(oldStates[suffixLine:newTotal], oldStates[oldTailStart:oldTailStart+oldTailLen])
					oldStates = oldStates[:newTotal]
					c.states = oldStates
					from := valid - 1
					state := c.states[from]
					converged := false
					var toks []editor.Token
					for i := from; i < line; {
						step := 256
						if i < suffixLine+4 {
							step = min(256, max(suffixLine-i+2, 2))
						}
						end := min(i+step, line)
						text := snap.Slice(snap.LineStart(i), snap.LineStart(end))
						for ; i < end; i++ {
							nl := strings.IndexByte(text, '\n')
							var ln string
							if nl >= 0 {
								ln, text = text[:nl], text[nl+1:]
							} else {
								ln, text = text, ""
							}
							if len(ln) <= maxTokenizeLine {
								toks, state = l.Tokenizer.Tokenize(ln, state, toks[:0])
							}
							nextLine := i + 1
							if nextLine >= suffixLine && nextLine < len(c.states) && c.states[nextLine] == state {
								converged = true
								break
							}
							if nextLine < len(c.states) {
								c.states[nextLine] = state
							} else {
								c.states = append(c.states, state)
							}
						}
						if converged {
							break
						}
					}
					if !converged && len(c.states) > line+1 {
						c.states = c.states[:line+1]
					}
					if line < len(c.states) {
						return c.states[line]
					}
				} else {
					c.states = oldStates[:valid]
				}
			}
		}
	}
	if from := len(c.states) - 1; from < line {
		c.states, _ = propagateLineStates(c.states, snap, l.Tokenizer, from, line, true)
	}
	return c.states[line]
}

// commonSuffix returns the length in bytes of the longest identical suffix of
// a and b that does not overlap the common prefix cp.
func commonSuffix(a, b editor.Snapshot, cp int) int {
	la, lb := a.Len(), b.Len()
	maxLen := min(la-cp, lb-cp)
	if maxLen <= 0 {
		return 0
	}
	// Check chunks from the end in doubling blocks using zero-alloc Chunks comparison.
	matched := 0
	step := 4096
	for matched < maxLen {
		n := min(step, maxLen-matched)
		aStart, aEnd := la-matched-n, la-matched
		bStart := lb - matched - n
		if sameSnapshotSlice(a, aStart, aEnd, b, bStart) {
			matched += n
			if step < 1<<20 {
				step *= 2
			}
			continue
		}
		// Narrow down to the exact byte inside this block.
		lo, hi := 0, n
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if sameSnapshotSlice(a, aEnd-mid, aEnd, b, lb-matched-mid) {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		matched += lo
		break
	}
	return matched
}

func sameSnapshotSlice(a editor.Snapshot, aStart, aEnd int, b editor.Snapshot, bStart int) bool {
	same := true
	bOff := bStart
	a.Chunks(aStart, aEnd, func(s string) bool {
		b.Chunks(bOff, bOff+len(s), func(t string) bool {
			if s[:len(t)] != t {
				same = false
				return false
			}
			bOff += len(t)
			s = s[len(t):]
			return true
		})
		return same
	})
	return same
}

func commonPrefix(a, b editor.Snapshot, limit int) int {
	end := min(limit, a.Len(), b.Len())
	off := 0
	a.Chunks(0, end, func(s string) bool {
		same := true
		b.Chunks(off, off+len(s), func(t string) bool {
			if s[:len(t)] == t {
				off += len(t)
				s = s[len(t):]
				return true
			}
			for i := 0; i < len(t) && s[i] == t[i]; i++ {
				off++
			}
			same = false
			return false
		})
		return same
	})
	return off
}

func propagateLineStates(states []uint64, snap editor.Snapshot, t editor.Tokenizer, from, to int, keep bool) ([]uint64, uint64) {
	var state uint64
	if len(states) > from {
		state = states[from]
	}
	if keep {
		states = slices.Grow(states, to-from)
	}
	var toks []editor.Token
	for i := from; i < to; {
		end := min(i+256, to)
		text := snap.Slice(snap.LineStart(i), snap.LineStart(end))
		for ; i < end; i++ {
			nl := strings.IndexByte(text, '\n')
			var ln string
			if nl >= 0 {
				ln, text = text[:nl], text[nl+1:]
			} else {
				ln, text = text, ""
			}
			if len(ln) <= maxTokenizeLine {
				toks, state = t.Tokenize(ln, state, toks[:0])
			}
			if keep {
				states = append(states, state)
			}
		}
	}
	return states, state
}

func inComment(b *editor.Buffer, p editor.Pos) bool {
	return inCommentAt(b, p, nil)
}

func inCommentAt(b *editor.Buffer, p editor.Pos, cache *lexCache) bool {
	l := b.Language()
	if l == nil || l.Tokenizer == nil {
		return false
	}
	snap := b.Snapshot()
	if p.Line < 0 || p.Line >= snap.LineCount() {
		return false
	}
	state := cache.stateAt(snap, l, p.Line)
	col := max(0, p.Col)
	if col == 0 && state == 0 {
		return false
	}
	line := snap.Line(p.Line)
	col = min(col, len(line))
	if col > maxTokenizeLine {
		return false
	}
	// Append a space so a caret right after a closing delimiter (e.g. */) is
	// classified outside the comment while col == 0 inside one stays a comment.
	toks, _ := l.Tokenizer.Tokenize(line[:col]+" ", state, nil)
	return len(toks) > 0 && toks[len(toks)-1].End >= col+1 && toks[len(toks)-1].Kind == editor.TokenComment
}

// sameWords reports whether prefix is the word before each caret. The
// editor completes the word before the others only where they have the
// same, and puts the completion beside the others' words.
func sameWords(st *editor.State, prefix string) bool {
	b := st.Buffer
	chars := wordChars(b)
	for _, s := range st.Selections() {
		p := b.Pos(s.Head)
		line := b.Line(p.Line)
		if line[wordStart(line, p.Col, chars):p.Col] != prefix {
			return false
		}
	}
	return true
}
