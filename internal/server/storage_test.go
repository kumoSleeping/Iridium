package server

import (
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestStorageRepair(t *testing.T) {
	l := start(t)
	s := l.s
	// Never look at real home directories.
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("DSH_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", t.TempDir())
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "one"})
	l.waitReply("web", ch, "ok: one")
	id := l.agentOf(ch)
	if err := s.m.Stop(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st, err := s.ss.State(id)
		if err != nil || time.Now().After(end) {
			t.Fatal("holder exit", err)
		}
		if !st.Live {
			break
		}
	}
	if err := s.m.ArchiveBatch(t.Context(), []string{ch}, true); err != nil {
		t.Fatal(err)
	}
	path := "/v1/internal/storage"
	await := func() spaceReport {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var row spaceReport
			l.want(200, "web", "GET", path, nil, &row)
			if row.Error != "" || time.Now().After(end) {
				t.Fatal(row.Error, row.Running)
			}
			if row.Running == "" {
				return row
			}
		}
	}
	l.want(202, "web", "POST", path, spaceRequest{Action: "scan"}, nil)
	row := await()
	if len(row.Residual) != 1 || row.Residual[0] != id || row.Plan == "" {
		t.Fatalf("residuals: %v", row.Residual)
	}
	l.want(400, "web", "POST", path, spaceRequest{Action: "purge", Plan: row.Plan}, nil)
	req := spaceRequest{Action: "repair", Plan: row.Plan}
	l.want(202, "web", "POST", path, req, nil)
	if got := await(); len(got.Residual) != 0 || s.ch.In(ch, id) {
		t.Fatal("repair incomplete")
	}
	l.want(409, "web", "POST", path, req, nil)
}
