package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"lime/locales"
)

func TestIndependentFontSettingsLoadAndMigrate(t *testing.T) {
	t.Run("older settings inherit terminal font from content while preserving explicit values", func(t *testing.T) {
		dir := t.TempDir()
		raw := `{"ui_font":"Inter","content_font":"JetBrains Mono","font_size":16}`
		if err := os.WriteFile(settingsPath(dir), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := loadSettings(dir)
		if err != nil {
			t.Fatalf("loadSettings: %v", err)
		}
		if s.UIFont != "Inter" || s.UIFontSize != defaultUIFontSize {
			t.Fatalf("ui font = (%q, %v), want (Inter, %v)", s.UIFont, s.UIFontSize, float32(defaultUIFontSize))
		}
		if s.ContentFont != "JetBrains Mono" || s.FontSize != 16 {
			t.Fatalf("content font = (%q, %v), want (JetBrains Mono, 16)", s.ContentFont, s.FontSize)
		}
		if s.TerminalFont != "JetBrains Mono" || s.TerminalFontSize != 16 {
			t.Fatalf("migrated terminal font = (%q, %v), want (JetBrains Mono, 16)", s.TerminalFont, s.TerminalFontSize)
		}

		explicit := `{"content_font":"JetBrains Mono","font_size":16,"terminal_font":"","terminal_font_size":12}`
		if err := os.WriteFile(settingsPath(dir), []byte(explicit), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err = loadSettings(dir)
		if err != nil {
			t.Fatalf("loadSettings explicit: %v", err)
		}
		if s.TerminalFont != "" || s.TerminalFontSize != 12 {
			t.Fatalf("explicit terminal font = (%q, %v), want (\"\", 12)", s.TerminalFont, s.TerminalFontSize)
		}
	})

	t.Run("positive JSON sizes are preserved and non-positive fall back to defaults", func(t *testing.T) {
		dir := t.TempDir()
		raw := `{"ui_font_size":0,"font_size":60,"terminal_font_size":-2}`
		if err := os.WriteFile(settingsPath(dir), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := loadSettings(dir)
		if err != nil {
			t.Fatalf("loadSettings: %v", err)
		}
		if s.UIFontSize != defaultUIFontSize {
			t.Fatalf("ui_font_size = %v, want %v", s.UIFontSize, float32(defaultUIFontSize))
		}
		if s.FontSize != 60 {
			t.Fatalf("font_size = %v, want 60", s.FontSize)
		}
		if s.TerminalFontSize != defaultTerminalFontSize {
			t.Fatalf("terminal_font_size = %v, want %v", s.TerminalFontSize, float32(defaultTerminalFontSize))
		}
	})

	t.Run("all three categories save and reload independently", func(t *testing.T) {
		dir := t.TempDir()
		l := newLime(dir)
		l.set.UIFont, l.set.UIFontSize = "Inter", 15
		l.set.ContentFont, l.set.FontSize = "JetBrains Mono", 18
		l.set.TerminalFont, l.set.TerminalFontSize = "Fira Code", 12
		l.saveSettings()

		s, err := loadSettings(dir)
		if err != nil {
			t.Fatalf("loadSettings: %v", err)
		}
		if s.UIFont != "Inter" || s.UIFontSize != 15 ||
			s.ContentFont != "JetBrains Mono" || s.FontSize != 18 ||
			s.TerminalFont != "Fira Code" || s.TerminalFontSize != 12 {
			t.Fatalf("round-trip mismatch: %+v", s)
		}
	})
}

func TestIndependentFontSettingsUIAndApplication(t *testing.T) {
	a := newApp("")
	d := a.add("", "hello\n")
	a.prefs.open = true
	a.prefs.page = pageFonts
	tt := ui.NewTester(a.view, 900, 650)
	tt.Frame()

	if err := tt.Click(locales.SettingsUIFontLarger()); err != nil {
		t.Fatalf("click ui font larger: %v", err)
	}
	if a.set.UIFontSize != defaultUIFontSize+1 {
		t.Fatalf("UIFontSize = %v, want %v", a.set.UIFontSize, float32(defaultUIFontSize+1))
	}
	if a.set.FontSize != defaultFontSize || a.set.TerminalFontSize != defaultTerminalFontSize {
		t.Fatalf("changing UI size affected others: content=%v terminal=%v", a.set.FontSize, a.set.TerminalFontSize)
	}
	if a.uiThemeCached == nil || a.uiThemeCached.FontSize != defaultUIFontSize+1 {
		t.Fatalf("ui theme FontSize = %v, want %v", a.uiThemeCached, float32(defaultUIFontSize+1))
	}
	if d.st.Font.Size != defaultFontSize {
		t.Fatalf("editor font size changed to %v", d.st.Font.Size)
	}

	if err := tt.Click(locales.SettingsContentFontLarger()); err != nil {
		t.Fatalf("click content font larger: %v", err)
	}
	if err := tt.Click(locales.SettingsContentFontLarger()); err != nil {
		t.Fatalf("click content font larger twice: %v", err)
	}
	if a.set.FontSize != defaultFontSize+2 || d.st.Font.Size != defaultFontSize+2 {
		t.Fatalf("content size = (%v, %v), want %v", a.set.FontSize, d.st.Font.Size, float32(defaultFontSize+2))
	}
	if a.uiThemeCached.FontSize != defaultUIFontSize+1 || a.set.TerminalFontSize != defaultTerminalFontSize {
		t.Fatalf("changing content size affected others: ui=%v terminal=%v", a.uiThemeCached.FontSize, a.set.TerminalFontSize)
	}

	if terminalSupported {
		if err := tt.Click(locales.SettingsTerminalFontSmaller()); err != nil {
			t.Fatalf("click terminal font smaller: %v", err)
		}
		if a.set.TerminalFontSize != defaultTerminalFontSize-1 {
			t.Fatalf("TerminalFontSize = %v, want %v", a.set.TerminalFontSize, float32(defaultTerminalFontSize-1))
		}
		if a.set.UIFontSize != defaultUIFontSize+1 || a.set.FontSize != defaultFontSize+2 {
			t.Fatalf("changing terminal size affected others: ui=%v content=%v", a.set.UIFontSize, a.set.FontSize)
		}
	}
}

func TestUIFontSizeDoesNotAffectMarkdownPreview(t *testing.T) {
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("# Title\n\nBody text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newApp("")
	a.open([]string{readme})
	a.openPreview(a.current(), false)
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()

	preview := a.current().md
	baseSize := preview.theme.FontSize
	a.setUIFontSize(24)
	tt.Frame()
	if preview.theme.FontSize != baseSize {
		t.Fatalf("markdown preview FontSize = %v after UIFontSize=24, want %v", preview.theme.FontSize, baseSize)
	}
}

func TestFontSizeCommandPaletteFollowsFocus(t *testing.T) {
	a := newApp("")
	a.add("", "hello\n")
	created := installFakeTerminals(a)
	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()

	runPalette := func(query string) {
		t.Helper()
		tt.Key(ui.Cmd|ui.Shift, ui.KeyP)
		tt.Frame()
		tt.Type(query)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}

	// Editor focused: command palette font size commands adjust content font size only.
	runPalette(locales.CmdIncreaseFontSize())
	if a.set.FontSize != defaultFontSize+1 || a.set.TerminalFontSize != defaultTerminalFontSize || a.set.UIFontSize != defaultUIFontSize {
		t.Fatalf("editor palette increase: ui=%v content=%v terminal=%v", a.set.UIFontSize, a.set.FontSize, a.set.TerminalFontSize)
	}

	// Terminal focused: command palette font size commands adjust terminal font size only.
	a.showTerminal()
	tt.Frame()
	if !a.termPanelFocused {
		t.Fatal("expected terminal panel to be focused")
	}
	runPalette(locales.CmdIncreaseFontSize())
	if a.set.TerminalFontSize != defaultTerminalFontSize+1 || a.set.FontSize != defaultFontSize+1 {
		t.Fatalf("terminal palette increase: content=%v terminal=%v", a.set.FontSize, a.set.TerminalFontSize)
	}

	a.focusTerminal()
	tt.Frame()
	runPalette(locales.CmdResetFontSize())
	if a.set.TerminalFontSize != defaultTerminalFontSize || a.set.FontSize != defaultFontSize+1 {
		t.Fatalf("terminal palette reset: content=%v terminal=%v", a.set.FontSize, a.set.TerminalFontSize)
	}

	// Terminal wheel/key zoom callback updates TerminalFontSize only.
	if onZoom := (*created)[0].opts.onZoom; onZoom == nil {
		t.Fatal("expected onZoom callback")
	} else {
		if !onZoom(2, false) || a.set.TerminalFontSize != defaultTerminalFontSize+2 {
			t.Fatalf("onZoom(+2): terminal=%v", a.set.TerminalFontSize)
		}
		if !onZoom(0, true) || a.set.TerminalFontSize != defaultTerminalFontSize {
			t.Fatalf("onZoom(reset): terminal=%v", a.set.TerminalFontSize)
		}
		if a.set.FontSize != defaultFontSize+1 {
			t.Fatalf("onZoom modified content font size: %v", a.set.FontSize)
		}
	}
}

func TestTerminalRealSessionFontZoomAndIndependence(t *testing.T) {
	if !terminalSupported {
		t.Skip("terminal unsupported on this target")
	}
	a := newApp("")
	a.add("", "hello\n")
	tab := a.openTerminalInDir(t.TempDir())
	if tab == nil || tab.sess == nil {
		t.Fatalf("failed to start real terminal session: notice=%q", a.notice.text)
	}
	defer a.closeAllTerminals()

	tt := ui.NewTester(a.view, 900, 600)
	tt.Frame()
	if !a.termFocused {
		t.Fatal("expected real terminal to be focused")
	}

	// Cmd+= in a focused terminal must increment TerminalFontSize exactly once,
	// without double-firing or touching ContentFontSize.
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.set.TerminalFontSize != defaultTerminalFontSize+1 {
		t.Fatalf("after Cmd+= in terminal: TerminalFontSize = %v, want %v", a.set.TerminalFontSize, float32(defaultTerminalFontSize+1))
	}
	if a.set.FontSize != defaultFontSize {
		t.Fatalf("after Cmd+= in terminal: FontSize = %v, want %v", a.set.FontSize, float32(defaultFontSize))
	}

	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.set.TerminalFontSize != defaultTerminalFontSize {
		t.Fatalf("after Cmd+0 in terminal: TerminalFontSize = %v, want %v", a.set.TerminalFontSize, float32(defaultTerminalFontSize))
	}
}
