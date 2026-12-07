package server

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/folder"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
	"github.com/kumoSleeping/iridium/internal/session"
)

// Folders and files as a caller writes them (plan "ir"): ir api passes them on as given, the
// server makes them whole. A place is <app>:<path> at that app's computer, host:<path> here;
// without a prefix, the computer the caller's own session runs at (here, if none). There, ~ and
// ~/x are the home; ".", "" and a relative path go from the caller's session's folder, when it
// runs at that computer. No folder at all ("") and no session of the caller's there: that
// computer's scratch folder (scratchAt; kumo, 2026-12-03). host: (place.HostNames) and this node's
// own name are here, whatever computer the caller's session runs at.

// errWhole: a relative folder with no session of the caller's at that computer to go from.
func errWhole(p string) error {
	return fmt.Errorf("%w: %q: a whole path (or ~/…); no session of yours there to go from", session.ErrBadRequest, p)
}

// base is the caller's own session's computer ("" here) and folder; ok false: none.
func (s *Server) base(c caller) (machine, cwd string, ok bool) {
	if c.session == "" {
		return "", "", false
	}
	st, err := s.ss.State(c.session)
	if err != nil {
		return "", "", false
	}
	return st.Computer, st.Cwd, true
}

// where makes req's folder whole: req.Computer the app's ID ("" here), req.Cwd a whole path
// there; req.Node this one's ("" only: another's agent joins a channel, addAgent).
func (s *Server) where(ctx context.Context, c caller, req *api.NewSession) error {
	if req.Node != "" {
		node, err := s.nodeRef(req.Node)
		if err != nil {
			return err
		}
		if node != "" {
			return fmt.Errorf("%w: %s's agents join a channel here (POST internal/channels/{id}/members {node, agent}); a session is started here, or there", session.ErrBadRequest, s.nodeName(node))
		}
		req.Node = ""
	}
	dir, machine := req.Cwd, cmp.Or(req.Computer, req.Machine) // Machine: deprecated, before 0.3
	req.Machine = ""
	// In a workspace, no folder given: the workspace's (docs/workspaces.md; Satori's
	// channel.create guild_id).
	if dir == "" && machine == "" && req.Workspace != 0 && s.st != nil {
		w, err := s.st.Workspace(req.Workspace)
		if err != nil {
			return fmt.Errorf("%w: workspace %d: %w", session.ErrBadRequest, req.Workspace, err)
		}
		at := place.FromKey(w.Path)
		dir, machine = at.Path, at.App
	}
	host := machine != "" && s.isSelf(machine)
	if host {
		machine = ""
	}
	bm, bcwd, hasBase := s.base(c)
	if machine == "" {
		if name, path, ok := place.Split(dir); ok {
			dir = path
			if !s.isSelf(name) {
				machine = name
			}
		} else if hasBase && !host {
			machine = bm // no prefix: the caller's computer
		}
	}
	if machine != "" {
		id, err := s.computerRef(machine)
		if err != nil {
			return err
		}
		machine = id
	}
	// An agent is driven by the Iridium of its own computer alone (kumo, 2026-12-04): none is
	// started at another one from here.
	if machine != "" && (req.Agent != "" || req.Role != "") {
		return fmt.Errorf("%w: agents run on this Iridium's own computer, not at %s: its own Iridium offers them here by a server connection (docs/link.md)", session.ErrBadRequest, machine)
	}
	own := hasBase && bm == machine
	if machine != "" && !own {
		if err := s.usesComputer(c, machine); err != nil {
			return err
		}
	}
	if machine == "" && dir == "" && !own {
		p, err := s.scratchAt(ctx, "")
		req.Computer, req.Cwd = "", p
		return err
	}
	if machine == "" {
		p, err := s.hostPath(c, dir)
		if err != nil {
			return err
		}
		req.Computer, req.Cwd = "", p
		return nil
	}
	m := s.computerOf(machine)
	if m == nil { // never seen: its folder as given, for the checks after to judge
		req.Computer, req.Cwd = machine, dir
		return nil
	}
	switch {
	case (dir == "." || dir == "") && own:
		dir = bcwd
	case dir == "":
		p, err := s.scratchAt(ctx, machine)
		if err != nil {
			return err
		}
		dir = p
	case dir == "." || dir == "~":
		dir = m.Home
	case strings.HasPrefix(dir, "~/") || (m.Sep == `\` && strings.HasPrefix(dir, `~\`)):
		dir = remote.Join(m.Sep, m.Home, dir[2:])
	case remote.IsAbs(m.Sep, dir):
	case own:
		dir = remote.Join(m.Sep, bcwd, dir)
	default:
		return errWhole(dir)
	}
	req.Computer, req.Cwd = machine, dir
	return nil
}

// hostPath is p as a whole path here (host:p too): ~ the home, a relative path from the caller's
// session's folder when that runs here.
func (s *Server) hostPath(c caller, p string) (string, error) {
	return s.pathAt(c, folder.Host(s.files), p)
}

// scratchAt is the scratch folder of computer machine ("" here): Iridium in its home (~/Iridium,
// %USERPROFILE%\Iridium), where an agent started with no folder chosen works (kumo, 2026-12-03);
// made if it is not there (here mkdir, there its executor's fs.mkdir). Listed in 其他, as any
// folder no workspace holds. Nothing in it is ever cleaned away.
func (s *Server) scratchAt(ctx context.Context, machine string) (string, error) {
	if machine == "" {
		home, err := s.hostHome()
		if err != nil {
			return "", err
		}
		p := filepath.Join(home, api.ScratchDir)
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", fmt.Errorf("the scratch folder %s: %w", p, err)
		}
		return p, nil
	}
	m := s.computerOf(machine)
	if m == nil || m.Home == "" {
		return "", fmt.Errorf("%w: cwd: a folder at %s", session.ErrBadRequest, machine)
	}
	p := remote.Join(cmp.Or(m.Sep, "/"), m.Home, api.ScratchDir)
	var mc *remote.Machine
	if s.Remote != nil {
		mc = s.Remote.Find(machine)
	}
	if mc == nil {
		return p, nil // not connected: starting it there says so
	}
	if _, ok := mc.Hello(); !ok {
		return p, nil
	}
	if err := mc.Mkdir(ctx, p); err != nil && !wire.IsCode(err, wire.CodeExists) {
		return "", fmt.Errorf("the scratch folder %s at %s: %w", p, machine, err)
	}
	return p, nil
}

// hostHome is the home folder here: Home if set (tests), else the user's.
func (s *Server) hostHome() (string, error) {
	if s.Home != "" {
		return s.Home, nil
	}
	return os.UserHomeDir()
}
