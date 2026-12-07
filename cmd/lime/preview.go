package main

import (
	"bytes"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
	"golang.org/x/image/webp"

	"lime/locales"
)

type docKind int

const (
	textDoc docKind = iota
	imageDoc
	binaryDoc
	diffDoc
	commitDoc
	findDoc
	mdDoc
)

// imageExts are the images DecodeBitmap reads.
var imageExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"}

// fileKind tells how the file at path shows: an image by its extension,
// binary by a NUL in its first 8000 bytes, as Git tells, or else text.
func fileKind(path string) docKind {
	if slices.Contains(imageExts, strings.ToLower(filepath.Ext(path))) {
		return imageDoc
	}
	f, err := os.Open(path)
	if err != nil {
		return textDoc
	}
	defer f.Close()
	b := make([]byte, 8000)
	n, _ := io.ReadFull(f, b)
	// UTF-16 has NULs in the bytes of most characters.
	if bytes.HasPrefix(b[:n], []byte("\xff\xfe")) || bytes.HasPrefix(b[:n], []byte("\xfe\xff")) {
		return textDoc
	}
	if bytes.IndexByte(b[:n], 0) >= 0 {
		return binaryDoc
	}
	return textDoc
}

func decodeImageBitmap(b []byte) (*ui.Bitmap, error) {
	if img, err := ui.DecodeBitmap(b); err == nil {
		return img, nil
	}
	var decoded image.Image
	var err error
	if decoded, err = webp.Decode(bytes.NewReader(b)); err != nil {
		decoded, err = bmp.Decode(bytes.NewReader(b))
	}
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(decoded), nil
}

func (a *app) loadImage(d *doc) {
	if d.img != nil || d.loading || a.win == nil {
		return
	}
	d.loading = true
	path := d.path
	go func() {
		b, err := os.ReadFile(path)
		var img *ui.Bitmap
		if err == nil {
			img, err = decodeImageBitmap(b)
		}
		a.win.Update(func() {
			d.loading = false
			if err != nil {
				d.kind = binaryDoc
			}
			d.img = img
			bump(d.rev)
			// The tab may have moved to another window.
			a.l.redraw()
		})
	}()
}

func (a *app) preview(gi int, d *doc) {
	c := ui.Current()
	box := ui.Column().Key(key(d)).Style(
		style.Grow(1), style.Width(style.Fill), style.MinHeight(0),
		style.Padding(24), style.Align(style.Center), style.Justify(style.Center),
		style.Background(func() style.Color {
			a.l.rev.Get()
			c.Theme()
			return a.scheme.bg
		}),
	).OnClick(func() { a.focusGroup(gi) })
	if d.kind == imageDoc && d.img == nil {
		a.loadImage(d)
	}
	box.Children(func() {
		ui.Dynamic(func() {
			d.rev.Get()
			switch {
			case d.kind == binaryDoc:
				ui.Text(locales.PreviewBinary()).Style(style.TextColor(func() style.Color {
					a.l.rev.Get()
					c.Theme()
					return a.scheme.chrome().muted
				}))
			case d.img != nil:
				ui.Image(d.img).Fit(ui.ScaleDown).Style(style.Width(style.Fill), style.Height(style.Fill))
			}
		})
	})
}
