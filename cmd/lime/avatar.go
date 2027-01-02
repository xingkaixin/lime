package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// Avatars display at 15-20 DIPs; 48px is crisp at 2x Retina while cutting
	// RGBA memory from ~64 KB (128x128) to ~9 KB per decoded bitmap.
	avatarMaxPixels  = 48
	maxCachedAvatars = 256

	avatarTripFailures = 3
)

var (
	avatarNow         = time.Now
	avatarBackoffBase = 15 * time.Second
	avatarBackoffMax  = 60 * time.Second
	avatarAllowNoWin  = false
	avatarUpdate      = func(a *app, fn func()) {
		if a.win != nil {
			a.win.Update(fn)
		}
	}
)

// avatarURL is the picture GitHub keeps for the account of email, as Zed
// asks for it: by the email, from GitHub's CDN, without its API. Bots have
// none.
func avatarURL(email string) string {
	if strings.HasSuffix(strings.ToLower(email), "[bot]@users.noreply.github.com") {
		return ""
	}
	return "https://avatars.githubusercontent.com/u/e?email=" + url.QueryEscape(email) + "&s=128"
}

// Slow downloads must not hold up cached pictures as the history scrolls.
var (
	avatarCacheSlots = make(chan struct{}, 4)
	avatarFetchSlots = make(chan struct{}, 4)
)

type avatarBreaker struct {
	mu        sync.Mutex
	cond      *sync.Cond
	failures  int
	trips     int
	inFlight  int
	openUntil time.Time
	probing   bool
}

var avatarCircuit avatarBreaker

func avatarBackoffDuration(trips int) time.Duration {
	d := avatarBackoffBase
	for i := 1; i < trips && d < avatarBackoffMax; i++ {
		d *= 2
	}
	if d > avatarBackoffMax {
		d = avatarBackoffMax
	}
	return d
}

func (b *avatarBreaker) ensureCondLocked() {
	if b.cond == nil {
		b.cond = sync.NewCond(&b.mu)
	}
}

func (b *avatarBreaker) broadcastLocked() {
	if b.cond != nil {
		b.cond.Broadcast()
	}
}

func (b *avatarBreaker) reset() {
	b.mu.Lock()
	b.failures = 0
	b.trips = 0
	b.inFlight = 0
	b.openUntil = time.Time{}
	b.probing = false
	b.broadcastLocked()
	b.mu.Unlock()
}

func (b *avatarBreaker) state(now time.Time) (open bool, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() && now.Before(b.openUntil) {
		return true, b.openUntil
	}
	if b.probing {
		return true, now.Add(avatarBackoffBase)
	}
	return false, time.Time{}
}

func (b *avatarBreaker) preCheck(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() && (now.Before(b.openUntil) || b.probing) {
		return false
	}
	return true
}

// beginFetch gates a network download after a fetch slot is acquired.
// While an earlier failure has in-flight peers from the same wave, new dials
// wait for those peers to either succeed or trip the circuit instead of
// launching a second doomed wave into a blackholed network.
func (b *avatarBreaker) beginFetch() (allowed, isProbe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		now := avatarNow()
		if !b.openUntil.IsZero() {
			if now.Before(b.openUntil) || b.probing {
				return false, false
			}
			b.probing = true
			b.inFlight++
			return true, true
		}
		if b.failures > 0 && b.inFlight > 0 {
			b.ensureCondLocked()
			b.cond.Wait()
			continue
		}
		b.inFlight++
		return true, false
	}
}

func (b *avatarBreaker) cancelFetch(wasProbe bool) {
	b.mu.Lock()
	if b.inFlight > 0 {
		b.inFlight--
	}
	if wasProbe {
		b.probing = false
	}
	b.broadcastLocked()
	b.mu.Unlock()
}

func (b *avatarBreaker) recordSuccess() {
	b.mu.Lock()
	if b.inFlight > 0 {
		b.inFlight--
	}
	b.failures = 0
	b.trips = 0
	b.openUntil = time.Time{}
	b.probing = false
	b.broadcastLocked()
	b.mu.Unlock()
}

func (b *avatarBreaker) recordFailure(now time.Time, wasProbe bool) {
	b.mu.Lock()
	if b.inFlight > 0 {
		b.inFlight--
	}
	if wasProbe {
		b.probing = false
		b.trips++
		b.openUntil = now.Add(avatarBackoffDuration(b.trips))
		b.broadcastLocked()
		b.mu.Unlock()
		return
	}
	b.failures++
	// Keep the current cooldown window when concurrent in-flight requests
	// from the same wave fail after the circuit has already tripped.
	if b.openUntil.IsZero() || !now.Before(b.openUntil) {
		if b.failures >= avatarTripFailures {
			b.trips++
			b.openUntil = now.Add(avatarBackoffDuration(b.trips))
		}
	}
	b.broadcastLocked()
	b.mu.Unlock()
}

func writeAvatarCache(path string, data []byte) {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".avatar-*.tmp")
	if err != nil {
		return
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return
	}
	_ = os.Chmod(tmp, 0o644)
	if os.Rename(tmp, path) != nil {
		os.Remove(tmp)
	}
}

// loadAvatar reads the picture of email from the cache in dir, else
// fetches it there. An empty file marks an email with none. It blocks,
// so call it off the main thread.
func loadAvatar(dir, email string) *ui.Bitmap {
	bm, _ := loadAvatarResult(dir, email)
	return bm
}

func loadAvatarResult(dir, email string) (bm *ui.Bitmap, transientFail bool) {
	key := strings.ToLower(email)
	if avatarURL(key) == "" {
		return nil, false
	}
	sum := sha256.Sum256([]byte(key))
	path := filepath.Join(dir, "avatars", hex.EncodeToString(sum[:]))
	avatarCacheSlots <- struct{}{}
	b, err := os.ReadFile(path)
	<-avatarCacheSlots
	if err == nil {
		if len(b) == 0 {
			return nil, false
		}
		bm, _ = ui.DecodeBitmapScaled(b, avatarMaxPixels)
		return bm, false
	}

	if !avatarCircuit.preCheck(avatarNow()) {
		return nil, true
	}

	avatarFetchSlots <- struct{}{}
	defer func() { <-avatarFetchSlots }()

	allowed, isProbe := avatarCircuit.beginFetch()
	if !allowed {
		return nil, true
	}
	settled := false
	defer func() {
		if !settled {
			avatarCircuit.cancelFetch(isProbe)
		}
	}()

	b, err = fetchAvatar(key)
	if err != nil {
		settled = true
		avatarCircuit.recordFailure(avatarNow(), isProbe)
		return nil, true
	}
	settled = true
	avatarCircuit.recordSuccess()
	writeAvatarCache(path, b)
	if len(b) == 0 {
		return nil, false
	}
	bm, _ = ui.DecodeBitmapScaled(b, avatarMaxPixels)
	return bm, false
}

type avatarEntry struct {
	key        string
	picture    *ui.Signal[*ui.Bitmap]
	loading    bool
	done       bool
	retryAfter time.Time
	prev, next *avatarEntry
}

type avatarCache struct {
	entries    map[string]*avatarEntry
	head, tail *avatarEntry
}

func (c *avatarCache) len() int { return len(c.entries) }

func (c *avatarCache) get(key string) *avatarEntry {
	e := c.entries[key]
	if e != nil {
		c.moveToFront(e)
	}
	return e
}

func (c *avatarCache) put(e *avatarEntry) {
	if c.entries == nil {
		c.entries = make(map[string]*avatarEntry)
	}
	c.entries[e.key] = e
	c.pushFront(e)
	for len(c.entries) > maxCachedAvatars && c.tail != nil {
		old := c.tail
		c.remove(old)
		delete(c.entries, old.key)
	}
}

func (c *avatarCache) pushFront(e *avatarEntry) {
	e.prev = nil
	e.next = c.head
	if c.head != nil {
		c.head.prev = e
	} else {
		c.tail = e
	}
	c.head = e
}

func (c *avatarCache) remove(e *avatarEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		c.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		c.tail = e.prev
	}
	e.prev, e.next = nil, nil
}

func (c *avatarCache) moveToFront(e *avatarEntry) {
	if c.head == e {
		return
	}
	c.remove(e)
	c.pushFront(e)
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
	key := strings.ToLower(email)
	e := l.avatars.get(key)
	if e == nil {
		e = &avatarEntry{key: key, picture: ui.NewSignal[*ui.Bitmap](nil)}
		l.avatars.put(e)
	}
	// Tests open no window, and fetch nothing.
	if (a.win == nil && !avatarAllowNoWin) || l.dir == "" {
		return e.picture
	}
	if e.done || e.loading {
		return e.picture
	}
	now := avatarNow()
	if !e.retryAfter.IsZero() && now.Before(e.retryAfter) {
		return e.picture
	}
	e.loading = true
	dir := l.dir
	go func() {
		bm, transientFail := loadAvatarResult(dir, key)
		var retryAt time.Time
		if transientFail {
			now := avatarNow()
			if open, until := avatarCircuit.state(now); open {
				retryAt = until
			} else {
				retryAt = now.Add(avatarBackoffBase)
			}
		}
		avatarUpdate(a, func() {
			e.loading = false
			if bm != nil {
				e.done = true
				e.retryAfter = time.Time{}
				e.picture.Set(bm)
				return
			}
			if !transientFail {
				e.done = true
				e.retryAfter = time.Time{}
				return
			}
			e.retryAfter = retryAt
		})
	}()
	return e.picture
}
