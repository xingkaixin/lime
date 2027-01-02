package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/editor"
)

// The gutter marks a tab's changes as Sublime Text's mini_diff does:
// against the file's text in git, in the index or at HEAD as
// git_diff_target says, or against the text on disk for a file git does
// not track.

func (s *settings) diffRev() string {
	if s.GitDiffTarget == "head" {
		return "HEAD"
	}
	return ""
}

func (a *app) readBases(docs ...*doc) {
	var ds []*doc
	var paths []string
	var gens []int
	var bases []string
	var encs []*fileEncoding
	for _, d := range docs {
		d.baseGen++
		if d.path != "" && d.saved.Len() <= largeFile {
			ds = append(ds, d)
			paths = append(paths, d.path)
			gens = append(gens, d.baseGen)
			bases = append(bases, d.base)
			encs = append(encs, d.encoding())
		}
	}
	if len(ds) == 0 {
		return
	}
	rev := a.set.diffRev()
	type decodedBase struct {
		id          string
		text        string
		head        string
		headChecked bool
		unchanged   bool
		decodeOK    bool
	}
	a.background(func() func() {
		objs, unchanged, heads, headChecked := gitTextsWithHead(paths, rev, bases)
		res := make([]decodedBase, len(ds))
		for i, o := range objs {
			if unchanged[i] {
				res[i] = decodedBase{id: o.id, head: heads[i], headChecked: headChecked[i], unchanged: true}
				continue
			}
			if o.id == "" {
				res[i] = decodedBase{head: heads[i], headChecked: headChecked[i]}
				continue
			}
			text, ok := encs[i].decode(o.text)
			if !ok {
				res[i] = decodedBase{id: o.id, head: heads[i], headChecked: headChecked[i], decodeOK: false}
				continue
			}
			text, _ = splitLines(text)
			res[i] = decodedBase{id: o.id, text: text, head: heads[i], headChecked: headChecked[i], decodeOK: true}
		}
		return func() {
			for i, d := range ds {
				r := res[i]
				if d.path != paths[i] || d.baseGen != gens[i] {
					continue
				}
				changed := !r.unchanged && r.id != d.base
				if changed {
					switch {
					case r.id == "":
						d.diffDisk()
					case !r.decodeOK:
						// Text the file's encoding can't read back would mark
						// lines that may not have changed.
						d.diffDisk()
					default:
						d.setDiffBase(r.id, r.text)
					}
				}
				if d.blame != nil {
					headMoved := r.headChecked && d.blame.headChecked && r.head != d.blame.head
					if changed || headMoved {
						d.blame.stale = true
						bump(d.rev)
					}
				}
			}
		}
	})
}

func catObjectIDs(dir string, specs []string) []string {
	ids := make([]string, len(specs))
	if len(specs) == 0 {
		return ids
	}
	var in strings.Builder
	for _, s := range specs {
		in.WriteString(s)
		in.WriteByte('\n')
	}
	out, err := gitWith(dir, in.String(), "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return ids
	}
	for i := range specs {
		nl := strings.IndexByte(out, '\n')
		var line string
		if nl >= 0 {
			line, out = out[:nl], out[nl+1:]
		} else {
			line, out = out, ""
		}
		if line == "" || strings.HasSuffix(line, " missing") || strings.IndexByte(line, ' ') >= 0 {
			continue
		}
		ids[i] = strings.Clone(line)
	}
	return ids
}

type gitFolder struct{ dir, prefix string }

var gitDirName = filepath.Base

// A .git file also starts a new worktree, with a separate index. Keep
// the result only for this refresh so a new nested repo is picked up.
func gitBatchDir(dir string, folders map[string]gitFolder) gitFolder {
	if f, ok := folders[dir]; ok {
		return f
	}
	var f gitFolder
	name := gitDirName(dir)
	// Keep line breaks out of batch input. On macOS only -C lets Git
	// apply core.precomposeUnicode to decomposed directory names.
	if strings.ContainsAny(name, "\r\n") || runtime.GOOS == "darwin" && nfcString(name) != name {
		f.dir = dir
	} else if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		f.dir = dir
	} else if parent := filepath.Dir(dir); os.IsNotExist(err) && parent != dir {
		f = gitBatchDir(parent, folders)
		if f.dir != "" {
			f.prefix += name + "/"
		}
	}
	folders[dir] = f
	return f
}

// gitTexts reads the files at paths as rev has them, batching by worktree
// so git reads each index once. It blocks, so call it off the main thread.
func gitTexts(paths []string, rev string, knownBases []string) ([]object, []bool) {
	objs, unchanged, _, _ := gitTextsWithHead(paths, rev, knownBases)
	return objs, unchanged
}

func gitTextsWithHead(paths []string, rev string, knownBases []string) ([]object, []bool, []string, []bool) {
	objs := make([]object, len(paths))
	unchanged := make([]bool, len(paths))
	heads := make([]string, len(paths))
	headChecked := make([]bool, len(paths))
	type req struct {
		idx  int
		spec string
	}
	byDir := map[string][]req{}
	folders := map[string]gitFolder{}
	for i, p := range paths {
		// git keeps a link's target path, not the text the tab shows.
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			p = r
		}
		dir, name := filepath.Dir(p), filepath.Base(p)
		if err == nil && len(paths) > 1 && runtime.GOOS != "js" {
			if f := gitBatchDir(dir, folders); f.dir != "" {
				dir, name = f.dir, f.prefix+name
			}
		}
		spec := rev + ":./" + name
		if runtime.GOOS != "js" && strings.ContainsAny(name, "\r\n") {
			// A line break would split the batch and shift later tabs' replies.
			id, err := runGit(dir, "rev-parse", "--verify", spec)
			if err != nil {
				continue
			}
			spec = strings.TrimSpace(id)
		}
		byDir[dir] = append(byDir[dir], req{idx: i, spec: spec})
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for dir, reqs := range byDir {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			specs := make([]string, len(reqs))
			hasKnown := false
			for k, r := range reqs {
				specs[k] = r.spec
				if len(knownBases) > r.idx && knownBases[r.idx] != "" {
					hasKnown = true
				}
			}
			// Check OIDs first on native platforms so saving a tracked file does not
			// re-read and discard its entire unchanged git blob. Also batch HEAD in
			// the same cat-file call so commits/amends still invalidate blame.
			if hasKnown && runtime.GOOS != "js" {
				batchSpecs := make([]string, len(specs)+1)
				batchSpecs[0] = "HEAD"
				copy(batchSpecs[1:], specs)
				ids := catObjectIDs(dir, batchSpecs)
				headID := ids[0]
				fileIDs := ids[1:]
				var fetchReqs []req
				var fetchSpecs []string
				for k, r := range reqs {
					heads[r.idx] = headID
					headChecked[r.idx] = true
					id := fileIDs[k]
					if id == "" {
						continue
					}
					if len(knownBases) > r.idx && knownBases[r.idx] == id {
						objs[r.idx] = object{id: id}
						unchanged[r.idx] = true
						continue
					}
					fetchReqs = append(fetchReqs, r)
					fetchSpecs = append(fetchSpecs, id)
				}
				if len(fetchSpecs) > 0 {
					for k, o := range catObjects(dir, fetchSpecs) {
						objs[fetchReqs[k].idx] = o
					}
				}
				return
			}
			for k, o := range catObjects(dir, specs) {
				objs[reqs[k].idx] = o
			}
		})
	}
	wg.Wait()
	return objs, unchanged, heads, headChecked
}

func (d *doc) diffDisk() {
	text := ""
	if d.saved.Len() <= largeFile {
		text = d.saved.String()
	}
	d.setDiffBase("", text)
}

func (d *doc) setDiffBase(id, text string) {
	d.base = id
	switch {
	case d.saved.Len() > largeFile || len(text) > largeFile:
		d.st.DiffBase = nil
	case d.st.DiffBase == nil:
		d.st.DiffBase = editor.NewBuffer(text)
	default:
		d.st.DiffBase.Reset(text)
	}
}
