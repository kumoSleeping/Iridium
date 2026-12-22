package server

import (
	"fmt"

	"os"
	"path/filepath"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"

	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// moveOwn moves the sessions that were their own channel to channels of their own (docs/route.md "升级",
// store.MoveOwn), then removes the channels made for the agents that had been added to
// a channel (store.DropGreeted): an upgrade step after the sessions are loaded (AfterLoad). The
// report is kept as text in the state folder (iridium.own.txt) and a line of the log says what
// was moved. A move that failed left the database as it was: the daemon starts all the same, and
// tries again at its next start. Each of the two keeps its own mark besides, done once.
func moveOwn(cfg config.Config, m *session.Manager, logf func(string, ...any)) error {
	d := store.OwnDefaults{Everyone: channel.Everyone, PersonRow: channel.PersonRow, AgentOn: ownAgentOn}
	rep, err := m.Store().MoveOwn(d, session.NewChannelID, func(id string) store.OwnInfo {
		title, cwd, machine := m.Told(id)
		return store.OwnInfo{Name: title, Cwd: cwd, Machine: machine}
	})
	if rep != nil {
		text := rep.Text()
		if err != nil {
			text += "not moved: " + err.Error() + "\n"
		}
		if werr := os.WriteFile(filepath.Join(cfg.StatePath(), "iridium.own.txt"), []byte(text), 0o600); werr != nil {
			logf("server: the report of the sessions' move: %v", werr)
		}
		if err == nil {
			moved, copied := 0, 0
			for _, x := range rep.Moved {
				moved, copied = moved+x.Moved, copied+x.Copied
			}
			logf("server: %d sessions that were their own channel moved to channels: %d messages moved, %d copied, %d checks failed, %d ms (the copy before: %s)", len(rep.Moved), moved, copied, len(rep.Failed), rep.Ms, rep.Backup)
		}
	}
	if err != nil {
		return fmt.Errorf("the sessions that were their own channel were not moved, the database is as it was: %w (the report: iridium.own.txt)", err)
	}
	n, err := m.Store().DropGreeted()
	if err != nil {
		return fmt.Errorf("removing the channels made for agents added to a channel: %w", err)
	}
	if n > 0 {
		logf("server: %d channels made for agents added to a channel removed (the copy before: iridium.db.greeted.bak)", n)
	}
	return nil
}

// ownAgentOn is what wakes an agent moved to a channel of its own with nothing kept of it: the
// words of the person who made the channel (as makerOn), none where no person did.
func ownAgentOn(creator string) string {
	if ident.KindOf(creator) != ident.Person {
		return "[]"
	}
	return channel.EncodeTriggers([]api.Trigger{{Message: &api.MessageTrigger{From: []string{creator}}}})
}
