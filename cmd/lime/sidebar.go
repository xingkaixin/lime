package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

func (a *app) sideBar() {
	c := ui.Current()
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(func() s.Color {
			a.l.rev.Get()
			c.Theme()
			return a.shell().bg
		}),
	).ContextMenu(a.projectMenu).Children(func() {
		type sideKind int
		const (
			sideFiles sideKind = iota
			sideEmpty
			sideGitNone
			sideGitChanges
			sideGitHistory
		)
		ui.DynamicOn(func() sideKind {
			a.layoutRev.Get()
			a.sideRev.Get()
			tab := a.gitTabSig.Get()
			switch {
			case a.side == gitPanel && a.git.root == "":
				return sideGitNone
			case a.side == gitPanel && tab == historyTab:
				return sideGitHistory
			case a.side == gitPanel:
				return sideGitChanges
			case len(a.proj.folders) == 0:
				return sideEmpty
			default:
				return sideFiles
			}
		}, func(kind sideKind) {
			if kind != sideFiles {
				a.proj.rename = nil
				if len(a.proj.watches) > 0 || len(a.proj.dirs) > 0 || a.proj.treeValid {
					a.proj.forgetHidden()
					a.proj.treeValid = false
				}
			}
			switch kind {
			case sideGitNone:
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(locales.SideBarNoRepository()).Style(
						s.TextAlign(s.Center),
						s.Dynamic(func() s.Attr {
							a.l.rev.Get()
							c.Theme()
							return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().muted))
						}),
					)
				})
			case sideGitHistory:
				a.gitTabs()
				if a.hist.root != a.git.root || a.hist.stale {
					a.readHistory()
				}
				a.historyView()
			case sideGitChanges:
				a.gitTabs()
				if a.changes.root != a.git.root {
					a.readChanges()
				}
				a.changesView()
			case sideEmpty:
				a.sideBarEmpty()
			case sideFiles:
				ui.Effect(func() {
					a.sideRev.Get()
					if !slices.Equal(a.marks.folders, a.proj.folders) {
						a.readMarks()
					}
				})
				a.filesHeader()
				a.filesTree()
			}
		})
	})
}

type sidePanel int

const (
	noPanel sidePanel = iota
	filesPanel
	gitPanel
)

// togglePanel shows p, or hides the side bar while it shows p, as the
// panel buttons of Zed's status bar do.
func (a *app) togglePanel(p sidePanel) {
	if a.side == p {
		p = noPanel
	}
	a.showPanel(p)
}

// showPanel shows p in the window's side bar, and new windows open with
// the side bar as it is now.
func (a *app) showPanel(p sidePanel) {
	if p != filesPanel {
		a.proj.rename = nil
	}
	if p == gitPanel && a.side != gitPanel {
		if a.gitTab == historyTab {
			a.readHistory()
		} else {
			a.hist.stale = true
		}
		a.readChanges()
	}
	a.side = p
	a.set.SideBar = p != noPanel
	a.touchLayout()
	a.touchSide()
	a.l.saveSettings()
}

func (a *app) sideBarEmpty() {
	c := ui.Current()
	dragOver := ui.NewSignal(false)
	area := ui.Column().Style(
		s.Grow(1), s.Width(s.Fill), s.Margin(8), s.Padding(16), s.Gap(12),
		s.Align(s.Center), s.Justify(s.Center),
		colorFadeAnim,
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			th := c.Theme()
			attrs := []s.Attr{s.Radius(th.Radius)}
			if dragOver.Get() {
				attrs = append(attrs, s.BorderWidth(1), s.BorderColor(a.scheme.accent), s.Background(a.scheme.accent.Alpha(0.08)))
			} else {
				attrs = append(attrs, s.BorderWidth(0), s.Background(s.Transparent))
			}
			return s.Of(attrs...)
		}),
	).OnFileDrop(func(files []string) {
		a.open(files)
	}).OnFileDragOver(func(over bool) {
		dragOver.Set(over)
	})
	area.Children(func() {
		ui.Text(locales.SideBarDropFolder()).Style(
			s.TextAlign(s.Center),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().muted))
			}),
		)
		a.button(locales.MenuOpenFolder(), a.promptOpenFolder)
	})
}

var filesIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<path d="M2 2.5v8A1.5 1.5 0 003.5 12H7M2 5.5A1.5 1.5 0 003.5 7H7M5 2.5h9M9.5 7H14M9.5 12H14" />
	</g>
</svg>`))

var (
	sidePlusIcon     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><path d="M3 8h10M8 3v10"/></svg>`))
	sideCollapseIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><path d="M5 3h7.5A1.5 1.5 0 0 1 14 4.5V12M3.5 6h6A1.5 1.5 0 0 1 11 7.5v5A1.5 1.5 0 0 1 9.5 14h-6A1.5 1.5 0 0 1 2 12.5v-5A1.5 1.5 0 0 1 3.5 6ZM4.5 10h4"/></svg>`))
	treeChevronDown  = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 6.5 8 10l3.5-3.5"/></svg>`))
	treeChevronRight = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M6.5 4.5 10 8l-3.5 3.5"/></svg>`))
)

func (a *app) filesHeader() {
	c := ui.Current()
	toolBtn := func(icon *ui.SVG, label string, onClick func()) {
		btn := ui.ButtonBase().Style(
			s.Width(26), s.Height(24), s.Radius(5), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
			colorFadeAnim,
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Hover(s.Background(a.shell().hover))
			}),
		).Label(label).Tooltip(label).OnClick(onClick)
		btn.Children(func() {
			ui.Icon(icon).Style(
				s.Width(15), s.Height(15),
				s.TextColor(func() s.Color {
					a.l.rev.Get()
					c.Theme()
					return a.shell().sub
				}),
			)
		})
	}
	ui.Row().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(0, sideBarInset, 0, sideBarInset+10), s.Gap(2), s.Align(s.Center),
		s.Height(func() s.Length {
			a.l.rev.Get()
			return s.Px(a.uiTabBarHeight())
		}),
	).Children(func() {
		ui.Text(locales.SideBarFilesHeader()).Style(
			s.SingleLine(true), s.FontWeight(s.Semibold),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().sub))
			}),
		)
		ui.Box().Style(s.Grow(1))
		toolBtn(sidePlusIcon, locales.SideBarNewFile(), func() {
			a.revealPath = a.proj.folders[0]
			a.startCreate(a.revealPath, false)
		})
		toolBtn(sideCollapseIcon, locales.SideBarCollapseAll(), a.collapseAllFolders)
	})
}

func (a *app) collapseAllFolders() {
	changed := false
	for dir, open := range a.proj.open {
		if slices.Contains(a.proj.folders, dir) {
			continue
		}
		if *open {
			*open = false
			changed = true
		}
	}
	if changed {
		a.proj.treeValid = false
		a.touchSide()
	}
}

func (a *app) panelButtons() {
	ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
		a.panelButton(filesPanel, filesIcon, locales.SideBarFilesPanel(), "toggle_files_panel")
		a.panelButton(gitPanel, branchIcon, locales.SideBarGitPanel(), "toggle_git_panel")
		a.terminalPanelButton()
	})
}

func (a *app) panelButton(p sidePanel, icon *ui.SVG, label, id string) {
	c := ui.Current()
	onSig := ui.NewSignal(a.side == p)
	ui.Watch(func() bool {
		a.layoutRev.Get()
		return a.side == p
	}, func(v, _ bool) {
		onSig.Set(v)
	})
	btn := ui.ToggleBase(onSig).Key(id).Style(
		s.Width(26), s.Height(22), s.Radius(5), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		colorFadeAnim,
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			c.Theme()
			ch := a.shell()
			if onSig.Get() {
				return s.Of(s.Background(ch.picked), s.Hover(s.Background(ch.pickedHover)))
			}
			return s.Of(s.Background(s.Transparent), s.Hover(s.Background(ch.hover)))
		}),
	).Label(label).Tooltip(func() string {
		a.l.rev.Get()
		tip := label
		if k := a.l.keys.text(id); k != "" {
			tip += "  " + k
		}
		return tip
	}).OnClick(func() { a.run(id) })
	btn.Children(func() {
		ui.Icon(icon).Style(
			s.Width(15), s.Height(15),
			s.TextColor(func() s.Color {
				a.l.rev.Get()
				c.Theme()
				ch := a.shell()
				if onSig.Get() {
					return ch.ink
				}
				return ch.sub
			}),
		)
	})
}

var (
	branchIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<circle cx="4.5" cy="3.5" r="1.5" />
		<circle cx="4.5" cy="12.5" r="1.5" />
		<circle cx="11.5" cy="5.5" r="1.5" />
		<path d="M4.5 5v6M11.5 7c0 2.5-2 3-7 4" />
	</g>
</svg>`))
	commitIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
	<g fill="none" stroke="#4c4f69" stroke-linecap="round" stroke-linejoin="round">
		<circle cx="8" cy="8" r="2.5" />
		<path d="M.5 8h5M10.5 8h5" />
	</g>
</svg>`))
)

func (a *app) gitButton(icon *ui.SVG, text func() string, label string, onClick func()) ui.Element {
	c := ui.Current()
	btn := ui.ButtonBase().Key(label).Style(
		s.AlignSelf(s.Center), s.Padding(0, 6), s.Gap(5), s.Radius(5),
		s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Overflow(s.ClipX),
		colorFadeAnim,
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			c.Theme()
			return s.Of(
				s.Height(max(float32(26), a.uiFontSize(-1)+14)),
				s.Hover(s.Background(a.shell().hover)),
			)
		}),
	).Label(label).Tooltip(label).OnClick(onClick)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(
				s.Width(14), s.Height(14), s.NoShrink(true),
				s.TextColor(func() s.Color {
					a.l.rev.Get()
					c.Theme()
					return a.shell().sub
				}),
			)
		}
		ui.Text(text).Style(
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			s.FontFeatures("tnum"),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().sub))
			}),
		)
	})
	return btn
}

const (
	sideBarInset   = 8
	treeIcon       = 15
	treeGap        = 5
	treeDisclosure = 12
	treeIndent     = 16
	treePadLeft    = 4
	treePadRight   = 9
	treeRowHeight  = 26
)

var treeMotionAnim = ui.Animate(&ui.Transition{
	Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
	Position:  true,
	Colors:    true,
})

type treeDrag string

// copyMods held as a drag is let go copy rather than move, as Finder's
// Option and Explorer's Ctrl do.
var copyMods = func() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Alt
	}
	return ui.Ctrl
}()

func (a *app) treeCacheFresh() bool {
	p := &a.proj
	if !p.treeValid || p.treeBuiltGen != p.treeGen {
		return false
	}
	if p.treeCreate != p.create || (p.create != nil && p.treeCreateDir != p.create.dir) {
		return false
	}
	if p.treeRename != p.rename {
		return false
	}
	if !slices.Equal(p.treeFolders, p.folders) {
		return false
	}
	if !slices.Equal(p.treeFolderExcl, a.set.folderExcludes()) || !slices.Equal(p.treeFileExcl, a.set.fileExcludes()) {
		return false
	}
	for _, o := range p.treeOpen {
		if *o.ptr != o.val {
			return false
		}
	}
	return true
}

func (a *app) flattenTree() []treeRowItem {
	if a.treeCacheFresh() {
		return a.proj.treeRows
	}
	p := &a.proj
	rows := p.treeRows[:0]
	opens := p.treeOpen[:0]
	var walk func(root int, dir, name string, depth int)
	walk = func(root int, dir, name string, depth int) {
		open := p.isOpen(dir, depth == 0)
		isOpen := *open
		opens = append(opens, treeOpenSnap{ptr: open, val: isOpen})
		row := treeRowItem{
			root: root, path: dir, name: name, parent: dir, depth: depth, isDir: true, open: open,
		}
		if p.rename != nil && p.rename.root == root && p.rename.path == dir {
			row.rename = p.rename
		}
		rows = append(rows, row)
		if !isOpen {
			return
		}
		if cr := p.create; cr != nil && cr.dir == dir {
			rows = append(rows, treeRowItem{
				root: root, path: dir + "\x00create", parent: dir, depth: depth + 1, create: cr,
			})
		}
		for _, e := range a.shownDirItems(dir) {
			if e.isDir {
				walk(root, e.path, e.name, depth+1)
				continue
			}
			fRow := treeRowItem{
				root: root, path: e.path, name: e.name, parent: dir, depth: depth + 1,
			}
			if p.rename != nil && p.rename.root == root && p.rename.path == e.path {
				fRow.rename = p.rename
			}
			rows = append(rows, fRow)
		}
	}
	for i, f := range p.folders {
		walk(i, f, filepath.Base(f), 0)
	}
	p.treeRows = rows
	p.treeOpen = opens
	p.treeBuiltGen = p.treeGen
	p.treeValid = true
	p.treeFolders = append(p.treeFolders[:0], p.folders...)
	p.treeCreate = p.create
	if p.create != nil {
		p.treeCreateDir = p.create.dir
	} else {
		p.treeCreateDir = ""
	}
	p.treeRename = p.rename
	p.treeFolderExcl = append(p.treeFolderExcl[:0], a.set.folderExcludes()...)
	p.treeFileExcl = append(p.treeFileExcl[:0], a.set.fileExcludes()...)
	p.forgetHidden()
	return rows
}

func (a *app) filesTree() {
	c := ui.Current()
	dragging := ui.NewSignal(false)
	getRows := func() []treeRowItem {
		a.sideRev.Get()
		a.l.rev.Get()
		if a.proj.jump {
			c.DisableAnimations()
			a.proj.jump = false
		}
		return a.flattenTree()
	}
	activePath := ui.NewMemo(func() string {
		a.tabsRev.Get()
		if cur := a.current(); cur != nil {
			return cur.path
		}
		return ""
	})
	selectedPath := ui.NewSelector(activePath)
	var list *ui.ListElement[treeRowItem, any]
	list = ui.List(getRows, func(it treeRowItem) any {
		if it.create != nil {
			return it.create
		}
		if it.rename != nil {
			return it.rename
		}
		return treeRowKey{it.root, it.path}
	}, func(it treeRowItem, lr ui.ListRow) {
		if it.create != nil {
			a.treeInput(it.create, it.depth)
			return
		}
		if it.rename != nil {
			a.treeRenameInput(it.rename, it.depth, it.open, func() {
				list.ScrollTo(lr.Index(), 0)
			})
			return
		}
		dragTarget := it.parent
		if it.isDir {
			dragTarget = it.path
		}
		dragOver := ui.NewSignal(false)
		if it.isDir {
			open := it.open
			row := a.treeRow(it.path, it.name, it.depth, true, open, func() rowIcon {
				a.l.rev.Get()
				a.sideRev.Get()
				c.Theme()
				return a.folderIcon(*open)
			}, nil, dragOver).
				Expanded(func() bool {
					a.sideRev.Get()
					return *open
				}).
				OnClick(func() {
					*open = !*open
					a.touchSide()
				}).
				ContextMenu(func(m *ui.Menu) { a.folderMenu(m, it.root, it.path, it.depth == 0) })
			a.treeDrop(row, dragTarget, dragOver, c)
			if it.depth > 0 {
				treeSource(row, it.path, dragging)
			}
			return
		}
		row := a.treeRow(it.path, it.name, it.depth, false, nil, func() rowIcon {
			a.l.rev.Get()
			c.Theme()
			return a.fileIcon(it.path)
		}, func() bool {
			return it.path != "" && selectedPath.Is(it.path)
		}, dragOver).
			OnClick(func() { a.open([]string{it.path}) }).
			ContextMenu(func(m *ui.Menu) { a.fileMenu(m, it.root, it.path) })
		a.treeDrop(row, dragTarget, dragOver, c)
		treeSource(row, it.path, dragging)
	})
	list.Style(
		s.Grow(1), s.Width(s.Fill), s.Padding(0, sideBarInset, sideBarInset, sideBarInset),
		s.Cursor(func() s.CursorShape {
			if dragging.Get() && c.Modifiers()&copyMods != 0 {
				return s.CursorCopy
			}
			return s.CursorDefault
		}),
	).Role(ui.RoleTree)
	ui.Effect(func() {
		a.sideRev.Get()
		if a.revealPath != "" {
			rows := a.flattenTree()
			for i := range rows {
				if rows[i].create == nil && rows[i].path == a.revealPath {
					list.ScrollTo(i, 0)
					break
				}
			}
			a.revealPath = ""
		}
	})
}

// treeSource makes row drag path within the sidebar and to other apps.
func treeSource(row ui.Element, path string, dragging *ui.Signal[bool]) {
	row.Drag(treeDrag(path)).OnDragging(func(on bool) { dragging.Set(on) })
	if runtime.GOOS != "js" {
		if data, err := transfer.FileData(path); err == nil {
			row.DragData(data, transfer.DragOptions{
				Operations:      transfer.Copy,
				LocalOperations: transfer.Copy | transfer.Move,
			})
		}
	}
}

func (a *app) treeDrop(row ui.Element, target string, dragOver *ui.Signal[bool], c *ui.Context) {
	row.OnDropOperation[treeDrag](func(p treeDrag, offer transfer.Offer) transfer.Operation {
		return treeDropOperation(p, target, offer)
	}).OnDrop[treeDrag](func(p treeDrag, _ ui.Point) {
		if canDrop(string(p), target) {
			a.dropInto(string(p), target, c.Modifiers()&copyMods != 0)
		}
	}).OnDragOver[treeDrag](func(p treeDrag, over bool) {
		dragOver.Set(over && canDrop(string(p), target))
	})
}

func treeDropOperation(p treeDrag, target string, offer transfer.Offer) transfer.Operation {
	if !canDrop(string(p), target) {
		return transfer.None
	}
	if offer.Suggested == transfer.Copy && offer.Operations&transfer.Copy != 0 {
		return transfer.Copy
	}
	if offer.Operations&transfer.Move != 0 {
		return transfer.Move
	}
	return transfer.Copy
}

func (a *app) treeInput(cr *creation, depth int) {
	c := ui.Current()
	if cr.nameSig == nil {
		cr.nameSig = ui.NewSignal(cr.name)
	}
	ui.Watch(func() string { return cr.nameSig.Get() }, func(v, _ string) {
		cr.name = v
	})
	ui.Row().Key(cr).Style(
		s.Width(s.Fill), s.Gap(treeGap), s.Align(s.Center),
		treeMotionAnim,
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			t := c.Theme()
			return s.Of(
				s.Height(max(float32(treeRowHeight), t.FontSize+13)),
				s.Padding(0, treePadRight, 0, treePadLeft+treeIndent*float32(depth)+treeDisclosure+treeGap),
			)
		}),
	).Children(func() {
		ui.Dynamic(func() {
			a.l.rev.Get()
			c.Theme()
			ic := a.fileIcon(filepath.Join(cr.dir, cr.nameSig.Get()))
			if cr.folder {
				ic = a.folderIcon(false)
			}
			ic.view(treeIcon, ic.tint(a.scheme.chrome().muted))
		})
		in := ui.TextInputBase(cr.nameSig).
			OnSubmit(a.finishCreate).AutoFocus().Style(
			s.Grow(1), s.MinWidth(0),
			s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Text),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				t := c.Theme()
				pad := t.Space(0.5)
				return s.Of(s.Padding(pad), s.Margin(0, -pad-1), s.Radius(t.Space(1)))
			}),
		).OnShortcut(0, ui.KeyEscape, func() {
			a.proj.create = nil
			a.touchSide()
		}).OnPressOutside(func() {
			a.proj.create = nil
			a.touchSide()
		}).OnFocusLeave(func() {
			if cr.focused {
				a.proj.create = nil
				a.touchSide()
			}
		})
		ui.Effect(func() {
			if in.Focused() {
				cr.focused = true
			}
		})
		if cr.folder {
			in.Label(locales.MenuNewFolder())
		} else {
			in.Label(locales.MenuNewFile())
		}
	})
}

func (a *app) treeRenameInput(rn *renaming, depth int, open *bool, reveal func()) {
	c := ui.Current()
	ui.Watch(func() string { return rn.nameSig.Get() }, func(string, string) {
		if rn.errSig.Peek() != "" {
			rn.errSig.Set("")
		}
	})
	ui.Column().Key(rn).Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Gap(treeGap), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				t := c.Theme()
				return s.Of(
					s.Height(max(float32(treeRowHeight), t.FontSize+13)),
					s.Padding(0, treePadRight, 0, treePadLeft+treeIndent*float32(depth)+treeDisclosure+treeGap),
				)
			}),
		).Children(func() {
			ui.Dynamic(func() {
				a.l.rev.Get()
				a.sideRev.Get()
				c.Theme()
				var ic rowIcon
				if rn.dir {
					ic = a.folderIcon(open != nil && *open)
				} else {
					name := rn.nameSig.Get()
					if name == "" {
						name = filepath.Base(rn.path)
					}
					ic = a.fileIcon(filepath.Join(filepath.Dir(rn.path), name))
				}
				ic.view(treeIcon, ic.tint(a.scheme.chrome().muted))
			})
			in := ui.TextInputBase(rn.nameSig)
			in.OnSubmit(a.finishRename).AutoFocus().Style(
				s.Grow(1), s.MinWidth(0),
				s.Background(s.Palette.Background), s.BorderWidth(1), s.TextColor(s.Palette.Text),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					t := c.Theme()
					pad := t.Space(0.5)
					border := s.Palette.Accent
					if rn.errSig.Get() != "" {
						border = a.scheme.danger()
					}
					return s.Of(
						s.BorderColor(border),
						s.Padding(pad), s.Margin(0, -pad-1), s.Radius(t.Space(1)),
					)
				}),
			).OnShortcut(0, ui.KeyEscape, a.cancelRename).
				OnPressOutside(a.cancelRename).
				OnFocusLeave(a.cancelRename)
			if !rn.selected {
				rn.selected = true
				in.SetTextSelection(0, renameStemEnd(filepath.Base(rn.path), rn.dir))
			}
			in.Label(locales.MenuRename())
		})
		ui.Show(func() bool { return rn.errSig.Get() != "" }, func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					indent := float32(treePadLeft) + treeIndent*float32(depth) + treeDisclosure + treeGap + treeIcon + treeGap
					return s.Of(s.Padding(2, treePadRight, 4, indent))
				}),
			).Children(func() {
				ui.Text(rn.errSig).Style(
					s.Width(s.Fill), s.BorderWidth(1),
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						t := c.Theme()
						danger := a.scheme.danger()
						return s.Of(
							s.FontSize(a.uiFontSize(-1)),
							s.TextColor(danger),
							s.Background(danger.Alpha(0.12)),
							s.BorderColor(danger.Alpha(0.45)),
							s.Padding(3, 6),
							s.Radius(t.Space(1)),
						)
					}),
				)
			})
		})
	})
	ui.Effect(func() {
		if rn.errSig.Get() != "" {
			reveal()
		}
	})
}

func (a *app) treeRow(path, name string, depth int, isDir bool, open *bool, icon func() rowIcon, selected func() bool, dragOver *ui.Signal[bool]) ui.Element {
	c := ui.Current()
	hovered := ui.NewSignal(false)
	isSelected := func() bool {
		return selected != nil && selected()
	}
	isIgnored := func() bool {
		a.sideRev.Get()
		return a.marks.mark(path) == gitIgnored
	}
	row := ui.Row().Style(
		s.Width(s.Fill), s.Gap(treeGap), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			t := c.Theme()
			ch := a.shell()
			bg := s.Transparent
			switch {
			case dragOver.Get():
				bg = a.scheme.accent.Alpha(0.10)
			case isSelected() && hovered.Get():
				bg = ch.pickedHover
			case isSelected():
				bg = ch.picked
			case hovered.Get():
				bg = ch.hover
			}
			return s.Of(
				s.Height(max(float32(treeRowHeight), t.FontSize+13)),
				s.Padding(0, treePadRight, 0, treePadLeft+treeIndent*float32(depth)),
				s.Radius(6),
				s.Background(bg),
			)
		}),
	).Role(ui.RoleTreeItem).Level(depth + 1).Label(name).OnHover(func(in bool) {
		hovered.Set(in)
	})
	if selected != nil {
		row.Checked(selected)
	}

	if depth > 0 {
		row.Draw(func(p *ui.Painter, box ui.Rect) {
			col := a.scheme.chrome().hair
			for lvl := 1; lvl <= depth; lvl++ {
				x := box.X + float32(treePadLeft+(lvl-1)*treeIndent+treeDisclosure/2)
				p.Fill(ui.Rect{X: x, Y: box.Y, W: 1, H: box.H}, col, 0)
			}
		})
		ui.Watch(func() s.Color {
			a.l.rev.Get()
			c.Theme()
			return a.scheme.chrome().hair
		}, func(s.Color, s.Color) {
			row.Repaint()
		})
	}

	tintColor := func(ic rowIcon) s.Color {
		a.l.rev.Get()
		c.Theme()
		ch := a.shell()
		if isSelected() {
			return ch.ink
		}
		tint := ic.tint(ch.muted)
		if isIgnored() {
			tint = tint.Alpha(0.52)
		}
		return tint
	}

	row.Children(func() {
		if isDir && open != nil {
			ui.Icon(func() *ui.SVG {
				a.sideRev.Get()
				if *open {
					return treeChevronDown
				}
				return treeChevronRight
			}).Style(
				s.Width(treeDisclosure), s.Height(treeDisclosure), s.NoShrink(true),
				s.TextColor(func() s.Color {
					a.l.rev.Get()
					c.Theme()
					ch := a.shell()
					if isSelected() {
						return ch.ink
					}
					return ch.muted
				}),
			)
		} else {
			ui.Box().Style(s.Width(treeDisclosure), s.Height(treeDisclosure), s.NoShrink(true))
		}
		type sidebarIconKey struct {
			ic   rowIcon
			dual bool
		}
		ui.DynamicOn(func() sidebarIconKey {
			a.l.rev.Get()
			c.Theme()
			ic := icon()
			if ic.dual != nil && ic.color.A > 0 {
				t := tintColor(ic)
				return sidebarIconKey{ic: ic, dual: t.R == ic.color.R && t.G == ic.color.G && t.B == ic.color.B}
			}
			return sidebarIconKey{ic: ic}
		}, func(k sidebarIconKey) {
			ic := k.ic
			if k.dual {
				ui.Image(ic.dual).Style(
					s.Width(treeIcon), s.Height(treeIcon), s.NoShrink(true), s.TextColor(ic.color),
					s.Opacity(func() float32 {
						t := tintColor(ic)
						if t.A < ic.color.A {
							return float32(t.A) / float32(ic.color.A)
						}
						return 1
					}),
				)
				return
			}
			tintFn := func() s.Color { return tintColor(ic) }
			if ic.svg != nil {
				ui.Icon(ic.svg).Style(s.Width(treeIcon), s.Height(treeIcon), s.NoShrink(true), s.TextColor(tintFn))
				return
			}
			ui.Box().Style(s.Width(treeIcon), s.Height(treeIcon), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(ic.char).Style(s.Font(ic.font), s.FontSize(treeIcon*ic.scale), s.TextColor(tintFn), s.SingleLine(true))
			})
		})
		ui.Text(name).Style(
			s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0),
			s.Margin(0, 0, 0, 2),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				ch := a.shell()
				if isSelected() {
					return s.Of(s.TextColor(ch.ink), s.FontWeight(s.Semibold))
				}
				text := ch.tree
				if isIgnored() {
					text = ch.muted
				}
				return s.Of(s.TextColor(text), s.FontWeight(s.Regular))
			}),
		)
		if depth > 0 {
			ui.Show(func() bool {
				a.sideRev.Get()
				return a.marks.lookup(path).label != ""
			}, func() {
				ui.Text(func() string {
					a.sideRev.Get()
					return a.marks.lookup(path).label
				}).Style(
					s.NoShrink(true), s.FontWeight(s.Medium),
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						a.sideRev.Get()
						c.Theme()
						m := a.marks.mark(path)
						col := a.scheme.gitTint(m)
						if isSelected() {
							col = a.shell().ink
						}
						attrs := []s.Attr{s.FontSize(a.uiFontSize(-2)), s.TextColor(col)}
						if fam := a.set.font().Family; fam != "" {
							attrs = append(attrs, s.Font(fam))
						}
						return s.Of(attrs...)
					}),
				)
			})
		}
	})
	return row
}
