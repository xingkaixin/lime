package main

import (
	"cmp"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

// textCodec converts between an external character encoding and UTF-8.
type textCodec interface {
	decode(raw string) (string, bool)
	encode(text []byte) ([]byte, error)
}

// fileEncoding is an encoding files are read and saved in, by Sublime
// Text's name for it. The buffer holds the text as UTF-8 whatever the
// file's encoding.
type fileEncoding struct {
	name  string
	label func(locales.Messages) string
	codec textCodec
	bom   string
}

var utf8Encoding = &fileEncoding{name: "UTF-8"}

var errNotUTF8 = errors.New("text isn't UTF-8")

// defaultFallback is Sublime Text's fallback_encoding.
const defaultFallback = "Western (Windows 1252)"

func (e *fileEncoding) title(m locales.Messages) string {
	if e.label != nil {
		return e.label(m)
	}
	return e.name
}

func (e *fileEncoding) reopenID() string { return "reopen " + e.name }
func (e *fileEncoding) saveID() string   { return "save " + e.name }

func encodingNamed(name string) *fileEncoding {
	for _, e := range encodings {
		if strings.EqualFold(e.name, name) {
			return e
		}
	}
	return nil
}

func detectEncoding(raw, fallback string) *fileEncoding {
	for _, e := range encodings {
		if e.bom != "" && strings.HasPrefix(raw, e.bom) {
			return e
		}
	}
	if utf8.ValidString(raw) {
		return utf8Encoding
	}
	return cmp.Or(encodingNamed(fallback), encodingNamed(defaultFallback))
}

// decode is raw, bytes in e, as UTF-8 without e's BOM, and whether the
// text saves back as raw was. Bytes e has no character for decode to
// U+FFFD, which would save as another character; UTF-8 keeps them as
// they are.
func (e *fileEncoding) decode(raw string) (string, bool) {
	raw = strings.TrimPrefix(raw, e.bom)
	if e.codec == nil {
		return raw, true
	}
	return e.codec.decode(raw)
}

// openText is raw, a file's bytes, as UTF-8, and the encoding it is in:
// as detectEncoding has it, or UTF-8 where that would not save back as
// raw was, which keeps the bytes as they are.
func openText(raw, fallback string) (string, *fileEncoding) {
	e := detectEncoding(raw, fallback)
	if text, ok := e.decode(raw); ok {
		return text, e
	}
	return raw, utf8Encoding
}

// reopenText is raw, the file of a doc in e read again, in e where its
// BOM, or its characters past ASCII being UTF-8, don't say otherwise and
// it saves back as it was; else as openText has it.
func reopenText(raw string, e *fileEncoding, fallback string) (string, *fileEncoding) {
	if d := detectEncoding(raw, e.name); d == e || e.bom == "" && d == utf8Encoding && ascii(raw) {
		if text, ok := e.decode(raw); ok {
			return text, e
		}
	}
	return openText(raw, fallback)
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// encode is text, UTF-8, in e and after e's BOM, or the error of a
// character e has none for. Bytes of text that aren't UTF-8 are an error
// too, which the encoders of x/text would save as U+FFFD.
func (e *fileEncoding) encode(text []byte) ([]byte, error) {
	if e.codec != nil {
		if !utf8.Valid(text) {
			return nil, errNotUTF8
		}
		var err error
		if text, err = e.codec.encode(text); err != nil {
			return nil, err
		}
	}
	if e.bom == "" {
		return text, nil
	}
	return append([]byte(e.bom), text...), nil
}

func (d *doc) encoding() *fileEncoding { return cmp.Or(d.enc, utf8Encoding) }

func encodingCommands() []command {
	var c []command
	for _, e := range encodings {
		c = append(c,
			command{id: e.reopenID(), caption: func(m locales.Messages) string { return m.CmdReopenWithEncoding(e.title(m)) },
				run: withDoc(func(a *app, d *doc) { a.reopen(d, e) })},
			command{id: e.saveID(), caption: func(m locales.Messages) string { return m.CmdSaveWithEncoding(e.title(m)) },
				run: withSource(func(a *app, d *doc) {
					a.saveThen(d, e, nil)
				})})
	}
	return c
}

// reopenable reports whether d's file can be read again in another
// encoding: not over changes not saved, as in Sublime Text, which would
// lose them.
func reopenable(d *doc) bool { return d.kind == textDoc && d.path != "" && !d.dirty() }

func (a *app) reopen(d *doc, e *fileEncoding) {
	if !reopenable(d) {
		if d.path != "" {
			a.notifyError(locales.StatusReopenUnsaved())
		}
		return
	}
	raw, err := readText(d.path)
	if err != nil {
		go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(d.path)), err.Error())
		return
	}
	text, ok := e.decode(raw)
	if !ok {
		a.notifyError(locales.StatusNotInEncoding(e.title(locales.In(i18n.Locale()))))
		return
	}
	text, ending := splitLines(text)
	d.enc = e
	d.st.Buffer.Reset(text)
	d.st.Select(0, 0)
	d.setLineEnding(ending)
	d.saved, d.savedEnding = d.st.Buffer.Snapshot(), ending
	d.diffDisk()
	a.l.diskChanged(d)
	d.disk = stampOf(d.path)
	a.readBases(d)
}

func (a *app) encodingButton(d *doc) {
	tx := locales.In(i18n.Locale())
	name := d.encoding().title(tx)
	// The longest of the status bar's items gives way in a narrow window.
	a.statusMenu(name, locales.StatusEncoding(name), func(m *ui.Menu) {
		m.Submenu(locales.MenuReopenWithEncoding(), func(m *ui.Menu) {
			for _, e := range encodings {
				m.Item(e.title(tx)).OnClick(func() { a.run(e.reopenID()) })
			}
		}).Disabled(!reopenable(d))
		m.Submenu(locales.MenuSaveWithEncoding(), func(m *ui.Menu) {
			for _, e := range encodings {
				m.Item(e.title(tx)).OnClick(func() { a.run(e.saveID()) })
			}
		})
	}).Style(style.Shrink(1), style.MinWidth(0))
}
