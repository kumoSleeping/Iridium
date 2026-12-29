package remote

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/connectscript"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

var errUnregister = fault.New(fault.UnregisterFailed, "the computer did not confirm startup removal; the connection was kept")

// UnregisterService asks only the session whose capabilities we checked.
// Managing a connection alone never grants permission to run a legacy command.
func (m *Machine) UnregisterService(ctx context.Context, mayRun bool) error {
	m.mu.Lock()
	c, hi := m.conn, m.hello
	m.mu.Unlock()
	if c == nil || hi == nil {
		return wire.ErrOffline
	}
	switch {
	case slices.Contains(hi.Caps, wire.CapUnregister):
		var ack struct {
			Unregistered bool `json:"unregistered"`
		}
		if err := c.Call(ctx, wire.CapUnregister, struct{}{}, &ack); err != nil || !ack.Unregistered {
			return errUnregister
		}
	case mayRun && hi.Program == "ir-script 1" && hi.ShellOn() && slices.Contains(hi.Caps, wire.CapRun) &&
		(hi.OS != "windows" || slices.Contains(hi.Caps, wire.CapRunPS)):
		shell, line := connectscript.LegacyUnregister(hi.OS)
		if line == "" || !m.legacyUnregister(ctx, c, shell, line) {
			return errUnregister
		}
	default:
		return fault.New(fault.UnregisterUnsupported, "update the Lite Bash connector on the computer and retry")
	}
	if current, _ := m.Conn(); current != c || ctx.Err() != nil {
		return errUnregister
	}
	return nil
}

func (m *Machine) legacyUnregister(ctx context.Context, c *wire.Conn, shell, line string) bool {
	r, err := m.runOn(ctx, c, shell, line, "", nil)
	if err != nil {
		return false
	}
	var out strings.Builder
	for {
		ev, err := r.Next(ctx)
		if err != nil || ev.Gone || (!ev.Err && out.Len()+len(ev.Data) > 256) {
			stop, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = r.Stop(stop)
			return false
		}
		if !ev.Err {
			out.WriteString(ev.Data)
		}
		if x := ev.Exit; x != nil {
			return x.Code != nil && *x.Code == 0 && x.Error == "" && x.Signal == nil && strings.TrimSpace(out.String()) == "unregistered"
		}
	}
}
