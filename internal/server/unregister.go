package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

// A script's per-server startup entry must be gone before revocation drops the
// only connection that can confirm it. Full Iridium and plugin executors share
// their runtime with other connections and must not uninstall it.
func (s *Server) unregisterComputer(ctx context.Context, c caller, id string) error {
	var m *remote.Machine
	if s.Remote != nil {
		m = s.Remote.Find(id)
	}
	if m != nil {
		if hi, online := m.Hello(); online {
			if hi.NoService || !strings.HasPrefix(hi.Program, "ir-script ") {
				return nil
			}
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			err := m.UnregisterService(ctx, s.usesComputer(c, id) == nil)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
	if s.st == nil {
		return wire.ErrOffline
	}
	rows, err := s.st.Machines()
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Terminal == id {
			var prev keptComputer
			if err := json.Unmarshal(row.Info, &prev); err != nil {
				return err
			}
			if !prev.NoService && strings.HasPrefix(prev.Program, "ir-script ") {
				return wire.ErrOffline
			}
			break
		}
	}
	return nil
}
