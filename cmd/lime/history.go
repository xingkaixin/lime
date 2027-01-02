package main

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

const maxCommits = 300

type commit struct {
	hash, short, subject, author, email string
	when                                time.Time
}

// change is a file a commit or the work tree changes: added, modified,
// deleted or renamed (A, M, D, R), with its path before a rename; or in
// the work tree, untracked (?) or in conflict (U).
type change struct {
	status        byte
	path, oldPath string // relative to the work tree's top, with slashes
}

type history struct {
	root    string
	file    string // relative to root, with slashes; "" for all the commits
	github  bool   // a remote is on GitHub, which has its authors' avatars
	stale   bool
	commits []commit
	paths   []string // file's path in each commit, as renames left it
	gen     int      // counts the readings, for the last to win
	head    string
	loaded  bool
	cancel  context.CancelFunc
}

const logFormat = "%H%x1f%h%x1f%s%x1f%an%x1f%ae%x1f%at"

func parseCommit(rec string) (commit, bool) {
	f := strings.Split(rec, "\x1f")
	if len(f) != 6 {
		return commit{}, false
	}
	at, _ := strconv.ParseInt(f[5], 10, 64)
	return commit{f[0], f[1], f[2], f[3], f[4], time.Unix(at, 0)}, true
}

func readCommits(root string) []commit {
	return readCommitsCtx(context.Background(), root)
}

func readCommitsCtx(ctx context.Context, root string) []commit {
	out, _ := gitWithContext(ctx, root, "", "log", "-n"+strconv.Itoa(maxCommits), "--format="+logFormat+"%x1e")
	var cs []commit
	for _, rec := range strings.Split(out, "\x1e") {
		if cm, ok := parseCommit(strings.TrimSpace(rec)); ok {
			cs = append(cs, cm)
		}
	}
	return cs
}

func readFileCommits(root, file string) ([]commit, []string) {
	return readFileCommitsCtx(context.Background(), root, file)
}

func readFileCommitsCtx(ctx context.Context, root, file string) ([]commit, []string) {
	out, _ := gitWithContext(ctx, root, "", "--literal-pathspecs", "log", "--follow", "-n"+strconv.Itoa(maxCommits), "-z", "--name-only",
		"--format=%x1e"+logFormat, "--", file)
	var cs []commit
	var paths []string
	last := file
	for _, rec := range strings.Split(out, "\x1e") {
		head, names, _ := strings.Cut(rec, "\x00")
		cm, ok := parseCommit(head)
		if !ok {
			continue
		}
		// A merge lists no names: the path is the one after it.
		if p, _, _ := strings.Cut(strings.TrimPrefix(names, "\n"), "\x00"); p != "" {
			last = p
		}
		cs, paths = append(cs, cm), append(paths, last)
	}
	return cs, paths
}

func onGitHub(root string) bool {
	return onGitHubCtx(context.Background(), root)
}

// readHeadOID resolves HEAD's commit OID without spawning git when .git/HEAD
// points to a loose ref, falling back to git rev-parse for packed refs,
// linked worktrees, reftable repos, or JS.
func readHeadOID(ctx context.Context, root string) string {
	if runtime.GOOS != "js" {
		if data, err := os.ReadFile(filepath.Join(root, ".git", "HEAD")); err == nil {
			s := strings.TrimSpace(string(data))
			if isHash(s) {
				return s
			}
			if ref, ok := strings.CutPrefix(s, "ref: "); ok && ref != "" {
				rel := filepath.FromSlash(ref)
				if !strings.Contains(ref, "..") && filepath.IsLocal(rel) {
					if rdata, err := os.ReadFile(filepath.Join(root, ".git", rel)); err == nil {
						if oid := strings.TrimSpace(string(rdata)); isHash(oid) {
							return oid
						}
					}
				}
			}
		}
	}
	out, err := gitWithContext(ctx, root, "", "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func commitChanges(root, hash string) []change {
	out, _ := runGit(root, "diff-tree", "-r", "-z", "-M", "--name-status", "--root", "--no-commit-id", "--diff-merges=first-parent", hash)
	return parseCommitChanges(out)
}

func parseCommitChanges(out string) []change {
	var cs []change
	f := strings.Split(out, "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		if f[i] == "" {
			break
		}
		ch := change{status: f[i][0], path: f[i+1]}
		if ch.status == 'R' || ch.status == 'C' {
			if i+2 >= len(f) {
				break
			}
			ch.status, ch.oldPath, ch.path = 'R', f[i+1], f[i+2]
			i++
		}
		cs = append(cs, ch)
	}
	return cs
}

// readHistory reads the history again, keeping what shows until it is
// read, as the side bar shows it or git changes it.
func (a *app) readHistory() {
	if a.hist.cancel != nil {
		a.hist.cancel()
		a.hist.cancel = nil
	}
	root := a.git.root
	if root != a.hist.root {
		a.hist = history{root: root, gen: a.hist.gen}
	}
	if root == "" {
		return
	}
	a.hist.stale = false
	a.hist.gen++
	gen, file := a.hist.gen, a.hist.file
	cachedOK := a.hist.loaded && a.hist.root == root && a.hist.file == file
	cachedHead := a.hist.head
	ctx, cancel := context.WithCancel(context.Background())
	a.hist.cancel = cancel
	a.background(func() func() {
		defer cancel()
		head := readHeadOID(ctx, root)
		if ctx.Err() != nil {
			return func() {}
		}
		gh := onGitHubCtx(ctx, root)
		if ctx.Err() != nil {
			return func() {}
		}
		if cachedOK && head == cachedHead {
			return func() {
				if a.hist.gen == gen {
					a.hist.cancel = nil
					a.hist.github = gh
				}
			}
		}
		var cs []commit
		var paths []string
		if file != "" {
			cs, paths = readFileCommitsCtx(ctx, root, file)
		} else {
			cs = readCommitsCtx(ctx, root)
		}
		if ctx.Err() != nil {
			return func() {}
		}
		return func() {
			if a.hist.gen == gen {
				a.hist.cancel = nil
				a.hist.commits, a.hist.paths, a.hist.github = cs, paths, gh
				a.hist.head, a.hist.loaded = head, true
			}
		}
	})
}

// tracked reports whether File History can show the file at p: git has
// it in the project's repository, as far as the window knows. A text
// tab's gutter has its file's text in git.
func (a *app) tracked(p string) bool {
	if a.git.root == "" || p == "" || !within(p, a.git.root) && !within(p, a.git.dir) {
		return false
	}
	d := a.docAt(p)
	return d == nil || d.kind != textDoc || d.base != "" || d.saved.Len() > largeFile
}

// fileHistory shows the commits of the file at p in the git panel's
// History, as Sublime Merge's File History does.
func (a *app) fileHistory(p string) {
	root := a.git.root
	a.background(func() func() {
		// git keeps a link's target path, as the project's folder has it.
		real := p
		if r, err := filepath.EvalSymlinks(p); err == nil {
			real = r
		}
		rel, err := filepath.Rel(root, real)
		return func() {
			if err != nil || root != a.git.root || !filepath.IsLocal(rel) {
				return
			}
			if a.hist.cancel != nil {
				a.hist.cancel()
				a.hist.cancel = nil
			}
			if a.hist.root != root {
				a.hist = history{root: root, gen: a.hist.gen}
			}
			a.hist.file, a.hist.commits, a.hist.paths, a.hist.head, a.hist.loaded = filepath.ToSlash(rel), nil, nil, "", false
			a.setGitTab(historyTab)
			if a.side != gitPanel {
				a.showPanel(gitPanel)
			} else {
				a.readHistory()
			}
		}
	})
}

func ago(t, now time.Time) string {
	const day = 24 * time.Hour
	switch d := now.Sub(t); {
	case d < time.Minute:
		return locales.TimeJustNow()
	case d < time.Hour:
		return locales.TimeMinutesAgo(int(d / time.Minute))
	case d < day:
		return locales.TimeHoursAgo(int(d / time.Hour))
	case d < 7*day:
		return locales.TimeDaysAgo(int(d / day))
	case d < 30*day:
		return locales.TimeWeeksAgo(int(d / (7 * day)))
	case d < 365*day:
		return locales.TimeMonthsAgo(int(d / (30 * day)))
	default:
		return locales.TimeYearsAgo(int(d / (365 * day)))
	}
}

func (a *app) historyView() {
	c := ui.Current()
	h := &a.hist
	ui.Show(func() bool {
		a.sideRev.Get()
		return h.file != ""
	}, func() {
		a.fileHistoryBar()
	})
	now := time.Now()
	list := ui.List(func() []commit {
		a.sideRev.Get()
		return slices.Clone(h.commits)
	}, func(cm commit) string {
		return cm.hash
	}, func(cm commit, r ui.ListRow) {
		at := ""
		if idx := r.Index(); idx >= 0 && idx < len(h.paths) {
			at = h.paths[idx]
		}
		a.historyRow(cm, at, ago(cm.when, now))
	})
	list.Style(
		s.Grow(1), s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			return s.Padding(2, c.Theme().Space(1.5))
		}),
	).Dividers(s.Rule{Width: 1, Color: s.Palette.Text.Alpha(0.07)}).Label(locales.GitHistory())
}

func (a *app) fileHistoryBar() {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			th := c.Theme()
			return s.Of(
				s.Height(max(28, th.FontSize+15)),
				s.Padding(0, th.Space(1), 0, th.Space(3)),
				s.Gap(th.Space(1.5)),
			)
		}),
	).Children(func() {
		ui.Dynamic(func() {
			a.l.rev.Get()
			a.sideRev.Get()
			c.Theme()
			name := path.Base(a.hist.file)
			ic := a.fileIcon(name)
			ic.view(treeIcon, ic.tint(a.shell().muted))
		})
		ui.Text(func() string {
			a.sideRev.Get()
			return path.Base(a.hist.file)
		}).Style(
			s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true), s.MaxWidth(200),
			s.Dynamic(func() s.Attr {
				a.l.rev.Get()
				c.Theme()
				return s.Of(s.FontSize(a.uiFontSize(-1)), s.TextColor(a.shell().text))
			}),
		)
		ui.Show(func() bool {
			a.sideRev.Get()
			return path.Dir(a.hist.file) != "."
		}, func() {
			ui.Text(func() string {
				a.sideRev.Get()
				return path.Dir(a.hist.file)
			}).Style(
				s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(a.shell().muted))
				}),
			)
		})
		ui.Box().Style(s.Grow(1))
		a.barButton(closeIcon, locales.HistoryAllCommits(), func() bool { return false }, func() {
			a.hist.file, a.hist.commits, a.hist.paths, a.hist.head, a.hist.loaded = "", nil, nil, "", false
			a.touchSide()
			a.readHistory()
		})
	})
}

func (a *app) historyRow(cm commit, at, when string) {
	c := ui.Current()
	isSelected := func() bool {
		a.tabsRev.Get()
		d := a.current()
		return d != nil && d.commit != nil && d.commit.hash == cm.hash
	}
	subColor := func() s.Color {
		a.l.rev.Get()
		c.Theme()
		ch := a.shell()
		if isSelected() {
			return ch.ink.Alpha(0.8)
		}
		return ch.muted
	}
	row := ui.Column().Style(
		s.Width(s.Fill),
		colorFadeAnim,
		s.Dynamic(func() s.Attr {
			a.l.rev.Get()
			th := c.Theme()
			ch := a.shell()
			bg, hover := s.Transparent, ch.hover
			if isSelected() {
				bg, hover = ch.picked, ch.pickedHover
			}
			return s.Of(
				s.Padding(th.Space(1.75), th.Space(2)),
				s.Gap(th.Space(1)),
				s.Radius(6),
				s.Background(bg),
				s.Hover(s.Background(hover)),
			)
		}),
	).Label(cm.subject).Selected(isSelected).OnClick(func() { a.showCommit(cm).at = at })
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Baseline)).Children(func() {
			ui.Text(cm.subject).Style(
				s.FontWeight(s.Medium), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0),
				s.TextColor(func() s.Color {
					a.l.rev.Get()
					c.Theme()
					ch := a.shell()
					if isSelected() {
						return ch.ink
					}
					return ch.text
				}),
			)
			ui.Text(when).Style(
				s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(subColor()))
				}),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Align(s.Center),
				s.Gap(func() float32 {
					a.l.rev.Get()
					return c.Theme().Space(1.5)
				}),
			).Children(func() {
				a.avatar(cm.email, 15)
				ui.Text(cm.author).Style(
					s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
					s.Dynamic(func() s.Attr {
						a.l.rev.Get()
						c.Theme()
						return s.Of(s.FontSize(a.uiFontSize(-2)), s.TextColor(subColor()))
					}),
				)
			})
			ui.Text(cm.short).Style(
				s.SingleLine(true), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					a.l.rev.Get()
					c.Theme()
					return s.Of(s.Font(a.codeFont()), s.FontSize(a.uiFontSize(-2.5)), s.TextColor(subColor()))
				}),
			)
		})
	})
}
