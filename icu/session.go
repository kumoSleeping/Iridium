package icu

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxRetainedFrames = 20

// DefaultSessionDir returns the cache directory for a named session.
func DefaultSessionDir(baseDir, session string) (string, error) {
	if session == "" {
		session = "default"
	}
	// Keep session names safe as single directory segments.
	session = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, session)
	if baseDir == "" {
		if env := os.Getenv("IR_CU_DIR"); env != "" {
			baseDir = env
		} else {
			cacheDir, err := os.UserCacheDir()
			if err != nil {
				cacheDir = os.TempDir()
			}
			baseDir = filepath.Join(cacheDir, "ir-cu")
		}
	}
	dir := filepath.Join(baseDir, session)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func statePath(dir string) string {
	return filepath.Join(dir, "state.json")
}

// LoadState reads the last persisted FrameState from dir, or returns nil if none exists.
func LoadState(dir string) (*FrameState, error) {
	data, err := os.ReadFile(statePath(dir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st FrameState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("corrupt state.json: %w", err)
	}
	return &st, nil
}

// SaveState writes st atomically to dir/state.json.
func SaveState(dir string, st *FrameState) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := statePath(dir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, statePath(dir))
}

func framePaths(dir string, seq int, ext string) (rawPath, markedPath, latestRaw, latestMarked string) {
	prefix := fmt.Sprintf("%04d", seq)
	rawPath = filepath.Join(dir, prefix+"-raw."+ext)
	markedPath = filepath.Join(dir, prefix+"-marked."+ext)
	latestRaw = filepath.Join(dir, "latest-raw."+ext)
	latestMarked = filepath.Join(dir, "latest-marked."+ext)
	return
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// pruneOldFrames keeps at most maxRetainedFrames numbered raw/marked pairs in dir.
func pruneOldFrames(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	// A marked image is always saved. The raw image is optional.
	var seqs []int
	frames := make(map[int][]string)
	for _, e := range entries {
		prefix, suffix, ok := strings.Cut(e.Name(), "-")
		if !ok || len(prefix) < 4 || (!strings.HasPrefix(suffix, "marked.") && !strings.HasPrefix(suffix, "raw.")) {
			continue
		}
		n, err := strconv.Atoi(prefix)
		if err != nil || n < 1 || !e.Type().IsRegular() {
			continue
		}
		if _, seen := frames[n]; !seen {
			seqs = append(seqs, n)
		}
		frames[n] = append(frames[n], e.Name())
	}
	if len(seqs) <= maxRetainedFrames {
		return
	}
	slices.Sort(seqs)
	for _, n := range seqs[:len(seqs)-maxRetainedFrames] {
		for _, name := range frames[n] {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
