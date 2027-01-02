package main

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

func tabWidth(n int) string { return "set_setting tab_size " + strconv.Itoa(n) }

func indentCommands() []command {
	c := []command{
		{id: "toggle_setting translate_tabs_to_spaces", caption: locales.Messages.CmdIndentUsingSpaces, run: withDoc(func(a *app, d *doc) {
			_, spaces := a.indentOf(d)
			d.indent = editor.IndentSpaces
			if spaces {
				d.indent = editor.IndentTabs
			}
		})},
		{id: "detect_indentation", caption: locales.Messages.CmdGuessIndentation, run: withDoc(func(_ *app, d *doc) { d.guessIndent() })},
		{id: "expand_tabs", caption: locales.Messages.CmdConvertToSpaces, run: withDoc(func(a *app, d *doc) { a.convertIndent(d, true) })},
		{id: "unexpand_tabs", caption: locales.Messages.CmdConvertToTabs, run: withDoc(func(a *app, d *doc) { a.convertIndent(d, false) })},
	}
	for n := 1; n <= 8; n++ {
		caption := func(m locales.Messages) string { return m.CmdTabWidth(n) }
		c = append(c, command{id: tabWidth(n), caption: caption, run: withDoc(func(_ *app, d *doc) { d.tabSize = n })})
	}
	return c
}

func (a *app) applyIndent(d *doc) {
	// A tab_size of 0 in settings.json is the editor's default.
	d.st.TabSize, d.st.Indent = cmp.Or(d.tabSize, a.set.TabSize, 4), cmp.Or(d.indent, a.set.indent())
}

func (a *app) indentOf(d *doc) (size int, spaces bool) {
	a.applyIndent(d)
	return d.st.TabSize, indentUnit(d.st) != "\t"
}

func (a *app) indentButton(d *doc) {
	size, spaces := a.indentOf(d)
	text := locales.StatusTabSize(size)
	if spaces {
		text = locales.StatusSpaces(size)
	}
	a.statusMenu(text, text, func(m *ui.Menu) {
		m.Item(locales.MenuIndentUsingSpaces()).Checked(spaces).OnClick(func() {
			a.run("toggle_setting translate_tabs_to_spaces")
		})
		m.Separator()
		for n := 1; n <= 8; n++ {
			m.Item(locales.MenuTabWidth(n)).Checked(n == size).OnClick(func() {
				a.run(tabWidth(n))
			})
		}
		m.Separator()
		m.Item(locales.MenuGuessIndentation()).OnClick(func() {
			a.run("detect_indentation")
		})
		m.Separator()
		m.Item(locales.MenuConvertToSpaces()).OnClick(func() {
			a.run("expand_tabs")
		})
		m.Item(locales.MenuConvertToTabs()).OnClick(func() {
			a.run("unexpand_tabs")
		})
	})
}

// guessLines and guessBytes bound how much of a file guessIndent reads
// so large or minified files do not stall open.
const (
	guessLines = 10000
	guessBytes = 256 << 10
)

// guessIndent finds how text indents, as Sublime Text's
// detect_indentation does: with tabs when more lines start with one than
// with spaces, else with spaces as many as the step most lines indent by
// from the line before. The style is IndentAuto when no line is
// indented, and the size 0 when the text does not tell it.
func guessIndent(t editor.Snapshot) (size int, style editor.IndentStyle) {
	var steps [9]int
	tabs, spaced, prev := 0, 0, 0
	lineIdx := 0
	inLead := true
	leadFirst := byte(0)
	leadSpaces := 0
	inSpaces := true
	t.Chunks(0, min(t.Len(), guessBytes), func(chunk string) bool {
		for i := 0; i < len(chunk); {
			if !inLead {
				nl := strings.IndexByte(chunk[i:], '\n')
				if nl < 0 {
					return true
				}
				i += nl + 1
				lineIdx++
				if lineIdx >= guessLines {
					return false
				}
				inLead = true
				leadFirst = 0
				leadSpaces = 0
				inSpaces = true
				continue
			}
			c := chunk[i]
			if c == ' ' || c == '\t' {
				if leadFirst == 0 {
					leadFirst = c
				}
				if inSpaces {
					if c == ' ' {
						leadSpaces++
					} else {
						inSpaces = false
					}
				}
				i++
				continue
			}
			if c == '\n' {
				i++
				lineIdx++
				if lineIdx >= guessLines {
					return false
				}
				leadFirst = 0
				leadSpaces = 0
				inSpaces = true
				continue
			}
			// First non-whitespace byte on this line.
			if leadFirst == '\t' {
				tabs++
			} else {
				// One space is a block comment's " * " more often than indentation.
				if leadSpaces > 1 {
					spaced++
				}
				if step := leadSpaces - prev; step > 1 && step < len(steps) {
					steps[step]++
				}
				prev = leadSpaces
			}
			inLead = false
			i++
		}
		return true
	})
	switch {
	case tabs == 0 && spaced == 0:
		return 0, editor.IndentAuto
	case tabs >= spaced:
		return 0, editor.IndentTabs
	}
	for s := 2; s < len(steps); s++ {
		if steps[s] > steps[size] {
			size = s
		}
	}
	return size, editor.IndentSpaces
}

func (d *doc) guessIndent() {
	size, style := guessIndent(d.st.Buffer.Snapshot())
	if style == editor.IndentAuto {
		return
	}
	d.indent = style
	if size > 0 {
		d.tabSize = size
	}
}

func (a *app) convertIndent(d *doc, spaces bool) {
	size, _ := a.indentOf(d)
	t := d.st.Buffer.Snapshot()
	var edits []editor.Edit
	lineStart := 0
	off := 0
	inLead := true
	var lead []byte
	flushLine := func() {
		if len(lead) == 0 {
			return
		}
		col := 0
		needEdit := false
		for _, c := range lead {
			if c == '\t' {
				col += size - col%size
				if spaces {
					needEdit = true
				}
			} else {
				col++
			}
		}
		if !spaces {
			wantTabs, wantSpaces := col/size, col%size
			if len(lead) != wantTabs+wantSpaces {
				needEdit = true
			} else {
				for i := range wantTabs {
					if lead[i] != '\t' {
						needEdit = true
						break
					}
				}
				if !needEdit {
					for i := wantTabs; i < len(lead); i++ {
						if lead[i] != ' ' {
							needEdit = true
							break
						}
					}
				}
			}
		}
		if needEdit {
			to := strings.Repeat(" ", col)
			if !spaces {
				to = strings.Repeat("\t", col/size) + strings.Repeat(" ", col%size)
			}
			edits = append(edits, editor.Edit{Start: lineStart, End: lineStart + len(lead), Text: to})
		}
		lead = lead[:0]
	}
	t.Chunks(0, t.Len(), func(chunk string) bool {
		for i := 0; i < len(chunk); {
			if !inLead {
				nl := strings.IndexByte(chunk[i:], '\n')
				if nl < 0 {
					off += len(chunk) - i
					return true
				}
				off += nl + 1
				i += nl + 1
				lineStart = off
				inLead = true
				continue
			}
			c := chunk[i]
			if c == ' ' || c == '\t' {
				lead = append(lead, c)
				i++
				off++
				continue
			}
			flushLine()
			if c == '\n' {
				i++
				off++
				lineStart = off
				continue
			}
			inLead = false
			i++
			off++
		}
		return true
	})
	if inLead {
		flushLine()
	}
	d.st.Buffer.Edit(edits...)
	d.indent = editor.IndentTabs
	if spaces {
		d.indent = editor.IndentSpaces
	}
}

func translateTabs(style editor.IndentStyle) *bool {
	if style == editor.IndentAuto {
		return nil
	}
	spaces := style == editor.IndentSpaces
	return &spaces
}

func indentStyle(spaces *bool) editor.IndentStyle {
	switch {
	case spaces == nil:
		return editor.IndentAuto
	case *spaces:
		return editor.IndentSpaces
	}
	return editor.IndentTabs
}
