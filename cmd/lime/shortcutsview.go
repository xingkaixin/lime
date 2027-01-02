package main

import (
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

type shortcut struct {
	id   string
	name func(locales.Messages) string
}

type shortcutGroup struct {
	title func(locales.Messages) string
	items []shortcut
}

// shortcutGroups list the commands by the menus they are in. The keys of
// the editor's other commands, as the arrows', and of the system's menus,
// as Copy's, are not the user's to change.
var shortcutGroups = func() []shortcutGroup {
	type m = locales.Messages
	s := func(id string, name func(m) string) shortcut { return shortcut{id, name} }
	numbered := func(count int, id func(int) string, name func(m, int) string) []shortcut {
		var items []shortcut
		for i := range count {
			items = append(items, shortcut{id(i), func(msgs m) string { return name(msgs, i+1) }})
		}
		return items
	}
	var layoutItems, endingItems, encodingItems, cursorItems, fileIconItems []shortcut
	for _, e := range encodings {
		encodingItems = append(encodingItems,
			shortcut{e.reopenID(), func(msgs m) string { return msgs.CmdReopenWithEncoding(e.title(msgs)) }},
			shortcut{e.saveID(), func(msgs m) string { return msgs.CmdSaveWithEncoding(e.title(msgs)) }})
	}
	for _, e := range lineEndings {
		endingItems = append(endingItems, shortcut{e.id(), e.label})
	}
	for _, l := range layouts {
		layoutItems = append(layoutItems, shortcut{l.id(), func(msgs m) string { return msgs.CmdLayout(l.label(msgs)) }})
	}
	for _, ls := range layoutStyles {
		layoutItems = append(layoutItems, shortcut{ls.id(), func(msgs m) string { return msgs.CmdLayout(ls.label(msgs)) }})
	}
	for _, cs := range cursorStyles {
		cursorItems = append(cursorItems, shortcut{cs.id(), func(msgs m) string { return msgs.CmdCursorStyle(cs.label(msgs)) }})
	}
	for _, fs := range fileIconSets {
		fileIconItems = append(fileIconItems, shortcut{fs.id(), func(msgs m) string { return msgs.CmdFileIcons(fs.label(msgs)) }})
	}
	fileItems := []shortcut{
		s("new_file", m.MenuNewFile), s("new_window", m.MenuNewWindow), s("prompt_open", m.MenuOpen),
		s("prompt_open_folder", m.MenuOpenFolder), s("reopen_last_file", m.MenuReopenClosedFile),
		s("revert", m.MenuRevertFile),
		s("save", m.MenuSave), s("prompt_save_as", m.MenuSaveAs), s("save_all", m.MenuSaveAll),
		s("close", m.MenuCloseFile), s("close_window", m.MenuCloseWindow), s("show_settings", m.MenuSettings),
	}
	if cliSupported {
		fileItems = append(fileItems, s("install_cli", m.MenuInstallCLI))
	}
	fileItems = append(fileItems,
		s("copy_path", m.MenuCopyPath), s("reveal_in_side_bar", m.MenuRevealInSideBar), s("reveal_in_finder", m.MenuRevealInFinder),
		s("compare_with", m.CmdCompareWith), s("compare_with_clipboard", m.CmdCompareWithClipboard),
		s("diff_changes", m.CmdShowUnsavedChanges),
	)
	return []shortcutGroup{
		{m.MenuFile, append(fileItems, encodingItems...)},
		{m.ShortcutGroupEdit, []shortcut{
			s("soft_undo", m.ShortcutSoftUndo), s("soft_redo", m.ShortcutSoftRedo),
			s("toggle_comment", m.CmdToggleComment), s("toggle_block_comment", m.CmdToggleBlockComment),
			s("duplicate_line", m.CmdDuplicateLine), s("delete_line", m.CmdDeleteLine),
			s("swap_line_up", m.CmdSwapLineUp), s("swap_line_down", m.CmdSwapLineDown), s("join_lines", m.CmdJoinLines),
			s("indent", m.ShortcutIndent), s("unindent", m.ShortcutUnindent),
			s("insert_line_after", m.ShortcutInsertLineAfter), s("insert_line_before", m.ShortcutInsertLineBefore),
			s("transpose", m.ShortcutTranspose), s("delete_to_eol", m.ShortcutDeleteToEnd),
			s("delete_to_bol", m.ShortcutDeleteToStart), s("trim_trailing_white_space", m.CmdTrimTrailingWhiteSpace),
			s("auto_complete", m.ShortcutShowCompletions),
		}},
		{m.ShortcutGroupText, []shortcut{
			s("upper_case", m.CmdUpperCase), s("lower_case", m.CmdLowerCase), s("title_case", m.CmdTitleCase),
			s("swap_case", m.CmdSwapCase), s("convert_to_snake", m.CmdSnakeCase), s("convert_to_dash", m.CmdKebabCase),
			s("convert_to_camel", m.CmdCamelCase), s("convert_to_pascal", m.CmdPascalCase),
			s("sort_lines", m.CmdSortLines), s("sort_lines_case_sensitive", m.CmdSortLinesCaseSensitive),
			s("reverse_lines", m.CmdReverseLines), s("unique_lines", m.CmdUniqueLines),
			s("delete_blank_lines", m.CmdDeleteBlankLines), s("delete_blank_lines surplus", m.CmdDeleteSurplusBlankLines),
			s("format_json", m.CmdFormatJSON), s("minify_json", m.CmdMinifyJSON),
		}},
		{m.ShortcutGroupSelection, []shortcut{
			s("select_line", m.ShortcutSelectLine), s("expand_selection", m.ShortcutExpandSelection),
			s("split_selection_into_lines", m.CmdSplitSelection),
			s("add_cursor_above", m.ShortcutAddCursorAbove), s("add_cursor_below", m.ShortcutAddCursorBelow),
			s("move_to_bracket", m.ShortcutMoveToBracket),
		}},
		{m.MenuFind, []shortcut{
			s("show_panel find", m.MenuFindEllipsis), s("find_next", m.MenuFindNext), s("find_prev", m.MenuFindPrevious),
			s("show_panel replace", m.MenuReplace), s("find_all_under", m.MenuQuickFindAll),
			s("find_under_expand", m.MenuQuickAddNext), s("find_under_expand_skip", m.MenuQuickSkipNext),
			s("slurp_find_string", m.MenuUseSelectionForFind),
			s("show_panel find_in_files", m.MenuFindInFiles), s("next_result", m.ShortcutNextResult),
			s("prev_result", m.ShortcutPrevResult),
		}},
		{m.MenuView, slices.Concat([]shortcut{
			s("toggle_side_bar", m.StatusSideBar), s("toggle_files_panel", m.SideBarFilesPanel), s("toggle_git_panel", m.SideBarGitPanel),
			s("toggle_word_wrap", m.MenuWordWrap), s("toggle_rampage_mode", m.MenuRampageMode),
			s("increase_font_size", m.MenuLargerFont), s("decrease_font_size", m.MenuSmallerFont),
			s("reset_font_size", m.MenuResetFontSize), s("select_color_scheme", m.ShortcutSelectColorScheme),
			s("select_syntax", m.CmdSetSyntax), s("show_at_center", m.ShortcutScrollToCursor),
			s("open_markdown_preview", m.CmdOpenPreview), s("open_markdown_preview_to_the_side", m.CmdOpenPreviewToTheSide),
		}, cursorItems, fileIconItems)},
		{m.MenuIndentation, slices.Concat([]shortcut{
			s("toggle_setting translate_tabs_to_spaces", m.MenuIndentUsingSpaces),
		}, numbered(8, func(i int) string { return tabWidth(i + 1) }, m.MenuTabWidth), []shortcut{
			s("detect_indentation", m.MenuGuessIndentation),
			s("expand_tabs", m.MenuConvertToSpaces), s("unexpand_tabs", m.MenuConvertToTabs),
		})},
		{m.MenuLineEndings, endingItems},
		{m.ShortcutGroupFolding, append([]shortcut{
			s("fold", m.ShortcutFold), s("unfold", m.ShortcutUnfold), s("fold_all", m.ShortcutFoldAll), s("unfold_all", m.ShortcutUnfoldAll),
		}, numbered(9, func(i int) string { return foldLevel(i + 1) }, m.ShortcutFoldLevel)...)},
		{m.MenuGoto, []shortcut{
			s("show_goto", m.MenuGotoAnything), s("goto_symbol", m.MenuGotoSymbol), s("goto_line", m.MenuGotoLine), s("show_command_palette", m.MenuCommandPalette),
			s("goto_definition", m.ShortcutGotoDefinition), s("next_modification", m.MenuNextModification),
			s("prev_modification", m.MenuPreviousModification), s("revert_hunk", m.CmdRevertHunk),
			s("jump_back", m.CmdJumpBack), s("jump_forward", m.CmdJumpForward),
		}},
		{m.ShortcutGroupTabs, slices.Concat([]shortcut{
			s("close_other_tabs", m.MenuCloseOtherTabs),
			s("next_view", m.ShortcutNextTab), s("prev_view", m.ShortcutPrevTab),
			s("next_view_in_stack", m.ShortcutNextTabInStack), s("prev_view_in_stack", m.ShortcutPrevTabInStack),
		}, numbered(8, selectTab, m.ShortcutSelectTab), []shortcut{s("select_last_tab", m.ShortcutSelectLastTab)})},
		{m.ShortcutGroupLayout, slices.Concat(layoutItems, []shortcut{
			s("new_pane", m.MenuNewGroup), s("close_pane", m.MenuCloseGroup),
			s("focus_next_group", m.ShortcutFocusNextGroup), s("focus_prev_group", m.ShortcutFocusPrevGroup),
			s("move_to_next_group", m.ShortcutMoveToNextGroup), s("move_to_prev_group", m.ShortcutMoveToPrevGroup),
		}, numbered(4, focusGroup, m.ShortcutFocusGroup), numbered(4, moveToGroup, m.ShortcutMoveToGroup))},
		{m.MenuProject, []shortcut{
			s("prompt_open_project", m.MenuOpenProject), s("prompt_select_workspace", m.MenuQuickSwitchProject),
			s("save_project_as", m.MenuSaveProjectAs),
			s("close_project", m.MenuCloseProject),
			s("refresh_folders", m.MenuRefreshFolders),
		}},
		{m.ShortcutGroupGit, []shortcut{
			s("git_create_branch", m.CmdCreateBranch), s("git_delete_branch", m.CmdDeleteBranch),
			s("git_rename_branch", m.CmdRenameBranch), s("git_uncommit", m.CmdUncommit),
			s("git_push", m.CmdPush), s("git_pull", m.CmdPull), s("git_fetch", m.CmdFetch),
			s("sublime_merge_file_history", m.MenuFileHistory),
			s("toggle_blame", m.ShortcutToggleBlame), s("toggle_inline_blame", m.ShortcutToggleInlineBlame),
			s("copy_permalink_to_line", m.MenuCopyPermalink), s("open_permalink_to_line", m.MenuOpenOnGitHub),
		}},
		{m.ShortcutGroupTerminal, []shortcut{
			s("toggle_terminal", m.ShortcutToggleTerminal), s("toggle_bottom_dock", m.ShortcutToggleBottomDock),
			s("new_terminal", m.ShortcutNewTerminal), s("close_terminal", m.ShortcutCloseTerminal),
			s("clear_terminal", m.ShortcutClearTerminal), s("toggle_terminal_zoom", m.ShortcutToggleTerminalZoom),
			s("next_terminal", m.ShortcutNextTerminal), s("prev_terminal", m.ShortcutPrevTerminal),
			s("find_in_terminal", m.ShortcutFindInTerminal),
		}},
	}
}()

func shortcutNamed(id string) (shortcut, shortcutGroup) {
	for _, g := range shortcutGroups {
		for _, s := range g.items {
			if s.id == id {
				return s, g
			}
		}
	}
	unnamed := func(locales.Messages) string { return id }
	return shortcut{id, unnamed}, shortcutGroup{title: unnamed}
}

type recording struct {
	id      string
	chord   bool
	pending appKey
	notice  string
	focused bool // the recorder took the focus: losing it ends the recording
	seen    bool
}

var (
	shortcutsIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="1.75" y="3.75" width="12.5" height="8.5" rx="1.75"/><path d="M4.5 6.5h.01M6.83 6.5h.01M9.17 6.5h.01M11.5 6.5h.01M5.25 9.5h5.5"/></svg>`))
	warningIcon   = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.25 14.25 13.25H1.75z"/><path d="M8 6.5v3M8 11.4h.01"/></svg>`))
	resetIcon     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.25 8a4.75 4.75 0 1 0 1.4-3.36"/><path d="M3.25 2.75v2.5h2.5"/></svg>`))
)

func (a *app) shortcutsBar() {
	c := ui.Current()
	p := &a.prefs
	p.ensure()
	ui.Watch(func() int {
		a.l.rev.Get()
		return len(a.conflictKeys())
	}, func(n, _ int) {
		if n == 0 && p.conflictsSig.Peek() {
			p.conflicts = false
			p.conflictsSig.Set(false)
		}
	})
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(12), style.Padding(4, 24, 12)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.SearchField(p.querySig).Label(locales.SettingsShortcutsSearch()).OnChange(func() {
				p.query = p.querySig.Peek()
				p.conflicts = false
				p.conflictsSig.Set(false)
			}).Style(style.Grow(1), style.MinWidth(0))
			ui.ButtonBase().Style(
				style.Padding(0, 10),
				style.NoShrink(true),
				style.Radius(6),
				colorFadeAnim,
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					ch := a.scheme.chrome()
					return style.Of(
						style.Height(max(28, c.Theme().FontSize+15)),
						style.Hover(style.Background(ch.hover)),
					)
				}),
				style.Opacity(func() float32 {
					a.l.rev.Get()
					if len(a.set.Keys) == 0 {
						return 0.45
					}
					return 1
				}),
			).Label(locales.SettingsShortcutsResetAll()).Disabled(func() bool {
				a.l.rev.Get()
				return len(a.set.Keys) == 0
			}).OnClick(a.confirmResetKeys).Children(func() {
				ui.Text(locales.SettingsShortcutsResetAll()).Style(style.TextColor(func() style.Color {
					a.l.rev.Get()
					return a.scheme.chrome().sub
				}))
			})
		})
		ui.Show(func() bool {
			a.l.rev.Get()
			return len(a.conflictKeys()) > 0
		}, func() {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Gap(8),
				style.Padding(7, 10, 7, 12),
				style.Radius(8),
				style.Align(style.Center),
				style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					return style.Background(a.scheme.danger().Alpha(0.08))
				}),
			).Children(func() {
				ui.Icon(warningIcon).Style(
					style.Width(14),
					style.Height(14),
					style.NoShrink(true),
					style.TextColor(func() style.Color {
						a.l.rev.Get()
						return a.scheme.danger()
					}),
				)
				ui.Text(func() string {
					a.l.rev.Get()
					return locales.SettingsShortcutsConflicts(len(a.conflictKeys()))
				}).Style(style.Grow(1), style.MinWidth(0))
				filterLabel := func() string {
					if p.conflictsSig.Get() {
						return locales.SettingsShortcutsShowAll()
					}
					return locales.SettingsShortcutsOnlyConflicts()
				}
				ui.ButtonBase().Style(
					style.Padding(0, 8),
					style.NoShrink(true),
					style.Radius(5),
					colorFadeAnim,
					style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						d := a.scheme.danger()
						small := a.uiFontSize(-1)
						return style.Of(
							style.Height(max(22, small+10)),
							style.Background(d.Alpha(0.14)),
							style.Hover(style.Background(d.Alpha(0.22))),
						)
					}),
				).KeepFocus().Label(filterLabel).OnClick(func() {
					next := !p.conflictsSig.Peek()
					p.conflicts = next
					p.conflictsSig.Set(next)
				}).Children(func() {
					ui.Text(filterLabel).Style(style.Dynamic(func() style.Attr {
						a.l.rev.Get()
						return style.Of(style.FontSize(a.uiFontSize(-1)), style.FontWeight(style.Medium), style.TextColor(a.scheme.danger()))
					}))
				})
			})
		})
	})
}

type cachedShortcut struct {
	id      string
	name    string
	nameLow string
	enLow   string
}

type cachedShortcutGroup struct {
	enTitle string
	title   string
	items   []cachedShortcut
}

var (
	shortcutCacheLocale string
	shortcutCacheGroups []cachedShortcutGroup
)

func cachedShortcuts(loc string) []cachedShortcutGroup {
	if shortcutCacheGroups != nil && shortcutCacheLocale == loc {
		return shortcutCacheGroups
	}
	tx, en := locales.In(loc), locales.In("en")
	groups := make([]cachedShortcutGroup, len(shortcutGroups))
	for i, g := range shortcutGroups {
		items := make([]cachedShortcut, len(g.items))
		for j, s := range g.items {
			name := s.name(tx)
			items[j] = cachedShortcut{
				id:      s.id,
				name:    name,
				nameLow: strings.ToLower(name),
				enLow:   strings.ToLower(s.name(en)),
			}
		}
		groups[i] = cachedShortcutGroup{
			enTitle: g.title(en),
			title:   g.title(tx),
			items:   items,
		}
	}
	shortcutCacheLocale = loc
	shortcutCacheGroups = groups
	return groups
}

type shortcutItemKind uint8

const (
	scItemHeading shortcutItemKind = iota
	scItemRow
	scItemEmpty
	scItemConflictHead
	scItemConflictFoot
)

type shortcutItemKey struct {
	kind shortcutItemKind
	id   string
}

type shortcutListItem struct {
	kind          shortcutItemKind
	keyID         string
	id            string
	name          string
	group         string
	allowRecord   bool
	conflictKey   appKey
	conflictCount int
}

func (a *app) shortcutsPage() {
	p := &a.prefs
	p.ensure()
	ui.Watch(func() [3]any {
		return [3]any{p.conflictsSig.Get(), p.querySig.Get(), a.l.rev.Get()}
	}, func(_, _ [3]any) {
		if id := p.rec.id; id != "" && !a.shortcutVisible(id) {
			a.stopRecording()
		}
	})
	recID := ui.NewMemo(func() string {
		p.recRev.Get()
		return p.rec.id
	})
	recSel := ui.NewSelector(recID)

	var cachedItems []shortcutListItem
	itemsMemo := ui.NewMemoFunc(func() []shortcutListItem {
		var next []shortcutListItem
		if p.conflictsSig.Get() {
			a.l.rev.Get()
			next = a.buildConflictItems()
		} else {
			next = a.buildShortcutItems(p.querySig.Get())
		}
		if slices.Equal(cachedItems, next) {
			return cachedItems
		}
		cachedItems = next
		return cachedItems
	}, slices.Equal)

	ui.List(itemsMemo, func(it shortcutListItem) shortcutItemKey {
		return shortcutItemKey{kind: it.kind, id: it.keyID}
	}, func(it shortcutListItem, lr ui.ListRow) {
		switch it.kind {
		case scItemHeading:
			ui.Column().Style(
				style.Width(style.Fill),
				style.Dynamic(func() style.Attr {
					top := float32(20)
					if lr.Index() == 0 {
						top = 0
					}
					return style.Padding(top, 0, 10, 0)
				}),
			).Children(func() {
				a.heading(it.name, nil)
			})
		case scItemConflictHead:
			ui.Row().Style(
				style.Width(style.Fill), style.Gap(8), style.Align(style.Center),
				style.Dynamic(func() style.Attr {
					top := float32(20)
					if lr.Index() == 0 {
						top = 0
					}
					return style.Padding(top, 0, 10, 0)
				}),
			).Children(func() {
				a.keyChip("", it.conflictKey, nil)
				ui.Text(locales.SettingsShortcutsCommands(it.conflictCount)).Style(style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
				}))
			})
		case scItemRow:
			a.shortcutRow(it, lr, itemsMemo, recSel)
		case scItemEmpty:
			ui.Text(locales.SettingsShortcutsNone()).Style(style.TextColor(func() style.Color {
				a.l.rev.Get()
				return a.scheme.chrome().muted
			}))
		case scItemConflictFoot:
			ui.Column().Style(style.Width(style.Fill), style.Padding(20, 0, 0, 0)).Children(func() {
				ui.Text(locales.SettingsShortcutsResolve()).Style(style.Dynamic(func() style.Attr {
					a.l.rev.Get()
					return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
				}))
			})
		}
	}).EstimatedRowHeight(36).MadeWhileShown(func(shortcutListItem) bool { return true }).
		RowStyle(style.Of(style.Padding(0), style.Radius(0))).
		Style(style.Width(style.Fill))
}

func (a *app) shortcutVisible(id string) bool {
	if a.prefs.conflictsSig.Peek() {
		km := a.l.keys
		for _, k := range a.conflictKeys() {
			if slices.Contains(km.users[k], id) {
				return true
			}
		}
		return false
	}
	q := strings.ToLower(strings.TrimSpace(a.prefs.querySig.Peek()))
	for _, g := range cachedShortcuts(i18n.Locale()) {
		for _, s := range g.items {
			if s.id == id {
				return q == "" || strings.Contains(s.nameLow, q) || strings.Contains(s.enLow, q)
			}
		}
	}
	return false
}

func (a *app) buildShortcutItems(query string) []shortcutListItem {
	groups := cachedShortcuts(i18n.Locale())
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]shortcutListItem, 0, 64)
	for _, g := range groups {
		addedHead := false
		for _, s := range g.items {
			if q == "" || strings.Contains(s.nameLow, q) || strings.Contains(s.enLow, q) {
				if !addedHead {
					out = append(out, shortcutListItem{
						kind:  scItemHeading,
						keyID: g.enTitle,
						name:  g.title,
					})
					addedHead = true
				}
				out = append(out, shortcutListItem{
					kind:        scItemRow,
					keyID:       s.id,
					id:          s.id,
					name:        s.name,
					allowRecord: true,
				})
			}
		}
	}
	if len(out) == 0 {
		out = append(out, shortcutListItem{kind: scItemEmpty, keyID: "empty"})
	}
	return out
}

func (a *app) buildConflictItems() []shortcutListItem {
	km := a.l.keys
	tx := locales.In(i18n.Locale())
	seen := map[string]bool{}
	keys := a.conflictKeys()
	out := make([]shortcutListItem, 0, len(keys)*3+1)
	for _, k := range keys {
		spec := k.spec()
		users := km.users[k]
		out = append(out, shortcutListItem{
			kind:          scItemConflictHead,
			keyID:         spec,
			conflictKey:   k,
			conflictCount: len(users),
		})
		for _, id := range users {
			s, g := shortcutNamed(id)
			// A command in two conflicts records in its first row.
			allow := !seen[id]
			seen[id] = true
			out = append(out, shortcutListItem{
				kind:        scItemRow,
				keyID:       spec + "\x00" + id,
				id:          id,
				name:        s.name(tx),
				group:       g.title(tx),
				allowRecord: allow,
			})
		}
	}
	out = append(out, shortcutListItem{kind: scItemConflictFoot, keyID: "resolve"})
	return out
}

func (a *app) conflictKeys() []appKey {
	km := a.l.keys
	var keys []appKey
	for _, g := range shortcutGroups {
		for _, s := range g.items {
			for _, k := range km.keys[s.id] {
				if k := k.seq(); km.conflicted(k) && !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
	}
	return keys
}

func (a *app) shortcutRow(it shortcutListItem, lr ui.ListRow, itemsMemo *ui.Memo[[]shortcutListItem], recSel *ui.Selector[string]) {
	id, name, group, allowRecord := it.id, it.name, it.group, it.allowRecord
	hovered := ui.NewSignal(false)
	isRecording := func() bool {
		if !allowRecord {
			return false
		}
		return recSel.Is(id)
	}
	isHovered := func() bool {
		return hovered.Get() && !isRecording()
	}
	isModified := func() bool {
		a.l.rev.Get()
		return a.l.keys.changed[id]
	}
	hasKeys := func() bool {
		a.l.rev.Get()
		return len(a.l.keys.keys[id]) > 0
	}

	row := ui.Column().OnHover(func(in bool) { hovered.Set(in) }).Style(
		style.Width(style.Fill),
		style.MinHeight(36),
		style.Padding(7, 10, 7, 14),
		style.Gap(8),
		style.Overflow(style.Clip),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			items := itemsMemo.Get()
			idx := lr.Index()
			first := idx <= 0 || idx >= len(items) || items[idx-1].kind != scItemRow
			last := idx < 0 || idx+1 >= len(items) || items[idx+1].kind != scItemRow
			ch := a.scheme.chrome()
			bg := ch.panel.Mix(ch.text, 0.035)
			switch {
			case isRecording():
				bg = bg.Mix(a.scheme.accent, 0.06)
			case hovered.Get():
				bg = ch.panel.Mix(ch.text, 0.075)
			}
			var rad style.Attr
			switch {
			case first && last:
				rad = style.Radius(8)
			case first:
				rad = style.Radius(8, 8, 0, 0)
			case last:
				rad = style.Radius(0, 0, 8, 8)
			default:
				rad = style.Radius(0)
			}
			if first {
				return style.Of(style.Background(bg), rad, style.BorderWidth(0))
			}
			return style.Of(style.Background(bg), rad, style.BorderWidth(1, 0, 0, 0), style.BorderColor(style.Palette.Text.Alpha(0.09)))
		}),
	)
	row.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(22), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(name).Style(style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
				if group != "" {
					ui.Text(group).Style(
						style.SingleLine(true), style.NoShrink(true),
						style.Dynamic(func() style.Attr {
							a.l.rev.Get()
							return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(a.scheme.chrome().muted))
						}),
					)
				}
			})
			ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Show(isModified, func() {
					ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(func() style.Color {
							a.l.rev.Get()
							return a.scheme.accent
						}))
						ui.Text(locales.SettingsShortcutModified()).Style(
							style.SingleLine(true),
							style.Dynamic(func() style.Attr {
								a.l.rev.Get()
								return style.Of(style.FontSize(a.uiFontSize(-2)), style.TextColor(a.scheme.accent))
							}),
						)
					})
				})
				ui.Row().Style(style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Show(hasKeys, func() {
						var prevKeys []appKey
						rowKeys := ui.NewMemoFunc(func() []appKey {
							a.l.rev.Get()
							ks := a.l.keys.keys[id]
							if !slices.Equal(prevKeys, ks) {
								prevKeys = slices.Clone(ks)
							}
							return prevKeys
						}, slices.Equal)
						ui.For(rowKeys, func(k appKey) string { return k.spec() }, func(k appKey) {
							a.keyChip(id, k, isHovered)
						})
					})
					ui.Show(isRecording, func() {
						a.recorder(id, name)
					})
					ui.Show(isHovered, func() {
						a.iconButton(plusIcon, locales.SettingsShortcutAdd(), func() { a.startRecording(id) })
						ui.Show(isModified, func() {
							a.iconButton(resetIcon, locales.SettingsShortcutReset(), func() { a.l.setKeys(id, nil) })
						})
					})
				})
			})
		})
		ui.Show(isRecording, func() {
			a.recordingDetail(id)
		})
	})
}

func (a *app) keyChip(id string, k appKey, removable func() bool) {
	isConflict := ui.NewMemo(func() bool {
		a.l.rev.Get()
		return a.l.keys.conflicted(k)
	})
	colors := func() (fg, bg style.Color, conflict bool) {
		a.l.rev.Get()
		ch := a.scheme.chrome()
		fg, bg = ch.sub, ch.text.Alpha(0.075)
		conflict = isConflict.Get()
		if conflict {
			d := a.scheme.danger()
			fg, bg = d, d.Alpha(0.10)
		}
		return
	}
	ui.Row().Key(k.spec()).Style(
		style.Gap(4),
		style.Radius(5),
		style.Align(style.Center),
		style.NoShrink(true),
		style.Dynamic(func() style.Attr {
			fg, bg, conflict := colors()
			small := a.uiFontSize(-1)
			end := float32(7)
			if removable != nil && removable() {
				end = 3
			}
			borderAttr := style.Of(style.BorderWidth(0), style.BorderColor(style.Transparent))
			if conflict {
				borderAttr = style.Of(style.BorderWidth(1), style.BorderColor(fg.Alpha(0.45)))
			}
			return style.Of(
				style.Height(max(22, small+10)),
				style.Background(bg),
				style.Padding(0, end, 0, 7),
				borderAttr,
			)
		}),
	).Children(func() {
		ui.Show(isConflict, func() {
			ui.Icon(warningIcon).Style(style.Width(11), style.Height(11), style.TextColor(func() style.Color {
				fg, _, _ := colors()
				return fg
			}))
		})
		ui.Text(k.String()).Style(
			style.SingleLine(true),
			style.Dynamic(func() style.Attr {
				fg, _, _ := colors()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fg))
			}),
		)
		if removable == nil {
			return
		}
		ui.Show(removable, func() {
			ui.ButtonBase().Style(
				style.Width(14),
				style.Height(14),
				style.Radius(3),
				style.Align(style.Center),
				style.Justify(style.Center),
				colorFadeAnim,
				style.Dynamic(func() style.Attr {
					fg, _, _ := colors()
					return style.Hover(style.Background(fg.Alpha(0.12)))
				}),
			).Label(locales.SettingsShortcutRemove(k.String())).OnClick(func() {
				a.l.setKeys(id, a.l.keys.without(id, k))
			}).Children(func() {
				ui.Icon(closeIcon).Style(style.Width(10), style.Height(10), style.TextColor(func() style.Color {
					fg, bg, _ := colors()
					return fg.Mix(bg, 0.3)
				}))
			})
		})
	})
}

func (a *app) recorder(id, name string) {
	r := &a.prefs.rec
	state := func() (text string, fg, line style.Color, conflict bool) {
		a.l.rev.Get()
		a.prefs.recRev.Get()
		ch := a.scheme.chrome()
		text, fg, line = locales.SettingsShortcutPress(), ch.muted, a.scheme.accent
		conflict = r.pending != appKey{}
		switch {
		case conflict:
			d := a.scheme.danger()
			text, fg, line = r.pending.String(), d, d
		case r.chord:
			text, fg = shortcutText(ui.Cmd, ui.KeyK)+" …", ch.text
		}
		return
	}
	field := ui.Row().Key("recorder").Style(
		style.MinWidth(112),
		style.Padding(0, 8),
		style.Gap(4),
		style.Radius(5),
		style.BorderWidth(1),
		style.Align(style.Center),
		style.Dynamic(func() style.Attr {
			_, _, line, _ := state()
			small := a.uiFontSize(-1)
			return style.Of(
				style.Height(max(22, small+10)),
				style.BorderColor(line),
				style.Background(a.scheme.chrome().panel),
				style.Shadow(style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 3, Color: line.Alpha(0.2)}),
			)
		}),
	).Focusable().FocusRing(false).AutoFocus().
		Label(locales.SettingsShortcutRecord(name)).
		OnKey(func(ev ui.KeyEvent) bool { return a.record(id, ev) }).
		OnFocus(func(in bool) {
			if in {
				r.focused = true
			} else if r.focused {
				a.stopRecording()
			}
		})
	field.Children(func() {
		ui.Show(func() bool {
			a.prefs.recRev.Get()
			return r.pending != appKey{}
		}, func() {
			ui.Icon(warningIcon).Style(
				style.Width(11),
				style.Height(11),
				style.TextColor(func() style.Color {
					_, fg, _, _ := state()
					return fg
				}),
			)
		})
		ui.Text(func() string {
			text, _, _, _ := state()
			return text
		}).Style(
			style.SingleLine(true),
			style.Dynamic(func() style.Attr {
				_, fg, _, _ := state()
				return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fg))
			}),
		)
	})
}

func (a *app) recordingDetail(id string) {
	ui.Dynamic(func() {
		a.l.rev.Get()
		a.prefs.recRev.Get()
		r := &a.prefs.rec
		muted := a.scheme.chrome().muted
		small := a.uiFontSize(-1)
		switch {
		case r.pending != appKey{}:
			a.conflictPanel(id)
		case r.notice != "":
			ui.Text(r.notice).Style(style.FontSize(small), style.TextColor(a.scheme.danger()))
		case r.chord:
			ui.Text(locales.SettingsShortcutChordHint()).Style(style.FontSize(small), style.TextColor(muted))
		default:
			ui.Text(locales.SettingsShortcutRecordHint(shortcutText(ui.Cmd, ui.KeyK))).Style(style.FontSize(small), style.TextColor(muted))
		}
	})
}

func (a *app) conflictPanel(id string) {
	ch := a.scheme.chrome()
	tx := locales.In(i18n.Locale())
	k := a.prefs.rec.pending
	others := a.l.keys.others(k, id)
	hint := locales.SettingsShortcutReplaceMany(k.String())
	if len(others) == 1 {
		s, _ := shortcutNamed(others[0])
		hint = locales.SettingsShortcutReplaceOne(k.String(), s.name(tx))
	}
	d := a.scheme.danger()
	small := a.uiFontSize(-1)
	ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10, 12), style.Radius(6), style.Background(d.Alpha(0.08))).Children(func() {
		ui.Text(locales.SettingsShortcutTaken(k.String())).Style(style.FontSize(small), style.FontWeight(style.Bold), style.TextColor(d))
		ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
			for _, o := range others {
				s, g := shortcutNamed(o)
				ui.Row().Key(o).Style(style.Width(style.Fill), style.Gap(12), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
					ui.Text(s.name(tx))
					ui.Text(g.title(tx)).Style(style.FontSize(small), style.TextColor(ch.muted))
				})
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text(hint).Style(style.FontSize(small), style.TextColor(ch.muted), style.Grow(1), style.MinWidth(0))
			a.smallButton(locales.ButtonCancel, false, a.stopRecording)
			a.smallButton(locales.SettingsShortcutKeepBoth, false, func() { a.addKey(id, k, nil) })
			a.smallButton(locales.SettingsShortcutReplace, true, func() { a.addKey(id, k, others) })
		})
	})
}

func (a *app) startRecording(id string) {
	a.prefs.rec = recording{id: id}
	a.l.pauseMenu(true)
	a.prefs.bumpRec()
}

func (a *app) stopRecording() {
	a.prefs.rec = recording{}
	a.l.pauseMenu(false)
	a.prefs.bumpRec()
}

// record takes ev, the recorder's key, for the command named id: all
// of the keys, which are the recorder's while it records.
func (a *app) record(id string, ev ui.KeyEvent) bool {
	r := &a.prefs.rec
	key := ev.Key
	if key == ui.KeyUnknown {
		key = ev.Physical
	}
	switch {
	case key == ui.KeyUnknown:
		return true
	case ev.Mods == 0 && key == ui.KeyEscape:
		a.stopRecording()
		return true
	case !r.chord && ev.Mods == ui.Cmd && key == ui.KeyK:
		r.chord, r.pending, r.notice = true, appKey{}, ""
		a.prefs.bumpRec()
		return true
	}
	k := appKey{mods: ev.Mods, key: key, chord: r.chord, id: id}
	r.chord, r.pending, r.notice = false, appKey{}, refusal(k)
	km := a.l.keys
	switch {
	case r.notice != "":
		a.prefs.bumpRec()
	case slices.Contains(km.keys[id], k):
		a.stopRecording()
	case len(km.others(k, id)) > 0:
		r.pending = k
		a.prefs.bumpRec()
	default:
		a.addKey(id, k, nil)
	}
	return true
}

// refusal says why k cannot be a key of a command, "" when it can: a
// key without Cmd, Ctrl or Alt would be typed, and others are the
// system's or the editor's.
func refusal(k appKey) string {
	switch {
	case k.chord:
		return ""
	case k.mods&(ui.Super|ui.Ctrl|ui.Alt) == 0 && (k.key < ui.KeyF1 || k.key > ui.KeyF12) && !(k.key == ui.KeyEscape && k.mods != 0):
		return locales.SettingsShortcutNeedsModifier()
	case reserved[k.seq()]:
		return locales.SettingsShortcutReserved(k.String())
	}
	return ""
}

func (a *app) addKey(id string, k appKey, from []string) {
	km := a.l.keys
	for _, o := range from {
		a.l.setKeys(o, km.without(o, k))
	}
	a.l.setKeys(id, append(slices.Clone(km.keys[id]), k))
	a.stopRecording()
}

func (a *app) confirmResetKeys() {
	go func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             a.win,
			Type:               mygo.MessageQuestion,
			Message:            locales.SettingsShortcutsResetAllConfirm(),
			Buttons:            []string{locales.SettingsShortcutsResetAll(), locales.ButtonCancel()},
			DestructiveButtons: []int{0},
			CancelButton:       1,
		})
		if err == nil && res.Button == 0 {
			a.win.Update(func() { a.l.resetKeys() })
		}
	}()
}

// smallButton is a button that leaves the keyboard where it is, with
// the key being recorded.
func (a *app) smallButton(label func() string, primary bool, click func()) {
	colors := func() (bg, fg, line style.Color) {
		ch := a.scheme.chrome()
		bg, fg, line = ch.panel, ch.text, ch.line
		if primary {
			bg, fg, line = a.scheme.accent, textOn(a.scheme.accent), a.scheme.accent
		}
		return
	}
	btn := ui.ButtonBase().Style(
		style.Padding(0, 10),
		style.NoShrink(true),
		style.Radius(6),
		style.BorderWidth(1),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			bg, fg, line := colors()
			small := a.uiFontSize(-1)
			return style.Of(
				style.Height(max(24, small+12)),
				style.BorderColor(line),
				style.Background(bg),
				style.Hover(style.Background(bg.Mix(fg, 0.08))),
			)
		}),
	).KeepFocus().Label(label).OnClick(click)
	btn.Children(func() {
		ui.Text(label).Style(style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			_, fg, _ := colors()
			return style.Of(style.FontSize(a.uiFontSize(-1)), style.TextColor(fg))
		}))
	})
}

func (a *app) iconButton(icon *ui.SVG, label string, click func()) {
	btn := ui.ButtonBase().Style(
		style.Width(22),
		style.Height(22),
		style.Radius(5),
		style.Align(style.Center),
		style.Justify(style.Center),
		colorFadeAnim,
		style.Dynamic(func() style.Attr {
			a.l.rev.Get()
			ch := a.scheme.chrome()
			return style.Hover(style.Background(ch.panel.Mix(ch.text, 0.08)))
		}),
	).Label(label).Tooltip(label).OnClick(click)
	btn.Children(func() {
		ui.Icon(icon).Style(
			style.Width(14),
			style.Height(14),
			style.TextColor(func() style.Color {
				a.l.rev.Get()
				return a.scheme.chrome().muted
			}),
		)
	})
}

func textOn(bg style.Color) style.Color {
	lin := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	// White and black have the same contrast with a color of this
	// relative luminance, as WCAG measures it.
	if 0.2126*lin(bg.R)+0.7152*lin(bg.G)+0.0722*lin(bg.B) < 0.179 {
		return style.RGB(255, 255, 255)
	}
	return black
}
