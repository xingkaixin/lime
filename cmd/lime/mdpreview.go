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

// mdPreview is what a Markdown preview tab shows, as Zed's: the text of
// another tab as it reads, following its edits, saved or not.
type mdPreview struct {
	src             *doc
	text            string
	ver             uint64
	seen            uint64
	at              time.Time
	doc             *parser.Document
	parts           []mdPart
	opts            *markdown.Options
	dir             string
	theme           markdown.Theme
	listEl          *ui.ListElement[mdPart, partKey]
	anchor, heading string
	anchorSig       *ui.Signal[string]
	cancelTimer     func()
}

type mdPart struct {
	text, defs string
	headLevel  int
	headSlug   string
	n          int
}

// Keep definitions in the list item, outside its key, so a changed link
// rebuilds the row. Only mounted rows need a copy of the combined text.
func (pt mdPart) source() string {
	defs := pt.defs
	if len(defs) > previewPart && len(pt.text) <= previewPart && !strings.Contains(pt.text, "\\") {
		defs = pt.matchingDefs()
	}
	if defs == "" {
		return pt.text
	}
	return defs + "\n" + pt.text
}

// Parsing a long list of definitions for each short row slows scrolling.
// For plain [label]: URL lines a matching label must occur in the text.
// Keep possible matches in order and leave other forms to the parser.
func (pt mdPart) matchingDefs() string {
	if !strings.Contains(pt.text, "[") {
		return ""
	}
	text := parser.NormalizeLabel(pt.text)
	var used strings.Builder
	for line := range strings.Lines(pt.defs) {
		label, dest, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "]: ")
		if !ok || !strings.HasPrefix(label, "[") || strings.ContainsAny(label[1:], "[]\\ \t\r") ||
			dest == "" || strings.ContainsAny(dest, " \t\r") {
			return pt.defs
		}
		if strings.Contains(text, parser.NormalizeLabel(label[1:])) {
			used.WriteString(line)
		}
	}
	return used.String()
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

// show makes text, version ver of the source's, what p shows: whole, or
// in a part at each top-level heading, which a link to it scrolls to the
// top, and wherever a part grew to previewPart.
func (p *mdPreview) show(text string, ver uint64) {
	p.text, p.ver = text, ver
	p.parts = p.parts[:0]
	if len(text) <= previewWhole && p.doc == nil {
		p.parts = append(p.parts, mdPart{text: text})
		return
	}
	if p.doc == nil {
		p.doc = parser.New(parser.Default)
	}
	d := p.doc
	d.Set(text)
	// Link reference definitions are no block: they are between blocks
	// and after the last, with the ends of some (a table's last |, a
	// heading's closing #s), and go before each part for its links to
	// them.
	var defs strings.Builder
	addDefs := func(gap string) {
		if !strings.Contains(gap, "[") {
			return
		}
		for _, s := range strings.Split(gap, "\n\n") {
			if s = strings.TrimSpace(s); strings.HasPrefix(s, "[") && parser.Parse(s).Len() == 1 {
				defs.WriteString(s + "\n")
			}
		}
	}
	start, headLevel, headSlug, end := 0, 0, "", 0
	for i := range d.Children(0) {
		b := d.Block(i)
		addDefs(text[end:b.Start])
		end = b.End
		at := strings.LastIndexByte(text[:b.Start], '\n') + 1
		if at > start && (b.Kind == parser.Heading || at-start >= previewPart) {
			p.parts = append(p.parts, mdPart{text: text[start:at], headLevel: headLevel, headSlug: headSlug})
			start, headLevel, headSlug = at, 0, ""
		}
		if at == start && b.Kind == parser.Heading {
			headLevel = b.Level
			headSlug = markdown.Slug(parser.PlainText(d.Inlines(i)))
		}
	}
	addDefs(text[end:])
	p.parts = append(p.parts, mdPart{text: text[start:], headLevel: headLevel, headSlug: headSlug})
	seen := map[string]int{}
	for k := range p.parts {
		pt := &p.parts[k]
		pt.defs = defs.String()
		pt.n = seen[pt.text]
		seen[pt.text]++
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
	th := *c.Theme()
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
	if k := slices.IndexFunc(p.parts, func(pt mdPart) bool { return pt.headLevel > 0 && pt.headSlug == strings.ToLower(p.heading) }); k >= 0 {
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
		ui.Dynamic(func() {
			a.l.rev.Get()
			c.Theme()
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
				list := ui.List(func() []mdPart {
					d.rev.Get()
					return slices.Clone(p.parts)
				}, func(pt mdPart) partKey {
					return partKey{pt.text, pt.n}
				}, func(pt mdPart, r ui.ListRow) {
					ui.Column().Style(style.Dynamic(func() style.Attr {
						k := r.Index()
						d.rev.Get()
						top, bottom := th.BlockSpacing*th.FontSize, float32(0)
						if pt.headLevel > 0 {
							top = max(top, th.Headings[pt.headLevel-1].Top*th.FontSize)
						}
						if k == 0 {
							top = 24
						}
						if k == len(p.parts)-1 {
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

func (p *mdPreview) title() string { return locales.TabPreview(p.src.name()) }
