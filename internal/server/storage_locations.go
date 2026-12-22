package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
	"github.com/kumoSleeping/iridium/internal/session"
)

type storageLocations struct {
	session.StorageLocations
	DefaultScratch string `json:"defaultScratch"`
	DefaultCache   string `json:"defaultCache"`
}

func (s *Server) storageLocations() storageLocations {
	loc := storageLocations{StorageLocations: s.m.StorageLocations(), DefaultCache: s.cfg.StatePath()}
	if home, err := s.hostHome(); err == nil {
		loc.DefaultScratch = filepath.Join(home, api.ScratchDir)
	}
	if loc.Scratch == "" {
		loc.Scratch = loc.DefaultScratch
	}
	if loc.Cache == "" {
		loc.Cache = loc.DefaultCache
	}
	return loc
}

// Keep custom thumbnail caches separate from other nodes and user-owned files.
func (s *Server) cacheChild(root string) string {
	return filepath.Join(root, "iridium-thumbs-"+s.self)
}

func (s *Server) thumbsDir() string {
	root := s.m.StorageLocations().Cache
	if root == "" {
		return filepath.Join(s.cfg.StatePath(), "thumbs")
	}
	dir := s.cacheChild(root)
	// The directory could have been replaced by a symlink after configuration.
	if resolved, err := s.files.CheckPath(dir); err != nil || resolved != dir {
		return ""
	}
	return dir
}

func (s *Server) storagePath(raw, def string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("expected an absolute directory")
	}
	if filepath.Clean(p) == def {
		return "", nil
	}
	resolved, err := s.files.CheckPath(p)
	if err != nil {
		return "", err
	}
	if pathsafe.Within(resolved, s.cfg.StatePath()) || filepath.Dir(resolved) == resolved {
		return "", fmt.Errorf("choose a directory outside server state and below the volume root")
	}
	return resolved, nil
}

func (s *Server) writableDir(dir string) error {
	if dir == "" {
		return nil
	}
	if p, err := s.files.CheckPath(dir); err != nil || p != dir {
		return fmt.Errorf("unsafe directory %q", dir)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".iridium-write-*")
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return os.Remove(f.Name())
}

// Called under space.mu. Any outstanding cleanup preview belongs to the previous locations.
func (s *Server) saveLocations(w http.ResponseWriter, req spaceRequest) {
	if req.Scratch == nil || req.Cache == nil || req.GoCache == nil {
		refuse(w, fault.BadRequest, "scratch, cache and goCache required")
		return
	}
	old := s.storageLocations()
	var next session.StorageLocations
	var err error
	if next.Scratch, err = s.storagePath(*req.Scratch, old.DefaultScratch); err != nil {
		refuse(w, fault.BadRequest, "scratch: "+err.Error())
		return
	}
	if next.Cache, err = s.storagePath(*req.Cache, old.DefaultCache); err != nil {
		refuse(w, fault.BadRequest, "cache: "+err.Error())
		return
	}
	if next.GoCache, err = s.storagePath(*req.GoCache, ""); err != nil {
		refuse(w, fault.BadRequest, "goCache: "+err.Error())
		return
	}
	dirs := []string{next.Scratch}
	if next.Cache != "" {
		dirs = append(dirs, s.cacheChild(next.Cache))
	}
	if next.GoCache != "" {
		for _, sub := range []string{"build", "modules", "tmp"} {
			dirs = append(dirs, filepath.Join(next.GoCache, sub))
		}
	}
	for _, dir := range dirs {
		if err := s.writableDir(dir); err != nil {
			refuse(w, fault.BadRequest, err.Error())
			return
		}
	}
	if err := s.m.SetStorageLocations(next); err != nil {
		refuse(w, fault.Internal, err.Error())
		return
	}
	s.space.state = spaceReport{}
	reply(w, 200, spaceReport{Locations: s.storageLocations()})
}
