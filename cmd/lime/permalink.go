package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"lime/locales"
)

// Permalinks link to lines of a file on GitHub, at the commit HEAD names,
// as Zed's Copy Permalink to Line and Open Permalink to Line do.

var errNoGitHub = errors.New("no remote on GitHub")

// linkable reports whether d's file has a permalink: a file git has. The
// website's git has no remotes.
func (d *doc) linkable() bool {
	return runtime.GOOS != "js" && d.plain() && d.path != "" && d.base != ""
}

func currentLinkable(a *app) bool {
	d := a.current()
	return d != nil && d.linkable()
}

func (a *app) permalink(d *doc, open bool) {
	if d == nil || !d.linkable() {
		return
	}
	from, to := selectedLines(d.st)
	path, dirty := d.path, d.dirty()
	a.background(func() func() {
		link, pushed, same, err := readPermalink(path, from, to)
		return func() {
			switch {
			case errors.Is(err, errNoGitHub):
				a.notifyError(locales.StatusNoGitHub())
				return
			case err != nil:
				msg, _, _ := strings.Cut(err.Error(), "\n")
				a.notifyError(msg)
				return
			}
			if open {
				mygo.Shell.OpenExternal(link)
			} else {
				mygo.Clipboard.WriteText(link)
			}
			switch {
			case dirty || !same:
				a.notify(locales.StatusPermalinkChanged())
			case !pushed:
				a.notify(locales.StatusNotPushed())
			case !open:
				a.notify(locales.StatusPermalinkCopied())
			}
		}
	})
}

func (a *app) permalinkMenu(m *ui.Menu, d *doc) {
	m.Item(locales.MenuCopyPermalink()).Disabled(!d.linkable()).OnClick(func() {
		a.permalink(d, false)
	})
	m.Item(locales.MenuOpenOnGitHub()).Disabled(!d.linkable()).OnClick(func() {
		a.permalink(d, true)
	})
}

// selectedLines is the first and last line of st's selection, or its
// caret's line: a selection that ends at the start of a line leaves it out.
func selectedLines(st *editor.State) (int, int) {
	sel := st.Selection()
	start, end := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	t := st.Buffer.Snapshot()
	from, to := t.LineOf(start), t.LineOf(end)
	if to > from && t.LineStart(to) == end {
		to--
	}
	return from, to
}

// rendered are the extensions of the files GitHub renders, whose lines have
// anchors in its plain view alone.
var rendered = map[string]bool{
	".md": true, ".markdown": true, ".mdown": true, ".mkdn": true, ".rst": true, ".adoc": true, ".asciidoc": true,
	".org": true, ".textile": true, ".rdoc": true, ".pod": true, ".creole": true, ".mediawiki": true, ".wiki": true,
	".ipynb": true, ".csv": true, ".tsv": true,
}

// readPermalink reads the link on GitHub to lines from to to of the file at
// path, at HEAD's commit; whether a branch of the remote has the commit,
// without which the link opens nothing; and whether the file is the same
// as at HEAD, without which its lines may be others. It blocks, so call it
// off the main thread.
func readPermalink(path string, from, to int) (link string, pushed, same bool, err error) {
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	dir := filepath.Dir(real)
	var web, remote, out string
	var revErr error
	var wg sync.WaitGroup
	wg.Go(func() { web, remote = githubRepo(dir) })
	wg.Go(func() { out, revErr = runGit(dir, "rev-parse", "--show-prefix", "HEAD") })
	wg.Wait()
	if web == "" {
		return "", false, false, errNoGitHub
	}
	if revErr != nil {
		return "", false, false, revErr
	}
	prefix, head, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	var segs []string
	for _, s := range strings.Split(prefix+filepath.Base(real), "/") {
		segs = append(segs, url.PathEscape(s))
	}
	link = web + "/blob/" + head + "/" + strings.Join(segs, "/")
	if rendered[strings.ToLower(filepath.Ext(real))] {
		link += "?plain=1"
	}
	link += "#L" + strconv.Itoa(from+1)
	if to > from {
		link += "-L" + strconv.Itoa(to+1)
	}
	var diffErr error
	wg.Go(func() {
		_, diffErr = runGit(dir, "--literal-pathspecs", "diff", "--quiet", "HEAD", "--", filepath.Base(real))
	})
	wg.Go(func() {
		pushed = commitPushedToRemote(dir, head, remote)
	})
	wg.Wait()
	return link, pushed, diffErr == nil, nil
}

func commitPushedToRemote(dir, head, remote string) bool {
	// O(1) fast path when HEAD is already contained in its tracking upstream on remote.
	var up string
	var upErr, ancErr error
	var wg sync.WaitGroup
	wg.Go(func() { up, upErr = runGit(dir, "rev-parse", "--symbolic-full-name", "@{upstream}") })
	wg.Go(func() { _, ancErr = runGit(dir, "merge-base", "--is-ancestor", head, "@{upstream}") })
	wg.Wait()
	if upErr == nil && ancErr == nil && strings.HasPrefix(strings.TrimSpace(up), "refs/remotes/"+remote+"/") {
		return true
	}
	// Stop at the first matching remote branch instead of enumerating all refs.
	refs, _ := runGit(dir, "for-each-ref", "--count=1", "--contains="+head, "--format=%(refname)", "refs/remotes/"+remote+"/")
	return strings.TrimSpace(refs) != ""
}

type gitConfigKey struct {
	mod  time.Time
	size int64
}

type githubRepoEntry struct {
	stamp     gitConfigKey
	web       string
	remote    string
	hasGitHub bool
}

var (
	githubRepoMu    sync.Mutex
	githubRepoCache = map[string]githubRepoEntry{}
)

func findGitConfigStamp(dir string) (root string, stamp gitConfigKey, ok bool) {
	if runtime.GOOS == "js" || dir == "" {
		return "", gitConfigKey{}, false
	}
	cur := filepath.Clean(dir)
	for {
		cfg := filepath.Join(cur, ".git", "config")
		if fi, err := os.Stat(cfg); err == nil && !fi.IsDir() {
			return cur, gitConfigKey{mod: fi.ModTime(), size: fi.Size()}, true
		}
		if fi, err := os.Stat(filepath.Join(cur, ".git")); err == nil && !fi.IsDir() {
			// Linked worktree (.git file); skip config cache.
			return "", gitConfigKey{}, false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", gitConfigKey{}, false
		}
		cur = parent
	}
}

func githubRepoInfoCtx(ctx context.Context, dir string) (web, remote string, hasGitHub bool) {
	root, stamp, cacheable := findGitConfigStamp(dir)
	if cacheable {
		githubRepoMu.Lock()
		entry, ok := githubRepoCache[root]
		githubRepoMu.Unlock()
		if ok && entry.stamp == stamp {
			return entry.web, entry.remote, entry.hasGitHub
		}
	}
	out, err := gitWithContext(ctx, dir, "", "remote", "-v")
	if err != nil {
		return "", "", false
	}
	hasGitHub = strings.Contains(out, "github.com")
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		w, ok := githubWeb(f[1])
		if !ok {
			continue
		}
		if f[0] == "origin" {
			web, remote = w, f[0]
			break
		}
		if web == "" {
			web, remote = w, f[0]
		}
	}
	if cacheable {
		githubRepoMu.Lock()
		githubRepoCache[root] = githubRepoEntry{
			stamp:     stamp,
			web:       web,
			remote:    remote,
			hasGitHub: hasGitHub,
		}
		githubRepoMu.Unlock()
	}
	return web, remote, hasGitHub
}

// githubRepo reads the web address on GitHub of the repository of dir, and
// the name of its remote there: origin, or else the first on GitHub; ""
// for none. It blocks, so call it off the main thread.
func githubRepo(dir string) (web, remote string) {
	web, remote, _ = githubRepoInfoCtx(context.Background(), dir)
	return web, remote
}

func githubRepoCtx(ctx context.Context, dir string) (web, remote string) {
	web, remote, _ = githubRepoInfoCtx(ctx, dir)
	return web, remote
}

func onGitHubCtx(ctx context.Context, root string) bool {
	_, _, has := githubRepoInfoCtx(ctx, root)
	return has
}

func githubWeb(remote string) (string, bool) {
	var host, p string
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		host, p = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(remote, ":"); ok && !strings.Contains(at, "/") {
		host, p = at[strings.LastIndex(at, "@")+1:], rest
	}
	if !strings.EqualFold(host, "github.com") {
		return "", false
	}
	owner, repo, ok := strings.Cut(strings.TrimSuffix(strings.Trim(p, "/"), ".git"), "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", false
	}
	return "https://github.com/" + owner + "/" + repo, true
}
