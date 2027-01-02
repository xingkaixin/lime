package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"lime/locales"
)

type gitEnvKey struct{}

var (
	remoteTimeout       = 60 * time.Second
	remoteLowSpeedLimit = 1024
	remoteLowSpeedTime  = 15
	remoteSSHTimeout    = 15
	reportRemoteError   = func(title, body string) { go mygo.Dialog.Error(title, body) }
)

type remoteOp struct {
	root     string
	cancel   context.CancelFunc
	canceled atomic.Bool
}

var (
	remoteOpsMu sync.Mutex
	remoteOps   = map[*app]*remoteOp{}
)

func (a *app) cancelRemote() {
	remoteOpsMu.Lock()
	op := remoteOps[a]
	delete(remoteOps, a)
	remoteOpsMu.Unlock()
	if op != nil {
		op.canceled.Store(true)
		if op.cancel != nil {
			op.cancel()
		}
	}
}

func (a *app) cancelRemoteIfMoved(newDir string) {
	remoteOpsMu.Lock()
	op := remoteOps[a]
	if op == nil || (newDir != "" && (op.root == newDir || within(newDir, op.root))) {
		remoteOpsMu.Unlock()
		return
	}
	delete(remoteOps, a)
	remoteOpsMu.Unlock()
	op.canceled.Store(true)
	if op.cancel != nil {
		op.cancel()
	}
}

func (a *app) push()  { a.remoteRun(locales.StatusPushing(), "push") }
func (a *app) pull()  { a.remoteRun(locales.StatusPulling(), "pull") }
func (a *app) fetch() { a.remoteRun(locales.StatusFetching(), "fetch") }

func remoteTransportArgs() []string {
	return []string{
		"-c", "http.lowSpeedLimit=" + strconv.Itoa(remoteLowSpeedLimit),
		"-c", "http.lowSpeedTime=" + strconv.Itoa(remoteLowSpeedTime),
	}
}

func readGitConfigMap(ctx context.Context, dir string) map[string]string {
	out, err := gitWithContext(ctx, dir, "", "config", "--list", "--null")
	if err != nil {
		return nil
	}
	cfg := map[string]string{}
	for rec := range strings.SplitSeq(out, "\x00") {
		if rec == "" {
			continue
		}
		k, v, ok := strings.Cut(rec, "\n")
		if !ok {
			cfg[k] = "true"
		} else {
			cfg[k] = v
		}
	}
	return cfg
}

func withRemoteSSH(ctx context.Context, cfg map[string]string) context.Context {
	if runtime.GOOS == "js" {
		return ctx
	}
	if os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "" {
		return ctx
	}
	if cfg != nil && strings.TrimSpace(cfg["core.sshcommand"]) != "" {
		return ctx
	}
	cmd := fmt.Sprintf("ssh -o ConnectTimeout=%d -o ServerAliveInterval=%d -o ServerAliveCountMax=3", remoteSSHTimeout, remoteSSHTimeout)
	return context.WithValue(ctx, gitEnvKey{}, []string{"GIT_SSH_COMMAND=" + cmd})
}

// runRemotePull splits git pull into an unlocked network fetch followed by a
// repoLock-guarded local merge/rebase so stalled networks never block local
// staging or commits.
func runRemotePull(ctx context.Context, dir string, cfg map[string]string) error {
	branchOut, err := gitWithContext(ctx, dir, "", "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(branchOut)
	if err != nil || branch == "" {
		// Detached HEAD: git pull returns its standard error without modifying
		// the index or worktree.
		_, err = gitWithContext(ctx, dir, "", append(remoteTransportArgs(), "pull")...)
		return err
	}
	remote := strings.TrimSpace(cfg["branch."+branch+".remote"])
	mergeRef := strings.TrimSpace(cfg["branch."+branch+".merge"])
	if remote == "" || mergeRef == "" {
		// No tracking upstream configured: let git pull return its standard
		// tracking message without holding repoLock.
		_, err = gitWithContext(ctx, dir, "", append(remoteTransportArgs(), "pull")...)
		return err
	}

	// Phase 1 (unlocked): run all network I/O without holding repoLock(dir).
	if remote != "." {
		fetchArgs := append(remoteTransportArgs(), "fetch", remote)
		if _, err := gitWithContext(ctx, dir, "", fetchArgs...); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	target := "@{upstream}"
	if _, err := gitWithContext(ctx, dir, "", "rev-parse", "--verify", "-q", target); err != nil {
		if remote == "." {
			target = mergeRef
		} else {
			fetchArgs := append(remoteTransportArgs(), "fetch", remote, mergeRef)
			if _, err := gitWithContext(ctx, dir, "", fetchArgs...); err != nil {
				return err
			}
			target = "FETCH_HEAD"
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	rebaseVal := strings.TrimSpace(cfg["branch."+branch+".rebase"])
	if rebaseVal == "" {
		rebaseVal = strings.TrimSpace(cfg["pull.rebase"])
	}
	ffVal := strings.TrimSpace(cfg["pull.ff"])
	var integrateArgs []string
	switch strings.ToLower(rebaseVal) {
	case "true", "preserve", "interactive":
		integrateArgs = []string{"rebase", target}
	case "merges":
		integrateArgs = []string{"rebase", "--rebase-merges", target}
	default:
		switch strings.ToLower(ffVal) {
		case "only":
			integrateArgs = []string{"merge", "--ff-only", target}
		case "false":
			integrateArgs = []string{"merge", "--no-ff", target}
		default:
			integrateArgs = []string{"merge", target}
		}
	}

	// Phase 2 (locked): guard only the fast local merge/rebase with repoLock(dir).
	mu := repoLock(dir)
	mu.Lock()
	defer mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err = gitWithContext(ctx, dir, "", integrateArgs...)
	return err
}

func (a *app) remoteRun(status, command string) {
	if a.remote != "" {
		return
	}
	dir := a.git.root
	if dir == "" {
		return
	}
	a.cancelRemote()
	a.remote = status
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	op := &remoteOp{root: dir, cancel: cancel}
	remoteOpsMu.Lock()
	remoteOps[a] = op
	remoteOpsMu.Unlock()
	a.background(func() func() {
		defer cancel()
		cfg := readGitConfigMap(ctx, dir)
		runCtx := withRemoteSSH(ctx, cfg)
		var err error
		if ctx.Err() != nil {
			err = ctx.Err()
		} else {
			switch command {
			case "pull":
				err = runRemotePull(runCtx, dir, cfg)
			case "push":
				args := append(remoteTransportArgs(), "-c", "push.autoSetupRemote=true", "push")
				_, err = gitWithContext(runCtx, dir, "", args...)
			default:
				args := append(remoteTransportArgs(), command)
				_, err = gitWithContext(runCtx, dir, "", args...)
			}
		}
		return func() {
			remoteOpsMu.Lock()
			if remoteOps[a] == op {
				delete(remoteOps, a)
			}
			remoteOpsMu.Unlock()
			if op.canceled.Load() || a.git.root != dir {
				return
			}
			a.remote = ""
			if err != nil {
				reportRemoteError(locales.DialogGitFailed("git "+command), err.Error())
				a.readGit()
				return
			}
			if command == "pull" {
				a.refreshFolders()
				for _, w := range a.l.wins {
					w.reloadChanged()
				}
			}
			a.readGit()
		}
	})
}

// syncButton counts the commits the branch is ahead of its upstream and
// behind it, as one button to keep room for the branch's name: a click
// pulls those behind first, as Zed's git panel does, or pushes.
func (a *app) syncButton() {
	counts := func() string {
		a.sideRev.Get()
		var parts []string
		if a.git.ahead > 0 {
			parts = append(parts, "↑"+strconv.Itoa(a.git.ahead))
		}
		if a.git.behind > 0 {
			parts = append(parts, "↓"+strconv.Itoa(a.git.behind))
		}
		return strings.Join(parts, " ")
	}
	ui.Show(func() bool {
		a.sideRev.Get()
		return a.git.behind > 0
	}, func() {
		a.gitButton(nil, counts, locales.CmdPull(), a.pull).Style(s.NoShrink(true))
	}, func() {
		ui.Show(func() bool {
			a.sideRev.Get()
			return a.git.ahead > 0
		}, func() {
			a.gitButton(nil, counts, locales.CmdPush(), a.push).Style(s.NoShrink(true))
		})
	})
}
