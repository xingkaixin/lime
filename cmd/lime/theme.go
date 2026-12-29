package main

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// scheme is a color scheme: GitHub's, Sublime Text's, Flexoki's or
// Pierre's. The chrome around the editor derives from it, as Sublime's
// Adaptive theme does.
type scheme struct {
	name        string
	dark        bool
	bg, fg      style.Color
	caret, sel  style.Color
	accent      style.Color
	activeGuide style.Color
	find        style.Color
	bracket     style.Color
	tokens      map[editor.TokenKind]editor.TokenStyle

	code      *editor.Theme
	plainCode *editor.Theme
	chSet     bool
	ch        chrome
}

var schemes = []*scheme{
	{
		name: "GitHub Dark", dark: true,
		bg: style.Hex("#0d1117"), fg: style.Hex("#e6edf3"), caret: style.Hex("#2f81f7"), sel: style.Hex("#264f78"),
		accent: style.Hex("#2f81f7"), activeGuide: style.Hex("#6e7681"), find: style.Hex("#9e6a03"), bracket: style.Hex("#8b949e"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#ff7b72", editor.TokenType: "#ffa657", editor.TokenFunction: "#d2a8ff",
			editor.TokenProperty: "#79c0ff", editor.TokenConstant: "#79c0ff", editor.TokenNumber: "#79c0ff",
			editor.TokenString: "#a5d6ff", editor.TokenEscape: "#79c0ff", editor.TokenRegexp: "#7ee787",
			editor.TokenComment: "#8b949e", editor.TokenOperator: "#ff7b72", editor.TokenTag: "#7ee787",
			editor.TokenAttribute: "#79c0ff", editor.TokenMeta: "#d2a8ff", editor.TokenHeading: "#79c0ff/b",
			editor.TokenLink: "#a5d6ff", editor.TokenCode: "#a5d6ff", editor.TokenInserted: "#7ee787",
			editor.TokenDeleted: "#ffa198", editor.TokenInvalid: "#f85149",
		}),
	},
	{
		name: "GitHub Light",
		bg:   style.Hex("#ffffff"), fg: style.Hex("#1f2328"), caret: style.Hex("#0969da"), sel: style.Hex("#0969da").Alpha(0.2),
		accent: style.Hex("#0969da"), activeGuide: style.Hex("#8c959f"), find: style.Hex("#d4a72c"), bracket: style.Hex("#6e7781"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#cf222e", editor.TokenType: "#953800", editor.TokenFunction: "#8250df",
			editor.TokenProperty: "#0550ae", editor.TokenConstant: "#0550ae", editor.TokenNumber: "#0550ae",
			editor.TokenString: "#0a3069", editor.TokenEscape: "#0550ae", editor.TokenRegexp: "#116329",
			editor.TokenComment: "#6e7781", editor.TokenOperator: "#cf222e", editor.TokenTag: "#116329",
			editor.TokenAttribute: "#0550ae", editor.TokenMeta: "#8250df", editor.TokenHeading: "#0550ae/b",
			editor.TokenLink: "#0a3069", editor.TokenCode: "#0a3069", editor.TokenInserted: "#1a7f37",
			editor.TokenDeleted: "#cf222e", editor.TokenInvalid: "#d1242f",
		}),
	},
	{
		name: "GitHub Dark Dimmed", dark: true,
		bg: style.Hex("#22272e"), fg: style.Hex("#adbac7"), caret: style.Hex("#539bf5"), sel: style.Hex("#539bf5").Alpha(0.2),
		accent: style.Hex("#539bf5"), activeGuide: style.Hex("#636e7b"), find: style.Hex("#c69026"), bracket: style.Hex("#768390"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#f47067", editor.TokenType: "#f69d50", editor.TokenFunction: "#dcbdfb",
			editor.TokenProperty: "#6cb6ff", editor.TokenConstant: "#6cb6ff", editor.TokenNumber: "#6cb6ff",
			editor.TokenString: "#96d0ff", editor.TokenEscape: "#6cb6ff", editor.TokenRegexp: "#8ddb8c",
			editor.TokenComment: "#768390", editor.TokenOperator: "#f47067", editor.TokenTag: "#8ddb8c",
			editor.TokenAttribute: "#6cb6ff", editor.TokenMeta: "#dcbdfb", editor.TokenHeading: "#6cb6ff/b",
			editor.TokenLink: "#96d0ff", editor.TokenCode: "#96d0ff", editor.TokenInserted: "#8ddb8c",
			editor.TokenDeleted: "#ff938a", editor.TokenInvalid: "#f47067",
		}),
	},
	{
		name: "GitHub Dark High Contrast", dark: true,
		bg: style.Hex("#0a0c10"), fg: style.Hex("#f0f3f6"), caret: style.Hex("#71b7ff"), sel: style.Hex("#ffffff").Alpha(0.2),
		accent: style.Hex("#71b7ff"), activeGuide: style.Hex("#9ea7b3"), find: style.Hex("#f0b72f"), bracket: style.Hex("#bdc4cc"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#ff9492", editor.TokenType: "#ffb757", editor.TokenFunction: "#dbb7ff",
			editor.TokenProperty: "#91cbff", editor.TokenConstant: "#91cbff", editor.TokenNumber: "#91cbff",
			editor.TokenString: "#addcff", editor.TokenEscape: "#91cbff", editor.TokenRegexp: "#72f088",
			editor.TokenComment: "#bdc4cc", editor.TokenOperator: "#ff9492", editor.TokenTag: "#72f088",
			editor.TokenAttribute: "#91cbff", editor.TokenMeta: "#dbb7ff", editor.TokenHeading: "#91cbff/b",
			editor.TokenLink: "#addcff", editor.TokenCode: "#addcff", editor.TokenInserted: "#72f088",
			editor.TokenDeleted: "#ffb1af", editor.TokenInvalid: "#ff9492",
		}),
	},
	{
		name: "GitHub Light High Contrast",
		bg:   style.Hex("#ffffff"), fg: style.Hex("#0e1116"), caret: style.Hex("#0349b4"), sel: style.Hex("#0e1116").Alpha(0.2),
		accent: style.Hex("#0349b4"), activeGuide: style.Hex("#88929d"), find: style.Hex("#b58407"), bracket: style.Hex("#66707b"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#a0111f", editor.TokenType: "#702c00", editor.TokenFunction: "#622cbc",
			editor.TokenProperty: "#023b95", editor.TokenConstant: "#023b95", editor.TokenNumber: "#023b95",
			editor.TokenString: "#032563", editor.TokenEscape: "#023b95", editor.TokenRegexp: "#024c1a",
			editor.TokenComment: "#66707b", editor.TokenOperator: "#a0111f", editor.TokenTag: "#024c1a",
			editor.TokenAttribute: "#023b95", editor.TokenMeta: "#622cbc", editor.TokenHeading: "#023b95/b",
			editor.TokenLink: "#032563", editor.TokenCode: "#032563", editor.TokenInserted: "#024c1a",
			editor.TokenDeleted: "#a0111f", editor.TokenInvalid: "#a0111f",
		}),
	},
	{
		name: "Mariana", dark: true,
		bg: style.Hex("#303841"), fg: style.Hex("#d8dee9"), caret: style.Hex("#f9ae58"), sel: style.Hex("#596673").Alpha(0.7),
		accent: style.Hex("#5c99d6"), activeGuide: style.Hex("#5fb4b4"), find: style.Hex("#fac761"), bracket: style.Hex("#f9ae58"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#c695c6", editor.TokenType: "#6699cc/i", editor.TokenFunction: "#5fb4b4",
			editor.TokenConstant: "#ec5f66/i", editor.TokenNumber: "#f9ae58", editor.TokenString: "#99c794",
			editor.TokenEscape: "#c695c6", editor.TokenRegexp: "#99c794", editor.TokenComment: "#a6acb9",
			editor.TokenOperator: "#f97b58", editor.TokenTag: "#ec5f66", editor.TokenAttribute: "#c695c6",
			editor.TokenMeta: "#6699cc", editor.TokenHeading: "#f97b58/b", editor.TokenLink: "#6699cc",
			editor.TokenInserted: "#99c794", editor.TokenDeleted: "#ec5f66",
		}),
	},
	{
		name: "Monokai", dark: true,
		bg: style.Hex("#282923"), fg: style.Hex("#f8f8f2"), caret: style.Hex("#f8f8f0"), sel: style.Hex("#555449").Alpha(0.7),
		accent: style.Hex("#67d8ef"), activeGuide: style.Hex("#9f570f"), find: style.Hex("#ffe894"), bracket: style.Hex("#f8f8f2"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#f92472", editor.TokenType: "#67d8ef/i", editor.TokenFunction: "#a6e22c",
			editor.TokenConstant: "#ac80ff", editor.TokenNumber: "#ac80ff", editor.TokenString: "#e7db74",
			editor.TokenEscape: "#ac80ff", editor.TokenRegexp: "#e7db74", editor.TokenComment: "#74705d",
			editor.TokenOperator: "#f92472", editor.TokenTag: "#f92472", editor.TokenAttribute: "#a6e22c",
			editor.TokenMeta: "#67d8ef", editor.TokenHeading: "#a6e22c/b", editor.TokenLink: "#67d8ef",
			editor.TokenInserted: "#a6e22c", editor.TokenDeleted: "#f92472",
		}),
	},
	{
		name: "Breakers",
		bg:   style.Hex("#fcfdfd"), fg: style.Hex("#333333"), caret: style.Hex("#5fb4b4"), sel: style.Hex("#d8dcdf").Alpha(0.7),
		accent: style.Hex("#5c99d6"), activeGuide: style.Hex("#5fb4b4"), find: style.Hex("#fac761"), bracket: style.Hex("#f9ae58"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#c695c6", editor.TokenType: "#6699cc/i", editor.TokenFunction: "#5fb4b4",
			editor.TokenConstant: "#ec5f66/i", editor.TokenNumber: "#f9ae58", editor.TokenString: "#80b979",
			editor.TokenEscape: "#c695c6", editor.TokenRegexp: "#80b979", editor.TokenComment: "#999999",
			editor.TokenOperator: "#f97b58", editor.TokenTag: "#ec5f66", editor.TokenAttribute: "#c695c6",
			editor.TokenMeta: "#6699cc", editor.TokenHeading: "#f97b58/b", editor.TokenLink: "#6699cc",
			editor.TokenInserted: "#80b979", editor.TokenDeleted: "#ec5f66",
		}),
	},
	{
		name: "Celeste",
		bg:   style.Hex("#ffffff"), fg: style.Hex("#000000"), caret: style.Hex("#ff4d97"), sel: style.Hex("#333333").Alpha(0.08),
		accent: style.Hex("#f58a3d"), activeGuide: style.Hex("#e46767"), find: style.Hex("#ffdd33"), bracket: style.Hex("#f58a3d"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#000000/i", editor.TokenType: "#000000/i", editor.TokenFunction: "#f58a3d",
			editor.TokenConstant: "#000000/i", editor.TokenNumber: "#e46767", editor.TokenString: "#957350",
			editor.TokenEscape: "#f55c3d", editor.TokenRegexp: "#957350", editor.TokenComment: "#888888/i",
			editor.TokenOperator: "#666666", editor.TokenPunctuation: "#666666", editor.TokenTag: "#228ec3",
			editor.TokenAttribute: "#22c3a8", editor.TokenHeading: "#f58a3d/b", editor.TokenLink: "#228ec3",
			editor.TokenInserted: "#22c3a8", editor.TokenDeleted: "#e46767",
		}),
	},
	{
		name: "Sixteen",
		bg:   style.Hex("#ffffff"), fg: style.Hex("#545454"), caret: style.Hex("#383838"), sel: style.Hex("#d6d6d6").Alpha(0.7),
		accent: style.Hex("#3c97dd"), activeGuide: style.Hex("#86c1b9"), find: style.Hex("#f4c725"), bracket: style.Hex("#f09642"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#ba8caf", editor.TokenType: "#545454/i", editor.TokenFunction: "#3c97dd",
			editor.TokenConstant: "#f09642", editor.TokenNumber: "#f09642", editor.TokenString: "#9dbf40",
			editor.TokenEscape: "#86c1b9", editor.TokenRegexp: "#86c1b9", editor.TokenComment: "#b8b8b8",
			editor.TokenOperator: "#86c1b9", editor.TokenPunctuation: "#999999", editor.TokenTag: "#d2322d",
			editor.TokenAttribute: "#f09642", editor.TokenMeta: "#d2322d", editor.TokenHeading: "#3c97dd/b",
			editor.TokenLink: "#3c97dd", editor.TokenInserted: "#9dbf40", editor.TokenDeleted: "#d2322d",
		}),
	},
	// Flexoki marks selections and matches with borders, which the editor
	// does not draw: they take ui-2 and yellow, which show without one.
	{
		name: "Flexoki Dark", dark: true,
		bg: style.Hex("#100f0f"), fg: style.Hex("#cecdc3"), caret: style.Hex("#fffcf0"), sel: style.Hex("#343331"),
		accent: style.Hex("#4385be"), activeGuide: style.Hex("#575653"), find: style.Hex("#d0a215"), bracket: style.Hex("#879a39"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#879a39", editor.TokenType: "#da702c", editor.TokenFunction: "#da702c",
			editor.TokenConstant: "#d0a215", editor.TokenNumber: "#8b7ec8", editor.TokenString: "#3aa99f",
			editor.TokenEscape: "#d14d41", editor.TokenRegexp: "#3aa99f", editor.TokenComment: "#575653",
			editor.TokenOperator: "#878580", editor.TokenPunctuation: "#878580", editor.TokenTag: "#4385be",
			editor.TokenAttribute: "#da702c", editor.TokenMeta: "#d0a215", editor.TokenHeading: "#575653/b",
			editor.TokenLink: "#3aa99f", editor.TokenInserted: "#879a39", editor.TokenDeleted: "#d14d41",
		}),
	},
	{
		name: "Flexoki Light",
		bg:   style.Hex("#fffcf0"), fg: style.Hex("#100f0f"), caret: style.Hex("#100f0f"), sel: style.Hex("#dad8ce"),
		accent: style.Hex("#205ea6"), activeGuide: style.Hex("#b7b5ac"), find: style.Hex("#ad8301"), bracket: style.Hex("#66800b"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#66800b", editor.TokenType: "#bc5215", editor.TokenFunction: "#bc5215",
			editor.TokenConstant: "#ad8301", editor.TokenNumber: "#5e409d", editor.TokenString: "#24837b",
			editor.TokenEscape: "#af3029", editor.TokenRegexp: "#24837b", editor.TokenComment: "#b7b5ac",
			editor.TokenOperator: "#6f6e69", editor.TokenPunctuation: "#6f6e69", editor.TokenTag: "#205ea6",
			editor.TokenAttribute: "#bc5215", editor.TokenMeta: "#ad8301", editor.TokenHeading: "#b7b5ac/b",
			editor.TokenLink: "#24837b", editor.TokenInserted: "#66800b", editor.TokenDeleted: "#af3029",
		}),
	},
	{
		name: "Pierre Dark", dark: true,
		bg: style.Hex("#0a0a0a"), fg: style.Hex("#fafafa"), caret: style.Hex("#009fff"), sel: style.Hex("#009fff").Alpha(0.3),
		accent: style.Hex("#009fff"), activeGuide: style.Hex("#636363"), find: style.Hex("#ffca00"), bracket: style.Hex("#009fff"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#ff678d", editor.TokenType: "#d568ea", editor.TokenFunction: "#9d6afb",
			editor.TokenProperty: "#ffa359", editor.TokenConstant: "#ffd452", editor.TokenNumber: "#68cdf2",
			editor.TokenString: "#5ecc71", editor.TokenEscape: "#61d5c0", editor.TokenRegexp: "#64d1db",
			editor.TokenComment: "#737373", editor.TokenOperator: "#08c0ef", editor.TokenPunctuation: "#636363",
			editor.TokenTag: "#ff855e", editor.TokenAttribute: "#60d199", editor.TokenMeta: "#69b1ff",
			editor.TokenHeading: "#ff855e/b", editor.TokenLink: "#009fff", editor.TokenCode: "#5ecc71",
			editor.TokenInserted: "#07c480", editor.TokenDeleted: "#ff2e3f", editor.TokenInvalid: "#ff2e3f",
		}),
	},
	{
		name: "Pierre Light",
		bg:   style.Hex("#ffffff"), fg: style.Hex("#0a0a0a"), caret: style.Hex("#009fff"), sel: style.Hex("#009fff").Alpha(0.18),
		accent: style.Hex("#009fff"), activeGuide: style.Hex("#8a8a8a"), find: style.Hex("#d5a910"), bracket: style.Hex("#009fff"),
		tokens: tokens(map[editor.TokenKind]string{
			editor.TokenKeyword: "#d32a61", editor.TokenType: "#a631be", editor.TokenFunction: "#693acf",
			editor.TokenProperty: "#d47628", editor.TokenConstant: "#d5a910", editor.TokenNumber: "#1ca1c7",
			editor.TokenString: "#199f43", editor.TokenEscape: "#16a994", editor.TokenRegexp: "#17a5af",
			editor.TokenComment: "#737373", editor.TokenOperator: "#08c0ef", editor.TokenPunctuation: "#636363",
			editor.TokenTag: "#d5512f", editor.TokenAttribute: "#18a46c", editor.TokenMeta: "#1a85d4",
			editor.TokenHeading: "#d5512f/b", editor.TokenLink: "#009fff", editor.TokenCode: "#199f43",
			editor.TokenInserted: "#18a46c", editor.TokenDeleted: "#d52c36", editor.TokenInvalid: "#d52c36",
		}),
	},
}

func tokens(m map[editor.TokenKind]string) map[editor.TokenKind]editor.TokenStyle {
	out := make(map[editor.TokenKind]editor.TokenStyle, len(m))
	for k, s := range m {
		out[k] = editor.TokenStyle{Color: style.Hex(s[:7]), Italic: len(s) > 7 && s[8] == 'i', Bold: len(s) > 7 && s[8] == 'b'}
	}
	return out
}

func schemeNamed(name string) *scheme {
	for _, s := range schemes {
		if s.name == name {
			return s
		}
	}
	return nil
}

func (s *settings) scheme(systemDark bool) *scheme {
	return s.theme(s.Appearance == darkMode || s.Appearance != lightMode && systemDark)
}

func (s *settings) theme(dark bool) *scheme {
	name, fallback := s.LightTheme, "GitHub Light"
	if dark {
		name, fallback = s.DarkTheme, "GitHub Dark"
	}
	if sc := schemeNamed(name); sc != nil && sc.dark == dark {
		return sc
	}
	return schemeNamed(fallback)
}

var (
	black = style.RGB(0, 0, 0)
	white = style.RGB(255, 255, 255)
)

func (s *scheme) danger() style.Color { return s.tokens[editor.TokenDeleted].Color }

type chrome struct {
	bg, hover, line, hair, panel, tab style.Color
	text, tree, sub, muted            style.Color
	picked, pickedHover, ink, active  style.Color
}

func ensureContrast(c, bg, to style.Color, minRatio float64) style.Color {
	out := c
	for t := float32(0.05); t <= 1 && contrast(out, bg) < minRatio; t += 0.05 {
		out = c.Mix(to, t)
	}
	return out
}

func (s *scheme) chrome() chrome {
	if s.chSet {
		return s.ch
	}
	active := s.accent
	switch s.name {
	case "GitHub Light":
		active = style.Hex("#15845b")
	case "GitHub Dark":
		active = style.Hex("#70d5aa")
	}
	var bg, hair, line, panel, tree, sub, muted, picked, pickedHover, ink style.Color
	if s.dark {
		bg = s.bg.Mix(s.fg, 0.055)
		hair = s.bg.Mix(s.fg, 0.13)
		line = s.bg.Mix(s.fg, 0.21)
		panel = s.bg.Mix(white, 0.06)
		tree = s.fg.Mix(s.bg, 0.10)
		sub = s.fg.Mix(s.bg, 0.22)
		muted = s.fg.Mix(s.bg, 0.36)
		picked = bg.Mix(active, 0.18)
		pickedHover = bg.Mix(active, 0.24)
		ink = ensureContrast(active.Mix(white, 0.32), pickedHover, white, 4.5)
	} else {
		bg = s.bg.Mix(s.fg, 0.045)
		hair = s.bg.Mix(s.fg, 0.11)
		line = s.bg.Mix(s.fg, 0.19)
		panel = s.bg
		tree = s.fg.Mix(s.bg, 0.12)
		sub = s.fg.Mix(s.bg, 0.28)
		muted = s.fg.Mix(s.bg, 0.40)
		picked = bg.Mix(active, 0.13)
		pickedHover = bg.Mix(active, 0.19)
		ink = ensureContrast(active.Mix(s.fg, 0.28), pickedHover, black, 4.5)
	}
	s.ch = chrome{
		bg: bg, hover: s.fg.Alpha(0.065), line: line, hair: hair, panel: panel, tab: s.bg,
		text: s.fg, tree: tree, sub: sub, muted: muted,
		picked: picked, pickedHover: pickedHover, ink: ink, active: active,
	}
	s.chSet = true
	return s.ch
}

// shell is the chrome of the side bar, the tab bars and the status bar,
// which leave the window's material showing where it shows.
func (a *app) shell() chrome {
	ch := a.scheme.chrome()
	if a.ctx != nil && a.ctx.Vibrancy().Get() {
		ch.bg, ch.hover, ch.tab = style.Transparent, ch.text.Alpha(0.08), ch.tab.Alpha(0.5)
		ch.picked, ch.pickedHover = ch.active.Alpha(0.18), ch.active.Alpha(0.26)
	}
	return ch
}

func (s *scheme) uiTheme(base *ui.Theme) *ui.Theme {
	t := *base
	ch := s.chrome()
	t.Dark = s.dark
	t.Background, t.Text, t.TextMuted, t.Border = ch.bg, ch.text, ch.muted, ch.line
	t.Surface, t.SurfaceHover, t.SurfacePressed = ch.panel, ch.panel.Mix(s.fg, 0.08), ch.panel.Mix(s.fg, 0.14)
	t.Accent, t.AccentHover, t.AccentPressed = s.accent, s.accent.Mix(s.fg, 0.15), s.accent.Mix(black, 0.15)
	t.Selection, t.Focus = s.sel, s.accent.Alpha(0.6)
	return &t
}

func (s *scheme) occurrenceColor() style.Color {
	a := float32(0.12)
	if s.dark {
		a = 0.16
	}
	if s.sel.A > 0 && s.sel.A < 255 && s.sel.R == s.accent.R && s.sel.G == s.accent.G && s.sel.B == s.accent.B {
		a = min(a, float32(s.sel.A)/255*0.6)
	}
	return s.accent.Alpha(a)
}

func (s *scheme) editorTheme() *editor.Theme {
	if s.code != nil {
		return s.code
	}
	base := ui.LightTheme()
	if s.dark {
		base = ui.DarkTheme()
	}
	th := editor.DefaultTheme(base)
	clear(th.Tokens[:])
	for k, st := range s.tokens {
		th.Tokens[k] = st
	}
	th.Tokens[editor.TokenEmphasis] = editor.TokenStyle{Italic: true}
	th.Tokens[editor.TokenStrong] = editor.TokenStyle{Bold: true}
	th.Background, th.Text = s.bg, s.fg
	th.LineNumber, th.ActiveLineNumber = s.fg.Mix(s.bg, 0.55), s.fg
	th.Selection, th.InactiveSelection = s.sel, s.sel
	th.Cursor, th.MatchingBracket = s.caret, s.bracket
	th.Match, th.CurrentMatch = s.find.Alpha(0.3), s.find.Alpha(0.55)
	th.Occurrence = s.occurrenceColor()
	th.IndentGuide, th.ActiveIndentGuide = s.fg.Alpha(0.12), s.activeGuide.Alpha(0.7)
	th.Whitespace = s.fg.Alpha(0.3)
	red, orange, green := s.tokens[editor.TokenDeleted].Color, s.tokens[editor.TokenNumber].Color, s.tokens[editor.TokenInserted].Color
	th.Error, th.Warning, th.Info = red, orange, s.accent
	th.Added, th.Deleted, th.Modified = green, red, orange
	s.code = th
	return th
}

// plainEditorTheme suppresses MyGo's whole-word-only occurrence paint so
// Lime's TextBackgrounds can own substring occurrence highlights without
// double-blending whole-word matches.
func (s *scheme) plainEditorTheme() *editor.Theme {
	if s.plainCode != nil {
		return s.plainCode
	}
	th := *s.editorTheme()
	th.Occurrence = style.Transparent
	s.plainCode = &th
	return s.plainCode
}
