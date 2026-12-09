package server

import (
	"context"
	"runtime"
	"time"
)

// loadLoop writes the daemon's load to the log: the database's connections in use, the open
// files and the goroutines, every five minutes, and at once (ten seconds apart at the least)
// whenever a query has had to wait for a connection, so a pile-up is seen as it begins.
func (s *Server) loadLoop(ctx context.Context) {
	const every, look = 5 * time.Minute, 10 * time.Second
	t := time.NewTicker(look)
	defer t.Stop()
	var waits int64
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c := s.st.Conns()
			if c.Waits == waits && now.Sub(last) < every {
				continue
			}
			s.logf("load: db %d/%d in use, %d open, waited %d times (%s); %d files, %d goroutines",
				c.InUse, c.Max, c.Open, c.Waits, c.Waited.Round(time.Millisecond), openFiles(), runtime.NumGoroutine())
			waits, last = c.Waits, now
		}
	}
}
