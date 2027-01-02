package main

import (
	"cmp"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// item is a row of the quick panel. A command's alias is its English
// label, which a query matches in any language.
type item struct {
	label, alias, detail, hint string
	pick                       func()
	preview                    func()
	tab                        *doc
	path                       string
}

type panelRow struct {
	idx    int
	label  string
	detail string
	hint   string
}

type panel struct {
	query       string
	querySig    *ui.Signal[string]
	selSig      *ui.Signal[int]
	listRev     *ui.Signal[uint64]
	placeholder string
	list        func(query string) []item
	cancel      func()
	shown       []item
	rows        []panelRow
	listed      string
	loading     bool
	stale       bool
	sel         int
	start       int
	reveal      bool
	// submit makes the panel Sublime Text's input panel, without a list:
	// Enter gives it the query, which prompt captions.
	submit func(query string)
	prompt string
	// peek is the current tab's caret from before the rows that show as
	// they are selected moved it: it goes back as the panel closes.
	peek *peek
}

type peek struct {
	d    *doc
	sels []editor.Selection
	y    float64
}

const maxShown = 100

func (a *app) openPanel(p *panel) {
	a.closeProjectPicker()
	p.stale = true
	p.querySig = ui.NewSignal(p.query)
	a.panel = p
	a.touchPanel()
}

// refresh lists the items for the query. A query typed selects the first
// and shows it; items changed for the same query, as the project's files
// listed, keep the row selected.
func (p *panel) refresh() {
	if !p.stale && p.listed == p.query {
		return
	}
	old, typed := p.shown, p.listed != p.query
	p.shown, p.listed, p.stale = p.list(p.query), p.query, false
	switch {
	case old == nil:
		p.sel = min(p.start, max(len(p.shown)-1, 0))
	case typed:
		p.sel = 0
		if p.query != "" {
			p.preview()
		}
	case p.sel < len(old):
		was := old[p.sel]
		p.sel = max(slices.IndexFunc(p.shown, func(it item) bool { return it.label == was.label && it.detail == was.detail }), 0)
	}
	p.reveal = true
}

func (p *panel) preview() {
	if p.sel < len(p.shown) && p.shown[p.sel].preview != nil {
		p.shown[p.sel].preview()
	}
}

func (p *panel) syncRows() bool {
	if len(p.rows) == len(p.shown) {
		same := true
		for i, it := range p.shown {
			r := p.rows[i]
			if r.idx != i || r.label != it.label || r.detail != it.detail || r.hint != it.hint {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}
	rows := make([]panelRow, len(p.shown))
	for i, it := range p.shown {
		rows[i] = panelRow{idx: i, label: it.label, detail: it.detail, hint: it.hint}
	}
	p.rows = rows
	return true
}

func (a *app) movePanel(step int) {
	p := a.panel
	if p == nil {
		return
	}
	if n := len(p.shown); n > 0 {
		p.sel = ((p.sel+step)%n + n) % n
		p.reveal = true
		if p.selSig != nil {
			p.selSig.Set(p.sel)
		}
		p.preview()
	}
}

func (a *app) unpeek(p *panel) {
	if k := p.peek; k != nil {
		k.d.st.SetSelections(k.sels...)
		a.scroll = k
		a.scrollBack()
	}
}

func (a *app) scrollBackFor(d *doc) {
	if k := a.scroll; k != nil && k.d == d {
		a.scrollBack()
	}
}

// scrollBack scrolls the editor unpeek put the selections back in to
// where it was, after the editor built has revealed them, as it does
// selections set: unless they moved again.
func (a *app) scrollBack() {
	if k := a.scroll; k != nil {
		a.scroll = nil
		if slices.Equal(k.d.st.Selections(), k.sels) {
			k.d.st.SetScrollY(k.y)
		}
	}
}

func (a *app) pickPanel() {
	p := a.panel
	if p == nil || p.loading {
		return
	}
	if p.querySig != nil {
		p.query = p.querySig.Peek()
	}
	a.panel = nil
	a.touchPanel()
	a.unpeek(p)
	switch {
	case p.submit != nil:
		p.submit(p.query)
	case p.sel < len(p.shown) && p.shown[p.sel].pick != nil:
		p.shown[p.sel].pick()
	case p.cancel != nil:
		p.cancel()
	}
}

func (a *app) cancelPanel() {
	p := a.panel
	if p == nil {
		return
	}
	a.panel = nil
	a.touchPanel()
	a.unpeek(p)
	if p.cancel != nil {
		p.cancel()
	}
}

func lower(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + 'a' - 'A'
	}
	return b
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isBoundaryByte(s string, i int) bool {
	if i == 0 {
		return true
	}
	p := s[i-1]
	if p == '/' || p == '\\' || p == '_' || p == '-' || p == '.' || p == ' ' {
		return true
	}
	return s[i] >= 'A' && s[i] <= 'Z' && !(p >= 'A' && p <= 'Z')
}

func isBoundaryRune(sr []rune, i int) bool {
	if i == 0 {
		return true
	}
	p := sr[i-1]
	if p == '/' || p == '\\' || p == '_' || p == '-' || p == '.' || p == ' ' {
		return true
	}
	return unicode.IsUpper(sr[i]) && !unicode.IsUpper(p)
}

const (
	fuzzyNegInf    = -1 << 29
	fuzzyDPLimit   = 65536
	nameMatchBonus = 1_000_000
)

// fuzzy scores s for the letters of q in order, as Sublime Text matches
// them: more for runs and for the starts of words. Spaces in q match
// anything.
type fuzzyQuery struct {
	raw       string
	qb        []byte
	qr        []rune
	firstUTF8 []string
	mask      uint64
	ascii     bool
	maxScore  int
}

// lowerEquivUTF8 returns the UTF-8 encodings of every Unicode rune x whose
// unicode.ToLower(x) equals lowerR (or nil for RuneError, which matches invalid bytes).
func lowerEquivUTF8(lowerR rune) []string {
	if lowerR == utf8.RuneError {
		return nil
	}
	var out []string
	for f := lowerR; ; {
		if unicode.ToLower(f) == lowerR {
			out = append(out, string(f))
		}
		f = unicode.SimpleFold(f)
		if f == lowerR {
			break
		}
	}
	if lowerR == 'i' {
		// U+0130 ('İ') is the only Unicode rune with ToLower(r)==r0 outside SimpleFold(r0).
		out = append(out, "\u0130")
	}
	return out
}

func prepareFuzzyQuery(q string) fuzzyQuery {
	fq := fuzzyQuery{
		raw:   q,
		ascii: true,
		qb:    make([]byte, 0, len(q)),
		qr:    make([]rune, 0, len(q)),
	}
	m := 0
	for _, r := range q {
		if r == ' ' {
			continue
		}
		m++
		// Lowercase before testing for ASCII so K can match k.
		r = unicode.ToLower(r)
		fq.qr = append(fq.qr, r)
		if r >= utf8.RuneSelf {
			fq.ascii = false
			continue
		}
		fq.qb = append(fq.qb, byte(r))
		fq.mask |= asciiHintBit(byte(r))
	}
	if m > 0 {
		// A word start earns four points, then each consecutive match earns five.
		fq.maxScore = (5*m - 1) * 100
		fq.firstUTF8 = lowerEquivUTF8(fq.qr[0])
	}
	return fq
}

func (fq *fuzzyQuery) canBeat(s string, ascii bool, bonus, minScore int) bool {
	best := fq.maxScore + bonus
	if ascii {
		return fq.ascii && best-len(s) > minScore
	}
	// Only count runes if the length penalty could decide the cutoff.
	return best > minScore && (best-len(s) > minScore || best-utf8.RuneCountInString(s) > minScore)
}

func (fq *fuzzyQuery) match(s string) (int, bool) {
	if !fq.ascii {
		return fuzzyRunesPrepared(fq.qr, fq.firstUTF8, s)
	}
	return fuzzyBytesPrepared(fq.qr, fq.firstUTF8, fq.qb, s)
}

func (fq *fuzzyQuery) matchKnownASCII(s string, sASCII bool) (int, bool) {
	if !fq.ascii {
		if sASCII {
			return 0, false
		}
		return fuzzyRunesPrepared(fq.qr, fq.firstUTF8, s)
	}
	if sASCII {
		return fuzzyBytes(fq.raw, fq.qb, s)
	}
	return fuzzyRunesPrepared(fq.qr, fq.firstUTF8, s)
}

func fuzzy(q, s string) (int, bool) {
	var qStack [64]byte
	qb := qStack[:0]
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c >= utf8.RuneSelf {
			return fuzzyRunes(q, s)
		}
		if c == ' ' {
			continue
		}
		qb = append(qb, lower(c))
	}
	return fuzzyBytes(q, qb, s)
}

func fuzzyBytesPrepared(qr []rune, firstUTF8 []string, qb []byte, s string) (int, bool) {
	if len(qb) == 0 {
		if !isASCII(s) {
			return -utf8.RuneCountInString(s), true
		}
		return -len(s), true
	}
	if !isASCII(s) {
		return fuzzyRunesPrepared(qr, firstUTF8, s)
	}
	return fuzzyBytes("", qb, s)
}

func fuzzyBytes(q string, qb []byte, s string) (int, bool) {
	m := len(qb)
	if m == 0 {
		if !isASCII(s) {
			return -utf8.RuneCountInString(s), true
		}
		return -len(s), true
	}
	n := len(s)
	if m == 1 {
		q0 := qb[0]
		best := 0
		for i := 0; i < n; i++ {
			c := s[i]
			if c >= utf8.RuneSelf {
				return fuzzyRunes(q, s)
			}
			if lower(c) == q0 {
				if isBoundaryByte(s, i) {
					best = 4
				} else if best == 0 {
					best = 1
				}
			}
		}
		if best == 0 {
			return 0, false
		}
		return best*100 - n, true
	}
	lo, qi := -1, 0
	for i := 0; i < n; i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return fuzzyRunes(q, s)
		}
		if qi < m && lower(c) == qb[qi] {
			if qi == 0 {
				lo = i
			}
			qi++
		}
	}
	if qi < m {
		return 0, false
	}
	hi := n - 1
	qi = m - 1
	for i := n - 1; i >= lo; i-- {
		if lower(s[i]) == qb[qi] {
			if qi == m-1 {
				hi = i
			}
			qi--
			if qi < 0 {
				break
			}
		}
	}
	w := hi - lo + 1
	if m*w > fuzzyDPLimit {
		return fuzzyGreedyBytes(qb, s), true
	}
	var dStack, mStack [256]int
	var bStack [256]int8
	var d, best []int
	var bonus []int8
	if w <= len(dStack) {
		d, best, bonus = dStack[:w], mStack[:w], bStack[:w]
	} else {
		d, best, bonus = make([]int, w), make([]int, w), make([]int8, w)
	}
	for k := 0; k < w; k++ {
		if isBoundaryByte(s, lo+k) {
			bonus[k] = 3
		} else {
			bonus[k] = 0
		}
	}
	curM := fuzzyNegInf
	q0 := qb[0]
	for k := 0; k < w; k++ {
		v := fuzzyNegInf
		if lower(s[lo+k]) == q0 {
			v = 1 + int(bonus[k])
		}
		if v > curM {
			curM = v
		}
		d[k], best[k] = v, curM
	}
	for j := 1; j < m; j++ {
		qj := qb[j]
		diagD, diagM := fuzzyNegInf, fuzzyNegInf
		curM = fuzzyNegInf
		for k := 0; k < w; k++ {
			oldD, oldM := d[k], best[k]
			nextD := fuzzyNegInf
			if lower(s[lo+k]) == qj {
				if diagM > fuzzyNegInf {
					nextD = diagM + 1 + int(bonus[k])
				}
				if diagD > fuzzyNegInf {
					if c := diagD + 5; c > nextD {
						nextD = c
					}
				}
			}
			if nextD > curM {
				curM = nextD
			}
			d[k], best[k] = nextD, curM
			diagD, diagM = oldD, oldM
		}
	}
	return best[w-1]*100 - n, true
}

func fuzzyGreedyBytes(qb []byte, s string) int {
	score, last, i := 0, -2, 0
	for _, qc := range qb {
		for lower(s[i]) != qc {
			i++
		}
		score++
		switch {
		case i == last+1:
			score += 4
		case isBoundaryByte(s, i):
			score += 3
		}
		last = i
		i++
	}
	return score*100 - len(s)
}

func fuzzyRunes(q, s string) (int, bool) {
	var qrStack [64]rune
	qr := qrStack[:0]
	for _, r := range q {
		if r == ' ' {
			continue
		}
		qr = append(qr, unicode.ToLower(r))
	}
	var firstUTF8 []string
	if len(qr) > 0 {
		firstUTF8 = lowerEquivUTF8(qr[0])
	}
	return fuzzyRunesPrepared(qr, firstUTF8, s)
}

func fuzzyRunesPrepared(qr []rune, firstUTF8 []string, s string) (int, bool) {
	m := len(qr)
	if m == 0 {
		return -utf8.RuneCountInString(s), true
	}
	// Zero-allocation UTF-8 subsequence pre-check before decoding sr/sl.
	startByte, firstW := -1, 0
	if len(firstUTF8) == 1 {
		f0 := firstUTF8[0]
		if len(f0) == 1 {
			startByte = strings.IndexByte(s, f0[0])
		} else {
			startByte = strings.Index(s, f0)
		}
		if startByte < 0 {
			return 0, false
		}
		firstW = len(f0)
	} else if len(firstUTF8) > 1 {
		for _, f := range firstUTF8 {
			var idx int
			if len(f) == 1 {
				idx = strings.IndexByte(s, f[0])
			} else {
				idx = strings.Index(s, f)
			}
			if idx >= 0 && (startByte < 0 || idx < startByte) {
				startByte = idx
				firstW = len(f)
			}
		}
		if startByte < 0 {
			return 0, false
		}
	} else {
		q0 := qr[0]
		for pos := 0; pos < len(s); {
			r, w := utf8.DecodeRuneInString(s[pos:])
			if unicode.ToLower(r) == q0 {
				startByte, firstW = pos, w
				break
			}
			pos += w
		}
		if startByte < 0 {
			return 0, false
		}
	}
	if m > 1 {
		pos := startByte + firstW
		qi := 1
		for qi < m && pos < len(s) {
			want := qr[qi]
			c := s[pos]
			if c < utf8.RuneSelf {
				if rune(lower(c)) == want {
					qi++
				}
				pos++
				continue
			}
			r, w := utf8.DecodeRuneInString(s[pos:])
			if unicode.ToLower(r) == want {
				qi++
			}
			pos += w
		}
		if qi < m {
			return 0, false
		}
	}

	var srStack, slStack [256]rune
	var sr, sl []rune
	if len(s) <= len(srStack) {
		sr, sl = srStack[:0], slStack[:0]
	} else {
		nRunes := utf8.RuneCountInString(s)
		if nRunes <= len(srStack) {
			sr, sl = srStack[:0], slStack[:0]
		} else {
			sr = make([]rune, 0, nRunes)
			sl = make([]rune, 0, nRunes)
		}
	}
	lo, qi := -1, 0
	for pos := 0; pos < len(s); {
		var r, lr rune
		if c := s[pos]; c < utf8.RuneSelf {
			r = rune(c)
			lr = rune(lower(c))
			pos++
		} else {
			var w int
			r, w = utf8.DecodeRuneInString(s[pos:])
			lr = unicode.ToLower(r)
			pos += w
		}
		i := len(sr)
		sr = append(sr, r)
		sl = append(sl, lr)
		if qi < m && lr == qr[qi] {
			if qi == 0 {
				lo = i
			}
			qi++
		}
	}
	n := len(sr)
	if qi < m {
		return 0, false
	}
	hi := n - 1
	qi = m - 1
	for i := n - 1; i >= lo; i-- {
		if sl[i] == qr[qi] {
			if qi == m-1 {
				hi = i
			}
			qi--
			if qi < 0 {
				break
			}
		}
	}
	w := hi - lo + 1
	if m*w > fuzzyDPLimit {
		return fuzzyGreedyRunes(qr, sr, sl), true
	}
	var dStack, mStack [256]int
	var bStack [256]int8
	var d, best []int
	var bonus []int8
	if w <= len(dStack) {
		d, best, bonus = dStack[:w], mStack[:w], bStack[:w]
	} else {
		d, best, bonus = make([]int, w), make([]int, w), make([]int8, w)
	}
	for k := 0; k < w; k++ {
		if isBoundaryRune(sr, lo+k) {
			bonus[k] = 3
		} else {
			bonus[k] = 0
		}
	}
	curM := fuzzyNegInf
	q0 := qr[0]
	for k := 0; k < w; k++ {
		v := fuzzyNegInf
		if sl[lo+k] == q0 {
			v = 1 + int(bonus[k])
		}
		if v > curM {
			curM = v
		}
		d[k], best[k] = v, curM
	}
	for j := 1; j < m; j++ {
		qj := qr[j]
		diagD, diagM := fuzzyNegInf, fuzzyNegInf
		curM = fuzzyNegInf
		for k := 0; k < w; k++ {
			oldD, oldM := d[k], best[k]
			nextD := fuzzyNegInf
			if sl[lo+k] == qj {
				if diagM > fuzzyNegInf {
					nextD = diagM + 1 + int(bonus[k])
				}
				if diagD > fuzzyNegInf {
					if c := diagD + 5; c > nextD {
						nextD = c
					}
				}
			}
			if nextD > curM {
				curM = nextD
			}
			d[k], best[k] = nextD, curM
			diagD, diagM = oldD, oldM
		}
	}
	return best[w-1]*100 - n, true
}

func fuzzyGreedyRunes(qr, sr, sl []rune) int {
	score, last, i := 0, -2, 0
	for _, qc := range qr {
		for sl[i] != qc {
			i++
		}
		score++
		switch {
		case i == last+1:
			score += 4
		case isBoundaryRune(sr, i):
			score += 3
		}
		last = i
		i++
	}
	return score*100 - len(sr)
}

type rankedHit struct {
	idx   int
	score int
}

func worseHit(a, b rankedHit) bool {
	return a.score < b.score || a.score == b.score && a.idx > b.idx
}

func siftDownHit(h []rankedHit, i int) {
	n := len(h)
	for {
		l := 2*i + 1
		if l >= n {
			return
		}
		smallest := l
		if r := l + 1; r < n && worseHit(h[r], h[l]) {
			smallest = r
		}
		if !worseHit(h[smallest], h[i]) {
			return
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
}

func rankTop[T any](items []T, limit int, score func(*T) (int, bool)) []T {
	return rankTopPruned(items, limit, func(it *T, _ int) (int, bool) { return score(it) })
}

func rankTopPruned[T any](items []T, limit int, score func(it *T, minScore int) (int, bool)) []T {
	if limit <= 0 || len(items) == 0 {
		return nil
	}
	var top []rankedHit
	heapified := false
	minScore := math.MinInt
	for i := range items {
		s, ok := score(&items[i], minScore)
		if !ok {
			continue
		}
		if len(top) < limit {
			if top == nil {
				top = make([]rankedHit, 0, min(len(items), limit))
			}
			top = append(top, rankedHit{idx: i, score: s})
			if len(top) == limit {
				for k := len(top)/2 - 1; k >= 0; k-- {
					siftDownHit(top, k)
				}
				heapified = true
				minScore = top[0].score
			}
			continue
		}
		if !heapified {
			for k := len(top)/2 - 1; k >= 0; k-- {
				siftDownHit(top, k)
			}
			heapified = true
			minScore = top[0].score
		}
		// Since i > top[0].idx always holds, only a strictly higher score beats top[0].
		if s > top[0].score {
			top[0] = rankedHit{idx: i, score: s}
			siftDownHit(top, 0)
			minScore = top[0].score
		}
	}
	slices.SortFunc(top, func(x, y rankedHit) int {
		if c := cmp.Compare(y.score, x.score); c != 0 {
			return c
		}
		return cmp.Compare(x.idx, y.idx)
	})
	out := make([]T, len(top))
	for i, h := range top {
		out[i] = items[h.idx]
	}
	return out
}

func ranked(items []item, score func(it *item) (int, bool)) []item {
	return rankTop(items, maxShown, score)
}

func byLabel(q string) func(it *item) (int, bool) {
	return func(it *item) (int, bool) {
		if q == "" {
			return 0, true
		}
		s, ok := fuzzy(q, it.label)
		if as, aok := fuzzy(q, it.alias); aok && (!ok || as > s) {
			return as, true
		}
		return s, ok
	}
}

type gotoFile struct {
	tab         *doc
	path        string
	label       string
	detail      string
	labelMask   uint64
	detailMask  uint64
	labelASCII  bool
	detailASCII bool
}

func asciiMaskInfo(s string) (uint64, bool) {
	var m uint64
	allASCII := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			allASCII = false
			continue
		}
		m |= asciiHintBit(c)
	}
	if !allASCII {
		// Only K and İ lowercase to ASCII. Allow both to avoid decoding every path.
		m |= asciiHintBit('k') | asciiHintBit('i')
	}
	return m, allASCII
}

func fastBase(p string) string {
	if i := strings.LastIndexByte(p, filepath.Separator); i >= 0 && i+1 < len(p) {
		return p[i+1:]
	}
	return filepath.Base(p)
}

func (p *project) cachedGotoFiles() []gotoFile {
	var ptr *string
	if len(p.files) > 0 {
		ptr = &p.files[0]
	}
	if p.gotoEntries != nil && p.gotoGen == p.filesGen && p.gotoFilesLen == len(p.files) && p.gotoFilesPtr == ptr && slices.Equal(p.gotoFolders, p.folders) {
		return p.gotoEntries
	}
	entries := make([]gotoFile, len(p.files))
	for i, path := range p.files {
		lbl := fastBase(path)
		det := p.rel(path)
		lm, la := asciiMaskInfo(lbl)
		dm, da := asciiMaskInfo(det)
		entries[i] = gotoFile{
			path:        path,
			label:       lbl,
			detail:      det,
			labelMask:   lm,
			detailMask:  dm,
			labelASCII:  la,
			detailASCII: da,
		}
	}
	p.gotoGen = p.filesGen
	p.gotoFilesLen = len(p.files)
	p.gotoFilesPtr = ptr
	p.gotoFolders = append(p.gotoFolders[:0], p.folders...)
	p.gotoEntries = entries
	return entries
}

type gotoCache struct {
	valid    bool
	rev      int
	gen      int
	filesLen int
	filesPtr *string
	entries  []gotoFile
}

func (c *gotoCache) list(a *app) []gotoFile {
	var ptr *string
	if len(a.proj.files) > 0 {
		ptr = &a.proj.files[0]
	}
	if c.valid && c.gen == a.proj.filesGen && c.filesLen == len(a.proj.files) && c.filesPtr == ptr {
		return c.entries
	}
	base := a.proj.cachedGotoFiles()
	c.rev++
	if len(a.mru) == 0 {
		c.valid = true
		c.gen = a.proj.filesGen
		c.filesLen = len(a.proj.files)
		c.filesPtr = ptr
		c.entries = base
		return base
	}
	entries := make([]gotoFile, 0, len(a.mru)+len(base))
	seen := make(map[string]bool, len(a.mru))
	for _, d := range a.mru {
		detail := d.path
		if d.path != "" {
			seen[d.path] = true
			detail = a.proj.rel(d.path)
		}
		lbl := d.name()
		lm, la := asciiMaskInfo(lbl)
		dm, da := asciiMaskInfo(detail)
		entries = append(entries, gotoFile{
			tab:         d,
			label:       lbl,
			detail:      detail,
			labelMask:   lm,
			detailMask:  dm,
			labelASCII:  la,
			detailASCII: da,
		})
	}
	for _, f := range base {
		if seen[f.path] {
			continue
		}
		entries = append(entries, f)
	}
	c.valid = true
	c.gen = a.proj.filesGen
	c.filesLen = len(a.proj.files)
	c.filesPtr = ptr
	c.entries = entries
	return entries
}

func scoreGotoFile(fq *fuzzyQuery, f *gotoFile, minScore int) (int, bool) {
	if fq.raw == "" {
		return 0, true
	}
	if (fq.ascii || !f.labelASCII) && f.labelMask&fq.mask == fq.mask && fq.canBeat(f.label, f.labelASCII, nameMatchBonus, minScore) {
		if s, ok := fq.matchKnownASCII(f.label, f.labelASCII); ok {
			return s + nameMatchBonus, true
		}
	}
	if (!fq.ascii && f.detailASCII) || f.detailMask&fq.mask != fq.mask || !fq.canBeat(f.detail, f.detailASCII, 0, minScore) {
		return 0, false
	}
	return fq.matchKnownASCII(f.detail, f.detailASCII)
}

func parseGotoInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// parseGotoLoc splits optional :line or :line:col suffixes from a Goto Anything
// query while leaving filenames with non-numeric colons intact.
func parseGotoLoc(query string) (name string, line, col int, hasColon bool) {
	last := strings.LastIndexByte(query, ':')
	if last < 0 {
		return query, 0, 0, false
	}
	head, tail := query[:last], query[last+1:]
	if tail == "" {
		if prev := strings.LastIndexByte(head, ':'); prev >= 0 {
			if n, ok := parseGotoInt(head[prev+1:]); ok {
				return head[:prev], n, 0, true
			}
		}
		return head, 0, 0, true
	}
	n, ok := parseGotoInt(tail)
	if !ok {
		return query, 0, 0, false
	}
	if prev := strings.LastIndexByte(head, ':'); prev >= 0 {
		if l, ok := parseGotoInt(head[prev+1:]); ok {
			return head[:prev], l, n, true
		}
	}
	return head, n, 0, true
}

func gotoNeedsProjectFiles(q string) bool {
	if at := strings.LastIndexByte(q, '@'); at >= 0 {
		return at > 0
	}
	if name, _, _, hasColon := parseGotoLoc(q); hasColon && name == "" {
		return false
	}
	return true
}

// showGoto opens Goto Anything with query, as ":" for Goto Line or "@"
// for Goto Symbol: the open files and the project's, with ":line[:col]"
// or "@symbol" after a name or alone.
func (a *app) showGoto(query string) {
	indexed := len(a.proj.folders) == 0
	ensureIndexed := func() {
		if !indexed && len(a.proj.folders) > 0 {
			indexed = true
			a.indexFolders()
		}
	}
	if gotoNeedsProjectFiles(query) {
		ensureIndexed()
	}
	var syms symbolFile
	var files gotoCache
	p := &panel{query: query}
	p.list = func(q string) []item {
		p.loading = false
		if gotoNeedsProjectFiles(q) {
			ensureIndexed()
		}
		return a.gotoList(q, &syms, &files)
	}
	a.openPanel(p)
}

func (a *app) gotoList(query string, syms *symbolFile, cache *gotoCache) []item {
	if at := strings.LastIndexByte(query, '@'); at >= 0 {
		return a.symbolList(query[:at], query[at+1:], syms, cache)
	}
	name, line, col, hasColon := parseGotoLoc(query)
	if hasColon && name == "" {
		d := a.current()
		if d == nil {
			return nil
		}
		it := item{label: locales.PanelTypeLine(), detail: d.name()}
		if line > 0 {
			it.label = locales.PanelGoToLine(line)
			it.pick = func() { goToLine(d, line, col) }
		}
		return []item{it}
	}
	entries := cache.list(a)
	var top []gotoFile
	if name == "" {
		top = entries[:min(len(entries), maxShown)]
	} else {
		fq := prepareFuzzyQuery(name)
		top = rankTopPruned(entries, maxShown, func(f *gotoFile, minScore int) (int, bool) {
			return scoreGotoFile(&fq, f, minScore)
		})
	}
	items := make([]item, len(top))
	for i, f := range top {
		items[i] = a.gotoItem(f, line, col)
	}
	return items
}

func (a *app) gotoItem(f gotoFile, line, col int) item {
	if f.tab != nil {
		d := f.tab
		return item{label: f.label, detail: f.detail, tab: d, pick: func() {
			a.show(d)
			goToLine(d, line, col)
		}}
	}
	p := f.path
	return item{label: f.label, detail: f.detail, path: p, pick: func() {
		a.open([]string{p})
		if d := a.docAt(p); d != nil {
			goToLine(d, line, col)
		}
	}}
}

type diskSymbol struct {
	sym symbol
	pos editor.Pos
}

type symbolFile struct {
	d            *doc
	path         string
	diskSyms     []diskSymbol
	diskOK       bool
	gen          int
	loading      bool
	resolvedName string
	resolvedRev  int
	resolvedD    *doc
	resolvedPath string
	resolvedHit  bool
}

// symbolList lists for Goto Symbol the symbols of the current tab, or of
// the file Goto Anything lists first for name. The current tab's show as
// they are selected.
func (a *app) symbolList(name, query string, f *symbolFile, cache *gotoCache) []item {
	cur := a.current()
	d, path := cur, ""
	if name != "" {
		entries := cache.list(a)
		if !f.resolvedHit || f.resolvedName != name || f.resolvedRev != cache.rev {
			fq := prepareFuzzyQuery(name)
			top := rankTopPruned(entries, 1, func(g *gotoFile, minScore int) (int, bool) {
				return scoreGotoFile(&fq, g, minScore)
			})
			f.resolvedName, f.resolvedRev = name, cache.rev
			if len(top) == 0 {
				f.resolvedHit, f.resolvedD, f.resolvedPath = false, nil, ""
				return nil
			}
			f.resolvedHit, f.resolvedD, f.resolvedPath = true, top[0].tab, top[0].path
		}
		d, path = f.resolvedD, f.resolvedPath
	}
	if d != nil && !d.plain() {
		return nil
	}
	if d != nil {
		if f.d != d || f.path != "" || f.loading {
			f.gen++
			f.d, f.path, f.diskSyms, f.diskOK, f.loading = d, "", nil, false, false
		}
		buf := d.st.Buffer
		syms := cachedSymbols(d)
		var topSyms []symbol
		fq := prepareFuzzyQuery(query)
		if query == "" || (fq.ascii && len(fq.qb) == 0) {
			topSyms = syms[:min(len(syms), maxShown)]
		} else {
			topSyms = rankTopPruned(syms, maxShown, func(s *symbol, minScore int) (int, bool) {
				pad := max(s.level-1, 0) * 2
				if fq.ascii && isASCII(s.name) && fq.maxScore-len(s.name)-pad <= minScore {
					return 0, false
				}
				score, ok := fq.match(s.name)
				if !ok {
					return 0, false
				}
				return score - pad, true
			})
		}
		items := make([]item, len(topSyms))
		for i, s := range topSyms {
			pos, n := buf.Pos(s.at), len(s.name)
			it := item{label: strings.Repeat("  ", max(s.level-1, 0)) + s.name, pick: func() {
				a.show(d)
				selectSymbol(d, pos, n)
			}}
			if d == cur {
				it.preview = func() {
					if p := a.panel; p.peek == nil {
						p.peek = &peek{d, d.st.Selections(), d.st.ScrollY()}
					}
					selectSymbol(d, pos, n)
				}
			}
			items[i] = it
		}
		return items
	}
	if path == "" {
		return nil
	}
	if f.d != nil || f.path != path {
		f.gen++
		gen, p := f.gen, a.panel
		f.d, f.path, f.diskSyms, f.diskOK, f.loading = nil, path, nil, false, true
		a.background(func() func() {
			found, ok := readSymbols(path)
			return func() {
				if f.gen != gen || f.path != path {
					return
				}
				f.diskSyms, f.diskOK, f.loading = found, ok, false
				if a.panel == p && p != nil {
					p.stale = true
				}
			}
		})
	}
	if f.loading && a.panel != nil {
		a.panel.loading = true
	}
	if f.loading || !f.diskOK {
		return nil
	}
	syms := f.diskSyms
	var topSyms []diskSymbol
	fq := prepareFuzzyQuery(query)
	if query == "" || (fq.ascii && len(fq.qb) == 0) {
		topSyms = syms[:min(len(syms), maxShown)]
	} else {
		topSyms = rankTopPruned(syms, maxShown, func(ds *diskSymbol, minScore int) (int, bool) {
			s := &ds.sym
			pad := max(s.level-1, 0) * 2
			if fq.ascii && isASCII(s.name) && fq.maxScore-len(s.name)-pad <= minScore {
				return 0, false
			}
			score, ok := fq.match(s.name)
			if !ok {
				return 0, false
			}
			return score - pad, true
		})
	}
	items := make([]item, len(topSyms))
	for i, ds := range topSyms {
		pos, n := ds.pos, len(ds.sym.name)
		items[i] = item{label: strings.Repeat("  ", max(ds.sym.level-1, 0)) + ds.sym.name, pick: func() {
			a.open([]string{path})
			if o := a.docAt(path); o != nil {
				a.show(o)
				selectSymbol(o, pos, n)
			}
		}}
	}
	return items
}

func readSymbols(path string) ([]diskSymbol, bool) {
	l := editor.LanguageFor(path)
	if fi, err := os.Stat(path); err != nil || fi.Size() > largeFile || l == nil || fileKind(path) != textDoc {
		return nil, false
	}
	text, err := readText(path)
	if err != nil {
		return nil, false
	}
	if strings.IndexByte(text, '\r') >= 0 {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
	}
	found := symbols(l, text)
	out := make([]diskSymbol, len(found))
	line, lineStart, at := 0, 0, 0
	for i, s := range found {
		target := min(max(s.at, 0), len(text))
		if target < at {
			line, lineStart, at = 0, 0, 0
		}
		for at < target {
			j := strings.IndexByte(text[at:target], '\n')
			if j < 0 {
				at = target
				break
			}
			line++
			at += j + 1
			lineStart = at
		}
		out[i] = diskSymbol{sym: s, pos: editor.Pos{Line: line, Col: target - lineStart}}
	}
	return out, true
}

func selectSymbol(d *doc, p editor.Pos, n int) {
	d.st.GoTo(p)
	at := d.st.Cursor()
	d.st.Select(at, at+n)
	d.st.Refresh()
}

func scoreByName(name, label, detail string) (int, bool) {
	if name == "" {
		return 0, true
	}
	// A match in the name outranks one across the path without inverting negative scores.
	if s, ok := fuzzy(name, label); ok {
		return s + nameMatchBonus, true
	}
	return fuzzy(name, detail)
}

func byName(name string) func(it *item) (int, bool) {
	return func(it *item) (int, bool) {
		return scoreByName(name, it.label, it.detail)
	}
}

func goToLine(d *doc, line, col int) {
	if line <= 0 {
		return
	}
	snap := d.st.Buffer.Snapshot()
	ln := min(line, snap.LineCount()) - 1
	byteCol := 0
	if col > 1 {
		from, to := snap.LineStart(ln), snap.LineEnd(ln)
		rem := col - 1
		if to-from <= rem {
			byteCol = to - from
		} else {
			var carry [utf8.UTFMax]byte
			carryLen := 0
			snap.Chunks(from, to, func(chunk string) bool {
				i := 0
				if carryLen > 0 {
					for i < len(chunk) && carryLen < len(carry) && !utf8.RuneStart(chunk[i]) {
						carry[carryLen] = chunk[i]
						carryLen++
						i++
					}
					for off := 0; off < carryLen && rem > 0; {
						_, w := utf8.DecodeRune(carry[off:carryLen])
						byteCol += w
						off += w
						rem--
					}
					carryLen = 0
					if rem == 0 {
						return false
					}
				}
				for i < len(chunk) && rem > 0 {
					c := chunk[i]
					if c < utf8.RuneSelf {
						byteCol++
						i++
						rem--
						continue
					}
					if len(chunk)-i < utf8.UTFMax && !utf8.FullRuneInString(chunk[i:]) {
						carryLen = copy(carry[:], chunk[i:])
						return true
					}
					_, w := utf8.DecodeRuneInString(chunk[i:])
					byteCol += w
					i += w
					rem--
				}
				return rem > 0
			})
			if carryLen > 0 && rem > 0 {
				for off := 0; off < carryLen && rem > 0; {
					_, w := utf8.DecodeRune(carry[off:carryLen])
					byteCol += w
					off += w
					rem--
				}
			}
		}
	}
	d.st.GoTo(editor.Pos{Line: ln, Col: byteCol})
}

func (a *app) showCommandPalette() {
	tx, en := locales.In(i18n.Locale()), locales.In("en")
	termTarget := a.termPanelFocused
	var items []item
	for i := range commands {
		c := &commands[i]
		if c.caption != nil && (c.enabled == nil || c.enabled(a)) {
			pick := func() { c.run(a) }
			switch c.id {
			case "increase_font_size", "decrease_font_size", "reset_font_size":
				pick = func() {
					prev := a.termPanelFocused
					a.termPanelFocused = termTarget
					c.run(a)
					a.termPanelFocused = prev
				}
			}
			items = append(items, item{label: c.caption(tx), alias: c.caption(en), hint: a.l.keys.text(c.id), pick: pick})
		}
	}
	for _, l := range syntaxes() {
		name := syntaxName(l)
		items = append(items, item{label: tx.CmdSetSyntaxTo(name), alias: en.CmdSetSyntaxTo(name), pick: func() { a.setSyntax(l) }})
	}
	a.openPanel(&panel{placeholder: tx.PanelCommandPalette(), list: func(q string) []item { return ranked(items, byLabel(q)) }})
}

func (a *app) showSchemes() {
	before := *a.set
	var items []item
	start := 0
	for i, sc := range schemes {
		if sc == a.scheme {
			start = i
		}
		detail := locales.Light()
		if sc.dark {
			detail = locales.Dark()
		}
		items = append(items, item{
			label: sc.name, detail: detail,
			pick:    func() { a.setScheme(sc) },
			preview: func() { a.set.showScheme(sc, a.scheme.dark); a.l.redraw() },
		})
	}
	a.openPanel(&panel{
		placeholder: locales.PanelSelectColorScheme(), start: start,
		list:   func(q string) []item { return ranked(items, byLabel(q)) },
		cancel: func() { *a.set = before; a.l.redraw() },
	})
}

func (a *app) setScheme(sc *scheme) {
	a.set.showScheme(sc, a.scheme.dark)
	a.l.saveSettings()
}

func syntaxes() []*editor.Language { return append([]*editor.Language{nil}, editor.Languages()...) }

func syntaxName(l *editor.Language) string {
	if l == nil {
		return locales.PlainText()
	}
	return l.Name
}

func (a *app) setSyntax(l *editor.Language) {
	if d := a.current(); d != nil {
		d.st.Buffer.SetLanguage(l)
	}
}

func (a *app) showSyntaxes() {
	d := a.current()
	if d == nil {
		return
	}
	var items []item
	start := 0
	for i, l := range syntaxes() {
		if l == d.st.Buffer.Language() {
			start = i
		}
		items = append(items, item{label: syntaxName(l), pick: func() { d.st.Buffer.SetLanguage(l) }})
	}
	a.openPanel(&panel{placeholder: locales.PanelSetSyntax(), start: start, list: func(q string) []item { return ranked(items, byLabel(q)) }})
}

func (a *app) panelView() {
	c := ui.Current()
	ui.DynamicOn(func() *panel {
		a.panelRev.Get()
		return a.panel
	}, func(p *panel) {
		if p == nil {
			return
		}
		if p.querySig == nil {
			p.querySig = ui.NewSignal(p.query)
		}
		if p.submit == nil {
			p.refresh()
			p.syncRows()
		}
		if p.selSig == nil {
			p.selSig = ui.NewSignal(p.sel)
		}
		if p.listRev == nil {
			p.listRev = ui.NewSignal(uint64(0))
		}
		type panelSyncKey struct {
			q     string
			panel uint64
			side  uint64
		}
		ui.Watch(func() panelSyncKey {
			return panelSyncKey{
				q:     p.querySig.Get(),
				panel: a.panelRev.Get(),
				side:  a.sideRev.Get(),
			}
		}, func(k, _ panelSyncKey) {
			if a.panel != p {
				return
			}
			if p.query != k.q {
				p.query = k.q
			}
			if p.submit == nil && (p.stale || p.listed != p.query) {
				p.refresh()
				changed := p.syncRows()
				p.selSig.Set(p.sel)
				if changed {
					bump(p.listRev)
				}
			}
		})
		ui.Overlay(func() {
			box := ui.Column().Style(
				style.Position(style.Absolute), style.Top(40),
				style.Padding(8), style.Gap(6), style.Radius(8), style.BorderWidth(1),
				style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: 0, Color: black.Alpha(0.35)}),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					c.Theme()
					ch := a.scheme.chrome()
					w := c.Size().Get().Width
					width := min(float32(600), w-32)
					return style.Of(
						style.Left((w-width)/2), style.Width(width),
						style.Background(ch.panel), style.BorderColor(ch.line),
					)
				}),
			).OnPressOutside(a.cancelPanel).
				OverlayShortcut(0, ui.KeyEscape, a.cancelPanel).
				OnShortcut(0, ui.KeyUp, func() { a.movePanel(-1) }).
				OnShortcut(0, ui.KeyDown, func() { a.movePanel(1) })

			box.Children(func() {
				if p.submit != nil {
					ui.Text(p.prompt).Style(style.Padding(0, 2), style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
					}))
				}
				ui.TextInput(p.querySig).Placeholder(p.placeholder).
					OnSubmit(a.pickPanel).AutoFocus().Style(style.Width(style.Fill)).Label(locales.PanelLabel())

				if p.submit != nil {
					return
				}
				selCheck := ui.NewSelector[int](p.selSig)
				ui.Show(func() bool {
					p.listRev.Get()
					return len(p.rows) == 0
				}, func() {
					ui.Text(locales.PanelNoMatches()).Style(style.Padding(6, 10), style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						c.Theme()
						return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
					}))
				}, func() {
					list := ui.List(func() []panelRow {
						p.listRev.Get()
						return p.rows
					}, func(r panelRow) int {
						return r.idx
					}, func(r panelRow, _ ui.ListRow) {
						rowIdx := r.idx
						row := ui.Column().Style(
							style.Width(style.Fill), style.Padding(6, 10), style.Gap(2), style.Radius(4),
							style.Dynamic(func() style.Attr {
								a.l.rev.Get()
								c.Theme()
								if selCheck.Is(rowIdx) {
									return style.Background(a.scheme.chrome().panel.Mix(a.scheme.accent, 0.28))
								}
								return style.Background(style.Transparent)
							}),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
						).Label(r.label).OnClick(func() {
							p.sel = rowIdx
							a.pickPanel()
						})
						row.Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
								ui.Text(r.label).Style(
									style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0),
									style.TextColor(func() style.Color {
										a.l.rev.Get()
										c.Theme()
										return a.scheme.chrome().text
									}),
								)
								if r.hint != "" {
									ui.Text(r.hint).Style(
										style.NoShrink(true),
										style.Dynamic(func() style.Attr {
											a.l.rev.Get()
											c.Theme()
											return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
										}),
									)
								}
							})
							if r.detail != "" {
								ui.Text(r.detail).Style(
									style.SingleLine(true), style.Ellipsis("…"),
									style.Dynamic(func() style.Attr {
										a.l.rev.Get()
										c.Theme()
										return style.Of(style.FontSize(a.uiFontSize(-2)), style.TextColor(a.scheme.chrome().muted))
									}),
								)
							}
						})
					}).EstimatedRowHeight(44)
					list.Style(style.Width(style.Fill), style.MaxHeight(440))
					ui.Effect(func() {
						sel := p.selSig.Get()
						p.listRev.Get()
						if p.reveal {
							p.reveal = false
							list.ScrollTo(sel, 0)
						}
					})
				})
			})
		})
	})
}
