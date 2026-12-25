package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// command is something keys, menus and the command palette run, by the
// name of Sublime Text's command where it has one.
type command struct {
	id      string
	caption func(locales.Messages) string // nil keeps it out of the command palette
	run     func(a *app)
	ed      editor.Command    // the editor's command it runs, whose keys the editor takes
	enabled func(a *app) bool // nil for always; the command palette lists it only while true
}

func foldLevel(n int) string   { return "fold_by_level " + strconv.Itoa(n) }
func focusGroup(i int) string  { return "focus_group " + strconv.Itoa(i) }
func moveToGroup(i int) string { return "move_to_group " + strconv.Itoa(i) }
func selectTab(i int) string   { return "select_by_index " + strconv.Itoa(i) }

func withDoc(fn func(a *app, d *doc)) func(a *app) {
	return func(a *app) {
		if d := a.current(); d != nil && d.kind == textDoc {
			fn(a, d)
		}
	}
}

func withSource(fn func(a *app, d *doc)) func(a *app) {
	return func(a *app) {
		if d := a.current(); d != nil && d.source().kind == textDoc {
			fn(a, d.source())
		}
	}
}

func edit(id string, caption func(locales.Messages) string, cmd editor.Command) command {
	return command{id: id, caption: caption, run: func(a *app) {
		switch d := a.current(); {
		case d == nil:
		case d.cmp != nil:
			d.cmp.diff.Run(cmd)
		case d.kind == textDoc && cmd == editor.TrimTrailingWhitespace:
			trimTrailingWhitespace(d.st)
		case d.kind == textDoc:
			d.st.Run(cmd)
		}
	}, ed: cmd}
}

// MyGo fetches every line even when there's nothing to trim.
func trimTrailingWhitespace(st *editor.State) {
	if needsTrim(st.Buffer.Snapshot()) {
		st.Run(editor.TrimTrailingWhitespace)
	}
}

func needsTrim(t editor.Snapshot) bool {
	// An edit at EOF would otherwise make both scans cross the whole file.
	end := t.Len()
	tail := strings.TrimSuffix(t.Slice(max(0, end-2), end), "\n")
	if strings.HasSuffix(tail, " ") || strings.HasSuffix(tail, "\t") {
		return true
	}
	var space bool
	t.Chunks(0, end, func(s string) bool {
		if space && s[0] == '\n' {
			return false
		}
		if strings.IndexByte(s, ' ') < 0 && strings.IndexByte(s, '\t') < 0 {
			space = false
			return true
		}
		for i := 1; i < len(s); i++ {
			if s[i] == '\n' && (s[i-1] == ' ' || s[i-1] == '\t') {
				space = true
				return false
			}
		}
		last := s[len(s)-1]
		space = last == ' ' || last == '\t'
		return true
	})
	return space
}

func currentTracked(a *app) bool {
	d := a.current()
	return d != nil && a.tracked(d.path)
}

func currentMarkdown(a *app) bool {
	d := a.current()
	return d != nil && d.markdown()
}

func currentSaved(a *app) bool {
	d := a.current()
	return d != nil && d.path != ""
}

func currentInProject(a *app) bool {
	d := a.current()
	return d != nil && d.path != "" && a.proj.holds(d.path)
}

func currentRevertable(a *app) bool {
	d := a.current()
	return d != nil && d.kind == textDoc && d.path != ""
}

func (a *app) closeOtherTabs(g *group, keep *doc) {
	for _, d := range slices.Clone(g.docs) {
		if d == keep || keep.cmp != nil && (keep.cmp.src == d || keep.cmp.old == d) || keep.md != nil && keep.md.src == d {
			continue
		}
		a.closeDoc(d)
	}
}

func (a *app) revealInSideBar(path string) {
	if path == "" || !a.proj.holds(path) {
		return
	}
	a.revealPath = path
	if a.side != filesPanel {
		a.showPanel(filesPanel)
	}
	for _, f := range a.proj.folders {
		if !within(path, f) {
			continue
		}
		for dir := filepath.Dir(path); within(dir, f); dir = filepath.Dir(dir) {
			*a.proj.isOpen(dir, true) = true
			if dir == f {
				break
			}
		}
		break
	}
}

func (a *app) revert(d *doc) {
	if d == nil || d.kind != textDoc || d.path == "" {
		return
	}
	if !d.dirty() {
		a.revertDoc(d)
		return
	}
	name := d.name()
	win := a.win
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             win,
			Type:               mygo.MessageWarning,
			Message:            locales.DialogRevertFile(name),
			Detail:             locales.DialogUnsavedLost(),
			Buttons:            []string{locales.ButtonRevert(), locales.ButtonCancel()},
			DestructiveButtons: []int{0},
			CancelButton:       1,
		})
		if err == nil && res.Button == 0 && win != nil {
			win.Update(func() {
				if gi, _ := a.locate(d); gi >= 0 {
					a.revertDoc(d)
				}
			})
		}
	}()
}

func (a *app) revertDoc(d *doc) {
	if d == nil || d.kind != textDoc || d.path == "" {
		return
	}
	path, version, encoding, fallback := d.path, d.st.Buffer.Version(), d.encoding(), a.set.FallbackEncoding
	a.background(func() func() {
		disk := stampOf(path)
		raw, err := readText(path)
		if err != nil {
			return func() { go mygo.Dialog.Error(locales.DialogUnableToOpen(filepath.Base(path)), err.Error()) }
		}
		text, enc := reopenText(raw, encoding, fallback)
		text, ending := splitLines(text)
		return func() {
			if a.l.owner(d) != a || d.path != path || d.st.Buffer.Version() != version {
				return
			}
			d.enc = enc
			d.st.Buffer.Set(text)
			d.setLineEnding(ending)
			d.savedEnding = ending
			d.st.Buffer.MarkSaved()
			d.saved = d.st.Buffer.Snapshot()
			if d.base == "" || d.saved.Len() > largeFile {
				d.diffDisk()
			}
			a.l.diskChanged(d)
			d.disk = disk
			a.readBases(d)
		}
	})
}

// convertCase runs cmd, which converts the case of the selections, on
// them as caseSpans readies them, or as edit does in a diff tab, whose
// selections MyGo keeps to itself. It gives the editor no key, which would
// run cmd on the selections as they are.
func convertCase(id string, caption func(locales.Messages) string, cmd editor.Command, trim bool) command {
	return command{id: id, caption: caption, run: func(a *app) {
		switch d := a.current(); {
		case d == nil:
		case d.cmp != nil:
			d.cmp.diff.Run(cmd)
		case d.kind == textDoc:
			caseSpans(d.st, trim, func() { d.st.Run(cmd) })
		}
	}}
}

func (a *app) setFontSize(size float32) {
	next := clampFontSize(size)
	if next == a.set.FontSize {
		return
	}
	a.set.FontSize = next
	a.l.saveSettings()
}

func (a *app) setUIFontSize(size float32) {
	next := clampUIFontSize(size)
	if next == a.set.UIFontSize {
		return
	}
	a.set.UIFontSize = next
	a.l.saveSettings()
}

func (a *app) setTerminalFontSize(size float32) {
	next := clampFontSize(size)
	if next == a.set.TerminalFontSize {
		return
	}
	a.set.TerminalFontSize = next
	a.l.saveSettings()
}

// commands and commandByID are set by init: the commands' functions read
// them, which their initializers could not.
var (
	commands    []command
	commandByID map[string]*command
)

func init() {
	commands = makeCommands()
	commandByID = make(map[string]*command, len(commands))
	for i := range commands {
		commandByID[commands[i].id] = &commands[i]
	}
	initKeys()
}

func makeCommands() []command {
	c := []command{
		{id: "new_file", caption: locales.Messages.CmdNewFile, run: (*app).newFile},
		{id: "prompt_open", caption: locales.Messages.CmdOpen, run: (*app).promptOpen},
		{id: "prompt_open_folder", caption: locales.Messages.CmdOpenFolder, run: (*app).promptOpenFolder},
		{id: "reopen_last_file", caption: locales.Messages.CmdReopenClosedFile, run: (*app).reopenClosed},
		{id: "save", caption: locales.Messages.CmdSave, run: withSource((*app).save)},
		{id: "prompt_save_as", caption: locales.Messages.CmdSaveAs, run: withSource((*app).saveAs)},
		{id: "save_all", caption: locales.Messages.CmdSaveAll, run: (*app).saveAll},
		{id: "revert", caption: locales.Messages.CmdRevertFile, enabled: currentRevertable, run: withDoc((*app).revert)},
		{id: "close", caption: locales.Messages.CmdClose, run: func(a *app) {
			if a.termPanelFocused {
				a.closeTerminal()
				return
			}
			a.closeCurrent()
		}},
		{id: "close_other_tabs", caption: locales.Messages.CmdCloseOtherTabs, enabled: func(a *app) bool { return len(a.group().docs) > 1 }, run: func(a *app) {
			if d := a.current(); d != nil {
				a.closeOtherTabs(a.group(), d)
			}
		}},
		{id: "copy_path", caption: locales.Messages.CmdCopyPath, enabled: currentSaved, run: func(a *app) {
			if d := a.current(); d != nil && d.path != "" {
				mygo.Clipboard.WriteText(d.path)
			}
		}},
		{id: "reveal_in_side_bar", caption: locales.Messages.CmdRevealInSideBar, enabled: currentInProject, run: func(a *app) {
			if d := a.current(); d != nil {
				a.revealInSideBar(d.path)
			}
		}},
		{id: "reveal_in_finder", caption: locales.Messages.CmdRevealInFinder, enabled: currentSaved, run: func(a *app) {
			if d := a.current(); d != nil && d.path != "" {
				mygo.Shell.ShowItemInFolder(d.path)
			}
		}},
		{id: "new_window", caption: locales.Messages.CmdNewWindow, run: (*app).openWindow},
		{id: "close_window", caption: locales.Messages.CmdCloseWindow, run: func(a *app) { a.win.Close() }},

		{id: "show_goto", caption: locales.Messages.CmdGotoAnything, run: func(a *app) { a.showGoto("") }},
		{id: "show_command_palette", run: (*app).showCommandPalette},
		{id: "goto_line", caption: locales.Messages.CmdGotoLine, run: func(a *app) { a.showGoto(":") }},
		{id: "goto_symbol", caption: locales.Messages.CmdGotoSymbol, run: func(a *app) { a.showGoto("@") }},
		{id: "jump_back", caption: locales.Messages.CmdJumpBack, run: func(a *app) { a.jump(&a.jumps.back, &a.jumps.forward) }},
		{id: "jump_forward", caption: locales.Messages.CmdJumpForward, run: func(a *app) { a.jump(&a.jumps.forward, &a.jumps.back) }},
		{id: "show_panel find", run: func(a *app) {
			if a.termPanelFocused {
				a.showTerminalFind()
				return
			}
			a.showFind(false)
		}},
		{id: "show_panel replace", run: func(a *app) { a.showFind(true) }},
		{id: "show_panel find_in_files", run: func(a *app) { a.showFindInFiles("") }},
		{id: "next_result", run: func(a *app) { a.stepResult(1) }},
		{id: "prev_result", run: func(a *app) { a.stepResult(-1) }},
		{id: "next_view", run: func(a *app) {
			if a.termFocused {
				a.stepTerminal(1)
				return
			}
			a.selectTab(a.group().active + 1)
		}},
		{id: "prev_view", run: func(a *app) {
			if a.termFocused {
				a.stepTerminal(-1)
				return
			}
			a.selectTab(a.group().active - 1)
		}},
		{id: "next_view_in_stack", run: func(a *app) { a.cycleTabs(1) }},
		{id: "prev_view_in_stack", run: func(a *app) { a.cycleTabs(-1) }},
		{id: "select_last_tab", run: func(a *app) { a.selectTab(-1) }},

		{id: "toggle_side_bar", caption: locales.Messages.CmdToggleSideBar, run: func(a *app) {
			p := filesPanel
			if a.side != noPanel {
				p = noPanel
			}
			a.showPanel(p)
		}},
		{id: "toggle_files_panel", caption: locales.Messages.CmdToggleFilesPanel, run: func(a *app) { a.togglePanel(filesPanel) }},
		{id: "toggle_git_panel", caption: locales.Messages.CmdToggleGitPanel, run: func(a *app) { a.togglePanel(gitPanel) }},
		{id: "toggle_terminal", caption: realTerminal(locales.Messages.CmdToggleTerminal), run: (*app).toggleTerminal},
		{id: "toggle_bottom_dock", caption: realTerminal(locales.Messages.CmdToggleBottomDock), run: (*app).toggleBottomDock},
		{id: "new_terminal", caption: realTerminal(locales.Messages.CmdNewTerminal), run: (*app).newTerminal},
		{id: "close_terminal", caption: realTerminal(locales.Messages.CmdCloseTerminal), enabled: func(a *app) bool { return a.term.current() != nil }, run: (*app).closeTerminal},
		{id: "clear_terminal", caption: realTerminal(locales.Messages.CmdClearTerminal), enabled: func(a *app) bool { return a.term.current() != nil }, run: (*app).clearTerminal},
		{id: "toggle_terminal_zoom", caption: realTerminal(locales.Messages.CmdToggleTerminalZoom), enabled: func(a *app) bool { return a.term.open || len(a.term.tabs) > 0 }, run: (*app).toggleTerminalZoom},
		{id: "next_terminal", caption: realTerminal(locales.Messages.CmdNextTerminal), enabled: func(a *app) bool { return len(a.term.tabs) > 1 }, run: func(a *app) { a.stepTerminal(1) }},
		{id: "prev_terminal", caption: realTerminal(locales.Messages.CmdPrevTerminal), enabled: func(a *app) bool { return len(a.term.tabs) > 1 }, run: func(a *app) { a.stepTerminal(-1) }},
		{id: "find_in_terminal", caption: realTerminal(locales.Messages.CmdFindInTerminal), enabled: func(a *app) bool { return a.term.open && a.term.current() != nil }, run: (*app).showTerminalFind},
		{id: "toggle_word_wrap", caption: locales.Messages.CmdToggleWordWrap, run: func(a *app) {
			a.set.WordWrap = !a.set.WordWrap
			a.l.saveSettings()
		}},
		{id: "toggle_rampage_mode", caption: locales.Messages.CmdToggleRampageMode, run: func(a *app) {
			if a.set.rampage() {
				a.set.TypingMode = normalTyping
			} else {
				a.set.TypingMode = rampageTyping
			}
			a.l.saveSettings()
		}},
		{id: "increase_font_size", caption: locales.Messages.CmdIncreaseFontSize, run: func(a *app) {
			if a.termPanelFocused {
				a.setTerminalFontSize(a.set.terminalFontSize() + 1)
				return
			}
			a.setFontSize(a.set.fontSize() + 1)
		}},
		{id: "decrease_font_size", caption: locales.Messages.CmdDecreaseFontSize, run: func(a *app) {
			if a.termPanelFocused {
				a.setTerminalFontSize(a.set.terminalFontSize() - 1)
				return
			}
			a.setFontSize(a.set.fontSize() - 1)
		}},
		{id: "reset_font_size", caption: locales.Messages.CmdResetFontSize, run: func(a *app) {
			if a.termPanelFocused {
				a.setTerminalFontSize(defaultTerminalFontSize)
				return
			}
			a.setFontSize(defaultFontSize)
		}},
		{id: "show_settings", caption: locales.Messages.CmdSettings, run: (*app).showSettings},
		{id: "install_cli", caption: realCLI(locales.Messages.CmdInstallCLI), run: (*app).installCLI},
		{id: "select_color_scheme", caption: locales.Messages.CmdSelectColorScheme, run: (*app).showSchemes},
		{id: "select_syntax", caption: locales.Messages.CmdSetSyntax, run: (*app).showSyntaxes},
		{id: "new_pane", caption: locales.Messages.CmdNewPane, run: (*app).newPane},
		{id: "close_pane", caption: locales.Messages.CmdClosePane, run: (*app).closePane},
		{id: "focus_next_group", run: func(a *app) { a.focusGroup(a.neighbor(1)) }},
		{id: "focus_prev_group", run: func(a *app) { a.focusGroup(a.neighbor(-1)) }},
		{id: "move_to_next_group", run: func(a *app) { a.moveToGroup(a.neighbor(1)) }},
		{id: "move_to_prev_group", run: func(a *app) { a.moveToGroup(a.neighbor(-1)) }},

		{id: "prompt_open_project", caption: locales.Messages.CmdOpenProject, run: (*app).promptOpenProject},
		{id: "prompt_select_workspace", caption: locales.Messages.CmdQuickSwitchProject, run: (*app).showWorkspaces},
		{id: "save_project_as", caption: locales.Messages.CmdSaveProjectAs, run: (*app).promptSaveProject},
		{id: "close_project", caption: locales.Messages.CmdCloseProject, run: (*app).closeProject},
		{id: "refresh_folders", caption: locales.Messages.CmdRefreshFolders, run: (*app).refreshFolders},

		{id: "git_create_branch", caption: realGit(locales.Messages.CmdCreateBranch), run: inRepo((*app).promptCreateBranch)},
		{id: "git_delete_branch", caption: realGit(locales.Messages.CmdDeleteBranch), run: inRepo((*app).showDeleteBranch)},
		{id: "git_rename_branch", caption: realGit(locales.Messages.CmdRenameBranch), run: inRepo((*app).promptRenameBranch)},
		{id: "git_uncommit", caption: realGit(locales.Messages.CmdUncommit), run: inRepo((*app).uncommit)},
		{id: "git_push", caption: realGit(locales.Messages.CmdPush), run: inRepo((*app).push)},
		{id: "git_pull", caption: realGit(locales.Messages.CmdPull), run: inRepo((*app).pull)},
		{id: "git_fetch", caption: realGit(locales.Messages.CmdFetch), run: inRepo((*app).fetch)},
		{id: "sublime_merge_file_history", caption: locales.Messages.CmdFileHistory, enabled: currentTracked, run: func(a *app) {
			if currentTracked(a) {
				a.fileHistory(a.current().path)
			}
		}},
		{id: "toggle_blame", caption: locales.Messages.CmdToggleBlame, enabled: currentBlameable, run: (*app).toggleBlame},
		{id: "toggle_inline_blame", caption: locales.Messages.CmdToggleInlineBlame, run: func(a *app) {
			a.set.InlineBlame = !a.set.InlineBlame
			a.l.saveSettings()
		}},
		{id: "copy_permalink_to_line", caption: locales.Messages.CmdCopyPermalink, enabled: currentLinkable, run: func(a *app) { a.permalink(a.current(), false) }},
		{id: "open_permalink_to_line", caption: locales.Messages.CmdOpenOnGitHub, enabled: currentLinkable, run: func(a *app) { a.permalink(a.current(), true) }},

		convertCase("upper_case", locales.Messages.CmdUpperCase, editor.Uppercase, false),
		convertCase("lower_case", locales.Messages.CmdLowerCase, editor.Lowercase, false),
		convertCase("title_case", locales.Messages.CmdTitleCase, editor.TitleCase, false),
		{id: "swap_case", caption: locales.Messages.CmdSwapCase, run: withDoc(func(_ *app, d *doc) {
			caseSpans(d.st, false, func() { swapCase(d.st) })
		})},
		convertCase("convert_to_snake", locales.Messages.CmdSnakeCase, editor.SnakeCase, true),
		convertCase("convert_to_dash", locales.Messages.CmdKebabCase, editor.KebabCase, true),
		convertCase("convert_to_camel", locales.Messages.CmdCamelCase, editor.CamelCase, true),
		convertCase("convert_to_pascal", locales.Messages.CmdPascalCase, editor.PascalCase, true),
		edit("sort_lines", locales.Messages.CmdSortLines, editor.SortLinesCaseInsensitive),
		edit("sort_lines_case_sensitive", locales.Messages.CmdSortLinesCaseSensitive, editor.SortLines),
		edit("reverse_lines", locales.Messages.CmdReverseLines, editor.ReverseLines),
		edit("unique_lines", locales.Messages.CmdUniqueLines, editor.UniqueLines),
		{id: "delete_blank_lines", caption: locales.Messages.CmdDeleteBlankLines, run: withDoc(func(_ *app, d *doc) { deleteBlankLines(d.st, false) })},
		{id: "delete_blank_lines surplus", caption: locales.Messages.CmdDeleteSurplusBlankLines, run: withDoc(func(_ *app, d *doc) { deleteBlankLines(d.st, true) })},
		{id: "format_json", caption: locales.Messages.CmdFormatJSON, run: withDoc(func(a *app, d *doc) { a.formatJSON(d.st, false) })},
		{id: "minify_json", caption: locales.Messages.CmdMinifyJSON, run: withDoc(func(a *app, d *doc) { a.formatJSON(d.st, true) })},
		{id: "compare_with", caption: locales.Messages.CmdCompareWith, run: withDoc((*app).showCompare)},
		{id: "compare_with_clipboard", caption: locales.Messages.CmdCompareWithClipboard, run: withDoc((*app).compareClipboard)},
		{id: "diff_changes", caption: locales.Messages.CmdShowUnsavedChanges, run: withDoc((*app).showUnsavedChanges)},
		{id: "open_markdown_preview", caption: locales.Messages.CmdOpenPreview, enabled: currentMarkdown, run: withDoc(func(a *app, d *doc) { a.openPreview(d, false) })},
		{id: "open_markdown_preview_to_the_side", caption: locales.Messages.CmdOpenPreviewToTheSide, enabled: currentMarkdown, run: withDoc(func(a *app, d *doc) { a.openPreview(d, true) })},
		edit("toggle_comment", locales.Messages.CmdToggleComment, editor.ToggleComment),
		edit("toggle_block_comment", locales.Messages.CmdToggleBlockComment, editor.ToggleBlockComment),
		edit("split_selection_into_lines", locales.Messages.CmdSplitSelection, editor.SplitSelectionIntoLines),
		edit("join_lines", locales.Messages.CmdJoinLines, editor.JoinLines),
		edit("duplicate_line", locales.Messages.CmdDuplicateLine, editor.DuplicateSelection),
		edit("delete_line", locales.Messages.CmdDeleteLine, editor.DeleteLine),
		edit("swap_line_up", locales.Messages.CmdSwapLineUp, editor.MoveLinesUp),
		edit("swap_line_down", locales.Messages.CmdSwapLineDown, editor.MoveLinesDown),
		edit("trim_trailing_white_space", locales.Messages.CmdTrimTrailingWhiteSpace, editor.TrimTrailingWhitespace),
		edit("fold_all", locales.Messages.CmdFoldAll, editor.FoldAll),
		edit("unfold_all", locales.Messages.CmdUnfoldAll, editor.UnfoldAll),
		edit("next_modification", locales.Messages.CmdNextModification, editor.NextHunk),
		edit("prev_modification", locales.Messages.CmdPreviousModification, editor.PreviousHunk),
		edit("revert_hunk", locales.Messages.CmdRevertHunk, editor.RevertHunk),
		edit("soft_undo", nil, editor.UndoSelection),
		edit("soft_redo", nil, editor.RedoSelection),
		edit("indent", nil, editor.Indent),
		edit("unindent", nil, editor.Outdent),
		edit("insert_line_after", nil, editor.NewlineBelow),
		edit("insert_line_before", nil, editor.NewlineAbove),
		edit("transpose", nil, editor.Transpose),
		edit("select_line", nil, editor.SelectLine),
		edit("expand_selection", nil, editor.SelectLarger),
		edit("add_cursor_above", nil, editor.AddCursorAbove),
		edit("add_cursor_below", nil, editor.AddCursorBelow),
		edit("move_to_bracket", nil, editor.MoveToBracket),
		edit("fold", nil, editor.Fold),
		edit("unfold", nil, editor.Unfold),
		edit("goto_definition", nil, editor.GoToDefinition),
		edit("auto_complete", nil, editor.ShowCompletions),
		edit("delete_to_eol", nil, editor.DeleteToLineEnd),
		edit("delete_to_bol", nil, editor.DeleteToLineStart),
		edit("show_at_center", nil, editor.ScrollCursorCenter),
		{id: "find_next", run: func(a *app) {
			if a.termPanelFocused && a.term.findOpen {
				a.terminalFindNext()
				return
			}
			a.findStep(editor.FindNext)
		}},
		{id: "find_prev", run: func(a *app) {
			if a.termPanelFocused && a.term.findOpen {
				a.terminalFindPrev()
				return
			}
			a.findStep(editor.FindPrevious)
		}},
		{id: "find_under_expand", run: quickFind(func(st *editor.State) { st.Run(editor.SelectNext) })},
		{id: "find_all_under", run: quickFind(func(st *editor.State) { st.Run(editor.SelectAllMatches) })},
		{id: "find_under_expand_skip", run: quickFind(skipNext)},
		{id: "slurp_find_string", run: quickFind(func(st *editor.State) { st.Run(editor.UseSelectionForFind) })},
	}
	for i := range 9 {
		c = append(c, edit(foldLevel(i+1), nil, editor.FoldLevel1+editor.Command(i)))
	}
	for i := range 4 {
		c = append(c,
			command{id: focusGroup(i), run: func(a *app) { a.focusGroup(i) }},
			command{id: moveToGroup(i), run: func(a *app) { a.moveToGroup(i) }})
	}
	for i := range 8 {
		c = append(c, command{id: selectTab(i), run: func(a *app) {
			if g := a.group(); i < len(g.docs) {
				a.show(g.docs[i])
			}
		}})
	}
	for _, l := range layouts {
		caption := func(m locales.Messages) string { return m.CmdLayout(l.label(m)) }
		c = append(c, command{id: l.id(), caption: caption, run: func(a *app) { a.setLayout(l) }})
	}
	for _, s := range layoutStyles {
		caption := func(m locales.Messages) string { return m.CmdLayout(s.label(m)) }
		c = append(c, command{id: s.id(), caption: caption, run: func(a *app) {
			a.set.LayoutStyle = s.name
			a.l.saveSettings()
		}})
	}
	for _, s := range cursorStyles {
		caption := func(m locales.Messages) string { return m.CmdCursorStyle(s.label(m)) }
		c = append(c, command{id: s.id(), caption: caption, run: func(a *app) {
			a.set.CursorStyle = s.name
			a.l.saveSettings()
		}})
	}
	for _, s := range fileIconSets {
		caption := func(m locales.Messages) string { return m.CmdFileIcons(s.label(m)) }
		c = append(c, command{id: s.id(), caption: caption, run: func(a *app) {
			a.set.FileIcons = s.name
			a.l.saveSettings()
		}})
	}
	return slices.Concat(c, indentCommands(), lineEndingCommands(), encodingCommands())
}

// deleteBlankLines deletes the lines of white space alone from the lines
// of the selections, a caret alone taking all lines, as the
// DeleteBlankLines package does. With surplus it keeps the first line of
// each run of them.
func deleteBlankLines(st *editor.State, surplus bool) {
	t := st.Buffer.Snapshot()
	type span struct{ from, to int }
	var spans []span
	sels := st.Selections()
	if len(sels) == 1 && sels[0].Anchor == sels[0].Head {
		spans = []span{{0, t.LineCount() - 1}}
	} else {
		for _, s := range sels {
			a, z := min(s.Anchor, s.Head), max(s.Anchor, s.Head)
			sp := span{t.LineOf(a), t.LineOf(z)}
			if sp.to > sp.from && z == t.LineStart(sp.to) {
				sp.to--
			}
			if n := len(spans); n > 0 && sp.from <= spans[n-1].to {
				spans[n-1].to = max(spans[n-1].to, sp.to)
				continue
			}
			spans = append(spans, sp)
		}
	}
	last := t.LineCount() - 1
	var edits []editor.Edit
	for _, sp := range spans {
		run := false
		for i := sp.from; i <= sp.to; i++ {
			blank := strings.TrimSpace(t.Line(i)) == ""
			keep := !blank || surplus && !run
			run = blank
			switch {
			case keep:
			case i < last:
				edits = append(edits, editor.Edit{Start: t.LineStart(i), End: t.LineStart(i + 1)})
			default:
				// The last line loses its white space only, so the file keeps
				// its final newline.
				edits = append(edits, editor.Edit{Start: t.LineStart(i), End: t.LineEnd(i)})
			}
		}
	}
	st.Buffer.Edit(edits...)
}

// caseSpans readies the selections for convert, which converts the case
// of each, as Sublime Text's CaseConversion package does: a caret takes
// its word, trim leaves out the white space around a selection, and those
// that overlap merge, so that MyGo converts a word once. A caret in no
// word, or a selection of white space alone, stays out of convert's
// reach, as MyGo would take the white space or punctuation around it, and
// drop it from a name.
func caseSpans(st *editor.State, trim bool, convert func()) {
	t := st.Buffer.Snapshot()
	chars := wordChars(st.Buffer)
	var spans, rest []editor.Selection
	for _, s := range st.Selections() {
		a, z := min(s.Anchor, s.Head), max(s.Anchor, s.Head)
		switch {
		case a == z:
			line := t.LineOf(a)
			start, text := t.LineStart(line), t.Line(line)
			a, z = start+wordStart(text, a-start, chars), start+wordEnd(text, a-start, chars)
		case trim:
			text := t.Slice(a, z)
			z = a + len(strings.TrimRightFunc(text, unicode.IsSpace))
			a += len(text) - len(strings.TrimLeftFunc(text, unicode.IsSpace))
		}
		if a >= z {
			rest = append(rest, s)
		} else {
			spans = append(spans, editor.Selection{Anchor: a, Head: z})
		}
	}
	if len(spans) == 0 {
		return
	}
	st.SetSelections(spans...)
	before := st.Selections()
	convert()
	after := st.Selections()
	// A name converted to nothing merges with the selection it touches.
	if len(rest) == 0 || len(after) != len(before) {
		return
	}
	size := func(s editor.Selection) int { return max(s.Anchor, s.Head) - min(s.Anchor, s.Head) }
	shift, i := 0, 0
	for k, r := range rest {
		for ; i < len(before) && max(before[i].Anchor, before[i].Head) <= min(r.Anchor, r.Head); i++ {
			shift += size(after[i]) - size(before[i])
		}
		rest[k] = editor.Selection{Anchor: r.Anchor + shift, Head: r.Head + shift}
	}
	st.SetSelections(append(rest, after...)...)
}

// swapCase swaps the case of each selection, as Sublime Text's swap_case
// does, and selects what it swapped, as the editor's upper_case does.
func swapCase(st *editor.State) {
	t := st.Buffer.Snapshot()
	var edits []editor.Edit
	var sels []editor.Selection
	delta := 0
	for _, s := range st.Selections() {
		a, z := min(s.Anchor, s.Head), max(s.Anchor, s.Head)
		old := t.Slice(a, z)
		swapped := strings.Map(func(r rune) rune {
			if unicode.IsUpper(r) {
				return unicode.ToLower(r)
			}
			return unicode.ToUpper(r)
		}, old)
		edits = append(edits, editor.Edit{Start: a, End: z, Text: swapped})
		sels = append(sels, editor.Selection{Anchor: a + delta, Head: a + delta + len(swapped)})
		delta += len(swapped) - len(old)
	}
	st.Buffer.Edit(edits...)
	st.SetSelections(sels...)
}

// formatJSON indents, or with minify compacts, the JSON of each selection,
// or of all the text when nothing is selected. When one does not parse,
// none changes: the caret goes where it fails, which the status bar tells.
func (a *app) formatJSON(st *editor.State, minify bool) {
	t := st.Buffer.Snapshot()
	var spans [][2]int
	for _, s := range st.Selections() {
		if s.Anchor != s.Head {
			spans = append(spans, [2]int{min(s.Anchor, s.Head), max(s.Anchor, s.Head)})
		}
	}
	whole := len(spans) == 0
	if whole {
		spans = [][2]int{{0, t.Len()}}
	}
	unit := indentUnit(st)
	var edits []editor.Edit
	var sels []editor.Selection
	delta := 0
	for _, sp := range spans {
		// The white space around the JSON stays, as a file's final newline.
		src := t.Slice(sp[0], sp[1])
		trimmed := strings.TrimLeftFunc(src, unicode.IsSpace)
		lead := len(src) - len(trimmed)
		src = strings.TrimRightFunc(trimmed, unicode.IsSpace)
		at := sp[0] + lead
		var out bytes.Buffer
		var err error
		if minify {
			err = json.Compact(&out, []byte(src))
		} else {
			line := t.Line(t.LineOf(at))
			err = json.Indent(&out, []byte(src), line[:len(line)-len(strings.TrimLeft(line, " \t"))], unit)
		}
		if err != nil {
			a.jsonError(st, at, src, err)
			return
		}
		edits = append(edits, editor.Edit{Start: at, End: at + len(src), Text: out.String()})
		sels = append(sels, editor.Selection{Anchor: at + delta, Head: at + delta + out.Len()})
		delta += out.Len() - len(src)
	}
	st.Buffer.Edit(edits...)
	if !whole {
		st.SetSelections(sels...)
	}
}

func (a *app) jsonError(st *editor.State, at int, src string, err error) {
	var se *json.SyntaxError
	if !errors.As(err, &se) {
		return
	}
	// The scanner's messages name the character it stopped at so:
	// "invalid character '}' looking for beginning of object key string".
	if rest, ok := strings.CutPrefix(se.Error(), "invalid character "); ok {
		if i := strings.Index(rest, "' "); i > 0 {
			rest = rest[:i]
		}
		pos := at + max(int(se.Offset)-1, 0)
		st.Select(pos, pos)
		a.notifyError(locales.StatusInvalidJSON(strings.Trim(rest, "'")))
		return
	}
	st.Select(at+len(src), at+len(src))
	a.notifyError(locales.StatusIncompleteJSON())
}

// indentUnit is what a level of indentation inserts in st, chosen as its
// editor chooses it, which keeps that to itself.
func indentUnit(st *editor.State) string {
	l := st.Buffer.Language()
	if st.Indent == editor.IndentTabs || st.Indent == editor.IndentAuto && l != nil && l.HardTabs {
		return "\t"
	}
	size := st.TabSize
	if size <= 0 {
		size = 4
		if l != nil && l.TabSize > 0 {
			size = l.TabSize
		}
	}
	return strings.Repeat(" ", size)
}

func (a *app) run(id string) {
	if c := commandByID[id]; c != nil {
		c.run(a)
		a.touchAll()
	}
}
