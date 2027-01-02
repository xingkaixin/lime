package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"lime/locales"
)

type mdRefDef struct {
	key string
	raw string
}

type mdDefIndex struct {
	defs  []mdRefDef
	byKey map[string]int
}

// mdPreview is what a Markdown preview tab shows, as Zed's: the text of
// another tab as it reads, following its edits, saved or not.
type mdPreview struct {
	src             *doc
	text            string
	ver             uint64
	seen            uint64
	at              time.Time
	doc             *parser.Document
	docSynced       bool
	scratch         *parser.Document
	parts           []mdPart
	partOffsets     []int
	partHasDef      []bool
	headBlocks      []int
	headSlugs       []string
	partSeen        map[string]int
	partsVer        uint64
	defGaps         []string
	defIndex        *mdDefIndex
	opts            *markdown.Options
	dir             string
	theme           markdown.Theme
	listEl          *ui.ListElement[mdPart, partKey]
	anchor, heading string
	anchorSig       *ui.Signal[string]
	cancelTimer     func()
}

type mdPart struct {
	text      string
	defs      *mdDefIndex
	headLevel int
	n         int
}

// Keep definitions in the list item, outside its key, so a changed link
// rebuilds the row. Only mounted rows need a copy of the combined text.
func (pt mdPart) source() string {
	defs := pt.matchingDefs()
	if defs == "" {
		return pt.text
	}
	return defs + "\n" + pt.text
}

// matchingDefs scans pt.text in a single O(|part|) pass for CommonMark link
// labels and resolves them against the pre-indexed definition map.
func (pt mdPart) matchingDefs() string {
	idx := pt.defs
	if idx == nil || len(idx.defs) == 0 || strings.IndexByte(pt.text, '[') < 0 {
		return ""
	}
	s := pt.text
	var stackBuf [8]int
	matched := stackBuf[:0]
	var seenMap map[int]struct{}
	addMatch := func(di int) {
		if seenMap != nil {
			if _, ok := seenMap[di]; ok {
				return
			}
			seenMap[di] = struct{}{}
			matched = append(matched, di)
			return
		}
		for _, prev := range matched {
			if prev == di {
				return
			}
		}
		matched = append(matched, di)
		if len(matched) == 8 {
			seenMap = make(map[int]struct{}, 16)
			for _, prev := range matched {
				seenMap[prev] = struct{}{}
			}
		}
	}
	checkRaw := func(raw string) {
		if len(raw) == 0 || len(raw) > 1200 {
			return
		}
		if len(raw) <= 1000 {
			if k := normalizeRefLabel(raw); k != "" {
				if di, ok := idx.byKey[k]; ok {
					addMatch(di)
					return
				}
			}
		}
		if strings.IndexByte(raw, '\n') >= 0 && strings.IndexByte(raw, '>') >= 0 {
			if stripped := stripBlockquoteLines(raw); len(stripped) <= 1000 {
				if k := normalizeRefLabel(stripped); k != "" {
					if di, ok := idx.byKey[k]; ok {
						addMatch(di)
					}
				}
			}
		}
	}
	open := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			open = i
		case ']':
			if open >= 0 {
				checkRaw(s[open+1 : i])
				open = -1
			}
		}
	}
	if len(matched) == 0 {
		return ""
	}
	if len(matched) == 1 {
		return idx.defs[matched[0]].raw
	}
	slices.Sort(matched)
	var used strings.Builder
	for _, di := range matched {
		used.WriteString(idx.defs[di].raw)
	}
	return used.String()
}

func normalizeRefLabel(s string) string {
	needWork := false
	prevSpace := false
	n := len(s)
	for i := 0; i < n; i++ {
		c := s[i]
		if c >= 0x80 {
			return parser.NormalizeLabel(s)
		}
		if c >= 'A' && c <= 'Z' || c == '\t' || c == '\n' || c == '\r' {
			needWork = true
			continue
		}
		if c == ' ' {
			if i == 0 || i == n-1 || prevSpace {
				needWork = true
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
	}
	if !needWork {
		return s
	}
	var buf [64]byte
	var out []byte
	if n <= len(buf) {
		out = buf[:0]
	} else {
		out = make([]byte, 0, n)
	}
	space := false
	for i := 0; i < n; i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			space = len(out) > 0
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

func stripBlockquoteLines(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		nl := strings.IndexByte(s[i:], '\n')
		if nl < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i : i+nl+1])
		i += nl + 1
		for i < len(s) {
			j := i
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if j < len(s) && s[j] == '>' {
				i = j + 1
				if i < len(s) && s[i] == ' ' {
					i++
				}
				continue
			}
			break
		}
	}
	return b.String()
}

func isASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

func skipSPNL(s string, pos int) int {
	for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
		pos++
	}
	if pos < len(s) && s[pos] == '\r' {
		pos++
	}
	if pos < len(s) && s[pos] == '\n' {
		pos++
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
			pos++
		}
	}
	return pos
}

func scanLinkDestination(s string, i int) (int, bool) {
	if i < len(s) && s[i] == '<' {
		for j := i + 1; j < len(s); j++ {
			switch s[j] {
			case '\\':
				if j+1 < len(s) && isASCIIPunct(s[j+1]) {
					j++
				}
			case '\n', '\r', '<':
				return 0, false
			case '>':
				return j + 1, true
			}
		}
		return 0, false
	}
	parens := 0
	j := i
loop:
	for j < len(s) {
		c := s[j]
		switch {
		case c == '\\' && j+1 < len(s) && isASCIIPunct(s[j+1]):
			j += 2
		case c == '(':
			parens++
			if parens > 32 {
				return 0, false
			}
			j++
		case c == ')':
			if parens < 1 {
				break loop
			}
			parens--
			j++
		case c <= ' ' || c == 0x7f:
			break loop
		default:
			j++
		}
	}
	if j == i || parens != 0 {
		return 0, false
	}
	return j, true
}

func scanLinkTitle(s string, i int) (int, bool) {
	if i >= len(s) {
		return 0, false
	}
	end := s[i]
	switch end {
	case '"', '\'':
	case '(':
		end = ')'
	default:
		return 0, false
	}
	for j := i + 1; j < len(s); j++ {
		switch c := s[j]; {
		case c == '\\' && j+1 < len(s):
			j++
		case c == end:
			return j + 1, true
		case c == '(' && end == ')':
			return 0, false
		}
	}
	return 0, false
}

// parseOneLinkRefDef matches CommonMark link reference definition syntax
// (mirroring parser/inline.go parseReference) without allocating a Document.
func parseOneLinkRefDef(s string, start int) (raw, key string, next int, ok bool) {
	pos := start
	spaces := 0
	for pos < len(s) && s[pos] == ' ' && spaces < 3 {
		pos++
		spaces++
	}
	if pos >= len(s) || s[pos] != '[' {
		return "", "", 0, false
	}
	labelStart := pos + 1
	j := labelStart
	labelEnd := -1
	for j < len(s) && j-pos <= 1001 {
		switch s[j] {
		case '\\':
			j++
		case '[':
			return "", "", 0, false
		case ']':
			if j-pos > 1000 {
				return "", "", 0, false
			}
			labelEnd = j
			pos = j + 1
		}
		if labelEnd >= 0 {
			break
		}
		j++
	}
	if labelEnd < 0 || pos >= len(s) || s[pos] != ':' {
		return "", "", 0, false
	}
	pos++
	pos = skipSPNL(s, pos)
	pos, ok = scanLinkDestination(s, pos)
	if !ok {
		return "", "", 0, false
	}
	beforeTitle := pos
	pos = skipSPNL(s, pos)
	hasTitle := false
	if pos != beforeTitle {
		if tEnd, tok := scanLinkTitle(s, pos); tok {
			pos = tEnd
			hasTitle = true
		}
	}
	if !hasTitle {
		pos = beforeTitle
	}
	atEnd := func() bool {
		k := pos
		for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
			k++
		}
		if k < len(s) && s[k] == '\r' {
			k++
		}
		if k == len(s) || s[k] == '\n' {
			if k < len(s) {
				k++
			}
			pos = k
			return true
		}
		return false
	}
	if !atEnd() {
		if !hasTitle {
			return "", "", 0, false
		}
		pos = beforeTitle
		if !atEnd() {
			return "", "", 0, false
		}
	}
	key = normalizeRefLabel(s[labelStart:labelEnd])
	if key == "" {
		return "", "", 0, false
	}
	raw = s[start:pos]
	if !strings.HasSuffix(raw, "\n") {
		raw += "\n"
	}
	return raw, key, pos, true
}

func buildDefIndex(gaps []string) *mdDefIndex {
	var defs []mdRefDef
	var byKey map[string]int
	var chunkDefs []mdRefDef
	for _, gap := range gaps {
		rem := gap
		for {
			var chunk string
			if cut := strings.Index(rem, "\n\n"); cut >= 0 {
				chunk = rem[:cut]
				rem = rem[cut+2:]
			} else {
				chunk = rem
				rem = ""
			}
			s := strings.TrimSpace(chunk)
			if strings.HasPrefix(s, "[") {
				chunkDefs = chunkDefs[:0]
				pos := 0
				okAll := true
				for pos < len(s) {
					for pos < len(s) && (s[pos] == '\n' || s[pos] == '\r') {
						pos++
					}
					if pos >= len(s) {
						break
					}
					raw, key, next, ok := parseOneLinkRefDef(s, pos)
					if !ok {
						okAll = false
						break
					}
					chunkDefs = append(chunkDefs, mdRefDef{key: key, raw: raw})
					pos = next
				}
				if okAll && len(chunkDefs) > 0 {
					if byKey == nil {
						byKey = make(map[string]int, len(chunkDefs))
					}
					for _, df := range chunkDefs {
						if _, exists := byKey[df.key]; !exists {
							byKey[df.key] = len(defs)
							defs = append(defs, df)
						}
					}
				}
			}
			if rem == "" {
				break
			}
		}
	}
	if len(defs) == 0 {
		return nil
	}
	return &mdDefIndex{defs: defs, byKey: byKey}
}

// partKey is how the list knows a part as the text changes: by its text,
// and which of the parts of that text it is.
type partKey struct {
	text string
	n    int
}

// previewPause is how long the text of a preview's tab stays as it is
// before the preview shows it, as in Zed: typing in a long file does not
// parse it all again at every key.
const previewPause = 200 * time.Millisecond

// A Markdown view builds and lays out all its blocks at every frame. A
// text longer than previewWhole shows in parts of about previewPart, each
// a row of a list, which builds only the rows in view: a footnote shows
// in its part, and a reference to it from another part as written, [^1],
// and text is selected within a part. A shorter one shows whole, until it
// was cut in parts once: it stays so, and keeps its place as it shrinks.
const (
	previewWhole = 16 << 10
	previewPart  = 4 << 10
)

func (d *doc) markdown() bool {
	l := d.st.Buffer.Language()
	return d.plain() && l != nil && l.Name == "Markdown"
}

// openPreview opens a tab previewing src in its group, or with side in
// the group beside it, the source keeping the keyboard there, as Zed's
// markdown: open preview to the side does. With one group, the window
// splits into two columns first. A preview of src already in the group
// comes to the front instead.
func (a *app) openPreview(src *doc, side bool) {
	gi, _ := a.locate(src)
	if gi < 0 || !src.markdown() {
		return
	}
	if side {
		if len(a.groups) == 1 {
			a.setLayout(layoutOf(2, 1))
		}
		gi = (gi + 1) % len(a.groups)
	}
	g := a.groups[gi]
	i := slices.IndexFunc(g.docs, func(d *doc) bool { return d.md != nil && d.md.src == src })
	if i < 0 {
		v := src.st.Buffer.Version()
		d := newDoc("", "")
		d.kind, d.md = mdDoc, &mdPreview{src: src, seen: v}
		d.md.show(src.st.Buffer.String(), v)
		g.docs = append(g.docs, d)
		i = len(g.docs) - 1
	}
	if !side {
		a.show(g.docs[i])
		return
	}
	g.active = i
	a.show(src)
}

func (p *mdPreview) refresh(d *doc) {
	c := ui.Current()
	b := p.src.st.Buffer
	v := b.Version()
	if v == p.ver {
		return
	}
	if v != p.seen {
		p.seen, p.at = v, c.Now()
	}
	if wait := previewPause - c.Now().Sub(p.at); wait > 0 {
		if p.cancelTimer != nil {
			p.cancelTimer()
		}
		p.cancelTimer = c.After(wait, func() {
			p.cancelTimer = nil
			p.refresh(d)
			bump(d.rev)
		})
		return
	}
	p.show(b.String(), v)
	bump(d.rev)
}

func commonPrefixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	const step = 4096
	for i+step <= n && a[i:i+step] == b[i:i+step] {
		i += step
	}
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// tryUpdateSinglePart handles edits strictly contained within one clean part
// without re-running full-document block parsing or rebuilding def indexes.
func (p *mdPreview) tryUpdateSinglePart(text string) bool {
	if p.doc == nil || len(p.parts) < 2 || len(p.partOffsets) != len(p.parts)+1 || len(p.partHasDef) != len(p.parts) {
		return false
	}
	old := p.text
	if text == old {
		return true
	}
	pref := commonPrefixLen(old, text)
	// Find part k whose byte range [partOffsets[k], partOffsets[k+1]) contains pref.
	k, found := slices.BinarySearch(p.partOffsets, pref)
	if !found {
		k--
	}
	if k < 0 || k >= len(p.parts) {
		return false
	}
	if p.partHasDef[k] {
		return false
	}
	partStart := p.partOffsets[k]
	oldEnd := p.partOffsets[k+1]
	delta := len(text) - len(old)
	newEnd := oldEnd + delta
	if newEnd <= partStart || newEnd > len(text) || old[oldEnd:] != text[newEnd:] {
		return false
	}
	oldPart := p.parts[k].text
	newPart := text[partStart:newEnd]
	if len(newPart) >= previewPart {
		return false
	}
	if k > 0 && !strings.HasSuffix(p.parts[k-1].text, "\n\n") {
		return false
	}
	if !strings.HasSuffix(oldPart, "\n\n") || !strings.HasSuffix(newPart, "\n\n") {
		return false
	}
	// Ensure old and new part texts are unique so no other part's duplicate index n shifts.
	if p.partSeen[oldPart] != 1 || p.partSeen[newPart] != 0 {
		return false
	}
	if p.scratch == nil {
		p.scratch = parser.New(parser.Default)
	}
	const sentinel = "# _lime_sentinel_\n"
	sd := p.scratch
	sd.Set(newPart + sentinel)
	sentinelStart := len(newPart)
	headLevel := 0
	sentinelOK := false
	prevEnd := 0
	blockCount := 0
	for i := range sd.Children(0) {
		b := sd.Block(i)
		if b.Start == sentinelStart {
			sentinelOK = b.Kind == parser.Heading
			break
		}
		if b.End > sentinelStart {
			return false
		}
		if b.Kind == parser.FootnoteDefinition || b.Kind == parser.Frontmatter {
			return false
		}
		if strings.IndexByte(newPart[prevEnd:b.Start], '[') >= 0 {
			return false
		}
		prevEnd = b.End
		if blockCount == 0 {
			if b.Kind == parser.Heading {
				if strings.LastIndexByte(newPart[:b.Start], '\n')+1 != 0 {
					return false
				}
				headLevel = b.Level
			}
		} else if b.Kind == parser.Heading {
			return false
		}
		blockCount++
	}
	if !sentinelOK || blockCount == 0 || (k > 0 && (p.parts[k].headLevel > 0) != (headLevel > 0)) {
		return false
	}
	if strings.IndexByte(newPart[prevEnd:], '[') >= 0 {
		return false
	}
	cloned := strings.Clone(newPart)
	delete(p.partSeen, oldPart)
	p.partSeen[cloned] = 1
	p.parts[k] = mdPart{text: cloned, defs: p.defIndex, headLevel: headLevel, n: 0}
	if k < len(p.headSlugs) {
		p.headSlugs[k] = ""
	}
	if delta != 0 {
		for j := k + 1; j < len(p.partOffsets); j++ {
			p.partOffsets[j] += delta
		}
	}
	p.docSynced = false
	return true
}

// show makes text, version ver of the source's, what p shows: whole, or
// in a part at each top-level heading, which a link to it scrolls to the
// top, and wherever a part grew to previewPart.
func (p *mdPreview) show(text string, ver uint64) {
	p.ver = ver
	p.partsVer++
	if p.tryUpdateSinglePart(text) {
		p.text = text
		return
	}
	p.text = text
	p.parts = p.parts[:0]
	p.partOffsets = p.partOffsets[:0]
	p.partHasDef = p.partHasDef[:0]
	p.headBlocks = p.headBlocks[:0]
	clear(p.headSlugs)
	p.headSlugs = p.headSlugs[:0]
	if len(text) <= previewWhole && p.doc == nil {
		p.parts = append(p.parts, mdPart{text: text})
		p.docSynced = false
		return
	}
	if p.doc == nil {
		p.doc = parser.New(parser.Default)
	}
	d := p.doc
	d.Set(text)
	p.docSynced = true
	// Link reference definitions are no block: they are between blocks
	// and after the last, with the ends of some (a table's last |, a
	// heading's closing #s), and go before each part for its links to
	// them.
	var curGaps []string
	partDef := false
	collectGap := func(gap string) {
		if strings.IndexByte(gap, '[') >= 0 {
			curGaps = append(curGaps, gap)
			partDef = true
		}
	}
	start, headLevel, headBlock, end := 0, 0, -1, 0
	for i := range d.Children(0) {
		b := d.Block(i)
		gap := text[end:b.Start]
		end = b.End
		at := strings.LastIndexByte(text[:b.Start], '\n') + 1
		if at > start && (b.Kind == parser.Heading || at-start >= previewPart) {
			// Split gap at part boundary at so each part accurately tracks whether it held a def gap.
			if split := at - (b.Start - len(gap)); split > 0 && split < len(gap) {
				collectGap(gap[:split])
				p.parts = append(p.parts, mdPart{text: text[start:at], headLevel: headLevel})
				p.partOffsets = append(p.partOffsets, start)
				p.partHasDef = append(p.partHasDef, partDef)
				p.headBlocks = append(p.headBlocks, headBlock)
				start, headLevel, headBlock, partDef = at, 0, -1, false
				collectGap(gap[split:])
			} else {
				collectGap(gap)
				p.parts = append(p.parts, mdPart{text: text[start:at], headLevel: headLevel})
				p.partOffsets = append(p.partOffsets, start)
				p.partHasDef = append(p.partHasDef, partDef)
				p.headBlocks = append(p.headBlocks, headBlock)
				start, headLevel, headBlock, partDef = at, 0, -1, false
			}
		} else {
			collectGap(gap)
		}
		if b.Kind == parser.FootnoteDefinition || b.Kind == parser.Frontmatter {
			partDef = true
		}
		if at == start && b.Kind == parser.Heading {
			headLevel = b.Level
			headBlock = i
		}
	}
	collectGap(text[end:])
	if !slices.Equal(p.defGaps, curGaps) {
		p.defGaps = curGaps
		p.defIndex = buildDefIndex(curGaps)
	}
	p.parts = append(p.parts, mdPart{text: text[start:], headLevel: headLevel})
	p.partOffsets = append(p.partOffsets, start, len(text))
	p.partHasDef = append(p.partHasDef, partDef)
	p.headBlocks = append(p.headBlocks, headBlock)
	if p.partSeen == nil {
		p.partSeen = make(map[string]int, len(p.parts))
	} else {
		clear(p.partSeen)
	}
	for k := range p.parts {
		pt := &p.parts[k]
		pt.defs = p.defIndex
		pt.n = p.partSeen[pt.text]
		p.partSeen[pt.text]++
	}
}

func schemeCodeColors(sc *scheme) *markdown.CodeColors {
	eth := sc.editorTheme()
	cc := &markdown.CodeColors{Text: eth.Text}
	for i := range eth.Tokens {
		cc.Tokens[i] = markdown.TokenStyle{
			Color:  eth.Tokens[i].Color,
			Italic: eth.Tokens[i].Italic,
			Bold:   eth.Tokens[i].Bold,
		}
	}
	return cc
}

func (a *app) previewOptions(d *doc, p *mdPreview) *markdown.Options {
	c := ui.Current()
	dir := ""
	if p.src.path != "" {
		dir = filepath.Dir(p.src.path)
	}
	// Moving the document changes the base directory for cached images.
	if p.opts == nil || dir != p.dir {
		p.dir = dir
		p.opts = &markdown.Options{}
		p.opts.LoadImage = func(ctx context.Context, u string) (ui.ImageSource, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if s, err := url.PathUnescape(u); err == nil {
				u = s
			}
			path, ok := localFile(dir, strings.TrimPrefix(u, "file:"))
			if !ok {
				return nil, os.ErrNotExist
			}
			// FileImages only accepts paths inside dir. Previews also show
			// absolute paths and images in sibling folders.
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if strings.EqualFold(filepath.Ext(path), ".svg") {
				return ui.ParseSVG(data)
			}
			return ui.DecodeBitmap(data)
		}
	}
	// The default theme's spacing spaces the parts.
	th := *ui.Untrack(c.Theme)
	if a.uiThemeBase != nil {
		th.FontSize = a.uiThemeBase.FontSize
	}
	p.theme = *markdown.DefaultTheme(&th)
	p.theme.CodeFont, p.theme.CodeColors = a.set.ContentFont, schemeCodeColors(a.scheme)
	if p.anchorSig == nil {
		p.anchorSig = ui.NewSignal("")
	}
	p.opts.Theme = &p.theme
	p.opts.OnLink = func(link string) bool { a.followLink(c, d, p, link); return true }
	p.opts.Anchor = p.anchorSig.Get
	return p.opts
}

// localFile returns the file at path, from dir when relative, if it is an
// ordinary file of this machine. A volume longer than C:, as Windows reads
// \\host\share, \\?\ and \??\UNC\host, is another machine's, which it
// sends the user's credentials to, or a device's; reading a device such as
// /dev/zero never ends.
func localFile(dir, path string) (string, bool) {
	if len(filepath.VolumeName(path)) > 2 {
		return "", false
	}
	if !filepath.IsAbs(path) {
		if dir == "" {
			return "", false
		}
		path = filepath.Join(dir, filepath.FromSlash(path))
	}
	fi, err := os.Stat(path)
	return path, err == nil && fi.Mode().IsRegular()
}

func isHeading(d *parser.Document, i int, slug string) bool {
	return d.Block(i).Kind == parser.Heading && markdown.Slug(parser.PlainText(d.Inlines(i))) == strings.ToLower(slug)
}

// scrollToAnchor scrolls p.heading to the top of the view, as a link to
// it does in a browser, before the heading is built.
func (p *mdPreview) scrollToAnchor(d *parser.Document, i int) bool {
	if p.heading != "" && isHeading(d, i, p.heading) {
		box := ui.Box()
		c := ui.Current()
		c.Post(func() { box.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start}) })
		p.heading = ""
	}
	return false
}

// followLink goes where a link of p points: a web page to the browser, a
// heading of p to the top, or a file, by its path from p's, to a tab, as
// Zed's preview does. Other links do nothing.
func (a *app) followLink(c *ui.Context, d *doc, p *mdPreview, link string) {
	if s, ok := strings.CutPrefix(link, "#"); ok {
		if u, err := url.PathUnescape(s); err == nil {
			s = u
		}
		p.anchor = s
		p.scrollAnchorNow()
		bump(d.rev)
		return
	}
	scheme := ""
	if u, err := url.Parse(link); err == nil {
		scheme = u.Scheme
	}
	if scheme == "http" || scheme == "https" {
		c.OpenURL(link)
		return
	}
	path, _, _ := strings.Cut(link, "#")
	if s, err := url.PathUnescape(path); err == nil {
		path = s
	}
	// A path of Windows, as C:\docs, parses as of a scheme.
	if scheme != "" && !filepath.IsAbs(path) {
		return
	}
	if path, ok := localFile(p.dir, path); ok {
		a.open([]string{path})
	}
}

func (p *mdPreview) scrollAnchorNow() {
	p.heading, p.anchor = p.anchor, ""
	if p.heading == "" {
		return
	}
	want := strings.ToLower(p.heading)
	if k := p.headingPartIndex(want); k >= 0 {
		if p.listEl != nil {
			p.listEl.ScrollTo(k, style.Start)
		}
		p.heading = ""
		return
	}
	if p.anchorSig != nil {
		p.anchorSig.Set("")
		p.anchorSig.Set(p.heading)
	}
	p.heading = ""
}

func (a *app) previewTab(d *doc) {
	c := ui.Current()
	p := d.md
	ui.Watch(func() uint64 { return p.src.st.Version() }, func(uint64, uint64) {
		p.refresh(d)
	})
	ui.OnCleanup(func() {
		if p.cancelTimer != nil {
			p.cancelTimer()
			p.cancelTimer = nil
		}
	})
	col := ui.Column().Key(key(d)).Style(
		style.Grow(1), style.Width(style.Fill), style.MinHeight(0),
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			return a.scheme.bg
		}),
	)
	ui.Watch(func() bool { return col.FocusWithin() }, func(in, _ bool) {
		if in && a.current() != d {
			a.show(d)
		}
	})
	col.Children(func() {
		type previewStyleKey struct {
			dir      string
			uiTheme  *ui.Theme
			baseFont float32
			codeFont string
			sc       *scheme
		}
		ui.DynamicOn(func() previewStyleKey {
			a.l.rev.Get()
			th := c.Theme()
			dir := ""
			if p.src.path != "" {
				dir = filepath.Dir(p.src.path)
			}
			var baseFont float32
			if a.uiThemeBase != nil {
				baseFont = a.uiThemeBase.FontSize
			}
			return previewStyleKey{
				dir:      dir,
				uiTheme:  th,
				baseFont: baseFont,
				codeFont: a.set.ContentFont,
				sc:       a.scheme,
			}
		}, func(previewStyleKey) {
			opts := a.previewOptions(d, p)
			th := &p.theme
			ui.Show(func() bool {
				d.rev.Get()
				return len(p.parts) == 1
			}, func() {
				p.listEl = nil
				ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Label(d.name()).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(24, 32)).Children(func() {
						markdown.View(func() string {
							d.rev.Get()
							if len(p.parts) == 0 {
								return ""
							}
							return p.parts[0].source()
						}, opts)
					})
				})
			}, func() {
				var cachedParts []mdPart
				var cachedPartsVer uint64
				partsMemo := ui.NewMemoFunc(func() []mdPart {
					d.rev.Get()
					if cachedParts == nil || cachedPartsVer != p.partsVer {
						cachedParts = slices.Clone(p.parts)
						cachedPartsVer = p.partsVer
					}
					return cachedParts
				}, slices.Equal)
				lastPartIdx := ui.NewMemo(func() int {
					d.rev.Get()
					return len(p.parts) - 1
				})
				list := ui.List(partsMemo, func(pt mdPart) partKey {
					return partKey{pt.text, pt.n}
				}, func(pt mdPart, r ui.ListRow) {
					ui.Column().Style(style.Dynamic(func() style.Attr {
						k := r.Index()
						top, bottom := th.BlockSpacing*th.FontSize, float32(0)
						if pt.headLevel > 0 {
							top = max(top, th.Headings[pt.headLevel-1].Top*th.FontSize)
						}
						if k == 0 {
							top = 24
						}
						if k == lastPartIdx.Get() {
							bottom = 24
						}
						return style.Padding(top, 32, bottom, 32)
					})).Children(func() {
						markdown.View(pt.source(), opts)
					})
				})
				p.listEl = list
				list.Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Label(d.name())
			})
		})
	})
}

func (p *mdPreview) headingPartIndex(want string) int {
	if p.doc == nil {
		return -1
	}
	if !p.docSynced {
		p.doc.Set(p.text)
		p.docSynced = true
		p.headBlocks = p.headBlocks[:0]
		clear(p.headSlugs)
		p.headSlugs = p.headSlugs[:0]
		start, headBlock := 0, -1
		for i := range p.doc.Children(0) {
			b := p.doc.Block(i)
			at := strings.LastIndexByte(p.text[:b.Start], '\n') + 1
			if at > start && (b.Kind == parser.Heading || at-start >= previewPart) {
				p.headBlocks = append(p.headBlocks, headBlock)
				start, headBlock = at, -1
			}
			if at == start && b.Kind == parser.Heading {
				headBlock = i
			}
		}
		p.headBlocks = append(p.headBlocks, headBlock)
	}
	if len(p.headBlocks) != len(p.parts) {
		return -1
	}
	if len(p.headSlugs) != len(p.parts) {
		p.headSlugs = make([]string, len(p.parts))
	}
	for k, pt := range p.parts {
		if pt.headLevel == 0 {
			continue
		}
		slug := p.headSlugs[k]
		if slug == "" && p.headBlocks[k] >= 0 {
			slug = markdown.Slug(parser.PlainText(p.doc.Inlines(p.headBlocks[k])))
			p.headSlugs[k] = slug
		}
		if slug == want {
			return k
		}
	}
	return -1
}

func (p *mdPreview) title() string { return locales.TabPreview(p.src.name()) }
