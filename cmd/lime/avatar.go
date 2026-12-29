package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// avatarURL is the picture GitHub keeps for the account of email, as Zed
// asks for it: by the email, from GitHub's CDN, without its API. Bots have
// none.
func avatarURL(email string) string {
	if strings.HasSuffix(email, "[bot]@users.noreply.github.com") {
		return ""
	}
	return "https://avatars.githubusercontent.com/u/e?email=" + url.QueryEscape(email) + "&s=128"
}

// Slow downloads must not hold up cached pictures as the history scrolls.
var (
	avatarCacheSlots = make(chan struct{}, 4)
	avatarFetchSlots = make(chan struct{}, 4)
)

// loadAvatar reads the picture of email from the cache in dir, else
// fetches it there. An empty file marks an email with none. It blocks,
// so call it off the main thread.
func loadAvatar(dir, email string) *ui.Bitmap {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	path := filepath.Join(dir, "avatars", hex.EncodeToString(sum[:]))
	avatarCacheSlots <- struct{}{}
	b, err := os.ReadFile(path)
	if err == nil {
		defer func() { <-avatarCacheSlots }()
	} else {
		<-avatarCacheSlots
		avatarFetchSlots <- struct{}{}
		defer func() { <-avatarFetchSlots }()
		if b, err = fetchAvatar(email); err != nil {
			return nil
		}
		if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
			os.WriteFile(path, b, 0o644)
		}
	}
	if len(b) == 0 {
		return nil
	}
	bm, _ := ui.DecodeBitmap(b)
	return bm
}

var personIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<circle cx="8" cy="5.5" r="2.5" />
		<path d="M3.5 13c.5-2.3 2.3-3.5 4.5-3.5s4 1.2 4.5 3.5" />
	</g>
</svg>`))

// avatar shows the picture of the author of email where the repository
// is on GitHub, and a person in a circle until it loads or where it has
// none, as Zed does.
func (a *app) avatar(email string, size float32) {
	c := ui.Current()
	var picture *ui.Signal[*ui.Bitmap]
	if a.hist.github {
		picture = a.l.avatar(a, email)
	}
	box := ui.Box().Style(
		s.Width(size), s.Height(size), s.NoShrink(true),
		s.Radius(size/2), s.Overflow(s.Clip),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			a.l.rev.Get()
			c.Theme()
			if picture != nil && picture.Get() != nil {
				return s.Transparent
			}
			return a.shell().hover
		}),
	)
	render := func(bm *ui.Bitmap) {
		if bm != nil {
			ui.Image(bm).Style(s.Width(size), s.Height(size))
			return
		}
		ui.Icon(personIcon).Style(s.Width(size*0.7), s.Height(size*0.7), s.TextColor(func() s.Color {
			a.l.rev.Get()
			c.Theme()
			return a.shell().muted
		}))
	}
	box.Children(func() {
		if picture == nil {
			render(nil)
			return
		}
		ui.DynamicOn(picture.Get, render)
	})
}

// avatar shares a signal across all windows showing the same author.
// Its value stays nil until the picture loads or if there is none.
func (l *lime) avatar(a *app, email string) *ui.Signal[*ui.Bitmap] {
	if picture := l.avatars[email]; picture != nil {
		return picture
	}
	if l.avatars == nil {
		l.avatars = map[string]*ui.Signal[*ui.Bitmap]{}
	}
	picture := ui.NewSignal[*ui.Bitmap](nil)
	l.avatars[email] = picture
	// Tests open no window, and fetch nothing.
	if a.win == nil || l.dir == "" {
		return picture
	}
	dir := l.dir
	go func() {
		bm := loadAvatar(dir, email)
		if bm == nil {
			return
		}
		a.win.Update(func() { picture.Set(bm) })
	}()
	return picture
}
