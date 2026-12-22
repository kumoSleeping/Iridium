package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/pathsafe"
)

const worktreeMinAge = 3 * 24 * time.Hour

type parsedWorktree struct {
	path     string
	branch   string
	locked   bool
	bare     bool
	prunable bool
}

func scanMergedWorktrees(parent context.Context, seeds, activeCwds []string) ([]Entry, map[string]string) {
	if len(seeds) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	protected := normalizeProtectedPaths(activeCwds)
	seenRepo := map[string]bool{}
	seenWT := map[string]bool{}
	var entries []Entry
	mainRepos := map[string]string{}

	for _, seed := range seeds {
		if ctx.Err() != nil {
			break
		}
		seed = strings.TrimSpace(seed)
		if seed == "" || !filepath.IsAbs(seed) {
			continue
		}
		st, err := os.Stat(seed)
		if err != nil || !st.IsDir() {
			continue
		}
		wts, err := listGitWorktrees(ctx, seed)
		if err != nil || len(wts) <= 1 {
			continue
		}
		mainPath := filepath.Clean(wts[0].path)
		realMain := evalOrClean(mainPath)
		if seenRepo[realMain] {
			continue
		}
		seenRepo[realMain] = true

		// Index 0 is always the main working tree; never queue it.
		for _, wt := range wts[1:] {
			if ctx.Err() != nil {
				break
			}
			if wt.bare || wt.locked || wt.prunable || wt.path == "" || !filepath.IsAbs(wt.path) {
				continue
			}
			if wt.branch == "refs/heads/main" || wt.branch == "refs/heads/master" {
				continue
			}
			wtClean := filepath.Clean(wt.path)
			realWT := evalOrClean(wtClean)
			if realWT == realMain || seenWT[realWT] {
				continue
			}
			seenWT[realWT] = true
			if isProtectedWorktree(wtClean, realWT, protected) {
				continue
			}
			info, err := os.Lstat(wtClean)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !ownedByCurrentUser(info) {
				continue
			}
			// Linked worktrees always have a regular .git file pointing to <main>/.git/worktrees/<name>.
			gitFile, err := os.Lstat(filepath.Join(wtClean, ".git"))
			if err != nil || !gitFile.Mode().IsRegular() {
				continue
			}
			if time.Since(worktreeLastTouch(wtClean, info, gitFile)) < worktreeMinAge {
				continue
			}
			if !verifyCleanMergedWorktree(ctx, wtClean) {
				continue
			}
			entry, err := InspectUnder(ctx, filepath.Dir(wtClean), wtClean, true)
			if err != nil {
				continue
			}
			entries = append(entries, entry)
			mainRepos[entry.Path] = mainPath
		}
	}
	return entries, mainRepos
}

func worktreeLastTouch(wtPath string, dirInfo, gitFileInfo os.FileInfo) time.Time {
	latest := dirInfo.ModTime()
	if gitFileInfo.ModTime().After(latest) {
		latest = gitFileInfo.ModTime()
	}
	raw, err := os.ReadFile(filepath.Join(wtPath, ".git"))
	if err != nil {
		return latest
	}
	line := strings.TrimSpace(string(raw))
	gitDir, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return latest
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wtPath, gitDir)
	}
	for _, meta := range []string{"HEAD", "index", "ORIG_HEAD"} {
		if st, err := os.Lstat(filepath.Join(gitDir, meta)); err == nil && st.ModTime().After(latest) {
			latest = st.ModTime()
		}
	}
	return latest
}

func verifyCleanMergedWorktree(ctx context.Context, wtPath string) bool {
	gitFile, err := os.Lstat(filepath.Join(wtPath, ".git"))
	if err != nil || !gitFile.Mode().IsRegular() {
		return false
	}
	statusOut, err := runGitReadOnly(ctx, wtPath, "status", "--porcelain", "--untracked-files=all")
	if err != nil || len(bytes.TrimSpace(statusOut)) != 0 {
		return false
	}
	stashOut, err := runGitReadOnly(ctx, wtPath, "stash", "list")
	if err != nil || len(bytes.TrimSpace(stashOut)) != 0 {
		return false
	}
	if _, err := runGitReadOnly(ctx, wtPath, "merge-base", "--is-ancestor", "HEAD", "origin/main"); err != nil {
		return false
	}
	return true
}

func listGitWorktrees(ctx context.Context, dir string) ([]parsedWorktree, error) {
	out, err := runGitReadOnly(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []parsedWorktree
	var cur *parsedWorktree
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			if cur != nil {
				list = append(list, *cur)
				cur = nil
			}
			continue
		}
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			if cur != nil {
				list = append(list, *cur)
			}
			cur = &parsedWorktree{path: strings.TrimSpace(p)}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "branch "):
			cur.branch = strings.TrimSpace(strings.TrimPrefix(line, "branch "))
		case line == "bare":
			cur.bare = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.prunable = true
		}
	}
	if cur != nil {
		list = append(list, *cur)
	}
	return list, nil
}

func runGitReadOnly(parent context.Context, dir string, args ...string) ([]byte, error) {
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("git check failed")
	}
	return out, nil
}

func pruneWorktreeMeta(parent context.Context, mainRepo string) {
	if mainRepo == "" {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", mainRepo, "worktree", "prune")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	_ = cmd.Run()
}

func evalOrClean(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil && filepath.IsAbs(real) {
		return real
	}
	return clean
}

func normalizeProtectedPaths(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" || !filepath.IsAbs(p) || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if wd, err := os.Getwd(); err == nil {
		add(filepath.Clean(wd))
		add(evalOrClean(wd))
	}
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" || !filepath.IsAbs(raw) {
			continue
		}
		add(filepath.Clean(raw))
		add(evalOrClean(raw))
	}
	return out
}

func isProtectedWorktree(wtClean, realWT string, protected []string) bool {
	for _, p := range protected {
		if pathsafe.Within(p, wtClean) || pathsafe.Within(wtClean, p) || pathsafe.Within(p, realWT) || pathsafe.Within(realWT, p) {
			return true
		}
	}
	return false
}
