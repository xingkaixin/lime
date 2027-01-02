//go:build js

package main

import (
	"sync"
	"syscall/js"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	iconFontMu     sync.Mutex
	iconFontLoaded = map[string]bool{}
)

func resetIconFontLoaded(font string) {
	iconFontMu.Lock()
	delete(iconFontLoaded, font)
	iconFontMu.Unlock()
}

// ensureIconFont fetches icon fonts lazily from the website instead of
// embedding ~685 KB of TrueType fonts inside lime.wasm.
func ensureIconFont(font string) {
	if font == "" {
		return
	}
	fetch := js.Global().Get("fetch")
	if fetch.Type() != js.TypeFunction {
		return
	}
	iconFontMu.Lock()
	if iconFontLoaded[font] {
		iconFontMu.Unlock()
		return
	}
	iconFontLoaded[font] = true
	iconFontMu.Unlock()

	url := "fonts/" + font + ".ttf"
	if fn := js.Global().Get("limeFontURL"); fn.Type() == js.TypeFunction {
		if u := fn.Invoke(font); u.Type() == js.TypeString && u.String() != "" {
			url = u.String()
		}
	}

	var (
		onResp, onBuf, onErr js.Func
		releaseOnce          sync.Once
	)
	releaseAll := func() {
		releaseOnce.Do(func() {
			onResp.Release()
			onBuf.Release()
			onErr.Release()
		})
	}
	fail := func() {
		releaseAll()
		resetIconFontLoaded(font)
	}

	onErr = js.FuncOf(func(_ js.Value, _ []js.Value) any {
		fail()
		return nil
	})
	onBuf = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].IsNull() || args[0].IsUndefined() {
			fail()
			return nil
		}
		arr := js.Global().Get("Uint8Array").New(args[0])
		n := arr.Get("byteLength").Int()
		if n == 0 {
			fail()
			return nil
		}
		data := make([]byte, n)
		js.CopyBytesToGo(data, arr)
		releaseAll()
		mygo.RunOnMain(func() {
			if err := ui.RegisterFont(data, fileIconFamily(font)); err != nil {
				resetIconFontLoaded(font)
				return
			}
			if onIconFontLoaded != nil {
				onIconFontLoaded()
			}
		})
		return nil
	})
	onResp = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].IsNull() || args[0].IsUndefined() || !args[0].Get("ok").Bool() {
			fail()
			return nil
		}
		args[0].Call("arrayBuffer").Call("then", onBuf).Call("catch", onErr)
		return nil
	})

	fetch.Invoke(url).Call("then", onResp).Call("catch", onErr)
}
