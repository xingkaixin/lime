package main

import (
	"reflect"
	"runtime"
	"slices"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// gesture is what a press of the mouse does in Sublime Text, which the
// editor, after Zed, gives other modifiers.
type gesture int

const (
	pressAsIs gesture = iota
	pressAddCaret
	pressSubtract
	pressColumns
)

func mouseGesture(button int, mods ui.Modifiers) gesture {
	if mac {
		switch {
		case button == 2:
			return pressColumns
		case button != 0:
		case mods == ui.Super:
			return pressAddCaret
		case mods == ui.Super|ui.Shift:
			return pressSubtract
		case mods == ui.Alt, mods == ui.Alt|ui.Super:
			return pressColumns
		}
		return pressAsIs
	}
	switch {
	case button == 2 && runtime.GOOS == "windows", button == 1 && mods&ui.Shift != 0:
		return pressColumns
	case button != 0:
	case mods == ui.Ctrl:
		return pressAddCaret
	case mods == ui.Alt:
		return pressSubtract
	case mods == ui.Ctrl|ui.Alt|ui.Shift:
		return pressColumns
	}
	return pressAsIs
}

//go:linkname editorInput github.com/egoist/mygo/ui/editor.(*editor).input
func editorInput(ed unsafe.Pointer, ev editor.InputEvent) bool

var editorOffset = func() uintptr {
	f, ok := reflect.TypeFor[editor.State]().FieldByName("ed")
	if !ok {
		panic("editor.State has no ed field")
	}
	return f.Offset
}()

// bindInput wires Sublime Text's mousemap and chord cancellation onto d.st.
func (a *app) bindInput(d *doc) {
	st := d.st
	ed := unsafe.Add(unsafe.Pointer(st), editorOffset)
	var remapping bool
	st.OnInput = func(ev editor.InputEvent) bool {
		if remapping {
			return false
		}
		if trimEditorClip() {
			scheduleRelease()
		}
		switch ev.Kind {
		case editor.InputText:
			if a.chord {
				return true
			}
			a.typing(d, ev)
			return false
		case editor.InputKeyDown:
			if len(a.cycle) > 1 && (ev.Mods == 0 || ev.Mods == ui.Ctrl) {
				switch ev.Key {
				case ui.KeyDown:
					a.cycleTabs(1)
					return true
				case ui.KeyUp:
					a.cycleTabs(-1)
					return true
				case ui.KeyEscape:
					a.cancelCycle()
					return true
				case ui.KeyEnter:
					a.commitCycle()
					return true
				}
			}
			if !a.chord {
				return false
			}
			if ev.Key == ui.KeyUnknown {
				return false
			}
			if ev.Mods == 0 && (ev.Key == ui.KeyEscape || ev.Key == ui.KeyK) {
				a.setChord(false)
				return true
			}
			if a.runChordKey(ev.Mods, ev.Key) {
				return true
			}
			a.setChord(false)
			return true
		case editor.InputPointerDown:
			a.setChord(false)
			switch mouseGesture(ev.Button, ev.Mods) {
			case pressAddCaret:
				ev.Mods = ui.Alt
			case pressColumns:
				ev.Button, ev.Mods, ev.Clicks = 0, ui.Alt|ui.Shift, 1
				d.columns = true
			case pressSubtract:
				remapping = true
				subtract(ed, st, ev)
				remapping = false
				return true
			default:
				return false
			}
			remapping = true
			ok := editorInput(ed, ev)
			remapping = false
			return ok
		case editor.InputPointerMove, editor.InputPointerUp:
			if d.columns {
				ev.Button = 0
				d.columns = ev.Kind == editor.InputPointerMove
				remapping = true
				ok := editorInput(ed, ev)
				remapping = false
				return ok
			}
		}
		return false
	}
}

//go:linkname editorClip github.com/egoist/mygo/ui/editor.lastClip
var editorClip struct {
	text   string
	pieces []string
	lines  []bool
}

func init() {
	t := reflect.TypeOf(editorClip)
	want := []reflect.Type{reflect.TypeFor[string](), reflect.TypeFor[[]string](), reflect.TypeFor[[]bool]()}
	if t.NumField() != len(want) {
		panic("editorClip field count mismatch")
	}
	for i, wt := range want {
		if t.Field(i).Type != wt {
			panic("editorClip field type mismatch")
		}
	}
}

func trimEditorClip() bool {
	if len(editorClip.text) <= largeFile {
		return false
	}
	editorClip.text, editorClip.pieces, editorClip.lines = "", nil, nil
	return true
}

// subtract takes away the selection under the press ev, as Sublime
// Text's Cmd+Shift+click does, leaving a caret there when it was the
// only one.
func subtract(ed unsafe.Pointer, st *editor.State, ev editor.InputEvent) {
	sels := slices.Clone(st.Selections())
	ev.Mods, ev.Clicks = 0, 1
	editorInput(ed, ev)
	ev.Kind = editor.InputPointerUp
	editorInput(ed, ev)
	at := st.Cursor()
	rest := slices.DeleteFunc(sels, func(s editor.Selection) bool {
		return min(s.Anchor, s.Head) <= at && at <= max(s.Anchor, s.Head)
	})
	if len(rest) > 0 {
		st.SetSelections(rest...)
		st.Refresh()
	}
}
