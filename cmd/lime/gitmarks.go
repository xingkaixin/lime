package main

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/style"
)

// gitMark is what git says of a file or folder. A folder takes the
// highest mark of what it holds, ignored files apart.
type gitMark uint8

const (
	gitClean gitMark = iota
	gitIgnored
	gitAdded // or untracked
	gitDeleted
	gitModified
	gitConflict
)

type gitMarks struct {
	folders []string // the folders read; nil reads them again as the side bar shows them
	bases   map[string]gitBase
	cache   map[string]gitBadge
	// One reading runs at a time; again reads once more after it, for
	// what changed meanwhile, as a Save All or many changes on disk ask
	// for one each.
	reading, again bool
}

type gitBadge struct {
	mark  gitMark
	label string
}

type gitBase struct {
	marks  map[string]gitMark
	badges map[string]byte
	prefix string // "" or ending in a slash
}

// readMarks reads what git says of the side bar's files again, while it
// shows them, keeping what shows until it is read.
func (a *app) readMarks() {
	g := &a.marks
	if a.side != filesPanel {
		g.folders = nil
		return
	}
	g.folders = slices.Clone(a.proj.folders)
	if g.reading {
		g.again = true
		return
	}
	g.reading = true
	folders := g.folders
	a.background(func() func() {
		bases := readGitBases(folders)
		return func() {
			g.bases, g.cache, g.reading = bases, nil, false
			if g.again {
				g.again = false
				a.readMarks()
			}
		}
	})
}

// readGitBases reads what git says of the files in folders: in the work
// tree each is in, and in the repositories in those that git status
// shows as one entry. It blocks, so call it off the main thread.
func readGitBases(folders []string) map[string]gitBase {
	type place struct{ dir, top, prefix string }
	places := make([]place, len(folders))
	var wg sync.WaitGroup
	for i, f := range folders {
		wg.Go(func() {
			// The prefix, not the top, places f in its work tree: git gives
			// the top with the links in its path resolved.
			out, err := runGit(f, "rev-parse", "--path-format=absolute", "--show-toplevel", "--show-prefix")
			top, prefix, ok := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
			if err == nil && ok {
				places[i] = place{f, top, nfcString(prefix)}
			}
		})
	}
	wg.Wait()
	level := slices.DeleteFunc(places, func(p place) bool { return p.top == "" })

	bases := map[string]gitBase{}
	read := map[string]treeStatus{}
	for len(level) > 0 {
		var tops []string
		for _, p := range level {
			if _, ok := read[p.top]; !ok && !slices.Contains(tops, p.top) {
				tops = append(tops, p.top)
			}
		}
		ss := make([]treeStatus, len(tops))
		for i, top := range tops {
			wg.Go(func() { ss[i] = readTreeStatus(top) })
		}
		wg.Wait()
		for i, top := range tops {
			read[top] = ss[i]
		}
		var next []place
		for _, p := range level {
			s := read[p.top]
			bases[p.dir] = gitBase{s.marks, s.badges, p.prefix}
			for _, r := range s.repos {
				if rest, ok := strings.CutPrefix(r, p.prefix); ok {
					sub := filepath.Join(p.dir, filepath.FromSlash(rest))
					next = append(next, place{sub, sub, ""})
				}
			}
		}
		level = next
	}
	return bases
}

type treeStatus struct {
	marks  map[string]gitMark
	badges map[string]byte
	repos  []string
}

// readTreeStatus reads git status of the work tree at top, with the
// folders it ignores as one entry each, as node_modules would be too
// many. It blocks, so call it off the main thread.
func readTreeStatus(top string) treeStatus {
	out, _ := runGit(top, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignored=matching")
	return parseTreeStatus(out)
}

func parseTreeStatus(out string) treeStatus {
	s := treeStatus{marks: map[string]gitMark{}, badges: map[string]byte{}}
	for len(out) > 0 {
		var line string
		if z := strings.IndexByte(out, '\x00'); z >= 0 {
			line, out = out[:z], out[z+1:]
		} else {
			line, out = out, ""
		}
		if len(line) < 3 {
			continue
		}
		var p string
		var m gitMark
		var b byte
		switch line[0] {
		case '!':
			// It marks no folder it is in.
			p = nfcString(strings.TrimSuffix(line[2:], "/"))
			s.marks[p] = max(s.marks[p], gitIgnored)
			continue
		case '?':
			p, m, b = nfcString(line[2:]), gitAdded, 'U'
			// With all untracked files listed, a folder is a repository.
			if strings.HasSuffix(p, "/") {
				p = p[:len(p)-1]
				s.repos = append(s.repos, p)
			}
		case 'u':
			p, m, b = nfcString(statusField(line, 10)), gitConflict, '!'
		case '1', '2':
			if len(line) < 9 {
				continue
			}
			n := 8
			if line[0] == '2' {
				n = 9
				// Skip past the original path entry that follows a rename/copy.
				if z := strings.IndexByte(out, '\x00'); z >= 0 {
					out = out[z+1:]
				} else {
					out = ""
				}
			}
			mx, my := changeMark(line[2]), changeMark(line[3])
			m = max(mx, my)
			if my >= mx && my != gitClean {
				b = statusKind(line[3])
			} else {
				b = statusKind(line[2])
			}
			p = nfcString(statusField(line, n))
			// A submodule, S, whose tracked files changed, M, or that has
			// untracked files, U.
			if line[5] == 'S' && (line[7] == 'M' || line[8] == 'U') {
				s.repos = append(s.repos, p)
			}
		default:
			continue
		}
		for {
			prev := s.marks[p]
			if m > prev {
				s.marks[p] = m
				s.badges[p] = b
			} else if m == prev && (s.badges[p] == 0 || (s.badges[p] == 'U' && b != 'U')) {
				s.badges[p] = b
			}
			if p == "" {
				break
			}
			if j := strings.LastIndexByte(p, '/'); j >= 0 {
				p = p[:j]
			} else {
				p = ""
			}
		}
	}
	return s
}

func changeMark(c byte) gitMark {
	switch statusKind(c) {
	case '.':
		return gitClean
	case 'A', 'R':
		return gitAdded
	case 'D':
		return gitDeleted
	}
	return gitModified
}

// mark is what git says of the file or folder at path. The top of a
// repository in another takes the mark the other gives it, as one
// entry; what it holds, the marks its own gives them. Paths compare in
// NFC, as git on macOS prints them, where the names read from a folder
// may be in NFD.
func (g *gitMarks) mark(path string) gitMark {
	return g.lookup(path).mark
}

func (g *gitMarks) lookup(path string) gitBadge {
	if len(g.bases) == 0 {
		return gitBadge{}
	}
	if m, ok := g.cache[path]; ok {
		return m
	}
	m := g.computeMark(path)
	if g.cache == nil {
		g.cache = make(map[string]gitBadge, 64)
	}
	g.cache[path] = m
	return m
}

func (g *gitMarks) computeMark(path string) gitBadge {
	for p := path; ; {
		dir := filepath.Dir(p)
		if dir == p {
			break
		}
		if b, ok := g.bases[dir]; ok {
			rel := path[len(dir):]
			for len(rel) > 0 && rel[0] == filepath.Separator {
				rel = rel[1:]
			}
			if filepath.Separator != '/' {
				rel = filepath.ToSlash(rel)
			}
			if b.prefix != "" {
				rel = b.prefix + rel
			}
			return b.mark(nfcString(rel))
		}
		p = dir
	}
	if b, ok := g.bases[path]; ok {
		return b.mark(strings.TrimSuffix(b.prefix, "/"))
	}
	return gitBadge{}
}

func (b gitBase) mark(p string) gitBadge {
	if m, ok := b.marks[p]; ok {
		if c := b.badges[p]; c != 0 {
			return gitBadge{m, string(c)}
		}
		return gitBadge{mark: m}
	}
	// What an ignored folder holds, which git status leaves out.
	for j := strings.LastIndexByte(p, '/'); j > 0; j = strings.LastIndexByte(p, '/') {
		if p = p[:j]; b.marks[p] == gitIgnored {
			return gitBadge{mark: gitIgnored}
		}
	}
	return gitBadge{}
}

type gitTintKey struct {
	scheme *scheme
	mark   gitMark
}

var gitTintCache = map[gitTintKey]style.Color{}

// gitTint is the color of the status letter beside a file or folder: the
// gutter's, taken toward black on a light scheme, or white on a dark
// one, until it reads as text on the side bar, as some schemes' are too
// pale to.
func (s *scheme) gitTint(m gitMark) style.Color {
	key := gitTintKey{s, m}
	if tint, ok := gitTintCache[key]; ok {
		return tint
	}
	tint := s.computeGitTint(m)
	gitTintCache[key] = tint
	return tint
}

func (s *scheme) computeGitTint(m gitMark) style.Color {
	th := s.editorTheme()
	c := th.Modified
	switch m {
	case gitAdded:
		c = th.Added
	case gitDeleted, gitConflict:
		c = th.Deleted
	}
	to, bg := black, s.chrome().bg
	if s.dark {
		to = style.RGB(255, 255, 255)
	}
	return ensureContrast(c, bg, to, 4.5)
}

func contrast(a, b style.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func luminance(c style.Color) float64 {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}
