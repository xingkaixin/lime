package main

import (
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tabDrag is a tab the pointer drags, as in Sublime Text: along its tab
// bar, the other tabs making way, or pulled out of it, to another group or
// window, or let go elsewhere, to a window of its own. A window's only tab
// moves the window, and goes into the tab bar of another it is let go on.
type tabDrag struct {
	d     *doc
	g     *group
	grab  ui.Point
	start ui.Point
	at    ui.Point
	on    bool
	out   bool
	off   mygo.Point
	edge  time.Time
}

func (a *app) handleTabPointer(row ui.Element, g *group, d *doc, ev ui.PointerEvent) {
	if ev.Button == 2 {
		if ev.Kind == ui.PointerRelease {
			bounds := d.tabEl.Bounds()
			if ev.X >= 0 && ev.Y >= 0 && ev.X < bounds.W && ev.Y < bounds.H {
				a.closeDoc(d)
			}
		}
		return
	}
	if ev.Button != 0 {
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		a.drag = &tabDrag{
			d:     d,
			g:     g,
			grab:  ui.Point{X: ev.X, Y: ev.Y},
			start: ev.Window,
			at:    ev.Window,
		}
	case ui.PointerMove:
		t := a.drag
		if t == nil || t.d != d {
			return
		}
		t.g, t.at = g, ev.Window
		if !t.on {
			dx, dy := ev.Window.X-t.start.X, ev.Window.Y-t.start.Y
			if dx*dx+dy*dy < 16 {
				return
			}
			t.on = true
			a.show(d)
			if a.alone() {
				p := mygo.Screen.CursorScreenPoint()
				wx, wy := a.win.Position()
				t.off = mygo.Point{X: p.X - wx, Y: p.Y - wy}
			}
		}
		if a.alone() {
			p := mygo.Screen.CursorScreenPoint()
			a.win.SetPosition(p.X-t.off.X, p.Y-t.off.Y)
			return
		}
		if g.barEl.Valid() {
			if b := g.barEl.LayoutBounds(); b.W > 0 {
				g.bar = b
			}
		}
		b := g.bar
		t.out = t.at.Y < b.Y-b.H/2 || t.at.Y > b.Y+b.H*3/2 || t.at.X < b.X || t.at.X > b.X+b.W
		a.makeWay(g)
		if t.out {
			t.edge = time.Time{}
			a.stopDragScroll(g)
		} else {
			a.startDragScroll(g)
		}
		a.touchDrag()
	case ui.PointerRelease, ui.PointerCancel:
		t := a.drag
		if t == nil || t.d != d {
			return
		}
		a.stopDragScroll(g)
		a.drag = nil
		a.touchDrag()
		if ev.Kind == ui.PointerRelease && t.on && a.win != nil {
			a.win.Update(func() {
				a.dropTab(t)
				a.l.redraw()
			})
		}
	}
}

func (a *app) alone() bool { return a.win != nil && a.docCount() == 1 }

func docTabWidth(d *doc) float32 {
	return d.tabEl.LayoutBounds().W
}

func (a *app) makeWay(g *group) {
	t := a.drag
	if t == nil || !t.on || t.out || t.g != g {
		return
	}
	i := slices.Index(g.docs, t.d)
	if i < 0 {
		return
	}
	// Compare the dragged tab's left edge to the other tabs without its slot.
	x := t.at.X - t.grab.X - g.docs[0].tabEl.LayoutBounds().X + g.scroll
	to := 0
	for _, d := range g.docs {
		if d == t.d {
			continue
		}
		w := docTabWidth(d)
		if x < w/2 {
			break
		}
		x -= w
		to++
	}
	if to == i {
		return
	}
	cur := g.current()
	g.docs = slices.Insert(slices.Delete(g.docs, i, i+1), to, t.d)
	g.active = slices.Index(g.docs, cur)
	// The tab goes where the pointer shows it: the tabs scroll only as it
	// is held at an end (dragScroll).
	g.at = g.active
	a.touchTabs()
}

const (
	dragEdge  = 40
	dragSpeed = 600
)

func (a *app) stopDragScroll(g *group) {
	if g.dragTickCancel != nil {
		g.dragTickCancel()
		g.dragTickCancel = nil
	}
}

func (a *app) startDragScroll(g *group) {
	if g.dragTickCancel != nil || a.ctx == nil {
		return
	}
	g.dragTickCancel = a.ctx.After(16*time.Millisecond, func() {
		g.dragTickCancel = nil
		a.stepDragScroll(g)
	})
}

func (a *app) stepDragScroll(g *group) {
	a.stopDragScroll(g)
	_, room, over, _ := tabSpace(g.bar.W, len(g.docs))
	if over <= 0 {
		return
	}
	if !a.dragScroll(g, room, over) {
		return
	}
	g.setScroll(max(min(g.scroll, over), 0))
	a.makeWay(g)
	a.startDragScroll(g)
}

func (a *app) dragScroll(g *group, room, over float32) bool {
	c := a.ctx
	if c == nil {
		return false
	}
	t := a.drag
	if t == nil || t.g != g {
		return false
	}
	x := t.at.X - g.bar.X
	var dir float32
	switch {
	case !t.on || t.out:
	case x < dragEdge && g.scroll > 0:
		dir = -1
	case x > room-dragEdge && g.scroll < over:
		dir = 1
	}
	if dir == 0 {
		t.edge = time.Time{}
		return false
	}
	now := c.Now()
	if !t.edge.IsZero() {
		g.scroll += dir * dragSpeed * float32(now.Sub(t.edge).Seconds())
	}
	t.edge = now
	return true
}

func (a *app) draggedTab() {
	c := ui.Current()
	ui.Show(func() bool {
		a.dragRev.Get()
		t := a.drag
		return t != nil && t.on && !a.alone()
	}, func() {
		ui.DynamicOn(func() *doc {
			a.dragRev.Get()
			if a.drag == nil {
				return nil
			}
			return a.drag.d
		}, func(d *doc) {
			if d == nil {
				return
			}
			ghost := ui.Row().Style(
				style.Position(style.Absolute),
				style.Align(style.Center), style.Gap(7), style.Padding(0, 8, 0, 13),
				style.Radius(cardRadius, cardRadius, 0, 0),
				style.Dynamic(func() style.Attr {
					a.dragRev.Get()
					a.l.rev.Get()
					c.Theme()
					t := a.drag
					if t == nil || t.g == nil {
						return style.Of(style.Opacity(0))
					}
					s := a.scheme
					b := t.g.bar
					w := docTabWidth(t.d)
					h := max(float32(tabHeight), b.H-2)
					x, y := t.at.X-t.grab.X, t.at.Y-t.grab.Y
					if !t.out {
						x, y = min(max(x, b.X), max(b.X, b.X+b.W-w)), b.Y+b.H-h
					}
					shadow := style.BoxShadow{X: 0, Y: 1, Blur: 4, Spread: 0, Color: style.RGB(0, 0, 0).Alpha(0.15)}
					opacity := float32(1)
					if t.out {
						shadow = style.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: 0, Color: style.RGB(0, 0, 0).Alpha(0.25)}
						opacity = 0.9
					}
					return style.Of(
						style.Left(x), style.Top(y),
						style.Width(w), style.Height(h),
						style.Background(s.bg), style.Shadow(shadow), style.Opacity(opacity),
					)
				}),
			).PassThrough(true)
			ghost.Children(func() {
				a.tabIcon(d, func() style.Color {
					a.l.rev.Get()
					c.Theme()
					return a.scheme.chrome().text
				})
				a.tabTitle(d, func() string {
					a.tabsRev.Get()
					if a.drag != nil && a.drag.g != nil {
						return tabDirs(a.drag.g.docs)[d]
					}
					return ""
				}, func() style.Color {
					a.l.rev.Get()
					c.Theme()
					return a.scheme.chrome().text
				})
			})
		})
	})
}

func (a *app) dropTab(t *tabDrag) {
	alone := a.alone()
	if a.win == nil || !t.out && !alone {
		return
	}
	if !alone {
		if gi, i, ok := a.barAt(t.at.X, t.at.Y); ok {
			a.moveTab(t.d, gi, i)
			return
		}
	}
	p := mygo.Screen.CursorScreenPoint()
	for _, w := range a.l.wins {
		if w.win == nil || w == a {
			continue
		}
		cb := w.win.ContentBounds()
		if gi, i, ok := w.barAt(float32(p.X-cb.X), float32(p.Y-cb.Y)); ok {
			w.moveTab(t.d, gi, i)
			w.win.Focus()
			return
		}
	}
	// Browsers know no cursor on the screen, and show one window: a tab
	// let go there off the tab bars stays.
	if alone || runtime.GOOS == "js" {
		return
	}
	a.take(t.d)
	b := a.l.newWindow()
	b.groups[0].docs = []*doc{t.d}
	b.show(t.d)
	r, cb := a.win.Bounds(), a.win.ContentBounds()
	b.makeWindow(mygo.Rectangle{X: p.X - int(t.grab.X), Y: p.Y - int(t.grab.Y) - (cb.Y - r.Y), Width: r.Width, Height: r.Height})
}

func (a *app) barAt(x, y float32) (gi, i int, ok bool) {
	if a.docCount() == 0 {
		for gi, g := range a.groups {
			if !g.el.Valid() {
				continue
			}
			if b := g.el.LayoutBounds(); x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
				return gi, 0, true
			}
		}
		return 0, 0, false
	}
	for gi, g := range a.groups {
		if b := g.bar; x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
			pos := x - b.X + g.scroll
			var cur float32
			for idx, d := range g.docs {
				w := docTabWidth(d)
				if pos < cur+w/2 {
					return gi, idx, true
				}
				cur += w
			}
			return gi, len(g.docs), true
		}
	}
	return 0, 0, false
}
